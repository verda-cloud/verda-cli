# MCP Server Knowledge

## Quick Reference
- Command: `verda mcp serve` (stdio) — registered in `mcp.go`
- Client: lazy `clientFunc` resolved on first tool call, cached via `sync.Once` (both value and error are latched)
- Handlers never return Go errors for expected failures: they return `mcp.NewToolResultError(...)` (isError=true) so the agent sees the message
- Argument contract errors use `toolErrorResult` → JSON envelope `{"error": {code, message, details}}` mirroring `docs/agent-errors.md`

## Domain-Specific Rules

### Concurrency
- mcp-go dispatches tool calls on a worker pool — every handler may run concurrently
- ALL lazy/shared state goes through `Server.clientOnce` (`server.go`). Do not add check-then-set fields to `Server`
- Guard: `TestLazyClientInitConcurrent` in `lazy_init_test.go` fails under `-race` without it

### Confirm gates (hard requirement, mirrors `--yes`)
- Billing: `create_vm`, `create_volume` — `confirm: true` always required (schema marks it Required, but mcp-go does not enforce schemas — the handler gate is the enforcement)
- Destructive `vm_action`: `shutdown`, `force_shutdown`, `hibernate` (deprecated), `delete` — gated via the `vmActions` table's `destructive` flag
- Serverless, mirroring the CLI `--yes` set exactly: `create_container`, `create_batchjob`, `scale_container`, `unset_container_env`, `delete_secret` / `delete_file_secret` / `delete_registry_credentials` always; `container_action` for `restart` / `purge_queue` / `delete`; `batchjob_action` for `purge_queue` / `delete` (`containerActions` / `batchjobActions` tables). `pause`, `resume`, `set_container_env` are NOT gated, as in the CLI
- Registry: `delete_registry_image` always (`registry delete --yes`); the gate runs before the credentials file is even read (`TestDeleteRegistryImageConfirmGate` asserts `registryOpen` was not called)
- The gate runs BEFORE `verdaClient()`/API calls; a refused call must have zero side effects. Serverless create/scale run the offline `Request()` validation before the gate so argument errors surface first; tests assert zero requests via `mock.RequestCount`
- Agent-facing codes: `CONFIRMATION_REQUIRED`, `VALIDATION_ERROR`, `MISSING_REQUIRED_FLAGS` — same names as the CLI `--agent` contract

### API timeout
- The shared `http.Client` has no `Timeout`: every handler bounds its API calls, OAuth token request included, with `s.apiContext(ctx)` (`--timeout`, set via `SetAPITimeout` in `mcp.go`); `wait` polling keeps the raw ctx and its own deadline

### Action honesty
- Never report `"completed"` without observing it: default is `"accepted"`; `wait: true` polls via `cmdutil.PollInstanceStatus` (5 min timeout, nil writer — no TUI spinner over MCP)
- `vmActions.expectStatus` and the destructive set mirror `cmd/vm/action.go` — keep both in sync
- `cmdutil.PollInstanceStatus` reports GO errors on terminal failure statuses (`error`, `notfound`); `PollVolumeStatus` stops immediately on failed volume statuses (`VolumeFailedStatuses` in `cmd/util/status_messages.go`) instead of burning the timeout
- Serverless: `container_action` polls only `pause` → `paused` and `resume` → `healthy` (`waitForStatus`, 5 min); `restart` / `purge_queue` stay `accepted`. Like `scaling.Wait`, a transient read error is "not yet" and only a permanent 4xx (`scaling.Permanent`) ends the wait. `delete` is `completed` because the API waits server-side for `timeout_ms` (bounded by `serverless.DeleteTimeout`, not `--timeout`); `timeout_ms: 0` is `accepted`. `scale_container` uses `scaling.Wait` and keeps `accepted` + `wait_error` on a failed wait (the result's `previous`/`expected` are worth more than an error string). Creates never wait
- `batchjob_action` wait uses the JOB vocabulary, which differs from containers: `GET /job-deployments/{name}/status` returns `ready` (idle), `running`, `paused` or `terminating` (OpenAPI `GetScaledJobStatusResponseDto`; no `healthy`). `pause` → `paused`; `resume` → `ready` OR `running` (`expectStatuses` is a set). The SDK has no constants for these: `jobStatus*` in `tools_batchjob.go` is the only place they are spelled, keep the mock's `JobStatus*` in sync

### Serverless: import, never mirror
- `create_container` / `create_batchjob` start from `serverless.NewContainerCreateOptions()` / `NewBatchjobCreateOptions()` (the CLI defaults) and build via `Request()` — the scratch mount, `:latest` rejection, preset math and SDK validation live in `cmd/serverless`; `wire_format_test.go` there protects this surface too
- `serverlessArgError` rewrites the validators' `--flag` messages and `scaling.FieldError` into `VALIDATION_ERROR` with `details.field` in argument form (`flagToArg` holds the renames; `*_seconds` for durations). Add a row there when an argument name diverges from its flag
- Env tools resolve the inner container with `serverless.ContainerNameOf` and read the grouped env GET via `serverless.FetchEnvVars`; never send the deployment name as `container_name` (production 404). `set` splits add/update with `serverless.PartitionEnvVars`
- `argReader` latches the first argument error so the many-argument handlers stay under gocyclo; `optionalIntPtr` (nil = absent) is mandatory where 0 is legal (`min_replicas`, `cpu_util` off): `optionalInt` cannot tell absent from 0

### Registry (vccr.io): import, never mirror
- `tools_registry.go` runs on `registry.Session` (`cmd/registry/api.go`): `OpenSession` is the RunE pre-flight (profile → credentials file → `checkExpiry` → project id), `ListRepositories` / `ListTags` / `Delete` reuse the CLI's Harbor client, ref normalization (`resolveDeleteTarget`), error translation and `DeleteResult` constructors. New registry behavior goes into the Session, not the handler
- The registry tools never call `verdaClient()`: the registry credentials file is the auth. `Server.registryOpen` / `Server.registryStatus` are plain func fields set in `newServer` (read-only after construction, so no `clientOnce`); tests replace them with `registry.NewSessionWith(creds, fakeHarbor, nil)`; `fakeHarbor.err` drives the passthrough test (`TestRegistryToolsSurfaceSessionErrors`). The `Registry` in that session is nil, so a fake must not return `registry_access_denied` from `ListArtifacts`: that sends `ListTags` into the v2 fallback and nil-derefs. Fallback semantics are tested in `cmd/registry/api_test.go`, not here
- Registry errors are pre-translated `*cmdutil.AgentError`s with `registry_*` codes; `toolErrorResult` passes them through unchanged (`ClassifyError` step 1), so agents see `registry_not_configured`, `registry_credential_expired`, `registry_access_denied`, `registry_delete_blocked`, … exactly as `--agent` does
- `list_registry_tags` prefers Harbor artifacts (one call, push times) and falls back to v2 tags + HEAD only on `registry_access_denied` — the same fork interactive `ls` takes; the fallback honors `limit` (default 50, like `tags --limit`) and reports `metadata_source` / `metadata_capped` so the agent knows what is missing
- No `push` / `copy` tools: data-plane transfers run on `cmd.Context()` in the CLI precisely because they outlive `--timeout`; over MCP there is no progress channel and no cancellation beyond the request. Revisit only with an accepted/background design
- No `configure` tool: the secret would travel through the transcript (same rule as `create_secret`); `registry_status` is the read side

### Strict args
- mcp-go v0.47 performs NO schema validation or coercion for arguments — `GetArguments()` returns the raw map; handlers must reject wrong types themselves
- Use the strict helpers in `server.go`; never write `v, _ := m["x"].(string)` (silent zero values were review NEW-6)
- JSON numbers arrive as `float64`; `int` is accepted for direct-unit-test callers; strings are rejected
- `estimate_cost` prices storage via the API's `/volume-types` catalog; a `storage_type` absent from the catalog is a `VALIDATION_ERROR` listing `cmdutil.ValidVolumeTypeNames` — never $0 (mirrors `cost/estimate.go`)

## Gotchas
- `Server.getClient` closure in `mcp.go` mutates shared `Options` (`opts.Complete()`); the Once also serializes that
- `NewServer(nil)` is used by tests for registration-only checks — handlers would nil-deref on use; always pass a real client when testing handlers (`tools_test.go` shows the `mockapi` pattern). The registry handlers are the one exception: they never touch the client, so `newRegistryServer` builds on `NewServer(nil)` and swaps only the registry seams
- `create_vm`'s `wait` default is `true` (local `pollInstance`, 3s interval); `vm_action`'s `wait` default is `false`
- Every `mcp.NewTool` passes exactly one annotation preset (`readOnlyTool()`, `mutatingTool()`, `destructiveTool()` in `server.go`): mcp-go defaults to `destructiveHint=true, readOnlyHint=false`, so an unannotated tool tells clients a list call is destructive. `annotations_test.go` fails on any registered tool missing from its `toolClass` table. Action tools (`vm_action`, `container_action`, `batchjob_action`) are destructive because some of their actions are
- `add_ssh_key` is additive (not destructive/billing) — intentionally NOT gated
- No MCP tools exist for startup-script mutations or for `verda registry push` / `copy` / `configure` (see "Registry" above); if added, they need the same gate treatment
- No tool creates a secret, file secret or registry credentials (the value would travel through the agent transcript) and none returns a value; `list_secrets` is names only (`TestListSecretsNamesOnly` greps the output for `"value"`)
- `list_containers` without `status` carries no status (the list endpoint has none); with `status` it reads one status per row (`filterContainersByStatus`, 8 reads in flight so they share the `--timeout` budget concurrently). A row whose read failed is KEPT with `status_error` and no `status`: silently dropping it would hand the agent an incomplete list it cannot detect
- `unset_container_env` reports `removed` as observed (vars before minus after), not the request length; `set_container_env` says so in the error when adds landed and the update failed
- `update_container` / `update_batchjob` are absent: the CLI merge depends on `cmd.Flags().Changed()`; `scale_container` and the env tools cover the common changes

## Relationships
- Imports `cmdutil` for `PollInstanceStatus`, `Poll`, `WaitOptions`, `UniqueVolumeIDs`, `VolumeHourlyPrice`, `HoursInMonth`, `ValidVolumeTypeNames`; `cmd/serverless` for the exported create builders, env helpers, `DeleteTimeout`, `ResolveQueueLoad`, `Preset*`; `cmd/serverless/scaling` for `Change`, `Wait`, `BoundWarning`, `FieldError`; `cmd/registry` for `Session` (`OpenSession`, `NewSessionWith`, `Status`), `RepositoryLister` (fakes in tests) and the `MetadataSource*` constants
- Tests reuse `tests/contract/mockapi` (in-process mock API, covers oauth + instances + volumes + volume-types + ssh-keys + availability + balance + container deployments incl. env vars + job deployments + serverless catalog); `mock.RequestCount(method, path)` is the zero-side-effects probe, `DeleteQueries()` the `timeout`/`force` wire check
- mcp-go: `github.com/mark3labs/mcp-go@v0.47` — `AddTool` + `ToolHandlerFunc`; handler signature `(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error)`
