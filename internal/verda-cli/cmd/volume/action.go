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

package volume

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/spf13/cobra"
	"github.com/verda-cloud/verda-cli/pkg/tui"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

var validActionNames = []string{
	verda.VolumeActionDetach, verda.VolumeActionRename, verda.VolumeActionResize, verda.VolumeActionClone, verda.VolumeActionDelete,
}

type volumeAction struct {
	Name       string // --action value
	Label      string
	ConfirmMsg string
	WarningMsg string
	Prepare    func(ctx context.Context) error // collect user input before spinner
	Execute    func(ctx context.Context, client *verda.Client, vol *verda.Volume) error
}

func (a *volumeAction) isDestructive() bool {
	return a.ConfirmMsg != "" || a.WarningMsg != ""
}

type actionOptions struct {
	VolumeID string
	Action   string
	Name     string
	Size     int
	Yes      bool
	Wait     cmdutil.WaitOptions
}

// NewCmdAction creates the volume action command.
func NewCmdAction(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	opts := &actionOptions{}

	cmd := &cobra.Command{
		Use:   "action",
		Short: "Perform actions on a volume",
		Long: cmdutil.LongDesc(`
			Select a volume and perform an action: detach, rename,
			resize, clone, or delete.

			Pass --id and --action to skip the pickers. Rename takes
			--name, resize takes --size, and clone takes an optional
			--name (default: <volume name>-clone). Detach and delete
			ask for confirmation unless --yes is set.
		`),
		Example: cmdutil.Examples(`
			# Interactive: select volume then action
			verda volume action

			# Specify volume ID
			verda vol action --id abc-123

			# Non-interactive
			verda vol action --id abc-123 --action resize --size 200 --wait
			verda vol action --id abc-123 --action rename --name data-2
			verda vol action --id abc-123 --action detach --yes

			# Agent mode
			verda --agent vol action --id abc-123 --action clone --name data-copy
			verda --agent vol action --id abc-123 --action delete --yes
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runVolumeAction(cmd, f, ioStreams, opts)
		},
	}

	cmd.Flags().StringVar(&opts.VolumeID, "id", "", "Volume ID to act on")
	cmd.Flags().StringVar(&opts.Action, "action", "", "Action to perform: "+strings.Join(validActionNames, ", "))
	cmd.Flags().StringVar(&opts.Name, "name", "", "New name (rename) or clone name (clone)")
	cmd.Flags().IntVar(&opts.Size, "size", 0, "New size in GiB, must be larger than the current size (resize)")
	cmd.Flags().BoolVar(&opts.Yes, "yes", false, "Skip confirmation for detach and delete (required in agent mode)")
	opts.Wait.AddFlags(cmd.Flags(), false) // --wait defaults to false for volume action
	return cmd
}

// validateActionFlags runs before any API call so flag mistakes fail fast.
func validateActionFlags(cmd *cobra.Command, f cmdutil.Factory, opts *actionOptions) error {
	opts.Action = strings.ToLower(strings.TrimSpace(opts.Action))
	opts.Name = strings.TrimSpace(opts.Name)

	if opts.Action != "" && !slices.Contains(validActionNames, opts.Action) {
		return cmdutil.UsageErrorf(cmd, "unknown --action %q: valid actions are %s", opts.Action, strings.Join(validActionNames, ", "))
	}
	if f.AgentMode() {
		if err := validateAgentActionFlags(cmd, opts); err != nil {
			return err
		}
	}
	if cmd.Flags().Changed("name") && opts.Action != verda.VolumeActionRename && opts.Action != verda.VolumeActionClone {
		return cmdutil.UsageErrorf(cmd, "--name is only valid with --action rename or clone")
	}
	if cmd.Flags().Changed("size") && opts.Action != verda.VolumeActionResize {
		return cmdutil.UsageErrorf(cmd, "--size is only valid with --action resize")
	}
	if cmd.Flags().Changed("size") && opts.Size <= 0 {
		return cmdutil.UsageErrorf(cmd, "--size must be a positive number of GiB")
	}
	if cmd.Flags().Changed("name") && opts.Name == "" {
		return cmdutil.UsageErrorf(cmd, "--name cannot be empty")
	}
	return nil
}

// validateAgentActionFlags: agent mode never prompts, so every input must come from flags.
func validateAgentActionFlags(cmd *cobra.Command, opts *actionOptions) error {
	var missing []string
	if opts.VolumeID == "" {
		missing = append(missing, "--id")
	}
	if opts.Action == "" {
		missing = append(missing, "--action")
	}
	if opts.Action == verda.VolumeActionRename && opts.Name == "" {
		missing = append(missing, "--name")
	}
	if opts.Action == verda.VolumeActionResize && !cmd.Flags().Changed("size") {
		missing = append(missing, "--size")
	}
	if len(missing) > 0 {
		return cmdutil.NewMissingFlagsError(missing)
	}
	if (opts.Action == verda.VolumeActionDetach || opts.Action == verda.VolumeActionDelete) && !opts.Yes {
		return cmdutil.NewConfirmationRequiredError(opts.Action)
	}
	return nil
}

//nolint:gocyclo // Interactive CLI command with prompts, confirmation, and spinner — inherently complex.
func runVolumeAction(cmd *cobra.Command, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *actionOptions) error {
	if err := validateActionFlags(cmd, f, opts); err != nil {
		return err
	}

	client, err := f.VerdaClient()
	if err != nil {
		return err
	}

	prompter := f.Prompter()
	ctx := cmd.Context()

	if opts.VolumeID == "" {
		selected, err := selectVolume(ctx, f, ioStreams, client)
		if err != nil {
			return err
		}
		if selected == "" {
			return nil
		}
		opts.VolumeID = selected
	}

	fetchCtx, fetchCancel := context.WithTimeout(ctx, f.Options().Timeout)
	vol, err := client.Volumes.GetVolume(fetchCtx, opts.VolumeID)
	fetchCancel()
	if err != nil {
		return fmt.Errorf("fetching volume: %w", err)
	}

	var cloneID string
	actions := buildVolumeActions(prompter, vol, opts, f.AgentMode(), &cloneID)

	var action volumeAction
	if opts.Action != "" {
		action, err = resolveVolumeAction(opts.Action, actions)
		if err != nil {
			return err
		}
	} else {
		picked, err := selectVolumeAction(ctx, ioStreams, prompter, vol, actions)
		if err != nil {
			return err
		}
		if picked == nil {
			return nil
		}
		action = *picked
	}

	if action.isDestructive() && !opts.Yes {
		confirmed, err := confirmVolumeAction(ctx, ioStreams, prompter, &action, vol)
		if err != nil {
			if cmdutil.IsPromptCancel(err) {
				_, _ = fmt.Fprintln(ioStreams.ErrOut, "Canceled.")
				return nil
			}
			return err
		}
		if !confirmed {
			_, _ = fmt.Fprintln(ioStreams.ErrOut, "Canceled.")
			return nil
		}
	}

	// Collect user input before spinner.
	if action.Prepare != nil {
		if err := action.Prepare(ctx); err != nil {
			return err
		}
	}

	cmdutil.DebugJSON(ioStreams.ErrOut, f.Debug(), fmt.Sprintf("Action: %s on volume:", action.Label), map[string]string{
		"volume_id": vol.ID,
		"name":      vol.Name,
		"status":    vol.Status,
	})

	actionCtx, cancel := context.WithTimeout(ctx, f.Options().Timeout)
	defer cancel()

	err = cmdutil.RunWithSpinner(actionCtx, f.Status(), fmt.Sprintf("%s %s...", action.Label, vol.Name), func(ctx context.Context) error {
		return action.Execute(ctx, client, vol)
	})
	if err != nil {
		return err
	}

	// --wait means the volume is idle again, not that a rename or resize is
	// visible yet. Delete has nothing left to poll.
	status := "accepted"
	if opts.Wait.Wait && action.Name != verda.VolumeActionDelete {
		progress := ioStreams.ErrOut
		if f.AgentMode() {
			progress = nil
		}
		// A clone is a new volume; the source is usually idle already.
		waitID, expect := vol.ID, ""
		if cloneID != "" {
			waitID = cloneID
		}
		// Detach: right after the request the volume can still read "attached".
		if action.Name == verda.VolumeActionDetach {
			expect = "detached"
		}
		if _, err := cmdutil.PollVolumeStatus(ctx, progress, client, waitID, opts.Wait, expect); err != nil {
			return err
		}
		status = "completed"
	}

	if f.AgentMode() {
		result := map[string]string{
			"id":     vol.ID,
			"name":   vol.Name,
			"action": action.Name,
			"status": status,
		}
		if cloneID != "" {
			result["clone_id"] = cloneID
		}
		_, _ = cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), result)
		return nil
	}

	_, _ = fmt.Fprintf(ioStreams.Out, "Done: %s on %s (%s)\n", action.Label, vol.Name, vol.ID)
	if cloneID != "" {
		_, _ = fmt.Fprintf(ioStreams.Out, "Clone ID: %s\n", cloneID)
	}
	return nil
}

// resolveVolumeAction maps an --action value to one of the actions available for the volume.
func resolveVolumeAction(name string, actions []volumeAction) (volumeAction, error) {
	for i := range actions {
		if actions[i].Name == name {
			return actions[i], nil
		}
	}
	if name == verda.VolumeActionDetach {
		return volumeAction{}, errors.New("cannot detach: volume is not attached to an instance")
	}
	return volumeAction{}, fmt.Errorf("action %q is not available for this volume", name)
}

// selectVolumeAction shows the volume summary and prompts for an action.
// Returns nil when the user cancels or picks "Cancel".
func selectVolumeAction(ctx context.Context, ioStreams cmdutil.IOStreams, prompter tui.Prompter, vol *verda.Volume, actions []volumeAction) (*volumeAction, error) {
	renderVolumeSummary(ioStreams.Out, vol)

	labels := make([]string, 0, len(actions)+1)
	for i := range actions {
		labels = append(labels, actions[i].Label)
	}
	labels = append(labels, "Cancel")

	idx, err := prompter.Select(ctx, "Select action", labels, tui.WithShowHints(true))
	if err != nil {
		if cmdutil.IsPromptCancel(err) {
			return nil, nil // User pressed Esc/Ctrl+C.
		}
		return nil, err
	}
	if idx == len(actions) {
		return nil, nil
	}
	return &actions[idx], nil
}

func confirmVolumeAction(ctx context.Context, ioStreams cmdutil.IOStreams, prompter tui.Prompter, action *volumeAction, vol *verda.Volume) (bool, error) {
	warnStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
	if action.ConfirmMsg != "" {
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "\n  %s\n", action.ConfirmMsg)
	}
	if action.WarningMsg != "" {
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "\n  %s\n", warnStyle.Render(action.WarningMsg))
	}
	_, _ = fmt.Fprintln(ioStreams.ErrOut)
	return prompter.Confirm(ctx, fmt.Sprintf("Would you like to continue? (%s on %s)", action.Label, vol.Name))
}

// buildVolumeActions: Prepare closures take values from opts when set, else prompt.
// cloneID receives the new volume's ID after a successful clone.
func buildVolumeActions(prompter tui.Prompter, vol *verda.Volume, opts *actionOptions, agentMode bool, cloneID *string) []volumeAction {
	isAttached := vol.InstanceID != nil && *vol.InstanceID != ""
	var actions []volumeAction

	if isAttached {
		instanceID := *vol.InstanceID
		actions = append(actions, volumeAction{
			Name:       verda.VolumeActionDetach,
			Label:      "Detach",
			ConfirmMsg: "Detaching the volume will make it unavailable to the instance.",
			Execute: func(ctx context.Context, c *verda.Client, v *verda.Volume) error {
				return c.Volumes.DetachVolume(ctx, v.ID, verda.VolumeDetachRequest{InstanceID: instanceID})
			},
		})
	}

	newName := opts.Name
	actions = append(actions, volumeAction{
		Name:  verda.VolumeActionRename,
		Label: "Rename",
		Prepare: func(ctx context.Context) error {
			if newName != "" {
				return nil
			}
			n, err := promptName(ctx, prompter, "New name", vol.Name)
			newName = n
			return err
		},
		Execute: func(ctx context.Context, c *verda.Client, v *verda.Volume) error {
			return c.Volumes.RenameVolume(ctx, v.ID, verda.VolumeRenameRequest{Name: newName})
		},
	})

	newSize := opts.Size
	actions = append(actions, volumeAction{
		Name:  verda.VolumeActionResize,
		Label: "Resize (grow only)",
		Prepare: func(ctx context.Context) error {
			if newSize == 0 {
				s, err := promptNewSize(ctx, prompter, vol.Size)
				if err != nil {
					return err
				}
				newSize = s
			}
			if newSize <= vol.Size {
				return fmt.Errorf("new size must be greater than %d", vol.Size)
			}
			return nil
		},
		Execute: func(ctx context.Context, c *verda.Client, v *verda.Volume) error {
			return c.Volumes.ResizeVolume(ctx, v.ID, verda.VolumeResizeRequest{Size: newSize})
		},
	})

	cloneName := opts.Name
	actions = append(actions, volumeAction{
		Name:  verda.VolumeActionClone,
		Label: "Clone",
		Prepare: func(ctx context.Context) error {
			if cloneName != "" {
				return nil
			}
			if agentMode {
				cloneName = vol.Name + "-clone"
				return nil
			}
			n, err := promptName(ctx, prompter, "Clone name", vol.Name+"-clone")
			cloneName = n
			return err
		},
		Execute: func(ctx context.Context, c *verda.Client, v *verda.Volume) error {
			id, err := c.Volumes.CloneVolume(ctx, v.ID, verda.VolumeCloneRequest{Name: cloneName})
			if err != nil {
				return err
			}
			// The SDK returns "" with no error on an empty body; --wait would then poll the source.
			if id == "" {
				return errors.New("clone accepted but the API returned no clone ID")
			}
			*cloneID = id
			return nil
		},
	}, volumeAction{
		Name:       verda.VolumeActionDelete,
		Label:      "Delete",
		ConfirmMsg: "Deleted storage can be restored within 96 hours.",
		WarningMsg: "This action cannot be undone after the recovery period.",
		Execute: func(ctx context.Context, c *verda.Client, v *verda.Volume) error {
			return c.Volumes.DeleteVolume(ctx, v.ID, false)
		},
	})

	return actions
}

func promptNewSize(ctx context.Context, prompter tui.Prompter, current int) (int, error) {
	sizeStr, err := prompter.TextInput(ctx, fmt.Sprintf("New size in GiB (current: %d)", current))
	if err != nil {
		if cmdutil.IsPromptCancel(err) {
			return 0, errors.New("canceled")
		}
		return 0, err
	}
	sizeStr = strings.TrimSpace(sizeStr)
	if sizeStr == "" {
		return 0, errors.New("canceled")
	}
	s, err := strconv.Atoi(sizeStr)
	if err != nil {
		return 0, fmt.Errorf("new size must be greater than %d", current)
	}
	return s, nil
}

func promptName(ctx context.Context, prompter tui.Prompter, label, def string) (string, error) {
	n, err := prompter.TextInput(ctx, label, tui.WithDefault(def))
	if err != nil {
		if cmdutil.IsPromptCancel(err) {
			return "", errors.New("canceled")
		}
		return "", err
	}
	n = strings.TrimSpace(n)
	if n == "" {
		return "", errors.New("canceled")
	}
	return n, nil
}

func selectVolume(ctx context.Context, f cmdutil.Factory, ioStreams cmdutil.IOStreams, client *verda.Client) (string, error) {
	var sp interface{ Stop(string) }
	if status := f.Status(); status != nil {
		sp, _ = status.Spinner(ctx, "Loading volumes...")
	}
	volumes, err := client.Volumes.ListVolumes(ctx)
	if sp != nil {
		sp.Stop("")
	}
	if err != nil {
		return "", err
	}

	if len(volumes) == 0 {
		_, _ = fmt.Fprintln(ioStreams.Out, "No volumes found.")
		return "", nil
	}

	labels := make([]string, 0, len(volumes)+1)
	for i := range volumes {
		status := volumes[i].Status
		if volumes[i].IsOSVolume {
			status = "OS"
		}
		labels = append(labels, fmt.Sprintf("%-25s  %-10s  %5dGB  %-6s  %s", volumes[i].Name, status, volumes[i].Size, volumes[i].Type, volumes[i].Location))
	}
	labels = append(labels, "Cancel")

	idx, err := f.Prompter().Select(ctx, "Select volume (type to filter)", labels, tui.WithShowHints(true))
	if err != nil {
		if cmdutil.IsPromptCancel(err) {
			return "", nil // User pressed Esc/Ctrl+C during prompt.
		}
		return "", err
	}
	if idx == len(volumes) {
		return "", nil
	}
	return volumes[idx].ID, nil
}
