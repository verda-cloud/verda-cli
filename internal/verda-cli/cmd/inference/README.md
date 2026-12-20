# verda inference -- Verda Inference (LLM API)

Alias: `verda inf`. Everything is scoped to the project of the active credentials.

## Commands

| Command | Description | Key Flags |
|---------|-------------|-----------|
| `verda inference models` / `models list` | Model catalog | |
| `verda inference models get [<code>]` | One model + the project's rate limits for it | |
| `verda inference subscriptions` / `list` | Project subscriptions (table shows tenant status) | |
| `verda inference subscriptions status` | Active / suspended | |
| `verda inference subscriptions enable [<model>]` | Subscribe | `--tier` (default `standard`) |
| `verda inference subscriptions disable [<model>]` | Unsubscribe | `--tier`, `--yes` |
| `verda inference usage` | Tokens per day and model | `--from`, `--to`, `--key` |
| `verda inference limits` | Project quota tier and rate limits | `--all-tiers` |
| `verda inference setup [agent...]` | Connect local coding agents; interactive without arguments, prompt-free with them | `--model` (repeatable), `--dry-run`, `--rotate`, `--yes`, `--inference-url` |
| `verda inference remove [agent...]` | Undo setup for agents, delete their keys | `--yes`, `--dry-run` |

## Usage Examples

```bash
brew install verda-cloud/tap/verda-cli && verda auth login && verda inf setup

verda inf setup                              # checklist of the agents found here, then models, one confirmation
verda inf setup opencode                     # no prompt: earlier models, else the first available one
verda inf setup claude-code pi --model <code> --dry-run
verda inf setup opencode --rotate
verda inf remove pi --yes

verda auth keys create --label my-app       # API keys live under `verda auth keys` (code in keys.go)
verda --agent auth keys create --label ci -o json   # plaintext in "key"
```

## What setup writes

| Agent | File | Entries | Key |
|-------|------|---------|-----|
| `opencode` | `$XDG_CONFIG_HOME/opencode/opencode.jsonc` if present, else `opencode.json` (default `~/.config`) | `providers.verda` (opencode ≥ 2) or `provider.verda` (v1) | `~/.verda/agents/opencode.key`, referenced as `{file:…}` |
| `kimi` (Kimi Code) | `$KIMI_CODE_HOME/config.toml`, else `~/.kimi-code/config.toml`; the directory must already exist (see below) | `[providers.verda]` (`type = "openai"`), `[models."verda/<code>"]` with `display_name`, `max_context_size`, `max_output_size` when known | inline `api_key` |
| `claude-code` (alias `claude`) | `~/.verda/agents/claude-code.json` (`--settings` file) + `~/.local/bin/claude-verda` wrapper (0755) | `env` block (base URL, token, all model slots) | inline `ANTHROPIC_AUTH_TOKEN` |
| `pi` | `$PI_CODING_AGENT_DIR/models.json`, else `~/.pi/agent/models.json` | `providers.verda` (`api: "openai-completions"`, `models[]` with `contextWindow`/`maxTokens`) | `~/.verda/agents/pi.key`, read via `"apiKey": "!cat …"` |
| `codex` (hidden, `--experimental-agents`) | `$CODEX_HOME/config.toml` + `verda.config.toml` profile | `[model_providers.verda]` (`wire_api = "responses"`) | `~/.verda/agents/codex.key`, read by the `codex-verda` alias |

Kimi Code Desktop counts as installed even without `kimi` on PATH: setup finds
its app-state directory (macOS `~/Library/Application Support/kimi-code-app`,
Windows `%APPDATA%\kimi-code-app`). The app reads the same `~/.kimi-code`
providers and models, so the Verda models show up in its Composer model picker.

Kimi Code must have been launched once: setup never creates `~/.kimi-code`
(or `$KIMI_CODE_HOME`), because a config written before the first launch would
skip Kimi Code's offer to migrate the archived Kimi CLI's `~/.kimi`. Interactive
setup skips kimi with a hint (`run kimi once (or kimi migrate)`); non-interactive
and `--agent` runs fail with `AGENT_NOT_READY`, dry-run included.

Claude Code starts with `claude-verda`, a `#!/bin/sh` wrapper running
`claude --settings ~/.verda/agents/claude-code.json`; `~/.local/bin` is where
Claude Code's installer puts `claude`, and setup warns when it is not on PATH.
It starts in Manual mode (`permissions.defaultMode: "default"` in that file):
from 2027-02-16 Claude Code's auto mode needs Anthropic's server-side safety
check, which Verda models can't give. `claude-verda --permission-mode <mode>`
picks another mode for one session.
The codex alias goes in one marked block in `~/.zshrc` (`$ZDOTDIR`) or, for
bash, `~/.bashrc` (macOS without `~/.bashrc`: `~/.bash_profile`); other shells
get the line printed.

The verda profile gets its own inference key: setup writes
`verda_inference_api_key` and `verda_inference_api_key_id` to the active
profile in `~/.verda/credentials` when there is none, or when the stored id is
no longer listed. `remove` keeps it.

State: `~/.verda/inference-agents.yaml` (0600) — per profile and agent: key id,
label, models, base URL, files touched (with backup path).

## Endpoint override

`--inference-url` > `VERDA_INFERENCE_BASE_URL` / `inference.base-url` in
`~/.verda/config.yaml` > `verda_inference_base_url` in the credentials profile >
`https://inference.verda.com`. A trailing `/v1` is stripped; agents add their own paths.

## Architecture Notes

- `inference.go` -- group, `callAPI` (timeout + spinner), `writeStructured` (YAML via JSON round-trip), base URL.
- `models.go`, `subscriptions.go`, `keys.go`, `usage.go` (usage + limits) -- API commands.
- `setup.go` / `setup_output.go` / `remove.go` -- orchestration: resolve → plan (read-only) → confirm → apply.
- `agents.go` -- agent registry, `fileChange`, `applyChanges` (backup once, atomic writes, rollback via `fileUndo`), `cleanPatched` (remove restores the backup).
- `claude.go`, `opencode.go`, `pi.go`, `kimi.go`, `experimental.go` (codex) -- per-agent writers.
- `clikey.go` -- the verda profile's own inference key.
- `jsonc.go` (hujson AST edits), `tomledit.go` (text-level TOML table cut/insert), `rcblock.go`, `state.go`, `fsutil.go`, `env.go` (`hostEnv`, injectable).
