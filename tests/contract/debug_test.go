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
	"strings"
	"testing"

	"github.com/verda-cloud/verda-cli/tests/contract/mockapi"
)

func TestDebugRedaction(t *testing.T) {
	t.Parallel()

	assertNoSecrets := func(t *testing.T, r cliResult) {
		t.Helper()
		if strings.Contains(r.Stderr, testClientSecret) {
			t.Fatalf("stderr leaks client_secret value:\n%s", r.Stderr)
		}
		if strings.Contains(r.Stderr, "mock-access-token") {
			t.Fatalf("stderr leaks issued access token:\n%s", r.Stderr)
		}
		if !strings.Contains(r.Stderr, "DEBUG:") {
			t.Fatalf("expected debug output on stderr, got none:\nstdout: %s\nstderr: %s", r.Stdout, r.Stderr)
		}
	}

	t.Run("json token request", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		r := runCLI(t, srv, "--debug", "-o", "json", "locations")
		requireExit(t, r, 0)
		assertNoSecrets(t, r)
	})

	t.Run("form-encoded token fallback", func(t *testing.T) {
		t.Parallel()
		srv := newServer(t)
		srv.ForceFormTokenFallback(true)
		r := runCLI(t, srv, "--debug", "-o", "json", "locations")
		requireExit(t, r, 0)
		assertNoSecrets(t, r)
		if !strings.Contains(r.Stderr, "client_secret=<redacted>") {
			t.Fatalf("expected form-body redaction marker in stderr, got none:\n%s", r.Stderr)
		}
	})
}

func TestCreateDebugOutputOnce(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	r := runCLIEnv(t, srv, []string{"VERDA_DEBUG=true"}, "--debug", "-o", "json", "vm", "create",
		"--kind", "cpu", "--instance-type", mockapi.TypeCPU, "--os", "ubuntu-24.04",
		"--hostname", "debug-create", "--wait")
	requireExit(t, r, 0)
	var instance struct {
		ID string `json:"id"`
	}
	requireCleanJSON(t, r, &instance)
	if instance.ID == "" || strings.Count(r.Stdout+r.Stderr, instance.ID) != 1 {
		t.Fatalf("expected one instance ID across stdout and stderr:\n%s\n%s", r.Stdout, r.Stderr)
	}
	if strings.Count(r.Stderr, `"instance_type"`) != 1 || strings.Count(r.Stderr, "HTTP POST /instances ") != 1 {
		t.Fatalf("expected one request payload and one create status:\n%s", r.Stderr)
	}
}
