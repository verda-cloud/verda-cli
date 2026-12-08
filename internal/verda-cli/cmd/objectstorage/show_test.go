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

package objectstorage

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// writeCredsFile writes an INI credentials file under t.TempDir and returns its
// path. content is the raw INI body.
func writeCredsFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write creds file: %v", err)
	}
	return path
}

func runShow(t *testing.T, path string, args ...string) (stdout, stderr string) {
	t.Helper()
	return runShowFormat(t, "table", path, args...)
}

func runShowFormat(t *testing.T, format, path string, args ...string) (stdout, stderr string) {
	t.Helper()
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	f := cmdutil.NewTestFactory(nil)
	f.OutputFormatOverride = format
	// Mirror production wiring: clioptions.New() always sets AuthOptions, which
	// show reads to default the profile. The bare TestFactory leaves it nil.
	f.OptionsOverride = &clioptions.Options{
		Server:      "https://test.verda.com/v1",
		Timeout:     10 * time.Second,
		Output:      "table",
		AuthOptions: &clioptions.AuthOptions{},
	}
	cmd := NewCmdShow(f, cmdutil.IOStreams{Out: out, ErrOut: errOut})
	full := append([]string{"--credentials-file", path}, args...)
	cmd.SetArgs(full)
	cmd.SetContext(context.Background())
	if err := cmd.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return out.String(), errOut.String()
}

func TestShow_Configured(t *testing.T) {
	// no t.Parallel — NewTestFactory + shared package state kept consistent with siblings
	path := writeCredsFile(t, `[default]
verda_s3_access_key = AKIA123
verda_s3_secret_key = secret456
verda_s3_endpoint = https://objects.example.com
verda_s3_region = eu-north-1
`)
	stdout, stderr := runShow(t, path)

	for _, want := range []string{
		"profile:           default",
		"access_key_loaded: true",
		"secret_key_loaded: true",
		"https://objects.example.com",
		"eu-north-1",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stderr, "Missing") {
		t.Errorf("did not expect a 'Missing' warning for fully-configured creds:\n%s", stderr)
	}
}

// TestShow_NoEndpointShowsDefault: transfers fall back to DefaultEndpoint and
// defaultRegion, so show must not report them missing.
func TestShow_NoEndpointShowsDefault(t *testing.T) {
	// no t.Parallel
	path := writeCredsFile(t, `[default]
verda_s3_access_key = AKIA123
verda_s3_secret_key = secret456
`)
	stdout, stderr := runShow(t, path)

	if !strings.Contains(stdout, "endpoint:          "+DefaultEndpoint+" (default)") {
		t.Errorf("expected the default endpoint:\n%s", stdout)
	}
	if !strings.Contains(stdout, "region:            "+defaultRegion+" (default)") {
		t.Errorf("expected the default region:\n%s", stdout)
	}
	if strings.Contains(stderr, "Missing") {
		t.Errorf("no key is missing, got:\n%s", stderr)
	}
}

func TestShow_MissingSecretKeyIsReported(t *testing.T) {
	// no t.Parallel
	path := writeCredsFile(t, `[default]
verda_s3_access_key = AKIA123
`)
	_, stderr := runShow(t, path)

	if !strings.Contains(stderr, "Missing: secret key") {
		t.Errorf("expected 'Missing: secret key' on stderr:\n%s", stderr)
	}
}

func TestShow_NotConfigured(t *testing.T) {
	// no t.Parallel
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	stdout, stderr := runShow(t, missing)

	if !strings.Contains(stdout, "s3_configured") || !strings.Contains(stdout, "false") {
		t.Errorf("expected 's3_configured: false' for a missing creds file:\n%s", stdout)
	}
	if !strings.Contains(stderr, "No S3 credentials found") {
		t.Errorf("expected guidance on stderr when not configured:\n%s", stderr)
	}
}

func TestShow_CustomProfile(t *testing.T) {
	// no t.Parallel
	path := writeCredsFile(t, `[default]
verda_s3_access_key = default-key
verda_s3_secret_key = default-secret
verda_s3_endpoint = https://default.example.com

[staging]
verda_s3_access_key = staging-key
verda_s3_secret_key = staging-secret
verda_s3_endpoint = https://staging.example.com
verda_s3_region = eu-west-1
`)
	stdout, _ := runShow(t, path, "--profile", "staging")

	if !strings.Contains(stdout, "profile:           staging") {
		t.Errorf("expected the staging profile to be shown:\n%s", stdout)
	}
	if !strings.Contains(stdout, "https://staging.example.com") {
		t.Errorf("expected the staging endpoint, not default's:\n%s", stdout)
	}
	if strings.Contains(stdout, "https://default.example.com") {
		t.Errorf("staging show leaked the default profile's endpoint:\n%s", stdout)
	}
}

// show must report what the transfer commands will actually use. Before env
// support it read the file only, so an env-only setup that `ls` handles fine
// showed up here as "not configured".
func TestShow_EnvOnlyIsReportedConfigured(t *testing.T) {
	// no t.Parallel — t.Setenv
	t.Setenv("VERDA_S3_ACCESS_KEY", "REPLACE_ME_ENV_KEY")
	t.Setenv("VERDA_S3_SECRET_KEY", "REPLACE_ME_ENV_SECRET")
	t.Setenv("VERDA_S3_ENDPOINT", "https://env.example.invalid")
	t.Setenv("VERDA_S3_REGION", "eu-north-1")

	stdout, stderr := runShow(t, filepath.Join(t.TempDir(), "absent"))

	for _, want := range []string{
		"access_key_loaded: true",
		"secret_key_loaded: true",
		"https://env.example.invalid",
		"eu-north-1",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout missing %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "s3_configured:     false") {
		t.Errorf("env-only credentials reported as not configured:\n%s", stdout)
	}
	if strings.Contains(stderr, "No S3 credentials found") {
		t.Errorf("unexpected 'not found' warning for an env-only setup:\n%s", stderr)
	}
}

// The env_overrides line names the variables in play and must never print a
// value — this is the one command whose whole job is explaining credentials.
func TestShow_EnvOverridesNamesVariablesNotValues(t *testing.T) {
	// no t.Parallel — t.Setenv
	path := writeCredsFile(t, `[default]
verda_s3_access_key = AKIA123
verda_s3_secret_key = secret456
verda_s3_endpoint = https://objects.example.com
verda_s3_region = eu-north-1
`)
	t.Setenv("VERDA_S3_ENDPOINT", "https://env.example.invalid")

	stdout, _ := runShow(t, path)

	if !strings.Contains(stdout, "env_overrides:     VERDA_S3_ENDPOINT") {
		t.Errorf("env_overrides line missing or wrong:\n%s", stdout)
	}
	if strings.Contains(stdout, "VERDA_S3_ACCESS_KEY") {
		t.Errorf("listed a variable that was not set:\n%s", stdout)
	}
	// Per-field merge: the file's key material survives an endpoint override.
	if !strings.Contains(stdout, "https://env.example.invalid") {
		t.Errorf("endpoint not overridden by env:\n%s", stdout)
	}
	if !strings.Contains(stdout, "access_key_loaded: true") {
		t.Errorf("file key material lost:\n%s", stdout)
	}
}

// No credentials anywhere must still read as not configured.
func TestShow_NoFileNoEnvStaysNotConfigured(t *testing.T) {
	// no t.Parallel — t.Setenv
	for _, v := range []string{
		"VERDA_S3_ACCESS_KEY", "VERDA_S3_SECRET_KEY",
		"VERDA_S3_ENDPOINT", "VERDA_S3_REGION", "VERDA_S3_AUTH_MODE",
	} {
		t.Setenv(v, "")
	}

	stdout, stderr := runShow(t, filepath.Join(t.TempDir(), "absent"))

	if !strings.Contains(stdout, "s3_configured:     false") {
		t.Errorf("expected s3_configured: false:\n%s", stdout)
	}
	if strings.Contains(stdout, "env_overrides:") {
		t.Errorf("env_overrides printed with nothing set:\n%s", stdout)
	}
	if !strings.Contains(stderr, "No S3 credentials found") {
		t.Errorf("expected the not-found hint on stderr:\n%s", stderr)
	}
}

func TestShow_JSON(t *testing.T) {
	// no t.Parallel
	configured := writeCredsFile(t, `[default]
verda_s3_access_key = AKIA123
verda_s3_secret_key = secret456
`)
	noSecret := writeCredsFile(t, `[default]
verda_s3_access_key = AKIA123
`)
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	tests := []struct {
		name string
		path string
		want map[string]any
	}{
		{"configured, defaults", configured, map[string]any{
			"s3_configured": true, "access_key_loaded": true, "secret_key_loaded": true,
			"endpoint": DefaultEndpoint, "endpoint_default": true, "region": defaultRegion, "region_default": true,
		}},
		{"missing secret", noSecret, map[string]any{
			"s3_configured": false, "secret_key_loaded": false, "missing": []any{"secret key"},
		}},
		{"no credentials", missing, map[string]any{
			"s3_configured": false, "access_key_loaded": false, "missing": []any{"access key", "secret key", "endpoint"},
		}},
	}
	for _, tt := range tests {
		stdout, stderr := runShowFormat(t, "json", tt.path)
		var got map[string]any
		if err := json.Unmarshal([]byte(stdout), &got); err != nil {
			t.Fatalf("%s: stdout is not JSON: %v\n%s", tt.name, err, stdout)
		}
		for k, want := range tt.want {
			if gotJSON, wantJSON := mustJSON(t, got[k]), mustJSON(t, want); gotJSON != wantJSON {
				t.Errorf("%s: %s = %s, want %s", tt.name, k, gotJSON, wantJSON)
			}
		}
		if strings.Contains(stdout, "secret456") || strings.Contains(stdout, "AKIA123") {
			t.Errorf("%s: key material in output:\n%s", tt.name, stdout)
		}
		if stderr != "" {
			t.Errorf("%s: structured mode wrote prose to stderr:\n%s", tt.name, stderr)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
