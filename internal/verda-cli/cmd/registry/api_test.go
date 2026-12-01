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
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

func sessionCreds(host string) *options.RegistryCredentials {
	return &options.RegistryCredentials{
		Username:  "vcr-proj+cli",
		Secret:    "s3cret",
		Endpoint:  host,
		ProjectID: "proj",
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}
}

func agentCode(t *testing.T, err error) string {
	t.Helper()
	var ae *cmdutil.AgentError
	if !errors.As(err, &ae) {
		t.Fatalf("expected AgentError, got %T: %v", err, err)
	}
	return ae.Code
}

func writeCredsAt(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOpenSession_PreFlight(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		_, err := OpenSession("default", filepath.Join(t.TempDir(), "nope"))
		if got := agentCode(t, err); got != kindRegistryNotConfigured {
			t.Fatalf("code = %s", got)
		}
	})
	t.Run("expired", func(t *testing.T) {
		_, err := OpenSession("default", writeCredsAt(t, expiredLsCredsBody("vccr.io")))
		if got := agentCode(t, err); got != kindRegistryCredentialExpired {
			t.Fatalf("code = %s", got)
		}
	})
	t.Run("no project id", func(t *testing.T) {
		_, err := OpenSession("default", writeCredsAt(t, healthyVCRCredsBody("vccr.io", "")))
		if got := agentCode(t, err); got != kindRegistryNotConfigured {
			t.Fatalf("code = %s", got)
		}
	})
	t.Run("ok", func(t *testing.T) {
		sess, err := OpenSession("default", writeCredsAt(t, validLsCredsBody("vccr.io", "proj")))
		if err != nil {
			t.Fatal(err)
		}
		if sess.Creds.ProjectID != "proj" || sess.lister == nil || sess.reg == nil {
			t.Fatalf("session not fully built: %+v", sess)
		}
	})
}

func TestStatus_NeverFailsAndNeverLeaksSecret(t *testing.T) {
	got := Status("default", filepath.Join(t.TempDir(), "nope"))
	if got["registry_configured"] != false || got["profile"] != "default" {
		t.Fatalf("unconfigured status = %v", got)
	}

	got = Status("default", writeCredsAt(t, validLsCredsBody("vccr.io", "proj")))
	if got["registry_configured"] != true || got["project_id"] != "proj" || got["endpoint"] != "vccr.io" {
		t.Fatalf("configured status = %v", got)
	}
	if _, has := got["expires_at"]; !has {
		t.Error("expires_at missing")
	}
	for k, v := range got {
		if s, ok := v.(string); ok && s == "s3cret" {
			t.Fatalf("secret leaked under %q", k)
		}
	}
}

func TestSession_ListRepositories(t *testing.T) {
	lister := &fakeLister{repos: []RepositoryInfo{
		{Name: "zeta", FullName: "proj/zeta"},
		{Name: "alpha", FullName: "proj/alpha", ArtifactCount: 2},
	}}
	sess := NewSessionWith(sessionCreds("vccr.io"), lister, nil)

	got, err := sess.ListRepositories(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if lister.gotProject != "proj" || got.Project != "proj" || got.Endpoint != "vccr.io" {
		t.Fatalf("listing = %+v (project asked: %q)", got, lister.gotProject)
	}
	if len(got.Repositories) != 2 || got.Repositories[0].Name != "alpha" {
		t.Fatalf("expected sorted repositories, got %+v", got.Repositories)
	}

	empty := NewSessionWith(sessionCreds("vccr.io"), &fakeLister{}, nil)
	got, err = empty.ListRepositories(context.Background())
	if err != nil || got.Repositories == nil || len(got.Repositories) != 0 {
		t.Fatalf("empty project must marshal as [], got %+v (%v)", got, err)
	}
}

func TestSession_ListTags_Harbor(t *testing.T) {
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := old.Add(48 * time.Hour)
	lister := &fakeLister{artifactsByRepo: map[string][]ArtifactInfo{
		"my-app": {
			{Digest: "sha256:old", Tags: []string{"v1"}, Size: 10, PushTime: old},
			{Digest: "sha256:orphan", Size: 5},
			{Digest: "sha256:new", Tags: []string{"v2", "latest"}, Size: 20, PushTime: newer},
		},
	}}
	sess := NewSessionWith(sessionCreds("vccr.io"), lister, nil)

	got, err := sess.ListTags(context.Background(), "my-app:ignored-tag", 0)
	if err != nil {
		t.Fatal(err)
	}
	if lister.gotArtifactRepo != "my-app" {
		t.Fatalf("asked Harbor for %q", lister.gotArtifactRepo)
	}
	if got.Repository != "my-app" || got.PullBase != "vccr.io/proj/my-app" || got.MetadataSource != MetadataSourceHarbor {
		t.Fatalf("listing = %+v", got)
	}
	if len(got.Tags) != 3 || got.Tags[0].Tag != "v2" || got.Tags[1].Tag != "latest" || got.Tags[2].Tag != "v1" {
		t.Fatalf("expected newest-first tag rows, got %+v", got.Tags)
	}
	if got.Tags[0].PullRef != "vccr.io/proj/my-app:v2" || got.Tags[0].Digest != "sha256:new" || got.Tags[0].PushedAt == nil {
		t.Fatalf("row = %+v", got.Tags[0])
	}
	if len(got.UntaggedDigests) != 1 || got.UntaggedDigests[0] != "sha256:orphan" {
		t.Fatalf("untagged = %v", got.UntaggedDigests)
	}

	// A full reference to the credential's project is accepted; another
	// project is refused before any call.
	if _, err := sess.ListTags(context.Background(), "vccr.io/proj/my-app", 0); err != nil {
		t.Fatalf("full ref: %v", err)
	}
	_, err = sess.ListTags(context.Background(), "vccr.io/other/my-app", 0)
	if got := agentCode(t, err); got != kindRegistryInvalidReference {
		t.Fatalf("cross-project code = %s", got)
	}
}

func TestSession_ListTags_RegistryFallback(t *testing.T) {
	reg, host := newTestRegistry(t)
	writeRandomImage(t, reg, host+"/proj/my-app:v1")
	writeRandomImage(t, reg, host+"/proj/my-app:v2")
	writeRandomImage(t, reg, host+"/proj/my-app:v3")

	creds := sessionCreds(host)
	denied := &fakeLister{artifactsErr: &cmdutil.AgentError{Code: kindRegistryAccessDenied, Message: "403"}}
	sess := NewSessionWith(creds, denied, buildClient(creds, RetryConfig{}))

	got, err := sess.ListTags(context.Background(), "my-app", 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.MetadataSource != MetadataSourceRegistry || !got.MetadataCapped {
		t.Fatalf("expected capped registry fallback, got %+v", got)
	}
	if len(got.Tags) != 3 || got.Tags[0].Tag != "v1" || got.Tags[2].Tag != "v3" {
		t.Fatalf("tags = %+v", got.Tags)
	}
	if got.Tags[0].Digest == "" || got.Tags[0].Size == 0 || got.Tags[2].Digest != "" {
		t.Fatalf("metadata cap not honored: %+v", got.Tags)
	}
	if got.Tags[0].PullRef != host+"/proj/my-app:v1" || got.Tags[0].PushedAt != nil {
		t.Fatalf("row = %+v", got.Tags[0])
	}

	// A non-permission Harbor failure is surfaced, not papered over.
	boom := &fakeLister{artifactsErr: &cmdutil.AgentError{Code: kindRegistryInternalError, Message: "500"}}
	_, err = NewSessionWith(creds, boom, nil).ListTags(context.Background(), "my-app", 0)
	if got := agentCode(t, err); got != kindRegistryInternalError {
		t.Fatalf("code = %s", got)
	}
}

// sessionDeleteDigest: ggcr validates digests, so the fixture carries a
// real-shaped one.
var sessionDeleteDigest = "sha256:" + strings.Repeat("b", 64)

func newDeleteLister() *fakeLister {
	return &fakeLister{artifactsByRepo: map[string][]ArtifactInfo{
		"my-app": {
			{Digest: "sha256:aaa", Tags: []string{"v1", "stable"}},
			{Digest: sessionDeleteDigest, Tags: []string{"v2"}},
		},
	}}
}

func TestSession_DeleteRepository(t *testing.T) {
	lister := newDeleteLister()
	res, err := NewSessionWith(sessionCreds("vccr.io"), lister, nil).Delete(context.Background(), "my-app")
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != deleteActionRepository || res.Repository != "my-app" || res.DeletedArtifacts != 2 || res.Status != "completed" {
		t.Fatalf("result = %+v", res)
	}
	if len(lister.deletedRepos) != 1 || lister.deletedRepos[0] != "my-app" || len(lister.deletedArtifacts) != 0 {
		t.Fatalf("lister calls: repos=%v artifacts=%v", lister.deletedRepos, lister.deletedArtifacts)
	}

	blocked := newDeleteLister()
	blocked.deleteRepoErr = &cmdutil.AgentError{Code: kindRegistryDeleteBlocked, Message: "412"}
	_, err = NewSessionWith(sessionCreds("vccr.io"), blocked, nil).Delete(context.Background(), "my-app")
	if got := agentCode(t, err); got != kindRegistryDeleteBlocked {
		t.Fatalf("code = %s", got)
	}
}

func TestSession_DeleteArtifact(t *testing.T) {
	lister := newDeleteLister()
	sess := NewSessionWith(sessionCreds("vccr.io"), lister, nil)

	res, err := sess.Delete(context.Background(), "my-app:v1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Action != deleteActionArtifact || res.Reference != "v1" || res.Digest != "sha256:aaa" || len(res.RemovedTags) != 2 {
		t.Fatalf("tag result = %+v", res)
	}

	res, err = sess.Delete(context.Background(), "my-app@"+sessionDeleteDigest)
	if err != nil {
		t.Fatal(err)
	}
	if res.Reference != sessionDeleteDigest || len(res.RemovedTags) != 1 || res.RemovedTags[0] != "v2" {
		t.Fatalf("digest result = %+v", res)
	}

	want := []fakeDeletedArtifact{{Repo: "my-app", Reference: "v1"}, {Repo: "my-app", Reference: sessionDeleteDigest}}
	if len(lister.deletedRepos) != 0 || len(lister.deletedArtifacts) != 2 || lister.deletedArtifacts[0] != want[0] || lister.deletedArtifacts[1] != want[1] {
		t.Fatalf("lister calls: repos=%v artifacts=%v", lister.deletedRepos, lister.deletedArtifacts)
	}
}

func TestSession_DeleteCrossProjectRefusedBeforeAnyCall(t *testing.T) {
	lister := newDeleteLister()
	_, err := NewSessionWith(sessionCreds("vccr.io"), lister, nil).Delete(context.Background(), "vccr.io/other/my-app")
	if got := agentCode(t, err); got != kindRegistryInvalidReference {
		t.Fatalf("code = %s", got)
	}
	if len(lister.deletedRepos)+len(lister.deletedArtifacts) != 0 {
		t.Fatal("refused delete must not reach the lister")
	}
}

func TestSession_ListRepositories_ErrorTranslated(t *testing.T) {
	// A pre-translated Harbor error keeps its code.
	boom := &fakeLister{err: &cmdutil.AgentError{Code: kindRegistryInternalError, Message: "500"}}
	_, err := NewSessionWith(sessionCreds("vccr.io"), boom, nil).ListRepositories(context.Background())
	if got := agentCode(t, err); got != kindRegistryInternalError {
		t.Fatalf("code = %s", got)
	}

	// A 401 against a credential that expired after the session opened is
	// reported as expired, not as a generic auth failure.
	creds := sessionCreds("vccr.io")
	creds.ExpiresAt = time.Now().Add(-time.Hour)
	unauth := &fakeLister{err: newTransportError(401, transport.UnauthorizedErrorCode, "unauthorized", nil)}
	_, err = NewSessionWith(creds, unauth, nil).ListRepositories(context.Background())
	if got := agentCode(t, err); got != kindRegistryCredentialExpired {
		t.Fatalf("code = %s", got)
	}
}

func TestSession_ListTags_InvalidReferenceRefusedBeforeAnyCall(t *testing.T) {
	lister := &fakeLister{}
	_, err := NewSessionWith(sessionCreds("vccr.io"), lister, nil).ListTags(context.Background(), "my app", 0)
	if got := agentCode(t, err); got != kindRegistryInvalidReference {
		t.Fatalf("code = %s", got)
	}
	if lister.gotArtifactRepo != "" {
		t.Fatal("an invalid reference must not reach Harbor")
	}
}

func TestSession_ListTags_RegistryFallbackUnlimitedAndUnknownRepo(t *testing.T) {
	reg, host := newTestRegistry(t)
	writeRandomImage(t, reg, host+"/proj/my-app:v1")
	writeRandomImage(t, reg, host+"/proj/my-app:v2")

	creds := sessionCreds(host)
	denied := &fakeLister{artifactsErr: &cmdutil.AgentError{Code: kindRegistryAccessDenied, Message: "403"}}
	sess := NewSessionWith(creds, denied, buildClient(creds, RetryConfig{}))

	// metadataCap 0 means unlimited: every row carries its digest.
	got, err := sess.ListTags(context.Background(), "my-app", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.MetadataCapped || len(got.Tags) != 2 {
		t.Fatalf("expected an uncapped listing of 2 tags, got %+v", got)
	}
	for i := range got.Tags {
		if got.Tags[i].Digest == "" || got.Tags[i].Size == 0 {
			t.Fatalf("row %d missing metadata: %+v", i, got.Tags[i])
		}
	}

	// A repository the registry does not know: the v2 tag-list failure is
	// translated instead of leaking a transport error.
	_, err = sess.ListTags(context.Background(), "ghost", 0)
	if got := agentCode(t, err); got != kindRegistryRepoNotFound {
		t.Fatalf("code = %s", got)
	}
}

func TestSession_DeleteArtifact_ErrorAndBestEffortLookup(t *testing.T) {
	// Harbor refuses the delete (immutable tag / retention): code preserved.
	blocked := newDeleteLister()
	blocked.deleteArtifactErr = &cmdutil.AgentError{Code: kindRegistryDeleteBlocked, Message: "412"}
	_, err := NewSessionWith(sessionCreds("vccr.io"), blocked, nil).Delete(context.Background(), "my-app:v1")
	if got := agentCode(t, err); got != kindRegistryDeleteBlocked {
		t.Fatalf("code = %s", got)
	}

	// The pre-delete lookup failing must not stop the delete; the result just
	// carries no digest / removed tags.
	blind := newDeleteLister()
	blind.artifactsErr = &cmdutil.AgentError{Code: kindRegistryInternalError, Message: "500"}
	res, err := NewSessionWith(sessionCreds("vccr.io"), blind, nil).Delete(context.Background(), "my-app:v1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Digest != "" || res.RemovedTags != nil || len(blind.deletedArtifacts) != 1 {
		t.Fatalf("result = %+v, deletes = %v", res, blind.deletedArtifacts)
	}

	// A tag Harbor's listing does not know is still sent to Harbor (it is the
	// authority); only the enrichment is missing.
	lister := newDeleteLister()
	res, err = NewSessionWith(sessionCreds("vccr.io"), lister, nil).Delete(context.Background(), "my-app:ghost")
	if err != nil {
		t.Fatal(err)
	}
	if res.Reference != "ghost" || res.Digest != "" || len(lister.deletedArtifacts) != 1 || lister.deletedArtifacts[0].Reference != "ghost" {
		t.Fatalf("result = %+v, deletes = %v", res, lister.deletedArtifacts)
	}
}

func TestSession_DeleteInvalidReferenceRefusedBeforeAnyCall(t *testing.T) {
	lister := newDeleteLister()
	_, err := NewSessionWith(sessionCreds("vccr.io"), lister, nil).Delete(context.Background(), "my app:v1")
	if got := agentCode(t, err); got != kindRegistryInvalidReference {
		t.Fatalf("code = %s", got)
	}
	if lister.gotArtifactRepo != "" || len(lister.deletedRepos)+len(lister.deletedArtifacts) != 0 {
		t.Fatal("an invalid reference must not reach Harbor")
	}
}

// A tag deleted between the v2 tag list and its HEAD surfaces as a
// translated error on the fallback path, not as a raw transport error.
func TestSession_ListTags_RegistryFallbackHeadFailure(t *testing.T) {
	reg := &tagsOnlyRegistry{
		tagsFn: func(_ context.Context, _ string) ([]string, error) { return []string{"v1"}, nil },
		headFn: func(_ context.Context, _ string) (*v1.Descriptor, error) {
			return nil, newTransportError(404, transport.ManifestUnknownErrorCode, "manifest unknown", nil)
		},
	}
	denied := &fakeLister{artifactsErr: &cmdutil.AgentError{Code: kindRegistryAccessDenied, Message: "403"}}
	_, err := NewSessionWith(sessionCreds("vccr.io"), denied, reg).ListTags(context.Background(), "my-app", 0)
	if got := agentCode(t, err); got != kindRegistryTagNotFound {
		t.Fatalf("code = %s", got)
	}
}
