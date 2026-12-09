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
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"

	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

const backupSuffix = ".verda-bak"

// readFileIfExists returns nil data and exists=false for a missing file.
func readFileIfExists(path string) (data []byte, exists bool, err error) {
	data, err = os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// resolveWritePath follows symlinks, dangling ones included, so dotfile-manager
// links keep pointing at the real file instead of being replaced by a regular
// file on rename. A loop resolves to path itself; writeFileAtomic refuses it.
func resolveWritePath(path string) string {
	target, _ := clioptions.ResolveSymlinks(path)
	return target
}

// writeFileAtomic writes via a temp file in the same directory and renames it
// over path. An existing file keeps its mode unless forceMode is set.
func writeFileAtomic(path string, data []byte, mode fs.FileMode, forceMode bool) error {
	path, err := clioptions.ResolveSymlinks(path)
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create directory %s: %w", dir, err)
	}
	if st, err := os.Stat(path); err == nil && !forceMode {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".verda-tmp-*")
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return fmt.Errorf("cannot set permissions on %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}

// backupOnce copies path to path.verda-bak unless a backup already exists, so
// the backup always holds the content from before verda first touched it.
func backupOnce(path string, data []byte) (string, error) {
	backup := resolveWritePath(path) + backupSuffix
	if _, err := os.Stat(backup); err == nil {
		return backup, nil
	}
	mode := fs.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	if err := writeFileAtomic(backup, data, mode, true); err != nil {
		return "", err
	}
	return backup, nil
}

// removeTarget deletes the file a symlink at path points to, keeping the link
// (setup wrote through it), or path itself.
func removeTarget(path string) error {
	return removeFileIfExists(resolveWritePath(path))
}

func removeFileIfExists(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// ensureMode tightens a file whose content is already right, e.g. a secret
// file a no-op re-run does not rewrite. Windows has no Unix modes to repair.
func ensureMode(path string, mode fs.FileMode) error {
	if runtime.GOOS == goosWindows {
		return nil
	}
	path = resolveWritePath(path)
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Mode().Perm() == mode {
		return nil
	}
	return os.Chmod(path, mode)
}

// fileUndo puts back files a failed apply already changed, newest first.
type fileUndo []func() error

// change runs mutate on path and, only if it succeeds, records how to put
// path's previous bytes and mode (or its absence) back, and the symlink at
// path when there was one (a delete removes the link, not its target). A
// failed mutation leaves the file as it was (writes are atomic), so it needs
// no undo.
func (u *fileUndo) change(path string, mutate func() error) error {
	target := resolveWritePath(path)
	data, exists, err := readFileIfExists(target)
	if err != nil {
		return err
	}
	undo := func() error { return removeFileIfExists(target) }
	if exists {
		st, err := os.Stat(target)
		if err != nil {
			return err
		}
		mode := st.Mode().Perm()
		undo = func() error { return writeFileAtomic(target, data, mode, true) }
	}
	if link, err := os.Readlink(path); err == nil {
		restoreTarget := undo
		undo = func() error {
			if err := restoreTarget(); err != nil {
				return err
			}
			return restoreSymlink(path, link)
		}
	}
	if err := mutate(); err != nil {
		return err
	}
	*u = append(*u, undo)
	return nil
}

func restoreSymlink(path, link string) error {
	if cur, err := os.Readlink(path); err == nil && cur == link {
		return nil
	}
	if err := removeFileIfExists(path); err != nil {
		return err
	}
	return os.Symlink(link, path)
}

func (u fileUndo) rollback() error {
	var errs []error
	for i := len(u) - 1; i >= 0; i-- {
		if err := u[i](); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
