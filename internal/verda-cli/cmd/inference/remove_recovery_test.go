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
	"slices"
	"strings"
	"testing"
)

// A failed state save after remove restored the user's own verda entry must
// put setup's files back, so a retry restores the entry again instead of
// stripping it as setup's; the key is deleted only once the state is saved.
func TestRemoveRetryAfterStateSaveFailureKeepsUserEntry(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	path := h.path(".config/opencode/opencode.jsonc")
	writeFile(t, path, userVerdaOpenCode)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	afterSetup := readFile(t, path)

	restore := readOnlyDir(t, h.env.VerdaDir)
	_, _, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes")
	restore()
	if err == nil {
		t.Fatal("expected the state save to fail")
	}
	if got := readFile(t, path); got != afterSetup {
		t.Errorf("failed remove left opencode.jsonc changed:\n%s", got)
	}
	assertExists(t, path+backupSuffix)
	if len(api.deleted) != 0 {
		t.Errorf("key deleted before the state was saved: %v", api.deleted)
	}

	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, path); got != userVerdaOpenCode {
		t.Errorf("retry did not restore the user's file:\n%s", got)
	}
	if !slices.Equal(api.deleted, []string{"key-1"}) {
		t.Errorf("deleted = %v, want key-1", api.deleted)
	}
}

// A key whose deletion fails after the state is saved stays recorded and is
// deleted by the next run.
func TestRemoveRetriesFailedKeyDeletion(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	api.setFailDelete(true)
	_, stderr, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "could not delete API key key-1") {
		t.Errorf("stderr:\n%s", stderr)
	}
	if !strings.Contains(readFile(t, h.env.statePath()), "key-1") {
		t.Error("the undeleted key is not recorded in the state file")
	}

	api.setFailDelete(false)
	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(api.deleted, []string{"key-1"}) {
		t.Errorf("deleted = %v, want key-1", api.deleted)
	}
	if strings.Contains(readFile(t, h.env.statePath()), "key-1") {
		t.Error("the deleted key is still recorded")
	}
}

// The old key a rotation could not delete is retried by the next setup.
func TestSetupRetriesFailedRotationKeyDeletion(t *testing.T) {
	t.Parallel()
	api, h := newFakeAPI(), newTestHost(t)
	args := []string{"setup", "opencode", "--model", "kimi-k2"}
	if _, _, err := runInference(t, api, h, runOpts{}, args...); err != nil {
		t.Fatal(err)
	}
	api.setFailDelete(true)
	if _, _, err := runInference(t, api, h, runOpts{}, append(args, "--rotate")...); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readFile(t, h.env.statePath()), "- key-1") {
		t.Fatal("the undeleted old key is not recorded")
	}
	api.setFailDelete(false)
	if _, _, err := runInference(t, api, h, runOpts{}, args...); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(api.deleted, []string{"key-1"}) {
		t.Errorf("deleted = %v, want key-1", api.deleted)
	}
	if strings.Contains(readFile(t, h.env.statePath()), "pending_key_deletes") {
		t.Error("the deleted key is still pending")
	}
}

// A symlink whose target does not exist yet (a fresh dotfiles checkout) is
// kept: setup creates the target instead of replacing the link.
func TestSetupWritesThroughDanglingSymlink(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	link := h.path(".config/opencode/opencode.json")
	target := h.path("dotfiles/opencode.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../dotfiles/opencode.json", link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced (err %v)", err)
	}
	if !strings.Contains(readFile(t, target), `"verda"`) {
		t.Errorf("target not written:\n%s", readFile(t, target))
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes"); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, target)
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("remove deleted the link: %v", err)
	}
}

// A symlink loop is refused rather than replaced.
func TestSetupRefusesSymlinkLoop(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	link := h.path(".config/opencode/opencode.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("opencode.json", link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err == nil {
		t.Fatal("expected setup to refuse a symlink loop")
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced (err %v)", err)
	}
}

// Rolling back the deletion of a symlinked file recreates the link, not only
// the target's content.
func TestRemoveRollbackRecreatesSymlink(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "claude-code", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	settings := claudeCodeSettingsPath(h.env)
	target := h.path("dotfiles/claude-code.json")
	writeFile(t, target, readFile(t, settings))
	if err := os.Remove(settings); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, settings); err != nil {
		t.Fatal(err)
	}

	restore := readOnlyDir(t, claudeWrapperDir(h.env))
	_, _, err := runInference(t, api, h, runOpts{}, "remove", "claude-code", "--yes")
	restore()
	if err == nil {
		t.Fatal("expected removing the wrapper to fail")
	}
	if link, err := os.Readlink(settings); err != nil || link != target {
		t.Fatalf("settings link = %q, %v; want a link to %s", link, err, target)
	}
	assertExists(t, filepath.Join(claudeWrapperDir(h.env), "claude-verda"))
}

func (a *fakeAPI) setFailDelete(fail bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.failDelete = fail
}

func assertExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("%s: %v", path, err)
	}
}

// When setup aborts, cannot delete the key it created and cannot record it
// either (the state save failed in the first place), the error names the key.
func TestSetupAbortNamesKeyItCouldNotDeleteOrRecord(t *testing.T) {
	t.Parallel()
	skipWithoutUnixPerms(t)
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2"); err != nil {
		t.Fatal(err)
	}
	api.setFailDelete(true)
	restore := readOnlyDir(t, h.env.VerdaDir)
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "kimi-k2", "--rotate")
	restore()
	if err == nil || !strings.Contains(err.Error(), "verda auth keys delete key-2") {
		t.Fatalf("err = %v, want it to name key-2", err)
	}
	if strings.Contains(readFile(t, h.env.statePath()), "key-2") {
		t.Error("the state file was expected to stay unwritable")
	}
}
