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

package doctor

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// checkResult holds the outcome of a single diagnostic check.
type checkResult struct {
	Name   string `json:"name"`
	Status string `json:"status"` // "ok", "warn", "fail", "skip"
	Detail string `json:"detail,omitempty"`
}

// report is the structured output for the doctor command.
type report struct {
	Checks []checkResult `json:"checks"`
}

// NewCmdDoctor creates the doctor diagnostic command.
func NewCmdDoctor(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose common issues",
		Long: cmdutil.LongDesc(`
			Run a series of diagnostic checks against your Verda CLI
			installation and report any issues found. Checks include
			credential configuration, API reachability, authentication,
			CLI version, binary location, and directory permissions.
		`),
		Example: cmdutil.Examples(`
			# Run all diagnostic checks
			verda doctor

			# Output as JSON for scripting
			verda doctor -o json
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			// Best-effort credential resolution so doctor works even
			// when credentials are bad or missing.
			f.Options().Complete()
			return runDoctor(cmd, f, ioStreams)
		},
	}
}

func runDoctor(cmd *cobra.Command, f cmdutil.Factory, ioStreams cmdutil.IOStreams) error {
	ctx := cmd.Context()

	// 1. Credentials found
	credResult := checkCredentials(f)

	// 2. API reachable
	apiResult := checkAPIReachable(ctx, f)

	// 3. Authentication valid (skip if creds or API failed)
	authResult := checkAuthentication(ctx, f, credResult, apiResult)

	// CLI update check hits GitHub; spinner covers ~2s of silence.
	versionResult, _ := cmdutil.WithSpinner(ctx, f.Status(), "Checking for CLI updates...", func(ctx context.Context) (checkResult, error) {
		return checkCLIVersion(ctx), nil
	})

	checks := []checkResult{
		credResult,
		apiResult,
		authResult,
		versionResult,
		checkBinaryInstalled(),
		checkTemplatesDir(),
		checkConfigDir(),
	}

	r := report{Checks: checks}

	cmdutil.DebugJSON(ioStreams.ErrOut, f.Debug(), "Doctor report:", r)

	if wrote, err := cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), r); wrote {
		return err
	}

	// Human-readable table output.
	for _, c := range checks {
		symbol := statusSymbol(c.Status)
		detail := ""
		if c.Detail != "" {
			detail = " (" + c.Detail + ")"
		}
		_, _ = fmt.Fprintf(ioStreams.Out, "  %s %s%s\n", symbol, c.Name, detail)
	}

	return nil
}

// checkCredentials inspects the file only when credential resolution came up short.
func checkCredentials(f cmdutil.Factory) checkResult {
	name := "Credentials found"

	opts := f.Options()
	auth := opts.AuthOptions
	if err := opts.Validate(); err != nil {
		// INI parse errors can include the full line containing a secret.
		return checkResult{Name: name, Status: "fail", Detail: fmt.Sprintf("invalid configuration, check profile %q, credentials file and global options", auth.Profile)}
	}
	if auth.BearerToken != "" && (auth.ClientID == "" || auth.ClientSecret == "") {
		return checkResult{Name: name, Status: "fail", Detail: "a bearer token also requires a client ID and secret"}
	}
	if auth.ClientID != "" && auth.ClientSecret != "" {
		return checkResult{Name: name, Status: "ok", Detail: "client ID and secret configured"}
	}

	credFile := auth.CredentialsFile
	if credFile == "" {
		var err error
		credFile, err = clioptions.DefaultCredentialsFilePath()
		if err != nil {
			return checkResult{Name: name, Status: "fail", Detail: err.Error()}
		}
	}

	info, err := os.Stat(credFile)
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{Name: name, Status: "fail", Detail: shortPath(credFile) + " not found"}
		}
		return checkResult{Name: name, Status: "fail", Detail: err.Error()}
	}
	if info.IsDir() {
		return checkResult{Name: name, Status: "fail", Detail: shortPath(credFile) + " is a directory"}
	}

	return checkResult{Name: name, Status: "warn", Detail: shortPath(credFile) + " exists but credentials are missing or incomplete"}
}

// checkAPIReachable sends a HEAD request to the API server.
func checkAPIReachable(ctx context.Context, f cmdutil.Factory) checkResult {
	name := "API reachable"
	server := f.Options().Server

	ctx, cancel := context.WithTimeout(ctx, f.Options().Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, server, http.NoBody)
	if err != nil {
		return checkResult{Name: name, Status: "fail", Detail: err.Error()}
	}

	resp, err := f.HTTPClient().Do(req)
	if err != nil {
		return checkResult{Name: name, Status: "fail", Detail: err.Error()}
	}
	_ = resp.Body.Close()

	// Any HTTP response (even 4xx) means the server is reachable.
	return checkResult{Name: name, Status: "ok", Detail: server}
}

// checkAuthentication verifies that f.Token() returns a valid token.
func checkAuthentication(ctx context.Context, f cmdutil.Factory, cred, api checkResult) checkResult {
	name := "Authentication valid"

	if cred.Status != "ok" || api.Status != "ok" {
		return checkResult{Name: name, Status: "skip", Detail: "skipped"}
	}

	ctx, cancel := context.WithTimeout(ctx, f.Options().Timeout)
	defer cancel()

	// Token returns a supplied bearer token verbatim without contacting the API.
	if f.Options().AuthOptions.BearerToken != "" {
		return checkResult{Name: name, Status: "skip", Detail: "supplied bearer token was not verified"}
	}
	token := f.Token(ctx)
	if token == "" {
		return checkResult{Name: name, Status: "fail", Detail: "could not obtain token"}
	}

	return checkResult{Name: name, Status: "ok"}
}

// checkCLIVersion compares the current version against the latest release.
func checkCLIVersion(ctx context.Context) checkResult {
	name := "CLI up to date"

	latest, current, err := cmdutil.CheckVersion(ctx)
	if err != nil {
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	if cmdutil.CompareVersions(latest, current) > 0 {
		return checkResult{Name: name, Status: "warn", Detail: fmt.Sprintf("%s \u2192 %s available", current, latest)}
	}

	return checkResult{Name: name, Status: "ok", Detail: current}
}

// checkBinaryInstalled verifies the binary is in the recommended directory.
func checkBinaryInstalled() checkResult {
	name := "Binary installed"

	exe, err := os.Executable()
	if err != nil {
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	binDir, err := clioptions.VerdaBinDir()
	if err != nil {
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	exeDir := filepath.Dir(exe)
	if exeDir == binDir {
		return checkResult{Name: name, Status: "ok", Detail: shortPath(exe)}
	}

	return checkResult{Name: name, Status: "warn", Detail: fmt.Sprintf("running from %s, recommended: %s", shortPath(exe), shortPath(binDir))}
}

// checkTemplatesDir checks the templates directory existence and permissions.
func checkTemplatesDir() checkResult {
	name := "Templates directory"

	dir, err := cmdutil.TemplatesBaseDir()
	if err != nil {
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	return checkDirPerms(name, dir)
}

// checkConfigDir checks the config directory existence and permissions.
func checkConfigDir() checkResult {
	name := "Config directory"

	dir, err := clioptions.VerdaDir()
	if err != nil {
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	return checkDirPerms(name, dir)
}

// checkDirPerms checks that a directory exists and has secure permissions.
// If the directory doesn't exist, it returns ok (not an error — it may not
// have been created yet). On Windows, permission checks are skipped.
func checkDirPerms(name, dir string) checkResult {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return checkResult{Name: name, Status: "ok", Detail: shortPath(dir) + " (not created yet)"}
		}
		return checkResult{Name: name, Status: "warn", Detail: err.Error()}
	}

	if runtime.GOOS == "windows" {
		return checkResult{Name: name, Status: "ok", Detail: shortPath(dir)}
	}

	if !info.IsDir() {
		return checkResult{Name: name, Status: "warn", Detail: shortPath(dir) + " is not a directory"}
	}

	if hasLoosePerms(info) {
		return checkResult{
			Name:   name,
			Status: "warn",
			Detail: fmt.Sprintf("%s has permissions %s, recommended: 0700", shortPath(dir), info.Mode().Perm()),
		}
	}

	return checkResult{Name: name, Status: "ok", Detail: shortPath(dir)}
}

// hasLoosePerms reports whether group or other permission bits are set.
func hasLoosePerms(info fs.FileInfo) bool {
	return info.Mode().Perm()&0o077 != 0
}

// statusSymbol returns a human-readable status indicator.
func statusSymbol(status string) string {
	switch status {
	case "ok":
		return "\u2713" // ✓
	case "warn":
		return "!"
	case "fail":
		return "\u2717" // ✗
	case "skip":
		return "-"
	default:
		return "?"
	}
}

// shortPath replaces the user's home directory prefix with ~.
func shortPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	if p == home {
		return "~"
	}
	return p
}
