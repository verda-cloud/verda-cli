---
name: verda-cloud
description: Use when the user mentions Verda Cloud, Verda Inference (LLM API, model subscriptions, inference API keys, connecting coding agents to Verda models), GPU/CPU VMs, cloud instances, deploying servers, ML training infrastructure, cloud costs/billing, SSH into remote machines, object storage / S3 buckets, uploading or downloading files, or verda CLI commands.
---

# Verda Cloud

## MANDATORY — Read Before Every Command

**Every `verda` command MUST include these flags:**
- `--agent` — non-interactive mode, returns structured JSON errors
- `-o json` — structured output (NEVER scrape human-readable tables)

**Example:** `verda --agent instance-types --gpu -o json`

**NEVER do these:**
- NEVER run `verda` without `--agent -o json` (except `verda ssh` and `verda object-storage configure`, which are interactive — tell the user to run those)
- NEVER guess commands — consult the verda-reference skill or run `verda <cmd> --help`
- NEVER create resources without checking cost first
- NEVER delete/shutdown without explicit user confirmation
- NEVER hardcode instance types, locations, or image slugs — always discover them
- NEVER handle, ask for, or display credentials — auth is user-only via `verda auth login`

## Prerequisites

1. `which verda` — if missing: `brew install verda-cloud/tap/verda-cli`
2. `verda --agent auth show` — if exit code non-zero: tell user to run `verda auth login` (does not support -o json, do NOT display output)

## Classify the Request

| Type | Signal | Action |
|------|--------|--------|
| **Explore** | "what's available", "show me", "how much" | Discovery only. Do NOT create anything |
| **Deploy** | "create", "deploy", "spin up", "launch" | Deploy workflow below |
| **Manage** | "start", "stop", "delete", "SSH" | Find VM first, then act |
| **VM Info** | "my VMs", "instances", "what's running", "what's offline" | `verda --agent vm list -o json` (add `--status` to filter). Use `vm describe <id>` for a specific VM |
| **Cost** | "balance", "burn rate", "spending", "how much" | `verda --agent cost balance -o json` and/or `cost running -o json` |
| **Storage** | "volumes", "disks", "block storage" | `verda --agent volume list -o json` |
| **Object Storage** | "bucket", "S3", "object storage", "upload a file", "download a file" | `verda --agent object-storage ls -o json` (needs `object-storage configure` first — see below) |
| **Inference** | "LLM API", "inference", "models", "API key for models", "use Verda models in Claude Code/opencode/pi/kimi" | See Inference below |

### Explore — Use Specific Commands, Not `status`

Prefer the most specific command for the question. Do NOT use `verda status` as a catch-all.

| Question | Command |
|----------|---------|
| What's available / in stock? | `vm availability -o json` (filter: `--kind gpu\|cpu`) |
| Full catalog / specs / pricing? | `instance-types [--gpu\|--cpu] -o json` |
| My VMs / instances? | `vm list -o json` (filter: `--status running\|offline`) |
| Specific VM details? | `vm describe <id> -o json` |
| Balance / credits? | `cost balance -o json` |
| Running costs / spend? | `cost running -o json` |
| My volumes / storage? | `volume list -o json` |
| Overview / dashboard? | Combine: `vm list` + `cost balance` + `volume list` |

## Deploy Workflow

**Template shortcut:** `verda --agent template list -o json` — if user has templates, deploy with `verda --agent vm create --from <name> --hostname <name> --wait --wait-timeout 2m -o json` (skips steps 1-6).

Otherwise walk this chain. **ALWAYS** steps must run even if user specified values.

1. **Billing** *(skip if known)* — spot ("cheap", "testing") or on-demand (default)
2. **Compute** *(skip if known)* — GPU (ML/training/CUDA) or CPU (web/API/dev)
3. **Instance type** *(skip if user specified)* — `verda --agent instance-types [--gpu|--cpu] -o json`, present top 3 by price
4. **ALWAYS: Availability** — `verda --agent vm availability --type <type> [--spot] -o json`. Location depends on availability, NOT the reverse
5. **ALWAYS: Images** — `verda --agent images --type <type> -o json`. Use `image_type` field for `--os` flag. **NEVER guess** — they vary by instance type
6. **ALWAYS: SSH keys** — `verda --agent ssh-key list -o json`. If user named a key, find its ID
7. **ALWAYS: Cost** — `verda --agent cost balance -o json` + `verda --agent cost estimate --type <type> --os-volume 50 -o json`. Warn if runway < 24h
8. **Confirm** — show summary, wait for "yes"
9. **Create:**
   ```bash
   verda --agent vm create \
     --kind <kind> --instance-type <type> --location <loc> \
     --os <image> --hostname <name> --ssh-key <id> \
     [--is-spot] [--os-volume-size 50] --wait --wait-timeout 2m -o json
   ```
10. **Verify** — `verda --agent vm describe <id> -o json`. Tell user: `verda ssh <hostname>` (do NOT run it)

## Object Storage (S3)

S3-compatible object storage via the `object-storage` command (aliases `oss`, `d4`).
**Separate credentials** from the main API —
keys are prefixed `verda_s3_` and set up by `verda object-storage configure` (interactive,
user-only — like `auth login`; never run it yourself, never handle the keys).

1. **Check setup first:** `verda object-storage show` (prints text, not JSON). If it shows `s3_configured: false` (or `access_key_loaded: false`), tell the user to run `verda object-storage configure` (do NOT run it). Configured ⇔ `access_key_loaded: true`.
2. **Then operate** (all support `--agent -o json`):

| Question / intent | Command |
|-------------------|---------|
| List buckets | `verda --agent object-storage ls -o json` |
| List a bucket's contents | `verda --agent object-storage ls s3://bucket -o json` (add `--recursive`) |
| Upload a file | `verda --agent object-storage cp ./file s3://bucket/key -o json` |
| Download a file | `verda --agent object-storage cp s3://bucket/key ./file -o json` |
| Copy / move within S3 | `verda --agent object-storage cp\|mv s3://b/a s3://b/c -o json` |
| Mirror a directory | `verda --agent object-storage sync ./dir s3://bucket/prefix/ -o json` |
| Delete object(s) | `verda --agent object-storage rm s3://bucket/key --yes -o json` |
| Make / remove a bucket | `verda --agent object-storage mb\|rb s3://bucket -o json` (`rb` needs `--yes`) |
| Time-limited share URL | `verda --agent object-storage presign s3://bucket/key -o json` |

**Destructive (`rm`, `rb`):** require `--yes` in agent mode, else they return
`CONFIRMATION_REQUIRED`. `cp`/`mv`/`sync` don't prompt — confirm intent with the
user before bulk/`--recursive`/`--delete` operations. Always offer `--dryrun`
first for recursive deletes and `sync --delete`. See the verda-reference skill
for flags and output fields.

## Inference (LLM API)

`verda inference` (alias `inf`) manages Verda Inference for the project of the
user's credentials. OpenAI-compatible base URL `https://inference.verda.com/v1`,
Anthropic-compatible `https://inference.verda.com`; requests send
`Authorization: Bearer <dc_ key>` and `model: <endpoint_model>`.

| Question / intent | Command |
|-------------------|---------|
| Which models exist? | `verda --agent inf models -o json` (use `code` in CLI commands, `endpoint_model` in API requests) |
| One model + my rate limits | `verda --agent inf models get <code> -o json` |
| What am I subscribed to? Is inference active? | `verda --agent inf subscriptions -o json`, `inf subscriptions status -o json` |
| Subscribe / unsubscribe | `inf subscriptions enable <code> [--tier standard] -o json` / `inf subscriptions disable <code> --yes -o json` |
| Usage / tokens | `verda --agent inf usage [--from YYYY-MM-DD --to YYYY-MM-DD --key <id>] -o json` |
| Rate limits | `verda --agent inf limits [--all-tiers] -o json` |
| List keys (masked) | `verda --agent auth keys -o json` (`--type inference`, the default) |
| Connect coding agents to Verda | `verda --agent inf setup <agent...> [--model <code>] -o json` — agents `claude-code`, `opencode`, `pi`, `kimi`; `--dry-run` first; without `--model` it reuses earlier models or takes the first available one; `AGENT_NOT_READY` for kimi → user must run `kimi` once or `kimi migrate` |
| Disconnect | `verda --agent inf remove <agent> --yes -o json` |

**Keys:** prefer `inf setup` — it stores the key in a 0600 file / the agent's
config and never prints it. `auth keys create --label <l>` returns the plaintext
once in `key`: only run it when the user explicitly asks for a key, never echo
the value back into the chat, and tell the user to store it. `keys delete` and
`subscriptions disable` need `--yes` (confirm with the user first).
**Setup only adds:** it never changes the agent's default model; config files
it touches are backed up to `<file>.verda-bak`. Naming agents applies without a
prompt, so run `--dry-run` and show the user the plan first. Claude Code is
started with `claude-verda` (a wrapper in `~/.local/bin`), pi with
`pi --provider verda --model <endpoint_model>`. Setup also stores an inference
key in the verda profile (`verda_inference_api_key`) if it has none.

## Error Recovery

| Error Code | Action |
|------------|--------|
| `AUTH_ERROR` | Tell user: `verda auth login` |
| `INSUFFICIENT_BALANCE` | Show balance, suggest spot or smaller instance |
| `NOT_FOUND` | Re-fetch resource list, verify ID |
| `MISSING_REQUIRED_FLAGS` | Read `details.missing`, provide values, retry |
| `CONFIRMATION_REQUIRED` | Confirm with user, retry with `--yes` |
| `VALIDATION_ERROR` | Read `details.field` + `details.reason`, fix and retry |

## Presenting Results

Pick the format that fits the data:
- **Multiple items to compare** (instance types, pricing) → markdown table, keep columns minimal (4-6 max)
- **Single item** (one VM, one template) → short summary paragraph or key-value list
- **Dashboard / overview** → summary paragraph with key numbers highlighted
- **Never** dump raw JSON to the user

## Asking Good Questions

When request is vague ("I need a GPU"):
1. **Workload**: training, inference, fine-tuning? → determines GPU size
2. **Model size**: parameter count → VRAM (7B≈16GB, 13B≈24GB, 70B≈80GB+)
3. **Budget**: hourly budget constraint?

Ask ONE question at a time.
