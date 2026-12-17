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
	"slices"
	"strings"
	"testing"

	tuitest "github.com/verda-cloud/verda-cli/pkg/tui/testing"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("%s should not exist (err=%v)", path, err)
	}
}

const userOpenCode = `{
  // personal config
  "$schema": "https://opencode.ai/config.json",
  "model": "anthropic/claude-sonnet-4", // my default
  "provider": {
    "ollama": {
      "npm": "@ai-sdk/openai-compatible",
      "options": { "baseURL": "http://localhost:11434/v1" },
    },
  },
}
`

const userKimi = `# Kimi config
default_model = "kimi-for-coding"

[providers.moonshot]
type = "kimi"
base_url = "https://api.moonshot.ai/v1"
api_key = "sk-user"

# my models
[models.kimi-for-coding]
provider = "moonshot"
model = "kimi-for-coding"
max_context_size = 262144
`

func TestSetupFreshNonInteractiveJSON(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)

	out, _, err := runInference(t, api, h, runOpts{format: "json"}, "setup", "opencode", "kimi", "--model", "qwen3-coder", "--model", "kimi-k2", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	var res setupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if res.DryRun || res.BaseURL != defaultInferenceBaseURL || len(res.Agents) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Agents[0].KeyAction != keyActionCreate || res.Agents[0].KeyID == "" || res.Agents[0].KeyLabel != "verda-cli opencode (testhost)" {
		t.Errorf("opencode agent result: %+v", res.Agents[0])
	}
	if strings.Contains(out, "dcs_plaintext") {
		t.Errorf("setup JSON must not contain plaintext keys:\n%s", out)
	}
	if len(api.subscribed) != 1 || api.subscribed[0] != "qwen3-coder/standard" {
		t.Errorf("subscribed = %v, want only the missing qwen3-coder/standard", api.subscribed)
	}
	if len(api.created) != 2 {
		t.Fatalf("created keys = %v", api.created)
	}

	keyFile := filepath.Join(h.env.VerdaDir, "agents", "opencode.key")
	if got := readFile(t, keyFile); got != "dcs_plaintext0001" {
		t.Errorf("opencode key file = %q", got)
	}
	assertMode(t, keyFile, 0o600)
	assertMode(t, h.env.statePath(), 0o600)

	oc := readFile(t, h.path(".config/opencode/opencode.json"))
	for _, want := range []string{`"provider"`, `"npm": "@ai-sdk/openai-compatible"`, `"baseURL": "https://inference.verda.com/v1"`,
		`"apiKey": "{file:~/.verda/agents/opencode.key}"`, `"Qwen/Qwen3-Coder"`, `"context": 262144`} {
		if !strings.Contains(oc, want) {
			t.Errorf("opencode.json missing %s:\n%s", want, oc)
		}
	}
	if strings.Contains(oc, "dcs_") {
		t.Errorf("opencode.json must reference the key file, not inline the key:\n%s", oc)
	}

	kimi := readFile(t, h.path(".kimi-code/config.toml"))
	for _, want := range []string{"[providers.verda]", `type = "openai"`, `api_key = "dcs_plaintext0002"`,
		`[models."verda/qwen3-coder"]`, `model = "Qwen/Qwen3-Coder"`, `display_name = "Qwen3 Coder"`, "max_context_size = 262144",
		"max_output_size = 65536", `[models."verda/kimi-k2"]`} {
		if !strings.Contains(kimi, want) {
			t.Errorf("kimi config missing %s:\n%s", want, kimi)
		}
	}
	assertMode(t, h.path(".kimi-code/config.toml"), 0o600)
	assertMissing(t, h.path(".zshrc"))
}

func TestSetupPreservesUserConfigAndRemoveRestoresIt(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	ocPath := h.path(".config/opencode/opencode.jsonc")
	kimiPath := h.path(".kimi-code/config.toml")
	writeFile(t, ocPath, userOpenCode)
	writeFile(t, kimiPath, userKimi)

	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "kimi", "--model", "kimi-k2", "--yes"); err != nil {
		t.Fatal(err)
	}
	oc := readFile(t, ocPath)
	for _, keep := range []string{"// personal config", `"model": "anthropic/claude-sonnet-4", // my default`, `"ollama"`, `"verda"`} {
		if !strings.Contains(oc, keep) {
			t.Errorf("opencode.jsonc lost %q:\n%s", keep, oc)
		}
	}
	kimi := readFile(t, kimiPath)
	if !strings.HasPrefix(kimi, userKimi) {
		t.Errorf("kimi config changed outside the verda tables:\n%s", kimi)
	}
	if got := readFile(t, ocPath+backupSuffix); got != userOpenCode {
		t.Errorf("opencode backup = %q", got)
	}
	if got := readFile(t, kimiPath+backupSuffix); got != userKimi {
		t.Errorf("kimi backup = %q", got)
	}

	out, _, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "kimi", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, ocPath); got != userOpenCode {
		t.Errorf("remove did not restore opencode.jsonc\n--- want\n%s\n--- got\n%s", userOpenCode, got)
	}
	if got := readFile(t, kimiPath); got != userKimi {
		t.Errorf("remove did not restore kimi config\n--- want\n%s\n--- got\n%s", userKimi, got)
	}
	if api.keyCount() != 0 || len(api.deleted) != 2 {
		t.Errorf("keys left = %d, deleted = %v", api.keyCount(), api.deleted)
	}
	assertMissing(t, filepath.Join(h.env.VerdaDir, "agents", "opencode.key"))
	st, err := loadState(h.env.statePath())
	if err != nil || len(st.allAgents()) != 0 {
		t.Errorf("state still lists agents: %v (err %v)", st.allAgents(), err)
	}
	if !strings.Contains(out, "deleted API key") {
		t.Errorf("remove output: %s", out)
	}
}

func TestSetupRerunIsIdempotent(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	writeFile(t, h.path(".kimi-code/config.toml"), userKimi)
	args := []string{"setup", "opencode", "kimi", "--model", "kimi-k2", "--yes"}
	if _, _, err := runInference(t, api, h, runOpts{}, args...); err != nil {
		t.Fatal(err)
	}
	oc1, kimi1 := readFile(t, h.path(".config/opencode/opencode.json")), readFile(t, h.path(".kimi-code/config.toml"))
	state1 := readFile(t, h.env.statePath())

	out, _, err := runInference(t, api, h, runOpts{format: "json"}, "setup", "opencode", "kimi", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 2 {
		t.Errorf("re-run created keys: %v", api.created)
	}
	if oc2 := readFile(t, h.path(".config/opencode/opencode.json")); oc2 != oc1 {
		t.Errorf("opencode.json changed on re-run\n%s\n---\n%s", oc1, oc2)
	}
	if kimi2 := readFile(t, h.path(".kimi-code/config.toml")); kimi2 != kimi1 {
		t.Errorf("kimi config changed on re-run\n%s\n---\n%s", kimi1, kimi2)
	}
	if state2 := readFile(t, h.env.statePath()); state2 != state1 {
		t.Errorf("state file changed on a no-op re-run\n%s\n---\n%s", state1, state2)
	}
	var res setupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	for _, a := range res.Agents {
		if a.KeyAction != keyActionReuse {
			t.Errorf("%s key action = %s, want reuse", a.Agent, a.KeyAction)
		}
		for _, f := range a.Files {
			if f.Action != actionUnchanged {
				t.Errorf("%s: %s %s on re-run", a.Agent, f.Action, f.Path)
			}
		}
	}
}

func TestSetupRotateReplacesKey(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "kimi", "--model", "kimi-k2", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "kimi", "--rotate", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 4 || api.keyCount() != 2 {
		t.Fatalf("created %v, live keys %d", api.created, api.keyCount())
	}
	if strings.Join(api.deleted, ",") != "key-1,key-2" {
		t.Errorf("deleted = %v, want the two original keys", api.deleted)
	}
	if got := readFile(t, filepath.Join(h.env.VerdaDir, "agents", "opencode.key")); got != "dcs_plaintext0003" {
		t.Errorf("opencode key not rotated: %q", got)
	}
	if kimi := readFile(t, h.path(".kimi-code/config.toml")); !strings.Contains(kimi, "dcs_plaintext0004") || strings.Contains(kimi, "dcs_plaintext0002") {
		t.Errorf("kimi key not rotated:\n%s", kimi)
	}
	st, _ := loadState(h.env.statePath())
	if rec := st.agent(defaultProfile, agentKimi); rec == nil || rec.KeyID != "key-4" {
		t.Errorf("state not updated: %+v", rec)
	}
}

func TestSetupReplacesKeyDeletedServerSide(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2", "--yes"); err != nil {
		t.Fatal(err)
	}
	api.keys = nil
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--yes"); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 2 {
		t.Errorf("expected a replacement key, created = %v", api.created)
	}
}

func TestSetupDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.vars["CODEX_HOME"] = h.path("codex")
	before := snapshot(t, h.env.Home)
	out, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "kimi", "codex", "--experimental-agents", "--model", "qwen3-coder", "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshot(t, h.env.Home); after != before {
		t.Errorf("dry run changed the home dir:\nbefore %s\nafter  %s", before, after)
	}
	if len(api.created) != 0 || len(api.subscribed) != 0 {
		t.Errorf("dry run called mutating APIs: keys %v, subs %v", api.created, api.subscribed)
	}
	for _, want := range []string{"Dry run", "subscribe the project to qwen3-coder", `create API key "verda-cli opencode (testhost)"`,
		"create ~/.config/opencode/opencode.json", "create ~/.kimi-code/config.toml", "alias block in ~/.zshrc"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry-run output missing %q:\n%s", want, out)
		}
	}
}

func snapshot(t *testing.T, root string) string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		paths = append(paths, p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(paths, ",")
}

func TestSetupKimiNotInitialized(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	if err := os.Remove(h.path(".kimi-code")); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{"--yes"}, {"--dry-run"}} {
		args := append([]string{"setup", "opencode", "kimi", "--model", "kimi-k2"}, extra...)
		_, _, err := runInference(t, api, h, runOpts{agent: true, format: "json"}, args...)
		if errCode(err) != "AGENT_NOT_READY" || !strings.Contains(err.Error(), "kimi migrate") {
			t.Fatalf("%v: err = %v, want AGENT_NOT_READY", extra, err)
		}
	}
	if len(api.created) != 0 {
		t.Errorf("keys created: %v", api.created)
	}
	assertMissing(t, h.path(".kimi-code"))
	assertMissing(t, h.path(".kimi"))
}

func TestSetupKimiHonorsKimiCodeHome(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.vars["KIMI_CODE_HOME"] = h.path("custom-kimi")
	if _, _, err := runInference(t, api, h, runOpts{agent: true, format: "json"}, "setup", "kimi", "--model", "kimi-k2", "--yes"); errCode(err) != "AGENT_NOT_READY" {
		t.Fatalf("missing KIMI_CODE_HOME dir: %v", err)
	}
	if err := os.MkdirAll(h.vars["KIMI_CODE_HOME"], 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "kimi", "--model", "kimi-k2", "--yes"); err != nil {
		t.Fatal(err)
	}
	kimi := readFile(t, h.path("custom-kimi/config.toml"))
	if !strings.Contains(kimi, `display_name = "Kimi K2"`) || strings.Contains(kimi, "max_output_size") {
		t.Errorf("kimi config (no max output known):\n%s", kimi)
	}
	assertMissing(t, h.path(".kimi-code/config.toml"))
}

func TestSetupNonInteractiveInputErrors(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
		code string
	}{
		{"no agent", []string{"setup", "--model", "kimi-k2", "--yes"}, "MISSING_REQUIRED_FLAGS"},
		{"rotate without yes", []string{"setup", "opencode", "--rotate"}, "CONFIRMATION_REQUIRED"},
		{"unknown agent", []string{"setup", "vim", "--yes"}, "VALIDATION_ERROR"},
		{"experimental hidden", []string{"setup", "codex", "--model", "kimi-k2", "--yes"}, "VALIDATION_ERROR"},
		{"unknown model", []string{"setup", "opencode", "--model", "nope", "--yes"}, "VALIDATION_ERROR"},
		{"coming soon", []string{"setup", "opencode", "--model", "future", "--yes"}, "VALIDATION_ERROR"},
		{"bad url", []string{"setup", "opencode", "--model", "kimi-k2", "--yes", "--inference-url", "ftp://x"}, "VALIDATION_ERROR"},
		{"remove without yes", []string{"remove", "opencode"}, "CONFIRMATION_REQUIRED"},
		{"remove without agent", []string{"remove", "--yes"}, "MISSING_REQUIRED_FLAGS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			api, h := newFakeAPI(), newTestHost(t)
			_, _, err := runInference(t, api, h, runOpts{agent: true, format: "json"}, tc.args...)
			if got := errCode(err); got != tc.code {
				t.Fatalf("code = %q, want %q (err: %v)", got, tc.code, err)
			}
			if len(api.created) != 0 {
				t.Errorf("keys created despite the error: %v", api.created)
			}
		})
	}
}

func TestSetupRefusesAgentOwnedByOtherProfile(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	st, _ := loadState(h.env.statePath())
	st.setAgent("staging", agentOpenCode, &agentRecord{KeyID: "key-x"})
	if err := saveState(h.env.statePath(), st); err != nil {
		t.Fatal(err)
	}
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2", "--yes")
	if err == nil || !strings.Contains(err.Error(), `profile "staging"`) {
		t.Fatalf("err = %v, want ownership error", err)
	}
}

func TestSetupFailureDeletesNewKey(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	writeFile(t, h.path(".kimi-code/config.toml"), "this is = = not toml\n")
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "kimi", "--model", "kimi-k2", "--yes")
	if err == nil || !strings.Contains(err.Error(), "not valid TOML") {
		t.Fatalf("err = %v, want TOML error", err)
	}
	if len(api.created) != 0 {
		t.Errorf("a key was created although the config could not be edited: %v", api.created)
	}
	if got := readFile(t, h.path(".kimi-code/config.toml")); got != "this is = = not toml\n" {
		t.Errorf("broken config was rewritten: %q", got)
	}
}

func TestSetupOpenCodeV2(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.version = "opencode 2.0.3\n"
	path := h.path(".config/opencode/opencode.json")
	writeFile(t, path, "{\n  \"provider\": {\n    \"verda\": {\"npm\": \"old\"}\n  }\n}\n")
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder", "--yes", "--inference-url", "https://staging.example/v1/"); err != nil {
		t.Fatal(err)
	}
	oc := readFile(t, path)
	for _, want := range []string{`"providers"`, `"package": "` + openCodeV2Package + `"`, `"settings"`,
		`"baseURL": "https://staging.example/v1"`, `"qwen3-coder": {`, `"modelID": "Qwen/Qwen3-Coder"`} {
		if !strings.Contains(oc, want) {
			t.Errorf("v2 config missing %s:\n%s", want, oc)
		}
	}
	if strings.Contains(oc, `"old"`) {
		t.Errorf("stale v1 verda entry kept:\n%s", oc)
	}
}

func TestSetupClaudeCodeWrapperAndCodexAlias(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.vars["PATH"] = "/usr/bin:" + h.path(".local/bin")
	rc := h.path(".zshrc")
	writeFile(t, rc, "export PATH=$PATH:/opt/bin\n")
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "codex", "claude", "--experimental-agents", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
	block := readFile(t, rc)
	if !strings.Contains(block, `alias codex-verda='VERDA_INFERENCE_API_KEY="$(cat "$HOME/.verda/agents/codex.key")" codex --profile verda'`) || strings.Contains(block, "claude") {
		t.Errorf(".zshrc should hold only the codex alias:\n%s", block)
	}
	codex := readFile(t, h.path(".codex/config.toml"))
	if !strings.Contains(codex, "[model_providers.verda]") || !strings.Contains(codex, `wire_api = "responses"`) || !strings.Contains(codex, `env_key = "VERDA_INFERENCE_API_KEY"`) {
		t.Errorf("codex config:\n%s", codex)
	}
	if prof := readFile(t, h.path(".codex/verda.config.toml")); !strings.Contains(prof, `model_provider = "verda"`) || !strings.Contains(prof, "model_context_window = 262144") {
		t.Errorf("codex profile:\n%s", prof)
	}
	settings := filepath.Join(h.env.VerdaDir, "agents", "claude-code.json")
	assertClaudeSettings(t, settings)
	wrapper := h.path(".local/bin/claude-verda")
	assertMode(t, wrapper, 0o755)
	if got := readFile(t, wrapper); !strings.HasPrefix(got, "#!/bin/sh\n") || !strings.Contains(got, `exec claude --settings "$HOME/.verda/agents/claude-code.json" "$@"`) || strings.Contains(got, "dcs_") {
		t.Errorf("claude-verda wrapper:\n%s", got)
	}

	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "codex", "--yes"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, rc); got != "export PATH=$PATH:/opt/bin\n" {
		t.Errorf(".zshrc not restored: %q", got)
	}
	assertMissing(t, h.path(".codex/verda.config.toml"))
	assertMissing(t, h.path(".codex/config.toml"))

	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "claude-code", "--yes"); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, settings)
	assertMissing(t, wrapper)
}

func assertClaudeSettings(t *testing.T, path string) {
	t.Helper()
	assertMode(t, path, 0o600)
	var s claudeCodeSettings
	if err := json.Unmarshal([]byte(readFile(t, path)), &s); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"ANTHROPIC_BASE_URL": defaultInferenceBaseURL, "ANTHROPIC_MODEL": "Qwen/Qwen3-Coder",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "262144", "CLAUDE_CODE_MAX_OUTPUT_TOKENS": "65536",
	}
	for k, v := range want {
		if s.Env[k] != v {
			t.Errorf("claude settings %s = %q, want %q", k, s.Env[k], v)
		}
	}
	if !strings.HasPrefix(s.Env["ANTHROPIC_AUTH_TOKEN"], "dcs_") {
		t.Error("claude settings miss the key")
	}
	if s.Permissions == nil || s.Permissions.DefaultMode != claudeManualMode {
		t.Errorf("claude settings permissions = %+v, want defaultMode %q", s.Permissions, claudeManualMode)
	}
}

func TestSetupClaudeCodeWarnsWhenWrapperDirNotOnPath(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.vars["PATH"] = "/usr/bin"
	_, stderr, err := runInference(t, api, h, runOpts{}, "setup", "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "~/.local/bin is not on PATH") {
		t.Errorf("expected a PATH warning, stderr:\n%s", stderr)
	}
}

func TestSetupPiKeepsOtherProvidersAndRemoveRestores(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	path := h.path(".pi/agent/models.json")
	orig := "{\n  \"providers\": {\n    \"ollama\": {\"baseUrl\": \"http://localhost:11434/v1\", \"api\": \"openai-completions\"}\n  }\n}\n"
	writeFile(t, path, orig)
	out, _, err := runInference(t, api, h, runOpts{}, "setup", "pi", "--model", "qwen3-coder")
	if err != nil {
		t.Fatal(err)
	}
	pi := readFile(t, path)
	for _, want := range []string{`"ollama"`, `"verda": {`, `"baseUrl": "https://inference.verda.com/v1"`, `"api": "openai-completions"`,
		`"apiKey": "!cat \"$HOME/.verda/agents/pi.key\""`, `"id": "Qwen/Qwen3-Coder"`, `"contextWindow": 262144`, `"maxTokens": 65536`} {
		if !strings.Contains(pi, want) {
			t.Errorf("models.json missing %s:\n%s", want, pi)
		}
	}
	if strings.Contains(pi, "dcs_") {
		t.Errorf("models.json must not inline the key:\n%s", pi)
	}
	assertMode(t, filepath.Join(h.env.VerdaDir, "agents", "pi.key"), 0o600)
	if !strings.Contains(out, "pi --provider verda --model Qwen/Qwen3-Coder") {
		t.Errorf("missing start hint:\n%s", out)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "pi", "--yes"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != orig {
		t.Errorf("models.json not restored:\n%s", got)
	}
}

func TestSetupPiFreshFileIsDeletedOnRemove(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.vars["PI_CODING_AGENT_DIR"] = h.path("pi-home")
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "pi"); err != nil {
		t.Fatal(err)
	}
	if pi := readFile(t, h.path("pi-home/models.json")); !strings.Contains(pi, `"$schema": "`+piSchema+`"`) {
		t.Errorf("fresh models.json:\n%s", pi)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "pi", "--yes"); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, h.path("pi-home/models.json"))
}

// Naming an agent needs no --model, --yes or prompt: the first available model is used.
func TestSetupNamedAgentPicksDefaultModel(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	out, _, err := runInference(t, api, h, runOpts{format: "json"}, "setup", "opencode")
	if err != nil {
		t.Fatal(err)
	}
	var res setupResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Models) != 1 || res.Models[0] != "qwen3-coder" {
		t.Errorf("models = %v, want the first available model", res.Models)
	}
}

func TestSetupStoresCLIKeyInProfile(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	creds := filepath.Join(h.env.VerdaDir, "credentials")
	writeFile(t, creds, "[default]\nverda_client_id = abc\n\n[staging]\nverda_client_id = def\n")
	o := runOpts{credentials: creds}
	out, _, err := runInference(t, api, h, o, "setup", "opencode")
	if err != nil {
		t.Fatal(err)
	}
	got, err := clioptions.LoadSharedCredentialsForProfile(creds, "default")
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientID != "abc" || !strings.HasPrefix(got.InferenceAPIKey, "dcs_") || got.InferenceAPIKeyID == "" {
		t.Errorf("profile after setup: %+v", got)
	}
	if other, _ := clioptions.LoadSharedCredentialsForProfile(creds, "staging"); other.ClientID != "def" || other.InferenceAPIKey != "" {
		t.Errorf("other profile changed: %+v", other)
	}
	assertMode(t, creds, 0o600)
	if !strings.Contains(out, "verda CLI has an inference key") || strings.Contains(out, got.InferenceAPIKey) {
		t.Errorf("stdout:\n%s", out)
	}
	if len(api.created) != 2 {
		t.Fatalf("created = %v, want the opencode key and the CLI key", api.created)
	}

	if _, _, err := runInference(t, api, h, o, "setup", "opencode"); err != nil {
		t.Fatal(err)
	}
	if len(api.created) != 2 {
		t.Errorf("re-run created keys: %v", api.created)
	}
	if _, _, err := runInference(t, api, h, o, "remove", "opencode", "--yes"); err != nil {
		t.Fatal(err)
	}
	if after, _ := clioptions.LoadSharedCredentialsForProfile(creds, "default"); after.InferenceAPIKey != got.InferenceAPIKey {
		t.Error("remove must keep the CLI key")
	}

	api.mu.Lock()
	api.keys = slices.DeleteFunc(api.keys, func(k verda.InferenceAPIKey) bool { return k.ID == got.InferenceAPIKeyID })
	api.mu.Unlock()
	if _, _, err := runInference(t, api, h, o, "setup", "opencode"); err != nil {
		t.Fatal(err)
	}
	if after, _ := clioptions.LoadSharedCredentialsForProfile(creds, "default"); after.InferenceAPIKey == got.InferenceAPIKey || after.InferenceAPIKeyID == got.InferenceAPIKeyID {
		t.Error("a CLI key deleted on the server should be replaced")
	}
}

func TestSetupAgentModeOutputHasNoPrompts(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	out, stderr, err := runInference(t, api, h, runOpts{agent: true, format: "json"}, "setup", "opencode", "--model", "kimi-k2", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(out)) {
		t.Errorf("stdout is not JSON:\n%s", out)
	}
	if stderr != "" {
		t.Errorf("agent mode wrote to stderr: %s", stderr)
	}
}

// Not parallel: flips the package-level terminal detection.
func TestSetupInteractive(t *testing.T) {
	orig := isInteractiveTerminal
	isInteractiveTerminal = func() bool { return true }
	t.Cleanup(func() { isInteractiveTerminal = orig })

	api, h := newFakeAPI(), newTestHost(t)
	h.installed = []string{"kimi"}
	p := tuitest.New().AddMultiSelect([]int{0}).AddMultiSelect([]int{0}).AddConfirm(true)
	out, stderr, err := runInference(t, api, h, runOpts{prompter: p}, "setup")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "Setup will:") || !strings.Contains(out, "Kimi Code is connected") || !strings.Contains(out, "kimi -m verda/qwen3-coder") {
		t.Errorf("stdout:\n%s\nstderr:\n%s", out, stderr)
	}
	if len(api.subscribed) != 1 {
		t.Errorf("subscriptions = %v", api.subscribed)
	}

	h2 := newTestHost(t)
	if err := os.Remove(h2.path(".kimi-code")); err != nil {
		t.Fatal(err)
	}
	_, stderr, err = runInference(t, api, h2, runOpts{prompter: tuitest.New().AddMultiSelect([]int{3})}, "setup")
	if err != nil || !strings.Contains(stderr, "Skipping Kimi Code:") {
		t.Errorf("uninitialized kimi should be skipped: %v\n%s", err, stderr)
	}

	// A named agent on a terminal still runs without any prompt.
	h3 := newTestHost(t)
	if _, _, err := runInference(t, api, h3, runOpts{prompter: tuitest.New()}, "setup", "opencode"); err != nil {
		t.Fatalf("named agent should not prompt: %v", err)
	}

	h.installed = []string{"opencode", "kimi"}
	declined := tuitest.New().AddMultiSelect([]int{0}).AddMultiSelect([]int{0}).AddConfirm(false)
	if _, _, err := runInference(t, api, h, runOpts{prompter: declined}, "setup"); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, h.path(".config/opencode/opencode.json"))
}

func TestKeyLabelLength(t *testing.T) {
	t.Parallel()
	if got := keyLabel("opencode", "host"); got != "verda-cli opencode (host)" {
		t.Errorf("label = %q", got)
	}
	long := keyLabel("claude-code", strings.Repeat("h", 300))
	if n := len([]rune(long)); n != maxKeyLabel || !strings.HasSuffix(long, ")") {
		t.Errorf("long label has %d runes: %q", n, long)
	}
}

func TestRCFileSelection(t *testing.T) {
	t.Parallel()
	h := newTestHost(t)
	exists := func(p string) bool { return p == h.path(".bashrc") }
	none := func(string) bool { return false }
	cases := []struct {
		shell, goos string
		exists      func(string) bool
		want        string
	}{
		{"/bin/zsh", "darwin", none, h.path(".zshrc")},
		{"/bin/bash", "linux", none, h.path(".bashrc")},
		{"/bin/bash", "darwin", none, h.path(".bash_profile")},
		{"/bin/bash", "darwin", exists, h.path(".bashrc")},
		{"/usr/bin/fish", "linux", none, ""},
	}
	for _, tc := range cases {
		h.vars["SHELL"], h.env.GOOS = tc.shell, tc.goos
		if got := rcFileFor(h.env, tc.exists); got != tc.want {
			t.Errorf("%s/%s: got %q, want %q", tc.shell, tc.goos, got, tc.want)
		}
	}
}

func TestReplaceRCBlock(t *testing.T) {
	t.Parallel()
	orig := "# zshrc\nexport A=1\n"
	block := renderRCBlock([]string{"alias a='b'"})
	added := replaceRCBlock(orig, block)
	if added != orig+"\n"+block {
		t.Errorf("add: %q", added)
	}
	if again := replaceRCBlock(added, block); again != added {
		t.Errorf("update not idempotent: %q", again)
	}
	updated := replaceRCBlock(added+"export B=2\n", renderRCBlock([]string{"alias c='d'"}))
	if !strings.Contains(updated, "alias c='d'") || strings.Contains(updated, "alias a='b'") || !strings.HasSuffix(updated, "export B=2\n") {
		t.Errorf("update: %q", updated)
	}
	if removed := replaceRCBlock(added, ""); removed != orig {
		t.Errorf("remove: %q", removed)
	}
}

func TestKimiDesktopDetection(t *testing.T) {
	t.Parallel()
	h := newTestHost(t)
	kimi := lookupAgent(agentKimi)
	if got := kimi.found(h.env); got != "" {
		t.Fatalf("nothing installed: found = %q", got)
	}
	h.env.GOOS = goosDarwin
	if err := os.MkdirAll(h.path("Library/Application Support/kimi-code-app"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := kimi.found(h.env); got != kimiDesktopNote {
		t.Errorf("macOS desktop app: found = %q", got)
	}
	h.installed = []string{"kimi"}
	if got := kimi.found(h.env); got != "installed" {
		t.Errorf("CLI on PATH wins: found = %q", got)
	}

	w := newTestHost(t)
	w.env.GOOS = goosWindows
	w.vars["APPDATA"] = w.path("AppData/Roaming")
	if err := os.MkdirAll(filepath.Join(w.vars["APPDATA"], "kimi-code-app"), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := kimi.found(w.env); got != kimiDesktopNote {
		t.Errorf("Windows desktop app: found = %q", got)
	}
}

func TestSetupKimiDesktopOnlyHints(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	h.env.GOOS = goosDarwin
	if err := os.MkdirAll(h.path("Library/Application Support/kimi-code-app"), 0o700); err != nil {
		t.Fatal(err)
	}
	out, _, err := runInference(t, api, h, runOpts{}, "setup", "kimi", "--model", "kimi-k2")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Kimi Code Desktop: pick verda/kimi-k2 in the Composer's model picker") || strings.Contains(out, "kimi -m") {
		t.Errorf("desktop-only hints:\n%s", out)
	}
	if !strings.Contains(readFile(t, h.path(".kimi-code/config.toml")), `[models."verda/kimi-k2"]`) {
		t.Error("the shared ~/.kimi-code/config.toml was not written")
	}
}

// Not parallel: flips the package-level terminal detection.
func TestSetupInteractiveOffersKimiDesktop(t *testing.T) {
	orig := isInteractiveTerminal
	isInteractiveTerminal = func() bool { return true }
	t.Cleanup(func() { isInteractiveTerminal = orig })

	api, h := newFakeAPI(), newTestHost(t)
	h.env.GOOS = goosDarwin
	if err := os.MkdirAll(h.path("Library/Application Support/kimi-code-app"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Kimi Code Desktop is the only agent found, so it is the only row offered.
	p := tuitest.New().AddMultiSelect([]int{0}).AddMultiSelect([]int{0}).AddConfirm(true)
	out, _, err := runInference(t, api, h, runOpts{prompter: p}, "setup")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Kimi Code is connected") {
		t.Errorf("stdout:\n%s", out)
	}
}
