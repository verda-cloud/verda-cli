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
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	"github.com/verda-cloud/verda-cli/internal/verda-cli/options"
	"github.com/verda-cloud/verda-cli/tests/contract/mockapi"
)

func TestDoctorEnvironmentCredentials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VERDA_HOME", dir)
	t.Setenv("VERDA_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("VERDA_CLIENT_ID", "env-id")
	t.Setenv("VERDA_CLIENT_SECRET", "env-secret")
	mock := mockapi.New()
	t.Cleanup(mock.Close)
	opts := options.NewOptions()
	opts.Server = mock.URL()
	opts.Complete()
	f := cmdutil.NewFactory(opts, cmdutil.IOStreams{ErrOut: io.Discard})
	cred := checkCredentials(f)
	if cred.Status != "ok" || strings.Contains(cred.Detail, "env-") {
		t.Fatal("expected resolved credentials without leaking values")
	}
	auth := checkAuthentication(t.Context(), f, cred, checkAPIReachable(t.Context(), f))
	if auth.Status != "ok" || mock.RequestCount(http.MethodPost, "/oauth2/token") != 1 {
		t.Fatal("expected an authentication attempt without a credentials file")
	}
}

func TestDoctorIncompleteCredentials(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VERDA_HOME", dir)
	opts := options.NewOptions()
	opts.AuthOptions.ClientID = "only-id"
	opts.AuthOptions.CredentialsFile = filepath.Join(dir, "credentials")
	f := cmdutil.NewFactory(opts, cmdutil.IOStreams{ErrOut: io.Discard})
	if got := checkCredentials(f); got.Status != "fail" {
		t.Fatalf("missing file: %+v", got)
	}
	if err := os.WriteFile(opts.AuthOptions.CredentialsFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := checkCredentials(f); got.Status != "warn" {
		t.Fatalf("incomplete credentials: %+v", got)
	}
}

func TestDoctorDoesNotClaimSuppliedTokenIsValid(t *testing.T) {
	opts := options.NewOptions()
	opts.AuthOptions.BearerToken = "unverified"
	opts.AuthOptions.ClientID = "test"
	opts.AuthOptions.ClientSecret = "test"
	f := cmdutil.NewFactory(opts, cmdutil.IOStreams{ErrOut: io.Discard})
	cred := checkCredentials(f)
	auth := checkAuthentication(t.Context(), f, cred, checkResult{Status: "ok"})
	if cred.Status != "ok" || auth.Status != "skip" || strings.Contains(auth.Detail, "unverified") {
		t.Fatalf("unexpected token diagnostics: %+v, %+v", cred, auth)
	}
}

func TestDoctorBearerTokenRequiresClientCredentials(t *testing.T) {
	opts := options.NewOptions()
	opts.AuthOptions.BearerToken = "unverified"
	f := cmdutil.NewFactory(opts, cmdutil.IOStreams{ErrOut: io.Discard})
	for _, pair := range [][2]string{{}, {"id", ""}, {"", "secret"}} {
		opts.AuthOptions.ClientID, opts.AuthOptions.ClientSecret = pair[0], pair[1]
		cred := checkCredentials(f)
		if cred.Status != "fail" || !strings.Contains(cred.Detail, "client ID and secret") || strings.Contains(cred.Detail, "unverified") {
			t.Fatalf("unexpected token diagnostics: %+v", cred)
		}
	}
}

func TestDoctorProfileResolutionFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "credentials")
	t.Setenv("VERDA_HOME", dir)
	t.Setenv("VERDA_SHARED_CREDENTIALS_FILE", path)
	t.Setenv("VERDA_PROFILE", "prod")
	t.Setenv("VERDA_CLIENT_ID", "env-id")
	t.Setenv("VERDA_CLIENT_SECRET", "env-secret")
	for _, contents := range []string{"[default]\n", "[prod]\nmalformed-secret\n"} {
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		opts := options.NewOptions()
		opts.Complete()
		f := cmdutil.NewFactory(opts, cmdutil.IOStreams{ErrOut: io.Discard})
		cred := checkCredentials(f)
		if cred.Status != "fail" || !strings.Contains(cred.Detail, "prod") || strings.Contains(cred.Detail, "secret") {
			t.Fatal("expected a profile failure without leaking credentials")
		}
	}
}

func TestDoctorCredentialsIgnoreInvalidTimeout(t *testing.T) {
	opts := options.NewOptions()
	opts.Timeout = -1
	opts.AuthOptions.ClientID = "id"
	opts.AuthOptions.ClientSecret = "secret"
	f := cmdutil.NewFactory(opts, cmdutil.IOStreams{ErrOut: io.Discard})
	if got := checkCredentials(f); got.Status != "ok" {
		t.Fatalf("unrelated timeout invalidated credentials: %+v", got)
	}
}
