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

package sshkey

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/spf13/cobra"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

func runAddCmd(t *testing.T, format string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "test-token", "token_type": "Bearer"})
	})
	mux.HandleFunc("POST /ssh-keys", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("k-1"))
	})
	mux.HandleFunc("GET /ssh-keys/k-1", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"id":"k-1","name":"my-key","key":"ssh-ed25519 AAA"}]`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	client, err := verda.NewClient(verda.WithBaseURL(srv.URL), verda.WithClientID("id"), verda.WithClientSecret("secret"))
	if err != nil {
		t.Fatalf("creating client: %v", err)
	}

	var out bytes.Buffer
	f := &cmdutil.TestFactory{ClientOverride: client, OutputFormatOverride: format}
	root := &cobra.Command{Use: "verda", SilenceUsage: true, SilenceErrors: true}
	root.AddCommand(NewCmdSSHKey(f, cmdutil.IOStreams{Out: &out, ErrOut: &bytes.Buffer{}}))
	root.SetArgs([]string{"ssh-key", "add", "--name", "my-key", "--public-key", "ssh-ed25519 AAA"})
	if err := root.Execute(); err != nil {
		t.Fatalf("ssh-key add: %v", err)
	}
	return out.String()
}

func TestAddJSONOutputIsTheCreatedKey(t *testing.T) {
	t.Parallel()

	var got cmdutil.SSHKeyView
	if err := json.Unmarshal([]byte(runAddCmd(t, "json")), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if got.ID != "k-1" || got.Name != "my-key" {
		t.Errorf("got %+v, want id k-1, name my-key", got)
	}
}

func TestAddTableOutputIsASentence(t *testing.T) {
	t.Parallel()

	if got := runAddCmd(t, "table"); got != "Added SSH key: my-key (k-1)\n" {
		t.Errorf("stdout = %q", got)
	}
}
