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
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/ini.v1"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

// TestConfigureProfilePicker_HonorsCredentialsFile guards the Medium bug: the
// profile picker must list the SAME file the save writes to. With
// --credentials-file pointing at fileB, the picker should show fileB's profiles,
// not those of the default/env file.
func TestConfigureProfilePicker_HonorsCredentialsFile(t *testing.T) {
	// No t.Parallel: t.Setenv.
	dir := t.TempDir()
	fileA := filepath.Join(dir, "default-creds")
	fileB := filepath.Join(dir, "explicit-creds")
	if err := os.WriteFile(fileA, []byte("[alpha]\nverda_s3_access_key = a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("[beta]\nverda_s3_access_key = b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERDA_SHARED_CREDENTIALS_FILE", fileA)

	step := configureStepProfile(&configureOptions{CredentialsFile: fileB})
	choices, err := step.Loader(context.Background(), nil, nil, nil)
	if err != nil {
		t.Fatalf("loader: %v", err)
	}
	var hasAlpha, hasBeta bool
	for _, c := range choices {
		hasAlpha = hasAlpha || c.Value == "alpha"
		hasBeta = hasBeta || c.Value == "beta"
	}
	if !hasBeta || hasAlpha {
		t.Errorf("choices = %+v; want beta (from --credentials-file) and not alpha", choices)
	}
}

// TestConfigureFlagMode_DefaultsEndpointAndRegion verifies that supplying only
// the keys runs non-interactively and fills in the default endpoint + region.
func TestConfigureFlagMode_DefaultsEndpointAndRegion(t *testing.T) {
	// No t.Parallel: t.Setenv.
	withTempVerdaHome(t)
	path := filepath.Join(t.TempDir(), "credentials")
	t.Setenv("VERDA_SHARED_CREDENTIALS_FILE", path)

	f := cmdutil.NewTestFactory(nil)
	cmd := NewCmdConfigure(f, cmdutil.IOStreams{Out: &bytes.Buffer{}, ErrOut: &bytes.Buffer{}})
	cmd.SetArgs([]string{"--access-key", "AKIA", "--secret-key", "secret"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("configure: %v", err)
	}

	cfg, err := ini.Load(path)
	if err != nil {
		t.Fatalf("load credentials: %v", err)
	}
	sec := cfg.Section("default")
	if got := sec.Key("verda_s3_endpoint").String(); got != DefaultEndpoint {
		t.Errorf("endpoint = %q, want default %q", got, DefaultEndpoint)
	}
	if got := sec.Key("verda_s3_region").String(); got != defaultRegion {
		t.Errorf("region = %q, want default %q", got, defaultRegion)
	}
}

// A sole named profile holds the API keys every other command auto-detects.
// Writing S3 keys to a new [default] beside it would make the CLI prefer
// [default] and lose those API keys.
func TestConfigureFlagMode_WritesToSoleNamedProfile(t *testing.T) {
	// No t.Parallel: t.Setenv.
	withTempVerdaHome(t)
	t.Setenv("VERDA_PROFILE", "")
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte("[kompassi]\nverda_client_id = REPLACE_ME_ID\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VERDA_SHARED_CREDENTIALS_FILE", path)

	out := &bytes.Buffer{}
	cmd := NewCmdConfigure(cmdutil.NewTestFactory(nil), cmdutil.IOStreams{Out: out, ErrOut: &bytes.Buffer{}})
	cmd.SetArgs([]string{"--access-key", "REPLACE_ME_KEY", "--secret-key", "REPLACE_ME_SECRET"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("configure: %v", err)
	}

	cfg, err := ini.Load(path)
	if err != nil {
		t.Fatalf("load credentials: %v", err)
	}
	if got := cfg.Section("kompassi").Key("verda_s3_access_key").String(); got != "REPLACE_ME_KEY" {
		t.Errorf("[kompassi] verda_s3_access_key = %q, want the configured key\noutput: %s", got, out)
	}
	if cfg.HasSection("default") {
		t.Errorf("configure created a [default] section beside the sole profile\noutput: %s", out)
	}
}

func TestResolveCredentialsFileUsesEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials")
	t.Setenv("VERDA_SHARED_CREDENTIALS_FILE", path)

	got, err := resolveCredentialsFile("")
	if err != nil {
		t.Fatalf("resolveCredentialsFile() error: %v", err)
	}
	if got != path {
		t.Fatalf("got %q, want %q", got, path)
	}
}

func TestResolveCredentialsFileExplicit(t *testing.T) {
	t.Parallel()

	got, err := resolveCredentialsFile("/custom/path")
	if err != nil {
		t.Fatalf("resolveCredentialsFile() error: %v", err)
	}
	if got != "/custom/path" {
		t.Fatalf("got %q, want %q", got, "/custom/path")
	}
}

func TestProfileChoices(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "credentials")
	content := `[default]
verda_s3_access_key = AKIA
verda_s3_secret_key = secret
verda_s3_endpoint = https://objects.example.storage

[production]
verda_client_id = api-only
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	choices := profileChoices(path)
	if len(choices) != 3 {
		t.Fatalf("choices = %d, want 3 (default, production, create-new): %+v", len(choices), choices)
	}
	if choices[0].Value != "default" || choices[0].Description != "S3 configured" {
		t.Errorf("choice[0] = %+v, want default / S3 configured", choices[0])
	}
	if choices[1].Value != "production" || choices[1].Description != "no S3 credentials yet" {
		t.Errorf("choice[1] = %+v, want production / no S3 credentials yet", choices[1])
	}
	if choices[2].Value != newProfileSentinel {
		t.Errorf("last choice = %+v, want the create-new sentinel", choices[2])
	}
}

func TestProfileChoices_NoFile(t *testing.T) {
	t.Parallel()
	choices := profileChoices(filepath.Join(t.TempDir(), "does-not-exist"))
	if len(choices) != 1 || choices[0].Value != newProfileSentinel {
		t.Errorf("with no credentials file, want only the create-new choice, got %+v", choices)
	}
}

func TestConfigureWritesINI(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "credentials")

	// Pre-populate with existing API credentials.
	existing := `[default]
verda_client_id = my-api-id
verda_client_secret = my-api-secret
`
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate what the configure command does: load, add S3 keys, save.
	cfg, err := ini.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	section, err := cfg.GetSection("default")
	if err != nil {
		t.Fatal(err)
	}

	section.Key("verda_s3_access_key").SetValue("AKIA123")
	section.Key("verda_s3_secret_key").SetValue("secret456")
	section.Key("verda_s3_endpoint").SetValue("https://objects.lab.verda.storage")
	section.Key("verda_s3_region").SetValue("us-east-1")

	if err := cfg.SaveTo(path); err != nil {
		t.Fatal(err)
	}

	// Verify API credentials are preserved.
	cfg2, err := ini.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	sec := cfg2.Section("default")
	if sec.Key("verda_client_id").String() != "my-api-id" {
		t.Error("API client_id was clobbered")
	}
	if sec.Key("verda_s3_access_key").String() != "AKIA123" {
		t.Error("S3 access_key not written")
	}
	if sec.Key("verda_s3_endpoint").String() != "https://objects.lab.verda.storage" {
		t.Error("S3 endpoint not written")
	}
}
