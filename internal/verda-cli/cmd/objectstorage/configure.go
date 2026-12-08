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

package objectstorage

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/ini.v1"

	"github.com/verda-cloud/verda-cli/pkg/tui/wizard"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

type configureOptions struct {
	Profile         string
	CredentialsFile string
	AccessKey       string
	SecretKey       string
	SecretKeyStdin  bool
	Endpoint        string
	Region          string
}

// NewCmdConfigure creates the s3 configure command.
func NewCmdConfigure(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	opts := &configureOptions{
		Profile: defaultProfileName,
		Region:  defaultRegion,
	}

	cmd := &cobra.Command{
		Use:   "configure",
		Short: "Configure S3 object storage credentials",
		Long: cmdutil.LongDesc(`
			Save S3 object storage credentials to the shared credentials file.

			Create an access key first in the Verda dashboard: log in, select your
			project, then open Project management → Credentials → Object Storage
			Access Keys. The endpoint and region are pre-filled with sensible
			defaults, so you usually only need to paste the access key and secret.

			S3 credentials are stored alongside API credentials using verda_s3_
			prefixed keys. Profile switching (--profile) works across both.

			Default file: ~/.verda/credentials
			Override with --credentials-file or VERDA_SHARED_CREDENTIALS_FILE.

			Resolution order for every object-storage command, per field:
			  1. Command flags (--access-key, --secret-key, --endpoint, --region)
			  2. VERDA_S3_ACCESS_KEY, VERDA_S3_SECRET_KEY, VERDA_S3_ENDPOINT,
			     VERDA_S3_REGION, VERDA_S3_AUTH_MODE
			  3. The credentials-file profile above

			The merge is per field, not all-or-nothing: setting only
			VERDA_S3_ENDPOINT overrides the endpoint and keeps the profile's keys.
			An empty variable counts as unset. A complete env set needs no file at
			all, which is how CI avoids writing secrets to disk.
		`),
		Example: cmdutil.Examples(`
			# Interactive wizard (prompts for all fields)
			verda object-storage configure

			# Non-interactive with flags
			verda object-storage configure \
			  --access-key AKIA1234567890EXAMPLE \
			  --secret-key wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLE \
			  --endpoint https://objects.lab.verda.storage

			# Secret key on stdin (keeps it out of shell history and ps)
			printf '%s' "$SECRET_KEY" | verda object-storage configure \
			  --access-key AKIA1234567890EXAMPLE \
			  --secret-key-stdin

			# Different profile
			verda object-storage configure \
			  --profile staging \
			  --access-key AKIA... \
			  --secret-key ... \
			  --endpoint https://staging.objects.verda.storage
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.SecretKeyStdin {
				// Stdin is the secret, so the wizard cannot prompt for a missing access key.
				if strings.TrimSpace(opts.AccessKey) == "" {
					return cmdutil.UsageErrorf(cmd, "--access-key is required with --secret-key-stdin")
				}
				secret, err := cmdutil.ReadSecretFromStdin(ioStreams.In)
				if err != nil {
					return err
				}
				if strings.TrimSpace(secret) == "" {
					return cmdutil.UsageErrorf(cmd, "empty secret key read from stdin")
				}
				opts.SecretKey = secret
			}

			// Only the keys gate the wizard — endpoint/region have defaults, so
			// `configure --access-key X --secret-key Y` is fully non-interactive.
			if strings.TrimSpace(opts.AccessKey) == "" || strings.TrimSpace(opts.SecretKey) == "" {
				printConfigureIntro(ioStreams)
				flow := buildConfigureFlow(opts)
				engine := wizard.NewEngine(f.Prompter(), f.Status(), wizard.WithOutput(ioStreams.ErrOut))
				if err := engine.Run(cmd.Context(), flow); err != nil {
					return err
				}
			}

			if strings.TrimSpace(opts.AccessKey) == "" {
				return cmdutil.UsageErrorf(cmd, "--access-key is required")
			}
			if strings.TrimSpace(opts.SecretKey) == "" {
				return cmdutil.UsageErrorf(cmd, "--secret-key is required")
			}
			// Endpoint defaults when omitted (e.g. flag mode without --endpoint).
			if strings.TrimSpace(opts.Endpoint) == "" {
				opts.Endpoint = DefaultEndpoint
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

			section.Key("verda_s3_access_key").SetValue(opts.AccessKey)
			section.Key("verda_s3_secret_key").SetValue(opts.SecretKey)
			section.Key("verda_s3_endpoint").SetValue(opts.Endpoint)
			section.Key("verda_s3_region").SetValue(opts.Region)
			section.Key("verda_s3_auth_mode").SetValue("credentials")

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

			_, _ = fmt.Fprintf(ioStreams.Out, "S3 credentials saved to profile %q in %s\n", opts.Profile, path)
			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.Profile, "profile", opts.Profile, "Credentials profile name")
	flags.StringVar(&opts.CredentialsFile, "credentials-file", "", "Path to the shared credentials file")
	flags.StringVar(&opts.AccessKey, "access-key", "", "S3 access key ID")
	flags.StringVar(&opts.SecretKey, "secret-key", "", "S3 secret access key")
	flags.BoolVar(&opts.SecretKeyStdin, "secret-key-stdin", false, "Read the S3 secret access key from stdin")
	cmd.MarkFlagsMutuallyExclusive("secret-key", "secret-key-stdin")
	flags.StringVar(&opts.Endpoint, "endpoint", "", "S3 endpoint URL")
	flags.StringVar(&opts.Region, "region", opts.Region, "S3 region")

	return cmd
}

// printConfigureIntro reminds the user where to obtain the access key before the
// wizard prompts for it.
func printConfigureIntro(ioStreams cmdutil.IOStreams) {
	_, _ = fmt.Fprintln(ioStreams.ErrOut, "\n  Create an Object Storage Access Key in the Verda dashboard first:")
	_, _ = fmt.Fprintln(ioStreams.ErrOut, "    log in → select your project → Project management → Credentials → Object Storage Access Keys")
	_, _ = fmt.Fprintln(ioStreams.ErrOut)
}
