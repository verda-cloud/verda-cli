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

package mcp

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
	"github.com/verda-cloud/verda-cli/tests/contract/mockapi"
)

// TestLazyClientInitConcurrent reproduces the lazy-init race: mcp-go dispatches
// tool calls on a worker pool, so the first parallel batch (e.g. list_vms +
// get_balance) hits the check-then-set on Server.client concurrently. Under
// -race this is a data race; functionally the factory must run exactly once.
func TestLazyClientInitConcurrent(t *testing.T) {
	t.Parallel()

	client, err := verda.NewClient(
		verda.WithBaseURL("http://127.0.0.1:1"),
		verda.WithClientID("test-id"),
		verda.WithClientSecret("test-secret"),
	)
	if err != nil {
		t.Fatalf("creating client: %v", err)
	}

	var calls atomic.Int32
	s := NewLazyServer(func() (*verda.Client, error) {
		calls.Add(1)
		// Widen the check-then-set window so parallel first calls overlap.
		time.Sleep(10 * time.Millisecond)
		return client, nil
	})

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Go(func() {
			c, err := s.verdaClient()
			if err != nil {
				errs <- err
				return
			}
			if c != client {
				errs <- errors.New("verdaClient returned the wrong client instance")
			}
		})
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("lazy client factory called %d times, want exactly 1", n)
	}
}

func TestServeRetriesCredentialResolutionUntilClientReady(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VERDA_HOME", dir)
	t.Setenv("VERDA_CLIENT_ID", "")
	t.Setenv("VERDA_CLIENT_SECRET", "")
	mock := mockapi.New()
	t.Cleanup(mock.Close)
	flags := options.NewOptions()
	flags.Server = mock.URL()
	flags.AuthOptions.Profile = "ci"
	path := filepath.Join(dir, "credentials")
	flags.AuthOptions.CredentialsFile = path
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := newServeServer(flags, cmdutil.IOStreams{ErrOut: io.Discard})
	write("[other]\n")
	if _, err := s.verdaClient(); err == nil {
		t.Fatal("missing profile should fail initialization")
	}
	write("[ci]\nverda_client_id = stale\n")
	req := callReq("create_volume", map[string]any{"name": "retry", "size_gb": 100, "confirm": true})
	result, err := s.handleCreateVolume(t.Context(), req)
	if err != nil || !result.IsError || mock.RequestCount(http.MethodPost, "/volumes") != 0 {
		t.Fatal("incomplete credentials must fail before any mutation")
	}
	write("[ci]\nverda_client_id = corrected\nverda_client_secret = test-secret\n")
	result, err = s.handleCreateVolume(t.Context(), req)
	if err != nil || result.IsError || mock.RequestCount(http.MethodPost, "/volumes") != 1 {
		t.Fatal("explicit retry should create exactly one volume")
	}
	client, err := s.verdaClient()
	if err != nil || client.ClientID != "corrected" {
		t.Fatal("failed attempt left stale credentials")
	}
	write("[ci]\nverda_client_id = another\nverda_client_secret = test-secret\n")
	if next, err := s.verdaClient(); err != nil || next != client || next.ClientID != "corrected" {
		t.Fatal("credential changes must not switch identities after initialization")
	}
}
