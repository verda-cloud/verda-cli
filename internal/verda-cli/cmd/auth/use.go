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
	"os"

	"github.com/spf13/cobra"
	"github.com/verda-cloud/verda-cli/pkg/tui"
	"go.yaml.in/yaml/v3"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// NewCmdUse creates the auth use command.
func NewCmdUse(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var credentialsFile string

	cmd := &cobra.Command{
		Use:   "use [PROFILE]",
		Short: "Switch the active auth profile",
		Long: cmdutil.LongDesc(`
			Set the default auth profile in ~/.verda/config.yaml.

			If no profile name is given, an interactive list of available
			profiles is shown.
		`),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolveCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}

			var profile string
			if len(args) > 0 {
				profile = args[0]
			} else {
				// Interactive: list profiles and let user pick.
				selected, err := selectProfile(cmd, f, path)
				if err != nil {
					return err
				}
				if selected == "" {
					return nil // User pressed Esc/Ctrl+C.
				}
				profile = selected
			}

			// Validate that the profile exists in the credentials file.
			if _, err := options.LoadSharedCredentialsForProfile(path, profile); err != nil {
				return err
			}

			configPath, err := defaultConfigFilePath()
			if err != nil {
				return err
			}
			if err := writeActiveProfile(configPath, profile); err != nil {
				return err
			}

			if wrote, err := cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), map[string]string{"profile": profile}); wrote {
				return err
			}
			_, _ = fmt.Fprintf(ioStreams.Out, "Active auth profile: %s\n", profile)
			return nil
		},
	}

	cmd.Flags().StringVar(&credentialsFile, "credentials-file", "", "Path to the shared credentials file")
	return cmd
}

// selectProfile lists profiles from the credentials file and prompts the user
// to pick one. Returns "" when the user cancels the selection.
func selectProfile(cmd *cobra.Command, f cmdutil.Factory, path string) (string, error) {
	profiles, err := options.ListProfiles(path)
	if err != nil {
		return "", err
	}
	if len(profiles) == 0 {
		return "", fmt.Errorf("no profiles found in %s — run 'verda auth login' first", path)
	}

	idx, err := f.Prompter().Select(cmd.Context(), "Select profile", profiles, tui.WithShowHints(true))
	if err != nil {
		if cmdutil.IsPromptCancel(err) {
			return "", nil // User pressed Esc/Ctrl+C.
		}
		return "", err
	}
	return profiles[idx], nil
}

func writeActiveProfile(path, profile string) error {
	cfg := map[string]any{}
	if data, err := os.ReadFile(path); err == nil { //nolint:gosec // controlled config path
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}

	authCfg, _ := cfg["auth"].(map[string]any)
	if authCfg == nil {
		authCfg = map[string]any{}
	}
	authCfg["profile"] = profile
	cfg["auth"] = authCfg

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return options.WriteSecureFile(path, data)
}
