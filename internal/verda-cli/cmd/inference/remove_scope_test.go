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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The first remove restores the user's own verda provider; a second remove has
// no record and must leave it alone.
func TestRemoveTwiceKeepsRestoredUserEntry(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	path := h.path(".config/opencode/opencode.jsonc")
	writeFile(t, path, userVerdaOpenCode)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		_, stderr, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes")
		if err != nil {
			t.Fatalf("remove %d: %v", i+1, err)
		}
		if got := readFile(t, path); got != userVerdaOpenCode {
			t.Fatalf("after remove %d:\n%s", i+1, got)
		}
		if i == 1 && !strings.Contains(stderr, "opencode is not set up") {
			t.Errorf("second remove stderr:\n%s", stderr)
		}
	}
}

// remove cleans the files setup recorded, even after the agent's env var
// moved, and leaves the config the env var points to now untouched.
func TestRemoveUsesRecordedPathsAfterEnvChange(t *testing.T) {
	t.Parallel()
	cases := []struct {
		agent, envVar string
		files         []string // relative to the env var's directory
	}{
		{agentOpenCode, "XDG_CONFIG_HOME", []string{"opencode/opencode.json"}},
		{agentPi, "PI_CODING_AGENT_DIR", []string{"models.json"}},
		{agentKimi, "KIMI_CODE_HOME", []string{"config.toml"}},
		{agentCodex, "CODEX_HOME", []string{"config.toml", codexProfile + ".config.toml"}},
	}
	for _, tc := range cases {
		t.Run(tc.agent, func(t *testing.T) {
			t.Parallel()
			api, h := newFakeAPI(), newTestHost(t)
			before, after := h.path("before"), h.path("after")
			for _, d := range []string{before, after} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			h.vars[tc.envVar] = before
			args := []string{"setup", tc.agent, "--model", "kimi-k2"}
			if tc.agent == agentCodex {
				args = append(args, "--experimental-agents")
			}
			if _, _, err := runInference(t, api, h, runOpts{}, args...); err != nil {
				t.Fatal(err)
			}
			// The new location holds what setup wrote, verda entries included.
			copies := map[string]string{}
			for _, f := range tc.files {
				copies[f] = readFile(t, filepath.Join(before, f))
				writeFile(t, filepath.Join(after, f), copies[f])
			}
			h.vars[tc.envVar] = after
			if _, _, err := runInference(t, api, h, runOpts{}, "remove", tc.agent, "--yes"); err != nil {
				t.Fatal(err)
			}
			for _, f := range tc.files {
				assertMissing(t, filepath.Join(before, f))
				if got := readFile(t, filepath.Join(after, f)); got != copies[f] {
					t.Errorf("%s changed:\n%s", f, got)
				}
			}
		})
	}
}
