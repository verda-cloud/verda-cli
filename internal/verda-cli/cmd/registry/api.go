// Copyright 2026 Verda Cloud Oy
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package registry

import (
	"context"
	"fmt"
	"sort"
	"time"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// Session is the cobra-free entry point for non-CLI surfaces (cmd/mcp). It
// carries the resolved credentials plus the Harbor and Docker-v2 clients, and
// its methods reuse the RunE bodies' pre-flight, lookup and error-translation
// plumbing — import, never mirror. One Session per call: it holds no state
// beyond its clients, so concurrent sessions are independent.
type Session struct {
	Creds  *options.RegistryCredentials
	lister RepositoryLister
	reg    Registry
}

// OpenSession resolves credentials exactly like a registry subcommand RunE:
// profile ("" = active profile), credentials file ("" = env / default path),
// then the expiry pre-flight and the project-id requirement. Every failure is
// a *cmdutil.AgentError (registry_not_configured / registry_credential_expired).
func OpenSession(profile, credentialsFile string) (*Session, error) {
	creds, err := options.LoadRegistryCredentialsForProfile(credentialsFilePath(credentialsFile), resolveProfile(profile))
	if err != nil {
		return nil, checkExpiry(nil)
	}
	if err := checkExpiry(creds); err != nil {
		return nil, err
	}
	if creds.ProjectID == "" {
		return nil, errNoProjectID()
	}
	return NewSessionWith(creds, buildHarborLister(creds, RetryConfig{}), buildClient(creds, RetryConfig{})), nil
}

// NewSessionWith builds a Session over explicit clients; tests in other
// packages use it to inject fakes without reaching the package swap points.
func NewSessionWith(creds *options.RegistryCredentials, lister RepositoryLister, reg Registry) *Session {
	return &Session{Creds: creds, lister: lister, reg: reg}
}

// Status is `verda registry show` as a document: credential presence,
// endpoint, project and expiry for the resolved profile. It never fails —
// "not configured" is a status, not an error — and never includes the secret.
func Status(profile, credentialsFile string) map[string]any {
	payload, _ := statusPayload(resolveProfile(profile), credentialsFilePath(credentialsFile))
	return payload
}

func errNoProjectID() error {
	return &cmdutil.AgentError{
		Code: kindRegistryNotConfigured,
		Message: "Active credential has no project id. Re-run `verda registry configure` " +
			"with the docker-login string from the Verda UI.",
		ExitCode: cmdutil.ExitBadArgs,
	}
}

// RepositoryListing is Session.ListRepositories' result: `registry ls -o json`
// plus the endpoint, so a caller can build pull references without a second
// call.
type RepositoryListing struct {
	Project      string           `json:"project"`
	Endpoint     string           `json:"endpoint"`
	Repositories []RepositoryInfo `json:"repositories"`
}

// ListRepositories lists every repository in the credential's project,
// sorted by name (the same Harbor path `registry ls` takes).
func (s *Session) ListRepositories(ctx context.Context) (*RepositoryListing, error) {
	repos, err := s.lister.ListRepositories(ctx, s.Creds.ProjectID)
	if err != nil {
		return nil, translateErrorWithExpiry(err, s.Creds)
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].Name < repos[j].Name })
	if repos == nil {
		repos = []RepositoryInfo{}
	}
	return &RepositoryListing{Project: s.Creds.ProjectID, Endpoint: s.Creds.Endpoint, Repositories: repos}, nil
}

// Metadata sources for TagListing: Harbor's artifact API (digest, size and
// push time in one call) or the Docker v2 tag list plus per-tag HEAD (what
// `registry tags` uses; no push time) when Harbor denies the artifact read.
const (
	MetadataSourceHarbor   = "harbor"
	MetadataSourceRegistry = "registry"
)

// TagInfo is one tag of a repository. Digest and Size are empty past the
// metadata cap on the registry path; PushedAt is only known from Harbor.
type TagInfo struct {
	Tag      string     `json:"tag"`
	Digest   string     `json:"digest,omitempty"`
	Size     int64      `json:"size,omitempty"`
	PushedAt *time.Time `json:"pushed_at,omitempty"`
	PullRef  string     `json:"pull_ref"`
}

// TagListing is Session.ListTags' result. Tags are newest first when push
// times are known, else lexical. UntaggedDigests lists artifacts no tag
// points at (SBOMs, referrers, orphaned manifests) so they stay deletable.
type TagListing struct {
	Repository      string    `json:"repository"`
	PullBase        string    `json:"pull_base"`
	Tags            []TagInfo `json:"tags"`
	UntaggedDigests []string  `json:"untagged_digests,omitempty"`
	MetadataSource  string    `json:"metadata_source"`
	MetadataCapped  bool      `json:"metadata_capped,omitempty"`
}

// ListTags lists the tags of rawRepo (short "app" or full
// "vccr.io/<project>/app"; a tag or digest suffix is ignored). metadataCap
// bounds the per-tag HEAD lookups on the registry fallback path only
// (0 = unlimited), mirroring `registry tags --limit`.
func (s *Session) ListTags(ctx context.Context, rawRepo string, metadataCap int) (*TagListing, error) {
	ref, err := s.resolveRepository(rawRepo)
	if err != nil {
		return nil, err
	}
	fullRepo := ref.FullRepository()
	base := repoPullBase(s.Creds.Endpoint, s.Creds.ProjectID, &RepositoryInfo{FullName: fullRepo})

	arts, artErr := s.lister.ListArtifacts(ctx, s.Creds.ProjectID, ref.Repository)
	switch {
	case artErr == nil:
		return tagListingFromArtifacts(ref.Repository, base, arts), nil
	case isAccessDenied(artErr):
		// Same fallback interactive ls takes: the v2 tag list usually works
		// for a credential whose Harbor artifact permission is missing.
		return s.tagListingViaRegistry(ctx, ref.Repository, fullRepo, base, metadataCap)
	default:
		return nil, translateErrorWithExpiry(artErr, s.Creds)
	}
}

// resolveRepository expands rawRepo against the session credentials and
// rejects references to another project (the Harbor calls are scoped to the
// credential's project, so a foreign ref would silently list the wrong one).
func (s *Session) resolveRepository(rawRepo string) (Ref, error) {
	ref, err := Normalize(rawRepo, s.Creds)
	if err != nil {
		return Ref{}, &cmdutil.AgentError{
			Code:     kindRegistryInvalidReference,
			Message:  err.Error(),
			ExitCode: cmdutil.ExitBadArgs,
		}
	}
	if ref.Project != "" && ref.Project != s.Creds.ProjectID {
		return Ref{}, &cmdutil.AgentError{
			Code: kindRegistryInvalidReference,
			Message: fmt.Sprintf(
				"Reference points at project %q but the active credential is for project %q.",
				ref.Project, s.Creds.ProjectID,
			),
			ExitCode: cmdutil.ExitBadArgs,
		}
	}
	return ref, nil
}

func tagListingFromArtifacts(repo, base string, arts []ArtifactInfo) *TagListing {
	sorted := make([]ArtifactInfo, len(arts))
	copy(sorted, arts)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].PushTime.After(sorted[j].PushTime) })

	out := &TagListing{Repository: repo, PullBase: base, Tags: []TagInfo{}, MetadataSource: MetadataSourceHarbor}
	for i := range sorted {
		a := &sorted[i]
		if len(a.Tags) == 0 {
			out.UntaggedDigests = append(out.UntaggedDigests, a.Digest)
			continue
		}
		var pushed *time.Time
		if !a.PushTime.IsZero() {
			t := a.PushTime
			pushed = &t
		}
		for _, tag := range a.Tags {
			out.Tags = append(out.Tags, TagInfo{
				Tag: tag, Digest: a.Digest, Size: a.Size, PushedAt: pushed, PullRef: base + ":" + tag,
			})
		}
	}
	return out
}

func (s *Session) tagListingViaRegistry(ctx context.Context, repo, fullRepo, base string, metadataCap int) (*TagListing, error) {
	tags, err := s.reg.Tags(ctx, fullRepo)
	if err != nil {
		return nil, translateErrorWithExpiry(err, s.Creds)
	}
	sort.Strings(tags)
	if metadataCap <= 0 {
		metadataCap = len(tags)
	}
	rows, err := fetchTagRows(ctx, s.reg, fullRepo, tags, metadataCap)
	if err != nil {
		return nil, translateErrorWithExpiry(err, s.Creds)
	}
	out := &TagListing{
		Repository:     repo,
		PullBase:       base,
		Tags:           make([]TagInfo, 0, len(rows)),
		MetadataSource: MetadataSourceRegistry,
		MetadataCapped: metadataCap < len(tags),
	}
	for i := range rows {
		out.Tags = append(out.Tags, TagInfo{
			Tag: rows[i].Tag, Digest: rows[i].Digest, Size: rows[i].Size, PullRef: base + ":" + rows[i].Tag,
		})
	}
	return out, nil
}

// Delete removes a repository (target "REPOSITORY") or one image
// ("REPOSITORY:TAG" / "REPOSITORY@DIGEST") — the non-interactive core of
// `registry delete --yes`. The caller owns confirmation: this method performs
// the delete unconditionally. The pre-delete artifact lookup is best-effort
// and only enriches the result.
func (s *Session) Delete(ctx context.Context, target string) (*DeleteResult, error) {
	dt, err := resolveDeleteTarget(target, s.Creds)
	if err != nil {
		return nil, err
	}
	project := s.Creds.ProjectID

	if dt.isArtifact {
		art := lookupArtifact(ctx, s.lister, project, dt.repository, dt.reference)
		if err := s.lister.DeleteArtifact(ctx, project, dt.repository, dt.reference); err != nil {
			return nil, translateErrorWithExpiry(err, s.Creds)
		}
		res := newArtifactDeleteResult(dt.repository, dt.reference, art)
		return &res, nil
	}

	artifactCount := -1
	if arts, lerr := s.lister.ListArtifacts(ctx, project, dt.repository); lerr == nil {
		artifactCount = len(arts)
	}
	if err := s.lister.DeleteRepository(ctx, project, dt.repository); err != nil {
		return nil, translateErrorWithExpiry(err, s.Creds)
	}
	res := newRepositoryDeleteResult(dt.repository, artifactCount)
	return &res, nil
}
