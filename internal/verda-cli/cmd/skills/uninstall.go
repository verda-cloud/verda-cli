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

package skills

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

var defaultSkillNames = []string{"verda-cloud.md", "verda-reference.md"}

type uninstallOptions struct {
	yes            bool
	agents         []string
	statePath      string
	skillNames     []string
	agentOverrides map[string]*Agent
}

func NewCmdUninstall(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	opts := &uninstallOptions{}
	cmd := &cobra.Command{
		Use:   "uninstall [agents...]",
		Short: "Remove installed AI agent skills",
		Long: cmdutil.LongDesc(`
			Remove verda-ai-skills from the specified AI agents.

			For copy-method agents (Claude Code, Cursor, Windsurf), skill files
			are deleted from the target directory. For append-method agents
			(Codex, Gemini, Copilot), the marked content block is removed from
			the target file, preserving surrounding content.

			Without arguments, shows an interactive picker of currently
			installed agents to select from.
		`),
		Example: cmdutil.Examples(`
			# Interactive — select from installed agents
			verda skills uninstall

			# Remove from specific agent
			verda skills uninstall claude-code

			# Remove from multiple agents
			verda skills uninstall claude-code cursor

			# Non-interactive — remove from all installed agents
			verda --agent skills uninstall --yes
		`),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts.agents = args
			return runUninstall(cmd.Context(), f, ioStreams, opts)
		},
	}
	cmd.Flags().BoolVarP(&opts.yes, "yes", "y", false, "Confirm skills uninstall (required in agent mode)")
	return cmd
}

func runUninstall(ctx context.Context, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *uninstallOptions) error {
	if f.AgentMode() && !opts.yes {
		return cmdutil.NewConfirmationRequiredError("skills uninstall")
	}
	statePath := opts.statePath
	if statePath == "" {
		var err error
		statePath, err = StatePath()
		if err != nil {
			return err
		}
	}

	state, err := LoadState(statePath)
	if err != nil {
		return fmt.Errorf("reading state: %w", err)
	}

	if state.Version == "" && len(opts.agents) == 0 {
		_, _ = fmt.Fprintln(ioStreams.Out, "No skills installed.")
		return nil
	}

	// Load manifest to resolve agent definitions.
	manifest, _ := fetchManifestForUninstall()

	selectedAgents, err := resolveUninstallAgents(ctx, f, ioStreams, opts, state, manifest)
	if err != nil {
		return err
	}
	if len(selectedAgents) == 0 {
		_, _ = fmt.Fprintln(ioStreams.ErrOut, "No agents selected.")
		return nil
	}

	// Confirm.
	if !opts.yes {
		agentNames := make([]string, len(selectedAgents))
		for i, a := range selectedAgents {
			agentNames[i] = a.DisplayName
		}
		prompt := fmt.Sprintf("Remove verda-ai-skills from %s?", strings.Join(agentNames, ", "))
		confirmed, confirmErr := f.Prompter().Confirm(ctx, prompt)
		if confirmErr != nil {
			return confirmErr
		}
		if !confirmed {
			_, _ = fmt.Fprintln(ioStreams.ErrOut, "Canceled.")
			return nil
		}
	}

	skillNames := opts.installedSkills(state)
	for _, agent := range selectedAgents {
		if removeErr := uninstallForAgent(agent, skillNames); removeErr != nil {
			_, _ = fmt.Fprintf(ioStreams.ErrOut, "  Warning: %s: %v\n", agent.DisplayName, removeErr)
			continue
		}
		_, _ = fmt.Fprintf(ioStreams.Out, "  Removed from %s\n", agent.DisplayName)
		state.RemoveAgent(agent.Name)
	}

	if len(state.Agents) == 0 {
		state.Version = ""
	}

	if saveErr := SaveState(statePath, state); saveErr != nil {
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "Warning: could not save state: %v\n", saveErr)
	}

	_, _ = fmt.Fprintln(ioStreams.Out, "\nDone.")
	return nil
}

func (opts *uninstallOptions) installedSkills(state *State) []string {
	if len(opts.skillNames) > 0 {
		return opts.skillNames
	}
	if len(state.Skills) > 0 {
		return state.Skills
	}
	return defaultSkillNames
}

func fetchManifestForUninstall() (*Manifest, error) {
	return LoadManifest()
}

func resolveUninstallAgents(ctx context.Context, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *uninstallOptions, state *State, manifest *Manifest) ([]*Agent, error) {
	if len(opts.agents) > 0 {
		resolved := make([]*Agent, 0, len(opts.agents))
		for _, name := range opts.agents {
			a := resolveUninstallAgent(opts, manifest, name)
			if a == nil {
				return nil, fmt.Errorf("unknown agent %q", name)
			}
			resolved = append(resolved, a)
		}
		return resolved, nil
	}

	if f.AgentMode() {
		resolved := make([]*Agent, 0, len(state.Agents))
		for _, name := range state.Agents {
			a := resolveUninstallAgent(opts, manifest, name)
			if a != nil {
				resolved = append(resolved, a)
			}
		}
		return resolved, nil
	}

	if len(state.Agents) == 0 {
		_, _ = fmt.Fprintln(ioStreams.Out, "No agents with skills installed.")
		return nil, nil
	}

	labels := make([]string, len(state.Agents))
	for i, name := range state.Agents {
		a := resolveUninstallAgent(opts, manifest, name)
		if a != nil {
			labels[i] = a.DisplayName
		} else {
			labels[i] = name
		}
	}

	selected, selectErr := f.Prompter().MultiSelect(ctx, "Select agents to remove skills from", labels)
	if selectErr != nil {
		return nil, selectErr
	}

	resolved := make([]*Agent, 0, len(selected))
	for _, idx := range selected {
		a := resolveUninstallAgent(opts, manifest, state.Agents[idx])
		if a != nil {
			resolved = append(resolved, a)
		}
	}
	return resolved, nil
}

// resolveUninstallAgent looks up an agent by name: overrides first, then manifest.
func resolveUninstallAgent(opts *uninstallOptions, manifest *Manifest, name string) *Agent {
	if opts.agentOverrides != nil {
		if a, ok := opts.agentOverrides[name]; ok {
			return a
		}
	}
	if manifest != nil {
		return manifest.Agents[name]
	}
	return nil
}

func uninstallForAgent(agent *Agent, skillNames []string) error {
	if agent.Method == methodAppend {
		return uninstallAppend(agent)
	}
	return uninstallCopy(agent, skillNames)
}

func uninstallCopy(agent *Agent, skillNames []string) error {
	dir := agent.TargetDir()
	for _, name := range skillNames {
		dest := agent.DestName(name)
		path := filepath.Join(dir, dest)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("removing %s: %w", path, err)
		}
		// Remove empty parent directory for subdirectory-based installs
		// (e.g. verda-cloud/SKILL.md leaves an empty verda-cloud/ dir).
		if parent := filepath.Dir(path); parent != dir {
			_ = os.Remove(parent) // best-effort; only succeeds if empty
		}
	}
	return nil
}

func uninstallAppend(agent *Agent) error {
	path := filepath.Join(agent.TargetDir(), agent.TargetFile())
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}

	content := string(data)
	before, _, okStart := strings.Cut(content, markerStart)
	_, after, okEnd := strings.Cut(content, markerEnd)
	if !okStart || !okEnd {
		return nil
	}

	before = strings.TrimRight(before, "\n")
	after = strings.TrimLeft(after, "\n")

	var result string
	switch {
	case before != "" && after != "":
		result = before + "\n\n" + after + "\n"
	case before != "":
		result = before + "\n"
	case after != "":
		result = after + "\n"
	}

	return os.WriteFile(path, []byte(result), 0o644) //nolint:gosec // non-sensitive markdown file
}
