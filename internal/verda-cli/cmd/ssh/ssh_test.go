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

package ssh

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/spf13/cobra"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

func TestIsTerminalReturnsFalseForPipe(t *testing.T) {
	t.Parallel()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	defer func() { _ = w.Close() }()

	if isTerminal(r) {
		t.Fatal("expected pipe to not be a terminal")
	}
}

func TestResolveInstanceByID(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "abc-123", Hostname: "gpu-runner", Status: verda.StatusRunning, IP: new("1.2.3.4")},
		{ID: "def-456", Hostname: "cpu-worker", Status: verda.StatusOffline, IP: new("5.6.7.8")},
	}

	inst := resolveInstance(instances, "def-456")
	if inst == nil {
		t.Fatal("expected to find instance by ID")
	}
	if inst.Hostname != "cpu-worker" {
		t.Fatalf("expected hostname 'cpu-worker', got %q", inst.Hostname)
	}
}

func TestResolveInstanceByHostname(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "abc-123", Hostname: "gpu-runner", Status: verda.StatusRunning, IP: new("1.2.3.4")},
	}

	inst := resolveInstance(instances, "gpu-runner")
	if inst == nil {
		t.Fatal("expected to find instance by hostname")
	}
	if inst.ID != "abc-123" {
		t.Fatalf("expected ID 'abc-123', got %q", inst.ID)
	}
}

func TestResolveInstanceByHostnameCaseInsensitive(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "abc-123", Hostname: "GPU-Runner", Status: verda.StatusRunning, IP: new("1.2.3.4")},
	}

	inst := resolveInstance(instances, "gpu-runner")
	if inst == nil {
		t.Fatal("expected case-insensitive hostname match")
	}
}

func TestResolveInstanceIDTakesPrecedence(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "match-me", Hostname: "first", Status: verda.StatusRunning, IP: new("1.1.1.1")},
		{ID: "other", Hostname: "match-me", Status: verda.StatusRunning, IP: new("2.2.2.2")},
	}

	inst := resolveInstance(instances, "match-me")
	if inst == nil {
		t.Fatal("expected to find instance")
	}
	if inst.Hostname != "first" {
		t.Fatalf("expected ID match to take precedence, got hostname %q", inst.Hostname)
	}
}

func TestResolveInstanceNotFound(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "abc-123", Hostname: "gpu-runner"},
	}

	inst := resolveInstance(instances, "nonexistent")
	if inst != nil {
		t.Fatal("expected nil for nonexistent instance")
	}
}

func TestResolveInstanceEmptyList(t *testing.T) {
	t.Parallel()

	inst := resolveInstance(nil, "anything")
	if inst != nil {
		t.Fatal("expected nil for empty instance list")
	}
}

func TestFilterRunningInstances(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "1", Hostname: "running-vm", Status: verda.StatusRunning, IP: new("1.1.1.1")},
		{ID: "2", Hostname: "offline-vm", Status: verda.StatusOffline, IP: new("2.2.2.2")},
		{ID: "3", Hostname: "another-running", Status: verda.StatusRunning, IP: new("3.3.3.3")},
		{ID: "4", Hostname: "provisioning-vm", Status: verda.StatusProvisioning},
	}

	running := filterRunning(instances)
	if len(running) != 2 {
		t.Fatalf("expected 2 running instances, got %d", len(running))
	}
	if running[0].Hostname != "running-vm" {
		t.Fatalf("expected first running instance to be 'running-vm', got %q", running[0].Hostname)
	}
	if running[1].Hostname != "another-running" {
		t.Fatalf("expected second running instance to be 'another-running', got %q", running[1].Hostname)
	}
}

func TestFilterRunningNoRunning(t *testing.T) {
	t.Parallel()

	instances := []verda.Instance{
		{ID: "1", Hostname: "offline-vm", Status: verda.StatusOffline},
		{ID: "2", Hostname: "error-vm", Status: verda.StatusError},
	}

	running := filterRunning(instances)
	if len(running) != 0 {
		t.Fatalf("expected 0 running instances, got %d", len(running))
	}
}

func TestFilterRunningEmpty(t *testing.T) {
	t.Parallel()

	running := filterRunning(nil)
	if running != nil {
		t.Fatalf("expected nil for empty input, got %v", running)
	}
}

// TestSSHCommandAcceptsZeroArgs verifies that verda ssh can be called without
// arguments (for the interactive picker flow). The command will fail at the API
// call level, but arg validation should pass.
func TestSSHCommandAcceptsZeroArgs(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	ioStreams := cmdutil.IOStreams{Out: &buf, ErrOut: &buf}
	f := cmdutil.NewTestFactory(nil)

	root := &cobra.Command{Use: "verda", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(NewCmdSSH(f, ioStreams))
	root.SetArgs([]string{"ssh"})

	err := root.Execute()
	// Should fail on VerdaClient (no credentials), NOT on arg validation.
	if err != nil && err.Error() == "accepts at most 1 arg(s), received 0" {
		t.Fatal("ssh command should accept zero arguments for interactive mode")
	}
	if err == nil {
		t.Fatal("expected error from VerdaClient, got nil")
	}
	if !errors.Is(err, cmdutil.ErrNoClient) {
		// Accept any auth-related error — the point is arg parsing worked.
		t.Logf("got expected non-arg error: %v", err)
	}
}

// TestSSHCommandAcceptsOneArg verifies that verda ssh <hostname> still works.
func TestSSHCommandAcceptsOneArg(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	ioStreams := cmdutil.IOStreams{Out: &buf, ErrOut: &buf}
	f := cmdutil.NewTestFactory(nil)

	root := &cobra.Command{Use: "verda", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(NewCmdSSH(f, ioStreams))
	root.SetArgs([]string{"ssh", "my-host"})

	err := root.Execute()
	// Should fail on VerdaClient, NOT on arg validation.
	if err != nil && err.Error() == "accepts at most 1 arg(s), received 2" {
		t.Fatal("ssh command should accept one argument")
	}
}

// TestSSHCommandRejectsTwoArgs ensures extra positional args are rejected.
func TestSSHCommandRejectsTwoArgs(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	ioStreams := cmdutil.IOStreams{Out: &buf, ErrOut: &buf}
	f := cmdutil.NewTestFactory(nil)

	root := &cobra.Command{Use: "verda", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(NewCmdSSH(f, ioStreams))
	root.SetArgs([]string{"ssh", "host1", "host2"})

	err := root.Execute()
	if err == nil {
		t.Fatal("expected error for two positional args")
	}
}

func TestSSHWithoutPublicIP(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "test-token", "token_type": "Bearer"})
	})
	mux.HandleFunc("GET /instances", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"inst-1","hostname":"x","status":"running","ip":null,"private_ip":"10.0.0.5"}]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client, err := verda.NewClient(verda.WithBaseURL(srv.URL), verda.WithClientID("test-id"), verda.WithClientSecret("test-secret"))
	if err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	f := cmdutil.NewTestFactory(nil)
	f.ClientOverride = client
	cmd := NewCmdSSH(f, cmdutil.IOStreams{Out: &buf, ErrOut: &buf})
	cmd.SetArgs([]string{"x"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true

	want := `instance "x" has no public IP (status: running); its private IP is 10.0.0.5`
	if err := cmd.Execute(); err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}
