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

package cmd

import (
	"errors"
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/verda-cloud/verda-cli/pkg/log"
	"github.com/verda-cloud/verda-cli/pkg/tui/bubbletea"
	"github.com/verda-cloud/verda-cli/pkg/version"

	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/auth"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/availability"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/completion"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/cost"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/doctor"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/images"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/inference"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/instancetypes"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/locations"
	mcpcmd "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/mcp"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/mk8s"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/network"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/objectstorage"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/registry"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/serverless"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/settings"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/skills"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/ssh"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/sshkey"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/startupscript"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/status"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/template"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/update"
	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/vm"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/volume"
	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// NewRootCommand creates the root `verda` cobra command with all subcommands
// organized into logical groups. It also returns the resolved Options so
// callers (e.g. main) can annotate errors with profile context.
func NewRootCommand(ioStreams cmdutil.IOStreams) (*cobra.Command, *clioptions.Options) {
	opts := clioptions.NewOptions()
	var showVersion bool

	cmd := &cobra.Command{
		Use:   rootCmdName,
		Short: "Command-line interface for Verda Cloud",
		Long: cmdutil.LongDesc(`
			Command-line interface for Verda Cloud.`),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if showVersion {
				_, _ = fmt.Fprint(cmd.OutOrStdout(), versionOutput())
				return ErrVersionRequested
			}
			printBanner(cmd.OutOrStdout())
			return cmd.Help()
		},
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Commands that legitimately run without resolved credentials (mcp serve,
			// auth show/use, registry/object-storage/skills trees, doctor).
			if skipCredentialResolution(cmd) {
				opts.ResolveAgentMode()
				log.Init(opts.Log)
				return nil
			}
			opts.Complete()
			if err := opts.Validate(); err != nil {
				return err
			}
			log.Init(opts.Log)
			// Best-effort theme from ~/.verda config.
			if theme := viper.GetString("settings.theme"); theme != "" {
				bubbletea.SetThemeByName(theme)
			}
			return nil
		},
		PersistentPostRun: func(cmd *cobra.Command, _ []string) {
			// Update hint: read disk cache only (doctor refreshes it over the network).
			if opts.Agent || opts.Output != "table" {
				return
			}
			if !shouldCheckVersion(cmd) {
				return
			}
			latest, current, err := cmdutil.CheckVersionFromCache()
			if err != nil || latest == "" {
				return
			}
			cmdutil.PrintVersionHint(ioStreams.ErrOut, latest, current)
		},
	}

	// --version / -v flag: print rich version info.
	cmd.PersistentFlags().BoolVarP(&showVersion, "version", "v", false, "Print version information")

	opts.AddFlags(cmd.PersistentFlags())
	_ = viper.BindPFlags(cmd.PersistentFlags())

	// Register completion values for the global --output flag.
	_ = cmd.RegisterFlagCompletionFunc("output", func(_ *cobra.Command, _ []string, _ string) ([]string, cobra.ShellCompDirective) {
		return []string{"json", "yaml", "table"}, cobra.ShellCompDirectiveNoFileComp
	})

	cobra.OnInitialize(func() {
		initConfig(viper.GetString(clioptions.FlagConfig))
	})

	// Cobra parses flags before running initialization hooks.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		initConfig(viper.GetString(clioptions.FlagConfig))
		return err
	})

	f := cmdutil.NewFactory(opts, ioStreams)

	resourceCmds := []*cobra.Command{
		availability.NewCmdAvailability(f, ioStreams),
		images.NewCmdImages(f, ioStreams),
		instancetypes.NewCmdInstanceTypes(f, ioStreams),
		locations.NewCmdLocations(f, ioStreams),
		network.NewCmdNetwork(f, ioStreams),
		registry.NewCmdRegistry(f, ioStreams),
		objectstorage.NewCmdObjectStorage(f, ioStreams),
		sshkey.NewCmdSSHKey(f, ioStreams),
		startupscript.NewCmdStartupScript(f, ioStreams),
		template.NewCmdTemplate(f, ioStreams),
		volume.NewCmdVolume(f, ioStreams),
	}

	groups := cmdutil.CommandGroups{
		{
			Message: "Auth Commands:",
			Commands: []*cobra.Command{
				newAuthCmd(f, ioStreams),
			},
		},
		{
			Message: "VM Commands:",
			Commands: []*cobra.Command{
				vm.NewCmdVM(f, ioStreams),
				ssh.NewCmdSSH(f, ioStreams),
			},
		},
	}
	groups = append(groups,
		cmdutil.CommandGroup{
			Message: "Serverless Commands:",
			Commands: []*cobra.Command{
				serverless.NewCmdContainer(f, ioStreams),
				serverless.NewCmdBatchjob(f, ioStreams),
			},
		},
		cmdutil.CommandGroup{
			Message: "Kubernetes Commands:",
			Commands: []*cobra.Command{
				mk8s.NewCmdMK8s(f, ioStreams),
			},
		},
		cmdutil.CommandGroup{
			Message: "Inference Commands:",
			Commands: []*cobra.Command{
				inference.NewCmdInference(f, ioStreams),
			},
		},
		cmdutil.CommandGroup{
			Message:  "Resource Commands:",
			Commands: resourceCmds,
		},
		cmdutil.CommandGroup{
			Message: "Info Commands:",
			Commands: []*cobra.Command{
				status.NewCmdStatus(f, ioStreams),
				cost.NewCmdCost(f, ioStreams),
			},
		},
		cmdutil.CommandGroup{
			Message: "AI Agent Commands:",
			Commands: []*cobra.Command{
				mcpcmd.NewCmdMCP(f, ioStreams),
				skills.NewCmdSkills(f, ioStreams),
			},
		},
		cmdutil.CommandGroup{
			Message: "Other Commands:",
			Commands: []*cobra.Command{
				completion.NewCmdCompletion(ioStreams),
				doctor.NewCmdDoctor(f, ioStreams),
				settings.NewCmdSettings(f, ioStreams),
				update.NewCmdUpdate(f, ioStreams),
				newVersionCommand(ioStreams),
			},
		},
	)

	groups.Add(cmd)
	cmdutil.SetUsageTemplate(cmd, groups)

	return cmd, opts
}

// skipCredentialResolution returns true for commands that should work
// without valid credentials (diagnostics, profile switching, etc.).
func skipCredentialResolution(cmd *cobra.Command) bool {
	parent := cmd.Parent()
	if parent == nil {
		return false
	}
	pName := parent.Name()
	switch {
	case cmd.Name() == "serve" && pName == "mcp":
		return true
	case cmd.Name() == "show" && pName == "auth":
		return true
	case cmd.Name() == "use" && pName == "auth":
		return true
	case pName == "skills":
		return true
	case pName == "object-storage":
		return true
	case pName == "registry":
		return true
	case cmd.Name() == "doctor" && pName == rootCmdName:
		return true
	case cmd.Name() == "version" && pName == rootCmdName:
		return true
	}
	return false
}

// shouldCheckVersion limits PostRun update hints to bare root/help only.
// PostRun never hits the network; doctor/update already surface version noise.
func shouldCheckVersion(cmd *cobra.Command) bool {
	switch cmd.Name() {
	case "help":
		return true
	case rootCmdName:
		// Root with no subcommand (prints help then PostRun).
		return true
	}
	return false
}

// ErrVersionRequested is returned by PersistentPreRunE when --version is set.
// Callers should check for this error and exit 0 instead of printing it.
var ErrVersionRequested = errors.New("version requested")

const (
	rootCmdName   = "verda"
	cliModulePath = "github.com/verda-cloud/verda-cli"
	sdkModulePath = "github.com/verda-cloud/verdacloud-sdk-go"
)

// versionOutput returns the formatted version string. GetFromDebugInfo (not
// Get) so commit/date survive builds without ldflags — `go install`, `make
// build` — by falling back to the vcs.* stamps Go embeds.
func versionOutput() string {
	info := version.GetFromDebugInfo(cliModulePath)

	out := "  Version:  " + info.GitVersion + "\n"
	if info.GitCommit != unknownVersionValue {
		out += "  Commit:   " + info.GitCommit
		if info.GitTreeState == "dirty" {
			out += " (dirty)"
		}
		out += "\n"
	}
	if info.BuildDate != unknownVersionValue {
		out += "  Built:    " + info.BuildDate + "\n"
	}
	out += "  Platform: " + info.Platform + "\n"
	out += "  SDK:      " + depVersion(sdkModulePath) + "\n"
	return out
}

// Mirrors the sentinel pkg/version uses for unstamped build vars.
const unknownVersionValue = "unknown"

func depVersion(modulePath string) string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return unknownVersionValue
	}
	for _, dep := range bi.Deps {
		if dep.Path == modulePath {
			if dep.Replace != nil {
				return dep.Replace.Version + " (replaced)"
			}
			return dep.Version
		}
	}
	return unknownVersionValue
}

// newAuthCmd adds `auth keys`; the key commands live with inference, whose setup shares them.
func newAuthCmd(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	cmd := auth.NewCmdAuth(f, ioStreams)
	cmd.AddCommand(inference.NewCmdKeys(f, ioStreams))
	return cmd
}
