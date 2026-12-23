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

// fakeVolumeAPI serves volumeJSON (with the requested ID) for any GET /volumes/{id} and records each
// fetched ID and every PUT /volumes action body. Clone returns "vol-2".
type fakeVolumeAPI struct {
	mu      sync.Mutex
	actions []map[string]any
	gets    []string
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
	mux.HandleFunc("GET /volumes/{id}", func(w http.ResponseWriter, r *http.Request) {
		api.mu.Lock()
		api.gets = append(api.gets, r.PathValue("id"))
		api.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(strings.Replace(volumeJSON, `"id":"vol-1"`, `"id":"`+r.PathValue("id")+`"`, 1)))
	})
	mux.HandleFunc("PUT /volumes", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		api.mu.Lock()
		api.actions = append(api.actions, body)
		api.mu.Unlock()
		w.WriteHeader(http.StatusAccepted)
		if body["action"] == verda.VolumeActionClone {
			_, _ = w.Write([]byte(`["vol-2"]`))
		}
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
		{"missing action", []string{"--id", "vol-1"}, "MISSING_REQUIRED_FLAGS"},
		{"size without action", []string{"--id", "vol-1", "--size", "200"}, "MISSING_REQUIRED_FLAGS"},
		{"rename without name", []string{"--id", "vol-1", "--action", "rename"}, "MISSING_REQUIRED_FLAGS"},
		{"delete without yes", []string{"--id", "vol-1", "--action", "delete"}, "CONFIRMATION_REQUIRED"},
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

// --wait after a clone must poll the new volume, not the (already idle) source.
func TestActionAgentCloneWaitPollsClone(t *testing.T) {
	t.Parallel()

	api, client := newFakeVolumeAPI(t, detachedVolume)
	f := &cmdutil.TestFactory{ClientOverride: client, AgentModeOverride: true, OutputFormatOverride: "json", PrompterOverride: tuitest.New()}

	out, err := runActionCmd(t, f, "--id", "vol-1", "--action", "clone", "--wait")
	if err != nil {
		t.Fatalf("clone: %v", err)
	}

	api.mu.Lock()
	gets := api.gets
	api.mu.Unlock()
	if len(gets) == 0 || gets[len(gets)-1] != "vol-2" {
		t.Errorf("polled %v, want last poll on vol-2", gets)
	}
	var result map[string]string
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out)
	}
	if result["clone_id"] != "vol-2" || result["status"] != "completed" {
		t.Errorf("result = %v", result)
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
