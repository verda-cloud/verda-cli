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
	"runtime"
	"testing"
)

const twoProfiles = "[default]\nverda_client_id = abc\nverda_client_secret = s1\n\n[staging]\nverda_client_id = def\nverda_client_secret = s2\n"

func TestWriteInferenceKeyToProfileTightensModeAndKeepsProfiles(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == windowsOS {
		t.Skip("Unix modes")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "credentials")
	if err := os.WriteFile(path, []byte(twoProfiles), 0o644); err != nil { //nolint:gosec // the loose mode is the case under test
		t.Fatal(err)
	}
	if err := WriteInferenceKeyToProfile(path, "default", "dc_test", "key-1"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 0600", st.Mode().Perm())
	}
	got, err := LoadSharedCredentialsForProfile(path, "default")
	if err != nil || got.InferenceAPIKey != "dc_test" || got.InferenceAPIKeyID != "key-1" || got.ClientSecret != "s1" {
		t.Errorf("default profile = %+v (err %v)", got, err)
	}
	if other, err := LoadSharedCredentialsForProfile(path, "staging"); err != nil || other.ClientSecret != "s2" || other.InferenceAPIKey != "" {
		t.Errorf("staging profile = %+v (err %v)", other, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
}

// A write that cannot complete must leave the old file whole, not truncated.
func TestWriteInferenceKeyToProfileFailureKeepsOriginal(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == windowsOS || os.Geteuid() == 0 {
		t.Skip("needs Unix directory permissions enforced")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "credentials")
	if err := os.WriteFile(path, []byte(twoProfiles), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // read-only dir makes the temp file fail
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) }) //nolint:gosec // restore for TempDir cleanup

	if err := WriteInferenceKeyToProfile(path, "default", "dc_test", "key-1"); err == nil {
		t.Fatal("expected an error writing into a read-only directory")
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || string(data) != twoProfiles {
		t.Errorf("credentials changed after a failed write: %q (err %v)", data, err)
	}
}

// A dangling link (dotfiles not written yet) keeps its link; the target is created.
func TestWriteInferenceKeyToProfileFollowsDanglingSymlink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == windowsOS {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real-credentials")
	link := filepath.Join(dir, "credentials")
	if err := os.Symlink("real-credentials", link); err != nil {
		t.Fatal(err)
	}
	if err := WriteInferenceKeyToProfile(link, "default", "dc_test", "key-1"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced by a regular file (err %v)", err)
	}
	if got, err := LoadSharedCredentialsForProfile(target, "default"); err != nil || got.InferenceAPIKey != "dc_test" {
		t.Errorf("target not written: %+v (err %v)", got, err)
	}
}

func TestWriteInferenceKeyToProfileFollowsSymlink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == windowsOS {
		t.Skip("symlinks need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "real-credentials")
	link := filepath.Join(dir, "credentials")
	if err := os.WriteFile(target, []byte(twoProfiles), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteInferenceKeyToProfile(link, "default", "dc_test", "key-1"); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(link); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced by a regular file (err %v)", err)
	}
	if got, err := LoadSharedCredentialsForProfile(target, "default"); err != nil || got.InferenceAPIKey != "dc_test" {
		t.Errorf("target not updated: %+v (err %v)", got, err)
	}
}
