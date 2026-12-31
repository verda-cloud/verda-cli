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

	"github.com/mark3labs/mcp-go/mcp"

	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/registry"
)

// Container registry (vccr.io) tools: `verda registry` without the TUI. They
// authenticate with the registry credentials `verda registry configure` saved,
// not the API client — verdaClient() is never touched here. Harbor calls are
// control-plane and run under apiContext. push / copy are deliberately absent:
// a multi-GB transfer outlives --timeout and has no progress channel over MCP.
//
// No per-call profile: like every other tool, the registry tools act as the
// profile the server started with (--auth.profile / VERDA_PROFILE / config),
// which registry.OpenSession resolves from an empty override.
//
// registryOpen / registryStatus default to the registry package; tests swap
// them (set before serving, read-only after — no clientOnce needed).
type registryOpenFn func() (*registry.Session, error)

type registryStatusFn func() map[string]any

func (s *Server) registerRegistryTools() {
	s.mcpServer.AddTool(
		mcp.NewTool("registry_status",
			readOnlyTool(),
			mcp.WithDescription("Show whether Verda Container Registry (vccr.io) credentials are configured for the server's profile: endpoint, project id, username and expiry. Never returns the secret. Call this first when a registry tool reports registry_not_configured or registry_credential_expired; credentials are configured with `verda registry configure`."),
		),
		s.handleRegistryStatus,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("list_registry_repositories",
			readOnlyTool(),
			mcp.WithDescription("List repositories in the Verda Container Registry project of the configured credentials (verda registry ls), with artifact and pull counts. Pull references are `<endpoint>/<project>/<name>:<tag>`; list_registry_tags gives them per tag."),
		),
		s.handleListRegistryRepositories,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("list_registry_tags",
			readOnlyTool(),
			mcp.WithDescription("List the tags of one repository in the Verda Container Registry (verda registry tags): digest, size, push time and the full pull reference per tag, newest first, plus untagged artifact digests. Use a pull_ref as `image` in create_container / create_batchjob. metadata_source is \"harbor\"; it is \"registry\" (no push times, metadata capped by limit) when the credential cannot read Harbor image details."),
			mcp.WithString("repository", mcp.Required(), mcp.Description("Repository name from list_registry_repositories (e.g. my-app) or a full reference (vccr.io/<project>/my-app); a tag suffix is ignored")),
			mcp.WithNumber("limit", mcp.Description("Cap on per-tag metadata lookups on the registry fallback path (default 50, 0 = unlimited)")),
		),
		s.handleListRegistryTags,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("delete_registry_image",
			destructiveTool(),
			mcp.WithDescription("Delete from the Verda Container Registry (irreversible). REQUIRES confirm: true. target REPOSITORY deletes the whole repository with every image and tag; REPOSITORY:TAG or REPOSITORY@DIGEST deletes that image — and every other tag pointing at the same digest. Fails with registry_delete_blocked when a tag immutability or retention policy forbids it."),
			mcp.WithString("target", mcp.Required(), mcp.Description("REPOSITORY, REPOSITORY:TAG or REPOSITORY@DIGEST (short names expand to the credential's project)")),
			mcp.WithBoolean("confirm", mcp.Required(), mcp.Description(confirmParamHint)),
		),
		s.handleDeleteRegistryImage,
	)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleRegistryStatus(_ context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return jsonResult(s.registryStatus())
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleListRegistryRepositories(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	sess, err := s.registryOpen()
	if err != nil {
		return toolErrorResult(err), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	listing, err := sess.ListRepositories(ctx)
	if err != nil {
		return toolErrorResult(err), nil
	}
	return jsonResult(listing)
}

// registryTagsDefaultLimit mirrors `registry tags --limit`'s default.
const registryTagsDefaultLimit = 50

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleListRegistryTags(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	r := &argReader{a: args(req)}
	repo := r.reqStr("repository")
	limit := r.intPtr("limit")
	if r.err != nil {
		return toolErrorResult(r.err), nil
	}
	metaCap := registryTagsDefaultLimit
	if limit != nil {
		metaCap = *limit
	}

	sess, err := s.registryOpen()
	if err != nil {
		return toolErrorResult(err), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	listing, err := sess.ListTags(ctx, repo, metaCap)
	if err != nil {
		return toolErrorResult(err), nil
	}
	return jsonResult(listing)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleDeleteRegistryImage(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	r := &argReader{a: args(req)}
	target := r.reqStr("target")
	confirm := r.boolean("confirm")
	if r.err != nil {
		return toolErrorResult(r.err), nil
	}
	// Gate before credentials are even read: a refused call has no side effects.
	if !confirm {
		return toolErrorResult(confirmationRequiredError("delete_registry_image")), nil
	}

	sess, err := s.registryOpen()
	if err != nil {
		return toolErrorResult(err), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	result, err := sess.Delete(ctx, target)
	if err != nil {
		return toolErrorResult(err), nil
	}
	return jsonResult(result)
}
