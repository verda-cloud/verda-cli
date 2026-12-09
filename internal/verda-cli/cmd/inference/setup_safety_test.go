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

package inference

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func skipWithoutUnixPerms(t *testing.T) {
	t.Helper()
	if runtime.GOOS == goosWindows || os.Geteuid() == 0 {
		t.Skip("needs Unix permissions enforced")
	}
}

// readOnlyDir makes dir unwritable for the rest of the test (until restore is called).
func readOnlyDir(t *testing.T, dir string) (restore func()) {
	t.Helper()
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // read-only dir makes the next write fail
		t.Fatal(err)
	}
	restore = func() { _ = os.Chmod(dir, 0o700) } //nolint:gosec // back to the TempDir default
	t.Cleanup(restore)
	return restore
}

// Kimi gets the key inline, so its config must end up 0600 even when it was
// world-readable before, and a no-op re-run must repair a loosened mode.
// A no-op re-run repairs secret modes without making the wrapper non-executable.
func TestSetupRerunKeepsClaudeWrapperExecutable(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	for range 2 {
		if _, _, err := runInference(t, api, h, runOpts{}, "setup", "claude-code", "--model", "kimi-k2"); err != nil {
			t.Fatal(err)
		}
		assertMode(t, claudeWrapperPath(h.env), 0o755)
		assertMode(t, claudeCodeSettingsPath(h.env), 0o600)
	}
}

func TestSetupKimiConfigIsSecret(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == goosWindows {
		t.Skip("Unix modes")
	}
	api, h := newFakeAPI(), newTestHost(t)
	path := h.path(".kimi-code/config.toml")
	writeFile(t, path, userKimi)
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the loose mode is the case under test
		t.Fatal(err)
	}
	args := []string{"setup", "kimi", "--model", "kimi-k2"}
	if _, _, err := runInference(t, api, h, runOpts{}, args...); err != nil {
		t.Fatal(err)
	}
	assertMode(t, path, 0o600)
	before := readFile(t, path)

	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // simulate a later loosening
		t.Fatal(err)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, args...); err != nil {
		t.Fatal(err)
	}
	assertMode(t, path, 0o600)
	if after := readFile(t, path); after != before {
		t.Errorf("no-op re-run changed the content\n%s\n---\n%s", before, after)
	}
}

// A rotation whose config write fails must put the old key back in the key
// file (the old key is still live) and delete the new one; a re-run then reuses
// the old key instead of trusting a key file that holds a deleted key.
func TestSetupRotateRollsBackWhenConfigWriteFails(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(h.env.VerdaDir, "agents", "opencode.key")
	ocPath := h.path(".config/opencode/opencode.json")
	key1, oc1, state1 := readFile(t, keyFile), readFile(t, ocPath), readFile(t, h.env.statePath())

	restore := readOnlyDir(t, filepath.Dir(ocPath))
	// A new model changes opencode.json, so its write runs after the key file's.
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2", "--rotate")
	if err == nil {
		t.Fatal("expected the opencode.json write to fail")
	}
	restore()

	if got := readFile(t, keyFile); got != key1 {
		t.Errorf("key file = %q, want the old key %q back", got, key1)
	}
	if got := readFile(t, ocPath); got != oc1 {
		t.Errorf("opencode.json changed:\n%s", got)
	}
	if got := readFile(t, h.env.statePath()); got != state1 {
		t.Errorf("state changed after a failed rotation:\n%s", got)
	}
	if !slices.Equal(api.deleted, []string{"key-2"}) || api.keyCount() != 1 {
		t.Errorf("deleted = %v, live keys = %d; want only the new key-2 deleted", api.deleted, api.keyCount())
	}

	out, _, err := runInference(t, api, h, runOpts{format: "json"}, "setup", "opencode")
	if err != nil {
		t.Fatal(err)
	}
	var res setupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if res.Agents[0].KeyAction != keyActionReuse || res.Agents[0].KeyID != "key-1" {
		t.Errorf("re-run after rollback: %+v", res.Agents[0])
	}
}

// When the state cannot be saved, the configs that already use the new key are
// put back too, so no file depends on a key the state does not record.
func TestSetupStateSaveFailureRollsBackFiles(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(h.env.VerdaDir, "agents", "opencode.key")
	ocPath := h.path(".config/opencode/opencode.json")
	key1, oc1 := readFile(t, keyFile), readFile(t, ocPath)

	// ~/.verda read-only: the state file cannot be replaced; ~/.verda/agents stays writable.
	restore := readOnlyDir(t, h.env.VerdaDir)
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2", "--rotate")
	restore()
	if err == nil {
		t.Fatal("expected the state save to fail")
	}
	if got := readFile(t, keyFile); got != key1 {
		t.Errorf("key file = %q, want %q", got, key1)
	}
	if got := readFile(t, ocPath); got != oc1 {
		t.Errorf("opencode.json not rolled back:\n%s", got)
	}
	if !slices.Equal(api.deleted, []string{"key-2"}) {
		t.Errorf("deleted = %v, want the new key-2", api.deleted)
	}
}

const userVerdaOpenCode = `{
  // my own Verda proxy
  "provider": {
    "verda": {
      "npm": "@ai-sdk/openai-compatible",
      "options": { "baseURL": "https://proxy.example/v1" }, // keep me
    },
  },
}
`

// A verda entry the user wrote by hand is replaced by setup (with a warning)
// and comes back byte-for-byte on remove.
func TestRemoveRestoresUserVerdaEntries(t *testing.T) {
	t.Parallel()
	userPi := "{\n  \"providers\": {\n    \"verda\": {\"baseUrl\": \"https://proxy.example/v1\", \"api\": \"openai-completions\"}\n  }\n}\n"
	userKimiVerda := userKimi + "\n[providers.verda]\ntype = \"openai\"\nbase_url = \"https://proxy.example/v1\"\napi_key = \"sk-mine\"\n"
	cases := []struct {
		agent, rel, orig, version string
	}{
		{agentOpenCode, ".config/opencode/opencode.jsonc", userVerdaOpenCode, ""},
		// opencode 2 moves our entry to providers.verda and drops the user's v1 one.
		{agentOpenCode, ".config/opencode/opencode.jsonc", userVerdaOpenCode, "opencode 2.0.3\n"},
		{agentPi, ".pi/agent/models.json", userPi, ""},
		{agentKimi, ".kimi-code/config.toml", userKimiVerda, ""},
	}
	for _, tc := range cases {
		t.Run(tc.agent+tc.version, func(t *testing.T) {
			t.Parallel()
			api, h := newFakeAPI(), newTestHost(t)
			h.version = tc.version
			path := h.path(tc.rel)
			writeFile(t, path, tc.orig)

			_, stderr, err := runInference(t, api, h, runOpts{}, "setup", tc.agent, "--model", "kimi-k2")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(stderr, "replacing the existing") != 1 {
				t.Errorf("want one replace warning, stderr:\n%s", stderr)
			}
			if got := readFile(t, path); strings.Contains(got, "proxy.example") {
				t.Errorf("setup kept the user's verda entry next to its own:\n%s", got)
			}

			if _, _, err := runInference(t, api, h, runOpts{}, "remove", tc.agent, "--yes"); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, path); got != tc.orig {
				t.Errorf("remove did not restore the user's verda entry\n--- want\n%s\n--- got\n%s", tc.orig, got)
			}
			assertMissing(t, path+backupSuffix)
		})
	}
}

// If the user edited the file after setup, remove keeps those edits, strips
// our entries, and points at the backup for the original verda entry.
func TestRemoveAfterUserEditKeepsEditsAndWarns(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	path := h.path(".config/opencode/opencode.jsonc")
	writeFile(t, path, userVerdaOpenCode)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(readFile(t, path), "// my own Verda proxy", "// my own Verda proxy, edited", 1)
	writeFile(t, path, edited)

	_, stderr, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	if !strings.Contains(got, "edited") || strings.Contains(got, `"verda"`) {
		t.Errorf("remove should keep the edit and drop verda:\n%s", got)
	}
	if !strings.Contains(stderr, "changed since setup") || !strings.Contains(stderr, backupSuffix) {
		t.Errorf("missing backup warning, stderr:\n%s", stderr)
	}
	if bak := readFile(t, path+backupSuffix); bak != userVerdaOpenCode {
		t.Errorf("backup must keep the original: %q", bak)
	}
}
