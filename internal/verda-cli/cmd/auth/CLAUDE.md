# Auth Command Knowledge

## Quick Reference
- Parent: `verda auth`
- Subcommands: `login`, `use PROFILE`, `show`, `keys` (API keys; code in `cmd/inference/keys.go`, mounted by `newAuthCmd` in `cmd/cmd.go`)
- Files:
  - `auth.go` -- Parent command; registers subcommands
  - `login.go` -- Save credentials to INI file; interactive or flag-driven
  - `wizard.go` -- 4-step wizard flow definition (profile, base-url, client-id, client-secret)
  - `use.go` -- Switch active profile by writing `~/.verda/config.yaml`
  - `show.go` -- Display resolved auth state (no secrets printed)
  - `path.go` -- Helpers: `resolveCredentialsFile`, `defaultConfigFilePath`
  - `auth_test.go` -- Tests for `writeActiveProfile`, `resolveCredentialsFile`
  - `wizard_test.go` -- Wizard flow tests with mock prompter
  - `login_test.go` -- Flag, stdin, and agent login tests covering new/named profile, merge, re-auth overwrite, 0600, flag-over-env

## Domain-Specific Logic
- `login` / `use` resolve the credentials file with `resolveCredentialsFile`: own `--credentials-file` > `VERDA_SHARED_CREDENTIALS_FILE` > `options.DefaultCredentialsFilePath()`. They ignore `--auth.credentials-file`, `VERDA_AUTH_CREDENTIALS_FILE` and config.yaml, unlike `show` and every other command (`Options.Complete`). The `auth` Long help states both orders.
- `use` writes `config.yaml` in `options.VerdaDir()` (`~/.verda`, or `VERDA_HOME`) at YAML path `auth.profile`, even when `--config` points elsewhere
- Credentials file uses AWS-style INI format with `verda_`-prefixed keys
- File permissions set to `0600` on non-Windows platforms after writing credentials
- `show` never prints actual secrets -- only booleans for whether they are loaded
- `use` validates the target profile exists in the credentials file before switching

## Gotchas & Edge Cases
- When a client ID or secret is missing, the wizard requires terminals on stdin and stderr regardless of output format. Agent mode and `--client-secret-stdin` never start it.
- `--client-secret-stdin` requires `--client-id` and rejects `--client-secret` before reading a pipe or redirected file.
- After the wizard runs, there is a second validation gate -- if client-id or client-secret is still empty (e.g., user cancelled the wizard), the command returns a usage error.
- `wizard.PasswordPrompt` is used for client-secret (masked input), while other fields use `wizard.TextInputPrompt`.
- The `selectThemeWizard` pattern of returning `nil` on wizard error (user cancel) is NOT used here -- login returns the wizard error directly.
- `writeActiveProfile` in `use.go` merges into existing config YAML rather than overwriting the whole file.
- `login` creates the `~/.verda/` directory via `options.EnsureVerdaDir()` before saving.
- **Never run `auth login` against the real config dir.** Set `VERDA_HOME` to a temp dir for
  any manual or pty-driven run (`make run.sandbox ARGS="auth login"`). Re-running login
  replaces an existing profile with no warning -- intentional, it is the re-auth path --
  and a client secret cannot be read back from the API, so a clobber is unrecoverable.
  `VERDA_SHARED_CREDENTIALS_FILE` alone is insufficient: `EnsureVerdaDir()` resolves
  through `VerdaDir()` and would still mkdir the real `~/.verda`. Tests must set
  `VERDA_HOME` for the same reason.
- `login_test.go` exercises the flag, stdin, and agent paths. Test interactive steps in `wizard_test.go` with a test engine to avoid running a real TUI.

## Relationships
- `cmdutil.Factory` / `cmdutil.IOStreams` -- standard dependency injection
- `options` package -- `VerdaDir()`, `DefaultCredentialsFilePath()`, `LoadSharedCredentialsForProfile()`, `EnsureVerdaDir()`, `WriteSecureFile()`
- `pkg/tui/wizard` -- wizard engine and step definitions
- `gopkg.in/ini.v1` -- INI file read/write for credentials
- `go.yaml.in/yaml/v3` -- YAML read/write for config
