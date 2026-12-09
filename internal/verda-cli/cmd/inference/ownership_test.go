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
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// ownedBy makes FileOwner report uid for dir and the real owner elsewhere.
func ownedBy(h *testHost, dir string, uid int) {
	h.env.FileOwner = func(path string, fi fs.FileInfo) (int, bool) {
		if path == filepath.Clean(dir) {
			return uid, true
		}
		return fileOwner(path, fi)
	}
}

func skipWithoutUID(t *testing.T) {
	t.Helper()
	if runtime.GOOS == goosWindows {
		t.Skip("no Unix owners")
	}
}

func assertUnsafe(t *testing.T, err error, path string) {
	t.Helper()
	if errCode(err) != "UNSAFE_DIRECTORY" || !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v, want UNSAFE_DIRECTORY naming %s", err, path)
	}
}

// sudo keeps HOME on macOS: a home another user owns is refused before any
// key, subscription or file is created.
func TestSetupRefusesHomeOwnedByAnotherUser(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	ownedBy(h, h.env.Home, os.Geteuid()+1)
	for _, extra := range [][]string{{"--yes"}, {"--dry-run"}} {
		args := append([]string{"setup", "opencode", "--model", "qwen3-coder"}, extra...)
		_, _, err := runInference(t, api, h, runOpts{agent: true, format: "json"}, args...)
		assertUnsafe(t, err, h.env.Home)
	}
	if len(api.created)+len(api.subscribed) != 0 {
		t.Errorf("created %v, subscribed %v", api.created, api.subscribed)
	}
	assertMissing(t, h.env.VerdaDir)
	assertMissing(t, h.path(".config"))
}

// remove trusts the paths in the state file, so it is refused the same way.
func TestRemoveRefusesHomeOwnedByAnotherUser(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
	config := h.path(".config/opencode/opencode.json")
	before := readFile(t, config)
	ownedBy(h, h.env.Home, os.Geteuid()+1)
	_, _, err := runInference(t, api, h, runOpts{agent: true, format: "json"}, "remove", "opencode", "--yes")
	assertUnsafe(t, err, h.env.Home)
	if len(api.deleted) != 0 {
		t.Errorf("deleted keys: %v", api.deleted)
	}
	if after := readFile(t, config); after != before {
		t.Error("remove changed the config")
	}
}

// Agent directories from the environment are checked too, by their closest
// existing parent when they do not exist yet.
func TestSetupRefusesEnvDirOwnedByAnotherUser(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	other := t.TempDir()
	h.vars["XDG_CONFIG_HOME"] = filepath.Join(other, "missing", "config")
	ownedBy(h, other, os.Geteuid()+1)
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder")
	assertUnsafe(t, err, other)
	assertMissing(t, filepath.Join(other, "missing"))
}

func TestSetupRefusesCredentialsDirOwnedByAnotherUser(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	other := t.TempDir()
	ownedBy(h, other, os.Geteuid()+1)
	o := runOpts{credentials: filepath.Join(other, "credentials")}
	_, _, err := runInference(t, api, h, o, "setup", "opencode", "--model", "qwen3-coder")
	assertUnsafe(t, err, other)
	if len(api.created) != 0 {
		t.Errorf("keys created: %v", api.created)
	}
}

// Anyone can plant a symlink in a world-writable directory such as /tmp.
func TestSetupRefusesWorldWritableDir(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	shared := t.TempDir()
	if err := os.Chmod(shared, 0o777); err != nil { //nolint:gosec // the loose mode is the case under test
		t.Fatal(err)
	}
	h.vars["XDG_CONFIG_HOME"] = filepath.Join(shared, "config")
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder")
	assertUnsafe(t, err, shared)
}

// root-owned directories cannot be planted by another user, so they pass.
func TestSetupAcceptsRootOwnedHome(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	ownedBy(h, h.env.Home, 0)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
}

func worldWritable(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, mode); err != nil { //nolint:gosec // the loose mode is the case under test
		t.Fatal(err)
	}
}

// A world-writable directory below a safe root is refused too: anyone could
// plant a symlink there that setup's write would follow.
func TestSetupRefusesWorldWritableAgentDir(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	dir := h.path(".config/opencode")
	worldWritable(t, dir, 0o777)
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder")
	assertUnsafe(t, err, dir)
	if len(api.created) != 0 {
		t.Errorf("keys created: %v", api.created)
	}
}

// The directory a symlinked config points into is checked as well.
func TestSetupRefusesSymlinkIntoWorldWritableDir(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	shared := t.TempDir()
	worldWritable(t, shared, 0o777)
	writeFile(t, filepath.Join(shared, "opencode.json"), userOpenCode)
	link := h.path(".config/opencode/opencode.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(shared, "opencode.json"), link); err != nil {
		t.Fatal(err)
	}
	_, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder")
	assertUnsafe(t, err, shared)
}

// remove checks the recorded paths before it deletes or restores anything.
func TestRemoveRefusesWorldWritableRecordedDir(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
	dir := h.path(".config/opencode")
	config := filepath.Join(dir, "opencode.json")
	before := readFile(t, config)
	worldWritable(t, dir, 0o777)
	_, _, err := runInference(t, api, h, runOpts{}, "remove", "opencode", "--yes")
	assertUnsafe(t, err, dir)
	if got := readFile(t, config); got != before {
		t.Error("remove changed the config")
	}
	if len(api.deleted) != 0 {
		t.Errorf("deleted keys: %v", api.deleted)
	}
}

// A sticky world-writable directory (like /tmp) higher up is fine: others
// cannot replace the directory of ours inside it.
func TestSetupAcceptsStickyAncestor(t *testing.T) {
	t.Parallel()
	skipWithoutUID(t)
	api, h := newFakeAPI(), newTestHost(t)
	shared := t.TempDir()
	worldWritable(t, shared, 0o777|os.ModeSticky)
	if err := os.Mkdir(filepath.Join(shared, "config"), 0o700); err != nil {
		t.Fatal(err)
	}
	h.vars["XDG_CONFIG_HOME"] = filepath.Join(shared, "config")
	if _, _, err := runInference(t, api, h, runOpts{}, "setup", "opencode", "--model", "qwen3-coder"); err != nil {
		t.Fatal(err)
	}
}
