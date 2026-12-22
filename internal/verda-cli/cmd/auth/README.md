# verda auth -- Manage shared credentials and profiles

## Commands

| Command | Description | Key Flags |
|---------|-------------|-----------|
| `verda auth login` | Save API credentials for a profile | `--profile`, `--base-url`, `--client-id`, `--client-secret`, `--client-secret-stdin`, `--credentials-file` |
| `verda auth use PROFILE` | Switch the active auth profile | `--credentials-file` |
| `verda auth show` | Show the resolved auth profile | (none) |
| `verda auth keys` / `keys list` | Inference API keys (masked) | (none) |
| `verda auth keys create` | New `dc_` key, plaintext printed once (`key` in JSON) | `--label` |
| `verda auth keys delete [<id>]` | Delete a key by id | `--yes` |

`auth keys` is implemented in `cmd/inference/keys.go` (inference setup shares its
listing) and attached to `auth` in `cmd/cmd.go`.

## Usage Examples

### Login
```bash
# Interactive wizard (prompts for all fields)
verda auth login

# Non-interactive with flags
verda auth login \
  --client-id your-client-id \
  --client-secret your-client-secret

# Staging profile with custom API endpoint
verda auth login \
  --profile staging \
  --base-url https://staging-api.verda.com/v1 \
  --client-id staging-id \
  --client-secret staging-secret

# Custom credentials file
verda auth login \
  --credentials-file /path/to/credentials \
  --client-id your-id \
  --client-secret your-secret
```

### Use
```bash
# Switch to a named profile
verda auth use staging
```

### Show
```bash
# Display the currently active profile and credential status
verda auth show
```

## Interactive vs Non-Interactive

Use `--client-secret-stdin` with `--client-id` and a pipe or redirected file.
It never prompts. Combining it with `--client-secret` is an error. The input
must contain one nonempty secret and fit within 64 KiB including line endings.
Agent mode returns only `profile` and `credentials_file` in JSON on success.

Outside agent mode, with stdin and stderr attached to terminals, `login` starts the wizard when a client ID or secret is missing and `--client-secret-stdin` is absent. The wizard runs on stderr for every output format and prompts for four fields in order: profile, base-url, client-id, client-secret. Fields already set via flags are skipped by the wizard (the `IsSet` callback controls this).

`use` and `show` are always non-interactive.

## Credential Resolution Order

Run `verda auth --help` for the full order in which flags, environment
variables, `~/.verda/config.yaml` and the credentials file are checked,
including how `login`, `use`, registry and object-storage differ. The
environment variables are listed in
[the authentication guide](../../../../docs/guides/authentication.md#environment-variables).

### Explicit Profile Selection

`--auth.profile` / `VERDA_PROFILE` choose WHICH credentials file section
supplies missing values — they do not promote stored values over inline
sources. The `auth` help says which selections are explicit and what that changes.

For example:

```bash
# Env var is set
export VERDA_CLIENT_ID=env-id

# Inline env still wins; [staging] only fills unset fields
verda vm list --auth.profile=staging
# → uses env-id (prior behavior silently used [staging]'s client ID —
#   fixed after a wrong-account report)

# A CLI flag wins over everything
verda vm list --auth.profile=staging --auth.client-id=flag-id
# → uses flag-id
```

## Architecture Notes

- **auth.go** -- Parent command registration; adds `login`, `use`, `show` subcommands.
- **login.go** -- Saves credentials to an AWS-style INI file (`~/.verda/credentials`). Creates or updates a named profile section. Sets file permissions to `0600` on Unix.
- **wizard.go** -- Defines the 4-step interactive wizard flow for `login` (profile -> base-url -> client-id -> client-secret). Uses `wizard.PasswordPrompt` for the client-secret step. Includes validation (non-empty, URL prefix check).
- **use.go** -- Switches the active profile by writing to `~/.verda/config.yaml` under `auth.profile`. Validates the profile exists in the credentials file before switching.
- **show.go** -- Reads resolved options from `Factory.Options()` and prints profile name, credentials file path, base URL, and whether client ID/secret are loaded (boolean, not the actual values).
- **path.go** -- Helper functions for resolving the credentials file path (flag > `VERDA_SHARED_CREDENTIALS_FILE` env var > default) and the config file path (`~/.verda/config.yaml`).
- **auth_test.go** -- Tests for `writeActiveProfile` and `resolveCredentialsFile`.
- **wizard_test.go** -- Tests the wizard flow with mock prompter, covering both full interactive and partial preset scenarios.

### Credentials Storage

- Format: AWS-style INI via `gopkg.in/ini.v1`
- Default path: `~/.verda/credentials`
- Keys per profile section: `verda_base_url`, `verda_client_id`, `verda_client_secret`

### Config Storage

- Format: YAML via `go.yaml.in/yaml/v3`
- Path: `~/.verda/config.yaml`
- Structure: `auth.profile` key holds the active profile name
