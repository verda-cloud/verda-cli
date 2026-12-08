# Inference Command Knowledge

## Quick Reference
- Parent: `verda inference` (alias `inf`); see README.md for the command table.
- SDK: `client.Inference` (verdacloud-sdk-go). Every route except `ListTiers` returns 404 while inference is not enabled for the project.
- `models get` / `subscriptions enable|disable` take the model **code**; requests to the API use `endpoint_model`.
- API keys are `verda auth keys` (`NewCmdKeys` in `keys.go`, mounted under `auth` in `cmd/cmd.go`); there is no `inference keys`.

## Setup / remove invariants
- **Add, never replace.** Only `verda`-named entries are written: `provider(s).verda` (opencode), `providers.verda` (pi), `[providers.verda]` + `[models."verda/*"]` (kimi), `[model_providers.verda]` (codex). Claude Code gets files of our own (`~/.verda/agents/claude-code.json`, `~/.local/bin/claude-verda`); `~/.claude` is never touched. Never touch `model`/`default_model` or other providers. A `verda` entry the user wrote by hand is replaced with a warning (`warnReplaced`); remove puts it back.
- **Byte preservation.** JSONC edits go through the hujson AST (`jsonc.go`), never `Patch`/`Format` (they reflow the file). TOML edits are text-level (`replaceTOMLTables`) and validated with go-toml before and after; an unparsable file is refused, never rewritten. Tests assert setup→remove restores the original bytes.
- **Backups**: a pre-existing file gets `<file>.verda-bak` the first time verda changes it (`backupOnce` never overwrites). Writes are atomic (temp + rename) and follow symlinks.
- **Remove restores** (`cleanPatched`): when the file with our entries stripped equals the backup with them stripped, the backup goes back verbatim and is deleted (this also restores a user's own `verda` entry). Otherwise the user edited the file since setup: only our entries are stripped and a warning names the backup.
- **Secret files** (`fileChange.Secret`: key files, `claude-code.json`, kimi `config.toml` with its inline `api_key`) are forced to 0600, also on a no-op re-run (`ensureMode`).
- **Keys**: one key per agent per machine, label `verda-cli <agent> (<hostname>)` (≤128 runes). Re-run reuses it when the API still lists the id and the plaintext is readable locally; otherwise a new key is created and the old id deleted after the configs are rewritten. Per agent, apply is a transaction: a failed file write or state save rolls back that agent's files (`fileUndo`, recorded only after each mutation succeeds) and its in-memory state record, then deletes the key created in that run (`abortAgent`). If the rollback itself fails, the new key is kept and the error names it, since a file may still use it.
- **Plaintext key** never goes to stdout/JSON from setup, never to `DebugJSON`; only `keys create` prints it (once). The SDK type redacts under `fmt` but not `encoding/json`.
- **Profiles**: agent configs are machine-global, so an agent belongs to one profile; setup/remove for another profile is refused with the command to run.
- **Modes**: no arguments on a TTY → checklist of the agents found (PATH or state; all agents when none is found), model checklist, one confirmation. Named agents → no prompt at all, even on a TTY (`resolveInputs` turns `interactive` off); models from `--model`, else state, else `defaultSetupModel`. Only `--rotate` in agent mode needs `--yes`.
- **Profile key** (`clikey.go`): planned after `buildPlans` (needs the listed key ids); created only when the profile has no `verda_inference_api_key` or its id is gone; written with `options.WriteInferenceKeyToProfile` (atomic temp + rename, 0600, so a failed write never truncates other profiles); `remove` never touches it. Skipped when there is no credentials file path.
- **Experimental agents** (`codex`) need `/v1/responses`, served only by the Global Router; hidden behind `--experimental-agents`. `remove` accepts it without the flag.
- **Ownership** (`ownership.go`): setup and remove refuse (`UNSAFE_DIRECTORY`) when `$HOME`, the verda dir, a path env var (`pathEnvVars`) or the credentials file's directory (nearest existing parent) is owned by a uid other than the effective uid or root, or is world-writable. Writes follow symlinks and remove trusts state-file paths, so this is what stops `sudo verda inf setup` (sudo keeps `HOME` on macOS) from writing or deleting files for whoever controls that home. A new env var that moves a write path goes into `pathEnvVars`.
- **Never point tests at a real home.** All paths come from `hostEnv`; tests use `newTestHost(t)` + the in-memory `fakeAPI`.

## Gotchas
- `--base-url` is the global API flag; the inference endpoint flag is `--inference-url`.
- Non-interactive `remove` needs `--yes` (or `--dry-run`); named `setup` needs neither.
- Claude Code does not know Verda model ids: without `CLAUDE_CODE_MAX_CONTEXT_TOKENS` (from `context_length`) it assumes a 1M window and warns on every start; `CLAUDE_CODE_MAX_OUTPUT_TOKENS` comes from `max_output_length`. Both are read from the `--settings` env block (verified with Claude Code 2.1.334).
- pi runs `"apiKey": "!cat <path>"` through the user's shell per request; the path comes from `shellPath`, so it is `"$HOME/…"`-quoted.
- Kimi Code (not the archived Kimi CLI with `~/.kimi`): config is `$KIMI_CODE_HOME/config.toml` else `~/.kimi-code/config.toml`; provider `type = "openai"` (Chat Completions). Setup never creates the Kimi Code home — doing so before its first launch skips the `~/.kimi` migration prompt — so a missing home skips kimi interactively and is `AGENT_NOT_READY` otherwise (`agentDef.ready`).
- Kimi Code Desktop shares `~/.kimi-code` (providers and models) with the CLI but installs no `kimi` binary, so `agentDef.detect` also finds its app-state dir: macOS `~/Library/Application Support/kimi-code-app`, Windows `%APPDATA%\kimi-code-app` (Linux: undocumented, CLI only). Desktop-only users get a Composer model-picker hint instead of `kimi -m`.
- Kimi requires `max_context_size`; when the API has no `context_length`, 131072 is used and a warning is printed. `max_output_size` is written only when the API has `max_output_length`.
- opencode version: `opencode --version` major ≥ 2 → `providers` (v2) format, else v1; unknown version → v2 only if the file already has `providers`. Switching formats removes our entry from the other key.
