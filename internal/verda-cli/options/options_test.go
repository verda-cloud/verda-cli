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

package options

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/viper"
)

func TestLoadSharedCredentials(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[default]
verda_client_id = default-id
verda_client_secret = default-secret

[dev]
verda_client_id = dev-id
verda_client_secret = dev-secret
verda_token = dev-token
`)

	creds, err := loadSharedCredentials(path, "dev")
	if err != nil {
		t.Fatalf("loadSharedCredentials() returned error: %v", err)
	}

	if creds.ClientID != "dev-id" || creds.ClientSecret != "dev-secret" || creds.BearerToken != "dev-token" {
		t.Fatalf("unexpected credentials: %+v", creds)
	}
}

func TestLoadSharedCredentialsInferenceBaseURL(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[staging]
verda_client_id = id
verda_client_secret = secret
verda_inference_base_url = https://inference.staging.example
`)

	creds, err := loadSharedCredentials(path, "staging")
	if err != nil {
		t.Fatalf("loadSharedCredentials() returned error: %v", err)
	}
	if creds.InferenceBaseURL != "https://inference.staging.example" {
		t.Fatalf("InferenceBaseURL = %q", creds.InferenceBaseURL)
	}
}

func TestOptionsCompleteLoadsSharedCredentials(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[default]
verda_client_id = default-id
verda_client_secret = default-secret
verda_token = default-token
`)

	opts := &Options{
		Server:  "https://api.verda.com/v1",
		Timeout: 30,
		AuthOptions: &AuthOptions{
			CredentialsFile: path,
			Profile:         "default",
		},
	}

	opts.Complete()

	if opts.AuthOptions.ClientID != "default-id" {
		t.Fatalf("expected client ID from shared credentials, got %q", opts.AuthOptions.ClientID)
	}
	if opts.AuthOptions.ClientSecret != "default-secret" {
		t.Fatalf("expected client secret from shared credentials, got %q", opts.AuthOptions.ClientSecret)
	}
	if opts.AuthOptions.BearerToken != "default-token" {
		t.Fatalf("expected bearer token from shared credentials, got %q", opts.AuthOptions.BearerToken)
	}
}

func TestOptionsCompleteKeepsExplicitValues(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[default]
verda_client_id = shared-id
verda_client_secret = shared-secret
`)

	opts := &Options{
		Server:  "https://api.verda.com/v1",
		Timeout: 30,
		AuthOptions: &AuthOptions{
			ClientID:        "flag-id",
			CredentialsFile: path,
			Profile:         "default",
		},
	}

	opts.Complete()

	if opts.AuthOptions.ClientID != "flag-id" {
		t.Fatalf("expected explicit client ID to win, got %q", opts.AuthOptions.ClientID)
	}
	if opts.AuthOptions.ClientSecret != "shared-secret" {
		t.Fatalf("expected missing client secret to come from shared credentials, got %q", opts.AuthOptions.ClientSecret)
	}
}

func TestOptionsValidateReturnsProfileError(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[default]
client_id = default-id
client_secret = default-secret
`)

	opts := &Options{
		Server:  "https://api.verda.com/v1",
		Timeout: 30,
		AuthOptions: &AuthOptions{
			CredentialsFile: path,
			Profile:         "missing",
		},
	}

	opts.Complete()

	if err := opts.Validate(); err == nil {
		t.Fatal("expected Validate() to return a missing-profile error")
	}
}

func writeCredentialsFile(t *testing.T, content string) string {
	t.Helper()

	dir := makeLocalTempDir(t)
	path := filepath.Join(dir, "credentials")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("os.WriteFile() returned error: %v", err)
	}
	return path
}

func makeLocalTempDir(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

func TestOptionsValidateOutputFormat(t *testing.T) {
	t.Parallel()

	valid := []string{"table", "json", "yaml"}
	for _, format := range valid {
		opts := &Options{
			Server:      "https://api.verda.com/v1",
			Timeout:     30,
			Output:      format,
			AuthOptions: &AuthOptions{},
		}
		if err := opts.Validate(); err != nil {
			t.Errorf("Validate() with output=%q returned error: %v", format, err)
		}
	}
}

func TestOptionsValidateRejectsInvalidOutput(t *testing.T) {
	t.Parallel()

	opts := &Options{
		Server:      "https://api.verda.com/v1",
		Timeout:     30,
		Output:      "xml",
		AuthOptions: &AuthOptions{},
	}

	err := opts.Validate()
	if err == nil {
		t.Fatal("expected Validate() to reject output=xml")
	}
	if !strings.Contains(err.Error(), "xml") {
		t.Fatalf("expected error to mention 'xml', got: %v", err)
	}
}

func TestOptionsCompleteDefaultsOutputToTable(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[default]
verda_client_id = id
verda_client_secret = secret
`)

	opts := &Options{
		Server:  "https://api.verda.com/v1",
		Timeout: 30,
		AuthOptions: &AuthOptions{
			CredentialsFile: path,
			Profile:         "default",
		},
	}

	opts.Complete()

	if opts.Output != "table" {
		t.Fatalf("expected Output to default to 'table', got %q", opts.Output)
	}
}

func TestOptionsCompleteKeepsExplicitOutput(t *testing.T) {
	t.Parallel()

	path := writeCredentialsFile(t, `
[default]
verda_client_id = id
verda_client_secret = secret
`)

	opts := &Options{
		Server:  "https://api.verda.com/v1",
		Timeout: 30,
		Output:  "json",
		AuthOptions: &AuthOptions{
			CredentialsFile: path,
			Profile:         "default",
		},
	}

	opts.Complete()

	if opts.Output != "json" {
		t.Fatalf("expected Output to remain 'json', got %q", opts.Output)
	}
}

// ---------------------------------------------------------------------------
// Credential resolution priority tests
//
// Per-field precedence is uniform, whether the profile is auto-resolved or
// explicitly selected (--auth.profile / VERDA_PROFILE):
//   1. CLI flag           (--auth.client-id=xxx)
//   2. Config file/viper  (auth.client-id; also VERDA_AUTH_CLIENT_ID via
//                          viper's AutomaticEnv binding)
//   3. Environment vars   (VERDA_CLIENT_ID)
//   4. Credentials file   (selected profile section fills only unset fields)
//
// An explicit profile selects WHICH credentials-file section supplies missing
// values (and pins its verda_base_url); it does NOT promote stored values over
// inline sources — that silently sent env-credentialed CI jobs to the wrong
// account (review MEDIUM: env vs profile precedence).
//
// These tests are NOT parallel because they mutate global viper state.
// ---------------------------------------------------------------------------

// credSource describes which sources to populate in a test case.
type credSource struct {
	flag  string // simulate --auth.client-id / --auth.client-secret
	viper string // simulate config file value
	env   string // simulate VERDA_CLIENT_ID / VERDA_CLIENT_SECRET
	cred  string // value in credentials file
}

func TestCredentialPriority(t *testing.T) {
	tests := []struct {
		name    string
		profile string // empty = auto-resolve, non-empty = explicit
		id      credSource
		secret  credSource
		wantID  string
		wantSec string
	}{
		// --- Auto-resolved profile: flag > viper > env > creds ---
		{
			name:    "all sources set, flag wins",
			id:      credSource{flag: "flag-id", viper: "viper-id", env: "env-id", cred: "cred-id"},
			secret:  credSource{flag: "flag-secret", viper: "viper-secret", env: "env-secret", cred: "cred-secret"},
			wantID:  "flag-id",
			wantSec: "flag-secret",
		},
		{
			name:    "no flag, viper wins over env and creds",
			id:      credSource{viper: "viper-id", env: "env-id", cred: "cred-id"},
			secret:  credSource{viper: "viper-secret", env: "env-secret", cred: "cred-secret"},
			wantID:  "viper-id",
			wantSec: "viper-secret",
		},
		{
			name:    "no flag or viper, env wins over creds",
			id:      credSource{env: "env-id", cred: "cred-id"},
			secret:  credSource{env: "env-secret", cred: "cred-secret"},
			wantID:  "env-id",
			wantSec: "env-secret",
		},
		{
			name:    "only creds file, used as fallback",
			id:      credSource{cred: "cred-id"},
			secret:  credSource{cred: "cred-secret"},
			wantID:  "cred-id",
			wantSec: "cred-secret",
		},
		{
			name:    "mixed: ID from flag, secret from env",
			id:      credSource{flag: "flag-id", cred: "cred-id"},
			secret:  credSource{env: "env-secret", cred: "cred-secret"},
			wantID:  "flag-id",
			wantSec: "env-secret",
		},
		{
			name:    "mixed: ID from viper, secret from creds",
			id:      credSource{viper: "viper-id", cred: "cred-id"},
			secret:  credSource{cred: "cred-secret"},
			wantID:  "viper-id",
			wantSec: "cred-secret",
		},

		// --- Explicit profile: same cascade — the profile fills only gaps ---
		{
			name:    "explicit profile: viper and env beat creds",
			profile: "staging",
			id:      credSource{viper: "viper-id", env: "env-id", cred: "staging-id"},
			secret:  credSource{viper: "viper-secret", env: "env-secret", cred: "staging-secret"},
			wantID:  "viper-id",
			wantSec: "viper-secret",
		},
		{
			name:    "explicit profile: env beats creds when no config",
			profile: "staging",
			id:      credSource{env: "env-id", cred: "staging-id"},
			secret:  credSource{env: "env-secret", cred: "staging-secret"},
			wantID:  "env-id",
			wantSec: "env-secret",
		},
		{
			name:    "explicit profile: flag still wins over creds",
			profile: "staging",
			id:      credSource{flag: "flag-id", cred: "staging-id"},
			secret:  credSource{cred: "staging-secret"},
			wantID:  "flag-id",
			wantSec: "staging-secret",
		},
		{
			name:    "explicit profile: mixed flag + creds + env",
			profile: "staging",
			id:      credSource{flag: "flag-id", env: "env-id", cred: "staging-id"},
			secret:  credSource{env: "env-secret", cred: "staging-secret"},
			wantID:  "flag-id",
			wantSec: "env-secret", // env creds beat the stored profile
		},
		{
			name:    "explicit profile: creds fill only unset fields",
			profile: "staging",
			id:      credSource{cred: "staging-id"},
			secret:  credSource{cred: "staging-secret"},
			wantID:  "staging-id",
			wantSec: "staging-secret",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// --- credentials file ---
			profile := tt.profile
			if profile == "" {
				profile = "default"
			}
			creds := "[" + profile + "]\n"
			if tt.id.cred != "" {
				creds += "verda_client_id = " + tt.id.cred + "\n"
			}
			if tt.secret.cred != "" {
				creds += "verda_client_secret = " + tt.secret.cred + "\n"
			}
			path := writeCredentialsFile(t, creds)

			// --- viper (config file) ---
			if tt.id.viper != "" {
				viper.Set("auth.client-id", tt.id.viper)
			}
			if tt.secret.viper != "" {
				viper.Set("auth.client-secret", tt.secret.viper)
			}
			t.Cleanup(func() {
				viper.Set("auth.client-id", "")
				viper.Set("auth.client-secret", "")
			})

			// --- environment variables ---
			if tt.id.env != "" {
				t.Setenv("VERDA_CLIENT_ID", tt.id.env)
			}
			if tt.secret.env != "" {
				t.Setenv("VERDA_CLIENT_SECRET", tt.secret.env)
			}

			// --- build options ---
			opts := &Options{
				Server:  defaultBaseURL,
				Timeout: 30,
				AuthOptions: &AuthOptions{
					ClientID:        tt.id.flag,
					ClientSecret:    tt.secret.flag,
					Profile:         tt.profile,
					CredentialsFile: path,
				},
			}

			opts.Complete()

			if opts.AuthOptions.ClientID != tt.wantID {
				t.Errorf("ClientID: want %q, got %q", tt.wantID, opts.AuthOptions.ClientID)
			}
			if opts.AuthOptions.ClientSecret != tt.wantSec {
				t.Errorf("ClientSecret: want %q, got %q", tt.wantSec, opts.AuthOptions.ClientSecret)
			}
		})
	}
}

// TestCredentialPriority_ViperEnvBinding: the real CLI enables viper
// AutomaticEnv with prefix VERDA (cmd/helper.go initConfig), so the
// VERDA_AUTH_CLIENT_ID/VERDA_AUTH_CLIENT_SECRET spellings land in the viper
// layer. They must beat an explicitly selected stored profile exactly like
// the documented VERDA_CLIENT_ID spelling does.
func TestCredentialPriority_ViperEnvBinding(t *testing.T) {
	// no t.Parallel — mutates global viper + env
	viper.Reset() // clear earlier tests' viper.Set("", "") overrides, which mask env
	viper.SetEnvPrefix("VERDA")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	viper.AutomaticEnv()
	t.Cleanup(viper.Reset)

	t.Setenv("VERDA_AUTH_CLIENT_ID", "viper-env-id")
	t.Setenv("VERDA_AUTH_CLIENT_SECRET", "viper-env-secret")

	path := writeCredentialsFile(t, "[staging]\nverda_client_id = staging-id\nverda_client_secret = staging-secret\n")

	opts := &Options{
		Server:  defaultBaseURL,
		Timeout: 30,
		AuthOptions: &AuthOptions{
			Profile:         "staging", // explicit profile selection
			CredentialsFile: path,
		},
	}
	opts.Complete()

	if got := opts.AuthOptions.ClientID; got != "viper-env-id" {
		t.Errorf("ClientID = %q, want viper-env-id (VERDA_AUTH_* beats stored profile)", got)
	}
	if got := opts.AuthOptions.ClientSecret; got != "viper-env-secret" {
		t.Errorf("ClientSecret = %q, want viper-env-secret (VERDA_AUTH_* beats stored profile)", got)
	}
}

func TestActiveProfile(t *testing.T) {
	// no t.Parallel — mutates global viper + env

	t.Run("flag wins", func(t *testing.T) {
		t.Setenv("VERDA_PROFILE", "envprof")
		viper.Set("auth.profile", "cfgprof")
		defer viper.Set("auth.profile", "")
		if got := ActiveProfile("flagprof"); got != "flagprof" {
			t.Errorf("ActiveProfile = %q, want flagprof (explicit flag wins)", got)
		}
	})

	t.Run("env over config", func(t *testing.T) {
		t.Setenv("VERDA_PROFILE", "envprof")
		viper.Set("auth.profile", "cfgprof")
		defer viper.Set("auth.profile", "")
		if got := ActiveProfile(""); got != "envprof" {
			t.Errorf("ActiveProfile = %q, want envprof (env over config)", got)
		}
	})

	t.Run("config when no flag/env (the auth-use path)", func(t *testing.T) {
		t.Setenv("VERDA_PROFILE", "")
		viper.Set("auth.profile", "production")
		defer viper.Set("auth.profile", "")
		if got := ActiveProfile(""); got != "production" {
			t.Errorf("ActiveProfile = %q, want production (config-file active profile)", got)
		}
	})

	t.Run("empty when nothing set", func(t *testing.T) {
		t.Setenv("VERDA_PROFILE", "")
		viper.Set("auth.profile", "")
		if got := ActiveProfile(""); got != "" {
			t.Errorf("ActiveProfile = %q, want empty (caller applies default)", got)
		}
	})
}

func TestResolveProfile(t *testing.T) {
	// no t.Parallel — mutates global viper + env

	const (
		soleNamed    = "[kompassi]\nverda_s3_access_key = REPLACE_ME_KEY\n"
		withDefault  = "[kompassi]\nverda_client_id = a\n\n[default]\nverda_client_id = b\n"
		twoNoDefault = "[kompassi]\nverda_client_id = a\n\n[staging]\nverda_client_id = b\n"
	)

	for _, tc := range []struct {
		name, file, flag, env, config, want string
	}{
		{name: "sole named profile is auto-detected", file: soleNamed, want: "kompassi"},
		{name: "default wins when it exists", file: withDefault, want: "default"},
		{name: "several profiles and no default falls back to default", file: twoNoDefault, want: "default"},
		{name: "empty file falls back to default", file: "", want: "default"},
		{name: "flag beats auto-detect", file: soleNamed, flag: "flagprof", want: "flagprof"},
		{name: "VERDA_PROFILE beats auto-detect", file: soleNamed, env: "envprof", want: "envprof"},
		{name: "auth use beats auto-detect", file: soleNamed, config: "cfgprof", want: "cfgprof"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VERDA_PROFILE", tc.env)
			viper.Set("auth.profile", tc.config)
			defer viper.Set("auth.profile", "")

			if got := ResolveProfile(tc.flag, writeCredentialsFile(t, tc.file)); got != tc.want {
				t.Errorf("ResolveProfile = %q, want %q", got, tc.want)
			}
		})
	}

	t.Run("missing or unknown file falls back to default", func(t *testing.T) {
		t.Setenv("VERDA_PROFILE", "")
		viper.Set("auth.profile", "")
		for _, path := range []string{"", filepath.Join(t.TempDir(), "absent")} {
			if got := ResolveProfile("", path); got != "default" {
				t.Errorf("ResolveProfile(%q) = %q, want default", path, got)
			}
		}
	})
}
