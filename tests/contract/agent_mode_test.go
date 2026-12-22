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

package contract

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/verda-cloud/verda-cli/tests/contract/mockapi"
)

// TestAgentVMListJSONPurity: in --agent mode stdout is machine-consumable
// JSON only — no spinner frames, no hint text, no ANSI — and stderr silent.
func TestAgentVMListJSONPurity(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	srv.SeedInstance("contract-alpha", mockapi.TypeCPU, mockapi.CPUOnDemandTotal)
	srv.SeedInstance("contract-beta", mockapi.TypeGPU1, mockapi.GPU1OnDemandTotal)

	r := runCLI(t, srv, "--agent", "vm", "list", "-o", "json")
	requireExit(t, r, 0)
	if r.Stderr != "" {
		t.Fatalf("stderr not empty in agent mode: %q", r.Stderr)
	}

	var instances []map[string]any
	requireCleanJSON(t, r, &instances)
	if len(instances) != 2 {
		t.Fatalf("got %d instances, want 2:\n%s", len(instances), r.Stdout)
	}
}

// TestAgentPromptBlocked: an interactive prompt in agent mode must fail fast
// with INTERACTIVE_PROMPT_BLOCKED, never block on stdin (stdin is /dev/null;
// if the safety net regresses this hangs and hits the command timeout).
func TestAgentPromptBlocked(t *testing.T) {
	t.Parallel()
	srv := newServer(t)

	r := runCLI(t, srv, "--agent", "settings", "theme")
	requireExit(t, r, 2)
	if r.Stdout != "" {
		t.Fatalf("stdout not empty on prompt-blocked path: %q", r.Stdout)
	}

	env := parseAgentError(t, r)
	if env.Error.Code != "INTERACTIVE_PROMPT_BLOCKED" {
		t.Fatalf("code = %q, want INTERACTIVE_PROMPT_BLOCKED\nstderr: %s", env.Error.Code, r.Stderr)
	}
	if got := env.Error.Details["prompt_type"]; got != "select" {
		t.Fatalf("details.prompt_type = %v, want select", got)
	}
	choices, ok := env.Error.Details["choices"].([]any)
	if !ok || len(choices) == 0 {
		t.Fatalf("details.choices = %v — agents need the option list to pick a flag value", env.Error.Details["choices"])
	}
	if r.Duration >= 5*time.Second {
		t.Fatalf("prompt-blocked path took %s — regression toward blocking on stdin", r.Duration)
	}
}

// TestAgentVolumeDeleteGate: destructive actions in agent mode require --yes
// (CONFIRMATION_REQUIRED, exit 2) and must not touch state; with --yes the
// delete executes and reports a structured result.
func TestAgentVolumeDeleteGate(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	vol := srv.SeedVolume("contract-vol", 100)

	r := runCLI(t, srv, "--agent", "volume", "delete", "--id", vol.ID)
	requireExit(t, r, 2)
	env := parseAgentError(t, r)
	if env.Error.Code != "CONFIRMATION_REQUIRED" {
		t.Fatalf("code = %q, want CONFIRMATION_REQUIRED\nstderr: %s", env.Error.Code, r.Stderr)
	}
	if got := env.Error.Details["action"]; got != "delete" {
		t.Fatalf("details.action = %v, want delete", got)
	}
	hint, _ := env.Error.Details["hint"].(string)
	if !strings.Contains(hint, "confirm") || !strings.Contains(hint, "--yes") {
		t.Fatalf("unsafe or missing confirmation hint: %q", hint)
	}
	if !srv.HasVolume(vol.ID) {
		t.Fatal("volume deleted despite missing --yes; mock count:", srv.VolumeCount())
	}

	r2 := runCLI(t, srv, "--agent", "volume", "delete", "--id", vol.ID, "--yes")
	requireExit(t, r2, 0)
	var result map[string]string
	requireCleanJSON(t, r2, &result)
	if result["action"] != "delete" || result["status"] != "completed" || result["id"] != vol.ID {
		t.Fatalf("unexpected delete result: %v", result)
	}
	if srv.HasVolume(vol.ID) {
		t.Fatal("volume still present after --yes delete")
	}
}

// TestAgentVMCreateReturnsAfterIssuance: --agent vm create must not block on
// the default --wait (the flag default is locked in before --agent is parsed).
// The mock flips instances to running on first read, so a poll would be fast —
// the real assertion is wire-level: zero GET /instances/{id} unless --wait was
// passed explicitly.
func TestAgentVMCreateReturnsAfterIssuance(t *testing.T) {
	t.Parallel()
	srv := newServer(t)

	r := runCLI(t, srv, "--agent", "vm", "create",
		"--kind", "cpu",
		"--instance-type", mockapi.TypeCPU,
		"--os", "ubuntu-24.04",
		"--hostname", "contract-nowait",
	)
	requireExit(t, r, 0)
	var inst struct {
		ID string `json:"id"`
	}
	requireCleanJSON(t, r, &inst)
	if inst.ID == "" {
		t.Fatalf("create returned empty instance id:\n%s", r.Stdout)
	}
	if n := srv.InstanceGetCount(); n != 0 {
		t.Fatalf("default --wait polled instance status %d times in agent mode; want 0 (agents poll via vm describe)", n)
	}
	if r.Duration >= 5*time.Second {
		t.Fatalf("issuance-only create took %s — regression toward blocking", r.Duration)
	}

	r2 := runCLI(t, srv, "--agent", "vm", "create",
		"--kind", "cpu",
		"--instance-type", mockapi.TypeCPU,
		"--os", "ubuntu-24.04",
		"--hostname", "contract-wait",
		"--wait",
	)
	requireExit(t, r2, 0)
	if n := srv.InstanceGetCount(); n == 0 {
		t.Fatal("explicit --wait in agent mode did not poll instance status")
	}
}

// TestAgentErrorClassification: HTTP status codes map to the documented
// error codes and exit codes (docs/agent-errors.md).
func TestAgentErrorClassification(t *testing.T) {
	t.Parallel()

	t.Run("401 maps to AUTH_ERROR exit 3", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		srv.FailRoute("/instances", 401)

		r := runCLI(t, srv, "--agent", "vm", "list")
		requireExit(t, r, 3)
		env := parseAgentError(t, r)
		if env.Error.Code != "AUTH_ERROR" {
			t.Fatalf("code = %q, want AUTH_ERROR\nstderr: %s", env.Error.Code, r.Stderr)
		}
		if hint, _ := env.Error.Details["hint"].(string); !strings.Contains(hint, "auth show") {
			t.Fatalf("missing credential diagnostic: %q", hint)
		}
		if got := env.Error.Details["status"]; got != float64(401) {
			t.Fatalf("details.status = %v, want 401", got)
		}
	})

	t.Run("500 maps to API_ERROR exit 4", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		srv.FailRoute("/instances", 500)

		r := runCLI(t, srv, "--agent", "vm", "list")
		requireExit(t, r, 4)
		env := parseAgentError(t, r)
		if env.Error.Code != "API_ERROR" {
			t.Fatalf("code = %q, want API_ERROR\nstderr: %s", env.Error.Code, r.Stderr)
		}
		if got := env.Error.Details["status"]; got != float64(500) {
			t.Fatalf("details.status = %v, want 500", got)
		}
	})
}

func requireAgentResult(t *testing.T, r cliResult) map[string]any {
	t.Helper()
	requireExit(t, r, 0)
	if r.Stderr != "" {
		t.Fatalf("unexpected agent stderr: %q", r.Stderr)
	}
	var result map[string]any
	requireCleanJSON(t, r, &result)
	return result
}

func TestAgentCredentialStatus(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	for _, tc := range []struct {
		command string
		env     []string
		loaded  bool
	}{
		{"auth", nil, true},
		{"auth", []string{"VERDA_CLIENT_ID=", "VERDA_CLIENT_SECRET="}, false},
		{"oss", nil, false},
		{"oss", []string{
			"VERDA_S3_ACCESS_KEY=" + testClientID,
			"VERDA_S3_SECRET_KEY=" + testClientSecret,
			"VERDA_S3_ENDPOINT=https://objects.example.com",
		}, true},
	} {
		r := runCLIEnv(t, srv, tc.env, "--agent", tc.command, "show")
		got := requireAgentResult(t, r)
		if strings.Contains(r.Stdout, testClientSecret) || strings.Contains(r.Stdout, testClientID) {
			t.Fatalf("%s show leaked credentials", tc.command)
		}
		if path, _ := got["credentials_file"].(string); got["profile"] != "default" || path == "" {
			t.Fatalf("missing profile information: %v", got)
		}
		if tc.command == "auth" {
			if got["client_id_loaded"] != tc.loaded || got["client_secret_loaded"] != tc.loaded || got["base_url"] != srv.URL() {
				t.Fatalf("unexpected auth status: %v", got)
			}
			continue
		}
		overrides, ok := got["env_overrides"].([]any)
		if !ok || len(overrides) != len(tc.env) || got["s3_configured"] != tc.loaded ||
			got["access_key_loaded"] != tc.loaded || got["secret_key_loaded"] != tc.loaded {
			t.Fatalf("unexpected S3 status: %v", got)
		}
	}
}

func TestAgentStartupScriptAdd(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	r := runCLI(t, srv, "--agent", "startup-script", "add", "--name", "boot", "--script", "echo script-body")
	got := requireAgentResult(t, r)
	if id, _ := got["id"].(string); id == "" || got["name"] != "boot" || strings.Contains(r.Stdout, "script-body") {
		t.Fatalf("expected script metadata without contents: %v", got)
	}
}

func TestAgentVolumeCreateStreams(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	args := []string{"volume", "create", "--name", "sample", "--size", "10", "--location", "FIN-01", "--yes"}
	r := runCLI(t, srv, args...)
	requireExit(t, r, 0)
	if !strings.Contains(r.Stderr, "Volume Summary") || !strings.Contains(r.Stdout, "Created volume:") {
		t.Fatalf("missing human output: %+v", r)
	}

	agentArgs := append([]string{"--agent"}, args...)
	for _, status := range []string{"created", "detached"} {
		if status == "detached" {
			agentArgs = append(agentArgs, "--wait")
		}
		got := requireAgentResult(t, runCLI(t, srv, agentArgs...))
		if id, _ := got["id"].(string); !srv.HasVolume(id) || got["status"] != status {
			t.Fatalf("unexpected volume result: %v", got)
		}
		if status == "created" && (got["hourly_price"] != 0.0017 || got["monthly_price"] != 1.2) {
			t.Fatalf("unexpected prices for 10 GiB at $0.12/GB/month: %v", got)
		}
	}

	srv.FailRoute("/volumes", 500)
	failed := runCLI(t, srv, agentArgs...)
	requireExit(t, failed, 4)
	if env := parseAgentError(t, failed); failed.Stdout != "" || env.Error.Code != "API_ERROR" {
		t.Fatalf("unexpected volume failure: %+v", failed)
	}
}

func TestAgentAuthUse(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte("[staging]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := requireAgentResult(t, runCLI(t, newServer(t), "--agent", "auth", "use", "staging", "--credentials-file", path))
	if got["profile"] != "staging" {
		t.Fatalf("unexpected active profile: %v", got)
	}
}

func TestAgentSSHKeyAdd(t *testing.T) {
	t.Parallel()
	r := runCLI(t, newServer(t), "--agent", "ssh-key", "add", "--name", "runner", "--public-key", "ssh-ed25519 test")
	got := requireAgentResult(t, r)
	if id, _ := got["id"].(string); id == "" || got["name"] != "runner" {
		t.Fatalf("unexpected key: %v", got)
	}
}

func TestEmptyVolumeBatch(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	for _, flags := range [][]string{{"--agent"}, {"-o", "json"}} {
		args := append(flags, "volume", "delete", "--all", "--yes")
		got := requireAgentResult(t, runCLI(t, srv, args...))
		if results, ok := got["results"].([]any); !ok || len(results) != 0 || got["total"] != float64(0) {
			t.Fatalf("expected empty batch: %v", got)
		}
	}
	r := runCLI(t, srv, "volume", "delete", "--all", "--yes")
	requireExit(t, r, 0)
	if strings.TrimSpace(r.Stdout) != "No matching volumes found." {
		t.Fatalf("unexpected table output: %q", r.Stdout)
	}
}

func TestAgentVolumeActionTimeout(t *testing.T) {
	t.Parallel()
	for _, path := range []string{"/volumes", "/volumes/sample"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			srv := newServer(t)
			srv.HangRoute(path)
			args := []string{"--agent", "--timeout", "1s", "volume", "action"}
			if path != "/volumes" {
				args = append(args, "--id", "sample")
			}
			r := runCLI(t, srv, args...)
			if r.ExitCode == 0 || r.Stdout != "" || r.Duration > 10*time.Second {
				t.Fatalf("expected bounded failure: %+v", r)
			}
			if msg := parseAgentError(t, r).Error.Message; !strings.Contains(msg, "deadline exceeded") {
				t.Fatalf("expected deadline error, got %q", msg)
			}
		})
	}
}

func TestAgentStorageConfiguration(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	env := []string{"VERDA_AGENT=1"}
	requireAgentResult(t, runCLIEnv(t, srv, env, "oss", "show"))
	r := runCLIEnv(t, srv, env, "oss", "configure", "--access-key", testClientID)
	requireExit(t, r, 2)
	if r.Stdout != "" || parseAgentError(t, r).Error.Code != "MISSING_REQUIRED_FLAGS" {
		t.Fatal("missing storage keys must fail without opening a wizard")
	}
	saved := runCLI(t, srv, "--agent", "oss", "configure", "--access-key", testClientID, "--secret-key", testClientSecret)
	result := requireAgentResult(t, saved)
	if result["profile"] != "default" || strings.Contains(saved.Stdout, testClientSecret) || strings.Contains(saved.Stdout, testClientID) {
		t.Fatal("expected only profile and path")
	}
}

func TestAgentVolumeActionHasNoSummaryBeforeError(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	vol := srv.SeedVolume("agent-volume", 100)
	r := runCLI(t, srv, "--agent", "volume", "action", "--id", vol.ID)
	requireExit(t, r, 2)
	if r.Stdout != "" || parseAgentError(t, r).Error.Code != "INTERACTIVE_PROMPT_BLOCKED" {
		t.Fatal("expected a structured prompt error without a volume card")
	}
}

func TestAgentStatusStripsURLSecrets(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	const endpoint = "https://user:password@example.org/v1?token=sensitive#private"
	const want = "https://example.org"
	auth := requireAgentResult(t, runCLI(t, srv, "--agent", "--base-url", endpoint, "auth", "show"))
	storage := requireAgentResult(t, runCLIEnv(t, srv, []string{"VERDA_S3_ENDPOINT=" + endpoint}, "--agent", "oss", "show"))
	table := runCLIEnv(t, srv, []string{"VERDA_S3_ENDPOINT=" + endpoint, "VERDA_S3_ACCESS_KEY=" + testClientID, "VERDA_S3_SECRET_KEY=" + testClientSecret}, "oss", "show")
	requireExit(t, table, 0)
	if !strings.Contains(table.Stdout, want) || strings.ContainsAny(table.Stdout, "@?#") || strings.Contains(table.Stdout, "/v1") {
		t.Fatal("human-readable storage status must also strip URL secrets")
	}
	if auth["base_url"] != want || storage["endpoint"] != want {
		t.Fatal("status URLs must omit userinfo, path, query and fragment")
	}
}

func TestAgentVolumeWaitFailurePreservesID(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	r := runCLI(t, srv, "--agent", "volume", "create", "--name", "accepted", "--size", "50", "--location", "FIN-01", "--yes", "--wait", "--wait-timeout", "0s")
	env := parseAgentError(t, r)
	id, _ := env.Error.Details["volume_id"].(string)
	if r.Stdout != "" || !srv.HasVolume(id) || env.Error.Details["hint"] == nil {
		t.Fatalf("expected accepted ID and guidance on poll error: %+v", r)
	}
}

func TestAgentStorageStatus(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	env := []string{"VERDA_S3_ACCESS_KEY=" + testClientID, "VERDA_S3_SECRET_KEY=" + testClientSecret}
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte("[default]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := requireAgentResult(t, runCLIEnv(t, srv, env, "--agent", "oss", "show", "--credentials-file", path, "--profile", "absent"))
	if got["s3_configured"] != false || got["endpoint"] != "" || got["region"] != "" ||
		got["access_key_loaded"] != true || got["secret_key_loaded"] != true {
		t.Fatalf("unexpected partial S3 status: %v", got)
	}

	if err := os.WriteFile(path, []byte("[default]\n"+testClientSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{path, t.TempDir()} {
		human := runCLI(t, srv, "oss", "show", "--credentials-file", file)
		requireExit(t, human, 1)
		if human.Stdout != "" || !strings.HasPrefix(human.Stderr, "cannot read S3 credentials,") || strings.Contains(human.Stderr, testClientSecret) {
			t.Fatal("expected a sanitized plain-text error")
		}
		r := runCLI(t, srv, "--agent", "oss", "show", "--credentials-file", file)
		requireExit(t, r, 3)
		if r.Stdout != "" || strings.Contains(r.Stderr, testClientSecret) || parseAgentError(t, r).Error.Code != "AUTH_ERROR" {
			t.Fatal("expected a sanitized credential error")
		}
	}
}
