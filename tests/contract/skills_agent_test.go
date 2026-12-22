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

package contract

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSkillsRequireAgentConfirmation(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	home := t.TempDir()
	env := []string{"HOME=" + home, "VERDA_HOME=" + home, "VERDA_AGENT=1"}
	blocked := func(args ...string) {
		t.Helper()
		r := runCLIEnv(t, srv, env, args...)
		requireExit(t, r, 2)
		if got := parseAgentError(t, r).Error.Code; got != "CONFIRMATION_REQUIRED" {
			t.Fatalf("%v: got %s", args, got)
		}
	}
	installed := filepath.Join(home, ".claude", "skills", "verda-cloud", "SKILL.md")
	blocked("skills", "install", "claude-code", "--force")
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Fatalf("unexpected install: %v", err)
	}
	requireExit(t, runCLIEnv(t, srv, env, "skills", "install", "claude-code", "--yes"), 0)
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("agent: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env = env[:2]
	blocked("skills", "uninstall")
	if _, err := os.Stat(installed); err != nil {
		t.Fatal(err)
	}
	requireExit(t, runCLIEnv(t, srv, env, "skills", "uninstall", "--yes"), 0)
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Fatalf("expected uninstall: %v", err)
	}
}

func TestAgentEarlyErrors(t *testing.T) {
	t.Parallel()
	srv := newServer(t)
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte("agent: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := runCLI(t, srv, "--agent", "nonexistent")
	if parseAgentError(t, r).Error.Code == "" {
		t.Fatal("missing error for unknown command")
	}
	for _, env := range [][]string{{"VERDA_AGENT=1"}, {"VERDA_HOME=" + home}} {
		for _, args := range [][]string{{"auth", "show", "extra"}, {"--bogus-flag"}, {"nonexistent"}} {
			r := runCLIEnv(t, srv, env, args...)
			if r.ExitCode == 0 || parseAgentError(t, r).Error.Code == "" {
				t.Fatalf("expected structured error for %v", args)
			}
		}
	}
}
