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

package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/registry"
	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// fakeHarbor is a RepositoryLister that records calls; the MCP tests only
// need the plumbing (gate, args, envelope), the registry package tests cover
// the listing / delete semantics behind registry.Session.
type fakeHarbor struct {
	repos     []registry.RepositoryInfo
	artifacts map[string][]registry.ArtifactInfo
	err       error // returned by every method when set
	calls     int
	deleted   []string
}

func (f *fakeHarbor) ListRepositories(_ context.Context, _ string) ([]registry.RepositoryInfo, error) {
	f.calls++
	return f.repos, f.err
}

func (f *fakeHarbor) ListArtifacts(_ context.Context, _, repo string) ([]registry.ArtifactInfo, error) {
	f.calls++
	return f.artifacts[repo], f.err
}

func (f *fakeHarbor) DeleteRepository(_ context.Context, _, repo string) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	f.deleted = append(f.deleted, repo)
	return nil
}

func (f *fakeHarbor) DeleteArtifact(_ context.Context, _, repo, ref string) error {
	f.calls++
	if f.err != nil {
		return f.err
	}
	f.deleted = append(f.deleted, repo+":"+ref)
	return nil
}

func registryTestCreds() *options.RegistryCredentials {
	return &options.RegistryCredentials{
		Username: "vcr-proj+cli", Secret: "s3cret", Endpoint: "vccr.io", ProjectID: "proj",
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}
}

// newRegistryServer wires a Server whose registry session is backed by the
// fake; gotProfile records what the handler asked to open.
func newRegistryServer(t *testing.T, harbor *fakeHarbor) (*Server, *string) {
	t.Helper()
	s := NewServer(nil)
	gotProfile := new(string)
	s.registryOpen = func(profile string) (*registry.Session, error) {
		*gotProfile = profile
		return registry.NewSessionWith(registryTestCreds(), harbor, nil), nil
	}
	s.registryStatus = func(profile string) map[string]any {
		*gotProfile = profile
		return map[string]any{"registry_configured": true, "profile": profile, "project_id": "proj"}
	}
	return s, gotProfile
}

func TestRegistryStatusTool(t *testing.T) {
	t.Parallel()
	s, gotProfile := newRegistryServer(t, &fakeHarbor{})

	out := parseSuccess(t, call(t, s.handleRegistryStatus, "registry_status", map[string]any{"profile": "staging"}))
	if out["registry_configured"] != true || *gotProfile != "staging" {
		t.Fatalf("status = %v (profile %q)", out, *gotProfile)
	}
	assertFieldError(t, call(t, s.handleRegistryStatus, "registry_status", map[string]any{"profile": 1}), "profile")
}

func TestListRegistryRepositoriesTool(t *testing.T) {
	t.Parallel()
	harbor := &fakeHarbor{repos: []registry.RepositoryInfo{{Name: "my-app", FullName: "proj/my-app", ArtifactCount: 3}}}
	s, gotProfile := newRegistryServer(t, harbor)

	out := parseSuccess(t, call(t, s.handleListRegistryRepositories, "list_registry_repositories", map[string]any{}))
	if *gotProfile != "" || out["project"] != "proj" || out["endpoint"] != "vccr.io" {
		t.Fatalf("listing = %v (profile %q)", out, *gotProfile)
	}
	if got := dig(t, out, "repositories", 0, "name"); got != "my-app" {
		t.Fatalf("repositories[0].name = %v", got)
	}
	assertFieldError(t, call(t, s.handleListRegistryRepositories, "list_registry_repositories", map[string]any{"profile": 1}), "profile")
}

func TestListRegistryTagsTool(t *testing.T) {
	t.Parallel()
	harbor := &fakeHarbor{artifacts: map[string][]registry.ArtifactInfo{
		"my-app": {{Digest: "sha256:abc", Tags: []string{"v1"}, Size: 42, PushTime: time.Now()}},
	}}
	s, _ := newRegistryServer(t, harbor)

	assertToolErrorCode(t, call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{}), "MISSING_REQUIRED_FLAGS")
	assertFieldError(t, call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{"repository": "my-app", "limit": "50"}), "limit")
	assertFieldError(t, call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{"repository": "my-app", "limit": -1}), "limit")
	assertFieldError(t, call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{"repository": "my-app", "limit": 2.5}), "limit")

	// A JSON number limit is accepted (its effect, the metadata cap on the
	// registry fallback, is covered in cmd/registry's Session tests).
	parseSuccess(t, call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{"repository": "my-app", "limit": float64(10), "profile": "staging"}))

	out := parseSuccess(t, call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{"repository": "my-app"}))
	if out["pull_base"] != "vccr.io/proj/my-app" || out["metadata_source"] != registry.MetadataSourceHarbor {
		t.Fatalf("listing = %v", out)
	}
	if got := dig(t, out, "tags", 0, "pull_ref"); got != "vccr.io/proj/my-app:v1" {
		t.Fatalf("tags[0].pull_ref = %v", got)
	}

	// Registry errors keep their registry_* code through the envelope.
	res := call(t, s.handleListRegistryTags, "list_registry_tags", map[string]any{"repository": "vccr.io/other/my-app"})
	assertToolErrorCode(t, res, "registry_invalid_reference")
}

func TestDeleteRegistryImageConfirmGate(t *testing.T) {
	t.Parallel()
	harbor := &fakeHarbor{artifacts: map[string][]registry.ArtifactInfo{
		"my-app": {{Digest: "sha256:abc", Tags: []string{"v1", "stable"}}},
	}}
	s, _ := newRegistryServer(t, harbor)
	opened := false
	inner := s.registryOpen
	s.registryOpen = func(profile string) (*registry.Session, error) {
		opened = true
		return inner(profile)
	}

	assertToolErrorCode(t, call(t, s.handleDeleteRegistryImage, "delete_registry_image", map[string]any{"target": "my-app"}), "CONFIRMATION_REQUIRED")
	assertToolErrorCode(t, call(t, s.handleDeleteRegistryImage, "delete_registry_image", map[string]any{"target": "my-app", "confirm": false}), "CONFIRMATION_REQUIRED")
	if opened || harbor.calls != 0 {
		t.Fatal("a refused delete must not open credentials or reach Harbor")
	}
	assertToolErrorCode(t, call(t, s.handleDeleteRegistryImage, "delete_registry_image", map[string]any{"confirm": true}), "MISSING_REQUIRED_FLAGS")

	out := parseSuccess(t, call(t, s.handleDeleteRegistryImage, "delete_registry_image", map[string]any{"target": "my-app:v1", "confirm": true}))
	if out["action"] != "delete_artifact" || out["digest"] != "sha256:abc" || out["status"] != statusCompleted {
		t.Fatalf("result = %v", out)
	}
	if len(harbor.deleted) != 1 || harbor.deleted[0] != "my-app:v1" {
		t.Fatalf("deleted = %v", harbor.deleted)
	}

	out = parseSuccess(t, call(t, s.handleDeleteRegistryImage, "delete_registry_image", map[string]any{"target": "my-app", "confirm": true}))
	if out["action"] != "delete_repository" || out["deleted_artifacts"] != float64(1) {
		t.Fatalf("result = %v", out)
	}
}

func TestRegistryToolsSurfaceNotConfigured(t *testing.T) {
	t.Parallel()
	s := NewServer(nil)
	s.registryOpen = func(string) (*registry.Session, error) {
		return nil, &cmdutil.AgentError{Code: "registry_not_configured", Message: "Run `verda registry configure` first."}
	}
	for name, h := range map[string]func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error){
		"list_registry_repositories": s.handleListRegistryRepositories,
		"list_registry_tags":         s.handleListRegistryTags,
		"delete_registry_image":      s.handleDeleteRegistryImage,
	} {
		res := call(t, h, name, map[string]any{"repository": "x", "target": "x", "confirm": true})
		details := toolErrorDetails(t, res, "registry_not_configured")
		if msg := resultText(t, res); !strings.Contains(msg, "verda registry configure") {
			t.Errorf("%s: message must point at the CLI, got %s (details %v)", name, msg, details)
		}
	}
}

// Harbor failures after the session opened keep their registry_* code; no
// handler wraps or re-classifies them.
func TestRegistryToolsSurfaceSessionErrors(t *testing.T) {
	t.Parallel()
	harbor := &fakeHarbor{err: &cmdutil.AgentError{Code: "registry_delete_blocked", Message: "Tag immutability policy blocks this delete."}}
	s, _ := newRegistryServer(t, harbor)

	for name, h := range map[string]func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error){
		"list_registry_repositories": s.handleListRegistryRepositories,
		"list_registry_tags":         s.handleListRegistryTags,
		"delete_registry_image":      s.handleDeleteRegistryImage,
	} {
		res := call(t, h, name, map[string]any{"repository": "my-app", "target": "my-app:v1", "confirm": true})
		assertToolErrorCode(t, res, "registry_delete_blocked")
		if msg := resultText(t, res); !strings.Contains(msg, "immutability") {
			t.Errorf("%s: Harbor message lost: %s", name, msg)
		}
	}
	if len(harbor.deleted) != 0 {
		t.Fatalf("a failed delete must not be recorded as done: %v", harbor.deleted)
	}
}
