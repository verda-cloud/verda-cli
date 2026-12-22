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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	tuitest "github.com/verda-cloud/verda-cli/pkg/tui/testing"
)

const detachedVolume = `{"id":"vol-1","name":"data","size":100,"type":"NVMe","status":"detached","instance_id":null,"location":"FIN-01"}`

// fakeVolumeAPI serves one volume and records every PUT /volumes action body.
type fakeVolumeAPI struct {
	mu      sync.Mutex
	actions []map[string]any
}

func (a *fakeVolumeAPI) recorded() []map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.actions
}

func newFakeVolumeAPI(t *testing.T, volumeJSON string) (*fakeVolumeAPI, *verda.Client) {
	t.Helper()
	api := &fakeVolumeAPI{}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "test-token", "token_type": "Bearer"})
	})
	mux.HandleFunc("GET /volumes/vol-1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(volumeJSON))
	})
	mux.HandleFunc("PUT /volumes", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		api.mu.Lock()
		api.actions = append(api.actions, body)
		api.mu.Unlock()
		if body["action"] == verda.VolumeActionClone {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`["vol-clone-1"]`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("DELETE /volumes/vol-1", func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		api.actions = append(api.actions, map[string]any{"action": "delete"})
		api.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := verda.NewClient(
		verda.WithBaseURL(srv.URL),
		verda.WithClientID("test-id"),
		verda.WithClientSecret("test-secret"),
	)
	if err != nil {
		t.Fatalf("creating client: %v", err)
	}
	return api, client
}

func runActionCmd(t *testing.T, f cmdutil.Factory, args ...string) (stdout string, err error) {
	t.Helper()
	var out bytes.Buffer
	cmd := NewCmdAction(f, cmdutil.IOStreams{Out: &out, ErrOut: &bytes.Buffer{}})
	cmd.SetArgs(args)
	cmd.SetContext(context.Background())
	cmd.SilenceUsage = true
	cmd.SilenceErrors = true
	err = cmd.Execute()
	return out.String(), err
}

func agentErrorCode(t *testing.T, err error) string {
	t.Helper()
	var ae *cmdutil.AgentError
	if !errors.As(err, &ae) {
		t.Fatalf("want *AgentError, got %T: %v", err, err)
	}
	return ae.Code
}

// Flag checks must fire before any API call: no client is configured here.
func TestActionAgentFlagGates(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		code string
	}{
		{"missing id and action", nil, "MISSING_REQUIRED_FLAGS"},
		{"missing action", []string{"--id", "vol-1"}, "MISSING_REQUIRED_FLAGS"},
		{"rename without name", []string{"--id", "vol-1", "--action", "rename"}, "MISSING_REQUIRED_FLAGS"},
		{"resize without size", []string{"--id", "vol-1", "--action", "resize"}, "MISSING_REQUIRED_FLAGS"},
		{"delete without yes", []string{"--id", "vol-1", "--action", "delete"}, "CONFIRMATION_REQUIRED"},
		{"detach without yes", []string{"--id", "vol-1", "--action", "detach"}, "CONFIRMATION_REQUIRED"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := &cmdutil.TestFactory{AgentModeOverride: true}
			_, err := runActionCmd(t, f, tt.args...)
			if got := agentErrorCode(t, err); got != tt.code {
				t.Errorf("code = %s, want %s", got, tt.code)
			}
		})
	}
}

func TestActionRejectsBadFlagCombinations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown action", []string{"--action", "explode"}, "unknown --action"},
		{"size with rename", []string{"--action", "rename", "--size", "200"}, "--size is only valid"},
		{"name with resize", []string{"--action", "resize", "--name", "x"}, "--name is only valid"},
		{"name without action", []string{"--name", "x"}, "--name is only valid"},
		{"zero size", []string{"--action", "resize", "--size", "0"}, "--size must be a positive"},
		{"blank name", []string{"--action", "rename", "--name", "  "}, "--name cannot be empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := runActionCmd(t, cmdutil.NewTestFactory(nil), tt.args...)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestActionAgentResizeSendsSizeAndPrintsJSON(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	// Empty mock prompter: any prompt would fail the command.
	f := &cmdutil.TestFactory{ClientOverride: client, AgentModeOverride: true, OutputFormatOverride: "json", PrompterOverride: tuitest.New()}

	out, err := runActionCmd(t, f, "--id", "vol-1", "--action", "resize", "--size", "200")
	if err != nil {
		t.Fatalf("resize: %v", err)
	}

	got := api.recorded()
	if len(got) != 1 || got[0]["action"] != "resize" || got[0]["size"] != float64(200) {
		t.Fatalf("API received %v, want one resize to 200", got)
	}
	var result map[string]string
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if result["id"] != "vol-1" || result["action"] != "resize" || result["status"] != "accepted" {
		t.Errorf("result = %v", result)
	}
}

func TestActionResizeMustGrow(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	f := &cmdutil.TestFactory{ClientOverride: client, AgentModeOverride: true, OutputFormatOverride: "json"}

	_, err := runActionCmd(t, f, "--id", "vol-1", "--action", "resize", "--size", "100")
	if err == nil || !strings.Contains(err.Error(), "greater than 100") {
		t.Fatalf("err = %v, want grow-only error", err)
	}
	if n := len(api.recorded()); n != 0 {
		t.Errorf("API received %d actions, want 0", n)
	}
}

func TestActionAgentCloneDefaultsNameAndReportsCloneID(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	f := &cmdutil.TestFactory{ClientOverride: client, AgentModeOverride: true, OutputFormatOverride: "json", PrompterOverride: tuitest.New()}

	out, err := runActionCmd(t, f, "--id", "vol-1", "--action", "clone")
	if err != nil {
		t.Fatalf("clone: %v", err)
	}
	if got := api.recorded(); len(got) != 1 || got[0]["name"] != "data-clone" {
		t.Fatalf("API received %v, want clone named data-clone", got)
	}
	var result map[string]string
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if result["clone_id"] != "vol-clone-1" {
		t.Errorf("clone_id = %q, want vol-clone-1", result["clone_id"])
	}
}

func TestActionDetachUnattachedVolumeFails(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	f := &cmdutil.TestFactory{ClientOverride: client, AgentModeOverride: true}

	_, err := runActionCmd(t, f, "--id", "vol-1", "--action", "detach", "--yes")
	if err == nil || !strings.Contains(err.Error(), "not attached") {
		t.Fatalf("err = %v, want not-attached error", err)
	}
	if n := len(api.recorded()); n != 0 {
		t.Errorf("API received %d actions, want 0", n)
	}
}

func TestActionDeleteWithYesSkipsPrompt(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	f := &cmdutil.TestFactory{ClientOverride: client, PrompterOverride: tuitest.New()}

	out, err := runActionCmd(t, f, "--id", "vol-1", "--action", "delete", "--yes")
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got := api.recorded(); len(got) != 1 || got[0]["action"] != "delete" {
		t.Fatalf("API received %v, want one delete", got)
	}
	if !strings.Contains(out, "Done: Delete on data") {
		t.Errorf("stdout = %q", out)
	}
}

func TestActionDeleteWithoutYesAsksAndRespectsNo(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	f := &cmdutil.TestFactory{ClientOverride: client, PrompterOverride: tuitest.New().AddConfirm(false)}

	if _, err := runActionCmd(t, f, "--id", "vol-1", "--action", "delete"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if n := len(api.recorded()); n != 0 {
		t.Errorf("API received %d actions after declining, want 0", n)
	}
}

func TestActionInteractiveRenameStillPrompts(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	// Detached volume: actions are Rename(0), Resize, Clone, Delete.
	prompter := tuitest.New().AddSelect(0).AddTextInput("renamed")
	f := &cmdutil.TestFactory{ClientOverride: client, PrompterOverride: prompter}

	if _, err := runActionCmd(t, f, "--id", "vol-1"); err != nil {
		t.Fatalf("interactive rename: %v", err)
	}
	if got := api.recorded(); len(got) != 1 || got[0]["action"] != "rename" || got[0]["name"] != "renamed" {
		t.Fatalf("API received %v, want rename to renamed", got)
	}
}
