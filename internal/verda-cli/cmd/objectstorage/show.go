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
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// NewCmdShow creates the s3 show command.
func NewCmdShow(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	var profile string
	var credentialsFile string

	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show S3 credential status",
		Long: cmdutil.LongDesc(`
			Show the current S3 credentials status for a profile.
			Secret values are not displayed — only whether they are loaded.
		`),
		Example: cmdutil.Examples(`
			# Show default profile
			verda object-storage show

			# Show specific profile
			verda object-storage show --profile staging
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := resolveCredentialsFile(credentialsFile)
			if err != nil {
				return err
			}

			if profile == "" {
				profile = options.ActiveProfile(f.Options().AuthOptions.Profile)
			}
			if profile == "" {
				profile = "default"
			}

			// Same resolver the transfer commands use, or show would report
			// "not configured" for an env-only setup that `ls` handles fine.
			creds, envApplied, err := options.ResolveS3Credentials(path, profile)
			view := newShowView(profile, path, envApplied, creds, err == nil)

			if wrote, werr := cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), view); wrote {
				return werr
			}
			printShowText(ioStreams, &view)
			return nil
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&profile, "profile", "", "Credentials profile to show (default: active profile)")
	flags.StringVar(&credentialsFile, "credentials-file", "", "Path to the shared credentials file")

	return cmd
}

// showView is the -o json/yaml shape of `object-storage show`; secrets appear only as *_loaded flags.
type showView struct {
	Profile         string   `json:"profile"                    yaml:"profile"`
	CredentialsFile string   `json:"credentials_file"           yaml:"credentials_file"`
	EnvOverrides    []string `json:"env_overrides,omitempty"    yaml:"env_overrides,omitempty"`
	Configured      bool     `json:"s3_configured"              yaml:"s3_configured"`
	AccessKeyLoaded bool     `json:"access_key_loaded"          yaml:"access_key_loaded"`
	SecretKeyLoaded bool     `json:"secret_key_loaded"          yaml:"secret_key_loaded"`
	Endpoint        string   `json:"endpoint"                   yaml:"endpoint"`
	EndpointDefault bool     `json:"endpoint_default,omitempty" yaml:"endpoint_default,omitempty"`
	Region          string   `json:"region"                     yaml:"region"`
	RegionDefault   bool     `json:"region_default,omitempty"   yaml:"region_default,omitempty"`
	Missing         []string `json:"missing,omitempty"          yaml:"missing,omitempty"`

	found bool // ResolveS3Credentials succeeded: a profile, or a complete env set
}

// newShowView: with a resolved profile, endpoint and region fall back to defaults in NewClient,
// so only keys can be missing; env-only setups (found=false) still need VERDA_S3_ENDPOINT.
func newShowView(profile, path string, envApplied []string, creds *options.S3Credentials, found bool) showView {
	v := showView{Profile: profile, CredentialsFile: path, EnvOverrides: envApplied, found: found}
	v.AccessKeyLoaded = creds.AccessKey != ""
	v.SecretKeyLoaded = creds.SecretKey != ""
	if !v.AccessKeyLoaded {
		v.Missing = append(v.Missing, "access key")
	}
	if !v.SecretKeyLoaded {
		v.Missing = append(v.Missing, "secret key")
	}
	if !found {
		if creds.Endpoint == "" {
			v.Missing = append(v.Missing, "endpoint")
		}
		return v
	}
	v.Endpoint, v.EndpointDefault = creds.Endpoint, creds.Endpoint == ""
	if v.EndpointDefault {
		v.Endpoint = DefaultEndpoint
	}
	v.Region, v.RegionDefault = creds.Region, creds.Region == ""
	if v.RegionDefault {
		v.Region = defaultRegion
	}
	v.Configured = len(v.Missing) == 0
	return v
}

func printShowText(ioStreams cmdutil.IOStreams, v *showView) {
	_, _ = fmt.Fprintf(ioStreams.Out, "profile:           %s\n", v.Profile)
	_, _ = fmt.Fprintf(ioStreams.Out, "credentials_file:  %s\n", v.CredentialsFile)
	if len(v.EnvOverrides) > 0 {
		_, _ = fmt.Fprintf(ioStreams.Out, "env_overrides:     %s\n", strings.Join(v.EnvOverrides, ", "))
	}

	if !v.found {
		_, _ = fmt.Fprintf(ioStreams.Out, "s3_configured:     false\n")
		_, _ = fmt.Fprintln(ioStreams.ErrOut)
		if v.AccessKeyLoaded && v.SecretKeyLoaded {
			_, _ = fmt.Fprintf(ioStreams.ErrOut, "Profile %q not found; keys from the environment also need VERDA_S3_ENDPOINT.\n", v.Profile)
		} else {
			_, _ = fmt.Fprintf(ioStreams.ErrOut, "No S3 credentials found for profile %q.\n", v.Profile)
		}
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "Run 'verda object-storage configure' to set up S3 credentials.\n")
		return
	}

	_, _ = fmt.Fprintf(ioStreams.Out, "access_key_loaded: %t\n", v.AccessKeyLoaded)
	_, _ = fmt.Fprintf(ioStreams.Out, "secret_key_loaded: %t\n", v.SecretKeyLoaded)
	_, _ = fmt.Fprintf(ioStreams.Out, "endpoint:          %s\n", withDefaultMark(v.Endpoint, v.EndpointDefault))
	_, _ = fmt.Fprintf(ioStreams.Out, "region:            %s\n", withDefaultMark(v.Region, v.RegionDefault))

	if len(v.Missing) > 0 {
		_, _ = fmt.Fprintln(ioStreams.ErrOut)
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "Missing: %s\n", strings.Join(v.Missing, ", "))
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "Run 'verda object-storage configure' to complete setup.\n")
	}
}

func withDefaultMark(value string, isDefault bool) string {
	if isDefault {
		return value + " (default)"
	}
	return value
}
