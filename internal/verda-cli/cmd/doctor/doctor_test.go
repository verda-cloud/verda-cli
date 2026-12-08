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
	"os"
	"path/filepath"
	"testing"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

func credFactory(credFile, id, secret string) *cmdutil.TestFactory {
	return &cmdutil.TestFactory{OptionsOverride: &clioptions.Options{
		AuthOptions: &clioptions.AuthOptions{CredentialsFile: credFile, ClientID: id, ClientSecret: secret},
	}}
}

func TestCheckCredentials(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missing := filepath.Join(dir, "missing")
	present := filepath.Join(dir, "credentials")
	if err := os.WriteFile(present, []byte("[default]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		file       string
		id, secret string
		want       string
	}{
		{"no file, env credentials", missing, "id", "secret", "ok"},
		{"file is a directory, env credentials", dir, "id", "secret", "ok"},
		{"no file, no credentials", missing, "", "", "fail"},
		{"no file, only client ID", missing, "id", "", "fail"},
		{"no file, whitespace credentials", missing, " ", " ", "fail"},
		{"file, credentials", present, "id", "secret", "ok"},
		{"file, no credentials", present, "", "", "warn"},
	}
	for _, tt := range tests {
		got := checkCredentials(credFactory(tt.file, tt.id, tt.secret))
		if got.Status != tt.want {
			t.Errorf("%s: status = %q (%s), want %q", tt.name, got.Status, got.Detail, tt.want)
		}
	}
}

func TestCheckAuthenticationRunsForEnvCredentials(t *testing.T) {
	t.Parallel()

	cred := checkCredentials(credFactory(filepath.Join(t.TempDir(), "missing"), "id", "secret"))
	got := checkAuthentication(t.Context(), &cmdutil.TestFactory{}, cred, checkResult{Status: "ok"})
	if got.Status == "skip" {
		t.Errorf("authentication check skipped for env credentials: %+v", got)
	}
}
