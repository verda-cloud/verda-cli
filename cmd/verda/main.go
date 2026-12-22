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

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"

	cmd "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd"
	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

func main() {
	root, opts := cmd.NewRootCommand(cmdutil.NewStdIOStreams())
	executed, err := root.ExecuteC()
	// Prompt cancellation stays silent even in agent mode.
	if err == nil || errors.Is(err, cmd.ErrVersionRequested) || cmdutil.IsPromptCancel(err) {
		return
	}

	// One classifier, two renderers: JSON envelope for agents, the same
	// classified message as plain text for humans.
	ae := cmdutil.ClassifyError(err)

	cmd.ResolveErrorMode(executed, opts, os.Args[1:])
	if opts.Agent || cmdutil.IsAgentError(err) {
		if opts.Agent {
			addRecoveryHint(executed.CommandPath(), ae)
		}
		cmdutil.WriteAgentError(os.Stderr, ae)
		os.Exit(ae.ExitCode)
	}

	msg := ae.Message
	// For auth-related errors, append profile context so the user
	// knows which profile was used and how to switch.
	if isAuthRelated(msg) && opts.AuthOptions != nil {
		auth := opts.AuthOptions
		msg += fmt.Sprintf("\n  using profile %q from %s", auth.Profile, auth.CredentialsFile)
		msg += "\n  hint: run 'verda auth use' to switch profile, or 'verda auth show' to check credentials"
	}
	fmt.Fprintln(os.Stderr, msg)
	// Human failures stay exit 1; ae.ExitCode is agent-mode only, so `$?`
	// keeps its meaning for existing callers.
	os.Exit(1)
}

func isAuthRelated(msg string) bool {
	lower := strings.ToLower(msg)
	return strings.Contains(lower, "401") ||
		strings.Contains(lower, "403") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "authentication failed") ||
		strings.Contains(lower, "invalid client")
}

func addRecoveryHint(path string, ae *cmdutil.AgentError) {
	hint := recoveryHint(path, ae.Code)
	if hint == "" || ae.Details["hint"] != nil {
		return
	}
	if ae.Details == nil {
		ae.Details = make(map[string]any)
	}
	ae.Details["hint"] = hint
}

// recoveryHint uses Cobra's canonical command path, never arguments or flag values.
func recoveryHint(path, code string) string {
	switch code {
	case "CONFIRMATION_REQUIRED":
		return "Ask the user to confirm this action before retrying with --yes."
	case "INTERACTIVE_PROMPT_BLOCKED", "MISSING_REQUIRED_FLAGS":
		return "Check '" + path + " --help' for the required arguments and flags."
	case "VALIDATION_ERROR":
		return "Check the reported constraint and current resource state before retrying."
	case "AUTH_ERROR":
		switch {
		case strings.HasPrefix(path, "verda object-storage "):
			return "Check the selected S3 profile with 'verda --agent object-storage show' using the same --profile if specified."
		case strings.HasPrefix(path, "verda registry "):
			return "Check the selected registry profile with 'verda --agent registry show' using the same --profile if specified."
		default:
			return "Check the active profile with 'verda --agent auth show' and ask the user to verify its permissions."
		}
	case "NOT_FOUND":
		return "Check the selected profile and filters for matching resources."
	case "INSUFFICIENT_BALANCE":
		return "Check 'verda --agent cost balance' and ask the user to review available funds."
	case "SSH_KEY_REQUIRED":
		return "List keys with 'verda --agent ssh-key list' and pass the selected ID with --ssh-key."
	case "API_ERROR":
		return "Check the API response and current resource state before retrying a change."
	default:
		return ""
	}
}
