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

package auth

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"
	"gopkg.in/ini.v1"

	"github.com/verda-cloud/verda-cli/pkg/tui/wizard"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

type loginOptions struct {
	Profile           string
	CredentialsFile   string
	BaseURL           string
	ClientID          string
	ClientSecret      string
	ClientSecretStdin bool
}

// NewCmdLogin creates the auth login command.
func NewCmdLogin(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	opts := &loginOptions{
		Profile: "default",
		BaseURL: "https://api.verda.com/v1",
	}

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Save API credentials for a profile",
		Long: cmdutil.LongDesc(`
			Save credentials to a shared credentials file in AWS-style INI format.

			Default file: ~/.verda/credentials
			Override with --credentials-file or VERDA_SHARED_CREDENTIALS_FILE.

			For automation, use --client-id and --client-secret-stdin to keep
			the secret out of the command line. Pipe a single nonempty line
			or redirect a file. This mode never prompts.

			Credentials are stored per profile:
			  [default]
			  verda_base_url      = https://api.verda.com/v1
			  verda_client_id     = your-client-id
			  verda_client_secret = your-client-secret
		`),
		Example: cmdutil.Examples(`
			# Interactive wizard (prompts for all fields)
			verda auth login

			# Read the secret from a file
			verda auth login --client-id your-client-id --client-secret-stdin < secret.txt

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
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := resolveLoginInput(cmd, f, ioStreams, opts); err != nil {
				return err
			}

			path, err := resolveCredentialsFile(opts.CredentialsFile)
			if err != nil {
				return err
			}

			cfg := ini.Empty()
			if _, err := os.Stat(path); err == nil {
				cfg, err = ini.Load(path)
				if err != nil {
					return err
				}
			}

			section, err := cfg.GetSection(opts.Profile)
			if err != nil {
				section, err = cfg.NewSection(opts.Profile)
				if err != nil {
					return err
				}
			}

			section.Key("verda_base_url").SetValue(opts.BaseURL)
			section.Key("verda_client_id").SetValue(opts.ClientID)
			section.Key("verda_client_secret").SetValue(opts.ClientSecret)

			if _, err := options.EnsureVerdaDir(); err != nil {
				return err
			}
			if err := cfg.SaveTo(path); err != nil {
				return err
			}
			// Restrict file permissions on Unix (no-op on Windows).
			if runtime.GOOS != "windows" {
				_ = os.Chmod(path, 0o600)
			}

			if wrote, err := cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), map[string]string{
				"profile": opts.Profile, "credentials_file": path,
			}); wrote {
				return err
			}
			_, _ = fmt.Fprintf(ioStreams.Out, "Saved profile %q to %s\n", opts.Profile, path)
			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.Profile, "profile", opts.Profile, "Credentials profile name")
	flags.StringVar(&opts.CredentialsFile, "credentials-file", "", "Path to the shared credentials file")
	flags.StringVar(&opts.BaseURL, "base-url", opts.BaseURL, "Verda API base URL")
	flags.StringVar(&opts.ClientID, "client-id", "", "Verda API client ID")
	flags.StringVar(&opts.ClientSecret, "client-secret", "", "Verda API client secret")
	flags.BoolVar(&opts.ClientSecretStdin, "client-secret-stdin", false, "Read the client secret from stdin instead of --client-secret")

	return cmd
}

func resolveLoginInput(cmd *cobra.Command, f cmdutil.Factory, streams cmdutil.IOStreams, opts *loginOptions) error {
	if opts.ClientSecretStdin && cmd.Flags().Changed("client-secret") {
		return cmdutil.UsageErrorf(cmd, "--client-secret and --client-secret-stdin are mutually exclusive")
	}

	missingID := strings.TrimSpace(opts.ClientID) == ""
	missingSecret := !opts.ClientSecretStdin && strings.TrimSpace(opts.ClientSecret) == ""
	if !missingID && !missingSecret {
		if opts.ClientSecretStdin {
			secret, err := readLoginSecret(cmd, streams.In)
			if err != nil {
				return err
			}
			opts.ClientSecret = secret
		}
		return nil
	}

	if f.AgentMode() {
		var missing []string
		if missingID {
			missing = append(missing, "--client-id")
		}
		if missingSecret {
			return cmdutil.NewMissingOneOfFlagsError(missing, []string{"--client-secret", "--client-secret-stdin"})
		}
		return cmdutil.NewMissingFlagsError(missing)
	}
	if opts.ClientSecretStdin || f.OutputFormat() != options.OutputTable || !term.IsTerminal(os.Stdin.Fd()) ||
		!cmdutil.IsStdoutTerminal() || !cmdutil.IsStderrTerminal() {
		return cmdutil.UsageErrorf(cmd, "provide --client-id and either --client-secret or --client-secret-stdin")
	}
	engine := wizard.NewEngine(f.Prompter(), f.Status(), wizard.WithOutput(streams.ErrOut))
	if err := engine.Run(cmd.Context(), buildLoginFlow(opts)); err != nil {
		return err
	}
	if strings.TrimSpace(opts.ClientID) == "" {
		return cmdutil.UsageErrorf(cmd, "--client-id is required")
	}
	if strings.TrimSpace(opts.ClientSecret) == "" {
		return cmdutil.UsageErrorf(cmd, "--client-secret is required")
	}
	return nil
}

func readLoginSecret(cmd *cobra.Command, in io.Reader) (string, error) {
	file, ok := in.(*os.File)
	if in == nil || (ok && term.IsTerminal(file.Fd())) {
		return "", cmdutil.UsageErrorf(cmd, "--client-secret-stdin requires a pipe or redirected file")
	}
	const limit = 64 * 1024
	data, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return "", cmdutil.UsageErrorf(cmd, "could not read client secret from stdin")
	}
	if len(data) > limit {
		return "", cmdutil.UsageErrorf(cmd, "client secret input exceeds 64 KiB")
	}
	secret := strings.TrimRight(string(data), "\r\n")
	if strings.TrimSpace(secret) == "" || strings.ContainsAny(secret, "\r\n") {
		return "", cmdutil.UsageErrorf(cmd, "expected a single nonempty client secret on stdin")
	}
	return secret, nil
}
