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
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"gopkg.in/ini.v1"
)

const (
	verdaDirName = ".verda"
	windowsOS    = "windows"
)

// VerdaDir returns the path to the Verda configuration directory.
//
// Resolution order:
//  1. VERDA_HOME environment variable (if set)
//  2. Platform default:
//     - macOS/Linux: ~/.verda
//     - Windows:     %USERPROFILE%\.verda
func VerdaDir() (string, error) {
	if dir := os.Getenv("VERDA_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w\n\n"+
			"Set the VERDA_HOME environment variable to specify the config directory", err)
	}
	return filepath.Join(home, verdaDirName), nil
}

// EnsureVerdaDir creates the Verda config directory if it doesn't exist,
// with restrictive permissions (0700 on Unix, default ACL on Windows).
func EnsureVerdaDir() (string, error) {
	dir, err := VerdaDir()
	if err != nil {
		return "", err
	}
	if err := MkdirSecure(dir); err != nil {
		return "", fmt.Errorf("cannot create config directory %s: %w\n\n"+
			"Check directory permissions or set VERDA_HOME to an alternative location", dir, err)
	}
	return dir, nil
}

// VerdaBinDir returns the path to the Verda binary directory (~/.verda/bin).
func VerdaBinDir() (string, error) {
	dir, err := VerdaDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "bin"), nil
}

// EnsureVerdaBinDir creates the Verda binary directory if it doesn't exist.
func EnsureVerdaBinDir() (string, error) {
	dir, err := VerdaBinDir()
	if err != nil {
		return "", err
	}
	if err := MkdirSecure(dir); err != nil {
		return "", fmt.Errorf("cannot create binary directory %s: %w", dir, err)
	}
	return dir, nil
}

// WriteSecureFile writes data to path with restrictive permissions.
// On Unix, the file is created with 0600. On Windows, it inherits the
// parent directory ACL (Go's os.WriteFile uses default security).
func WriteSecureFile(path string, data []byte) error {
	if err := MkdirSecure(filepath.Dir(path)); err != nil {
		return fmt.Errorf("cannot create directory for %s: %w", path, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	// On Unix, enforce 0600 even if umask was permissive.
	if runtime.GOOS != windowsOS {
		_ = os.Chmod(path, 0o600)
	}
	return nil
}

// MkdirSecure creates a directory (and parents) and sets 0700 on the leaf on Unix.
func MkdirSecure(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// On Unix, enforce 0700 on the leaf directory.
	if runtime.GOOS != windowsOS {
		_ = os.Chmod(dir, 0o700) //nolint:gosec // 0700 is correct for a config directory
	}
	return nil
}

// writeFileAtomicSecure replaces path with data through a 0600 temp file in
// the same directory, so a failed or interrupted write leaves the old file
// whole. A symlinked path keeps its link and the target is replaced.
func writeFileAtomicSecure(path string, data []byte) error {
	path, err := ResolveSymlinks(path)
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if runtime.GOOS != windowsOS {
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			return fmt.Errorf("cannot set permissions on %s: %w", path, err)
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}

// saveINISecure writes cfg to path atomically with 0600 permissions.
func saveINISecure(cfg *ini.File, path string) error {
	var buf bytes.Buffer
	if _, err := cfg.WriteTo(&buf); err != nil {
		return err
	}
	return writeFileAtomicSecure(path, buf.Bytes())
}

// maxSymlinks bounds ResolveSymlinks, like the kernel's ELOOP limit.
const maxSymlinks = 40

// ResolveSymlinks returns the file a write to path should replace: the final
// target of a symlink chain, also when that target does not exist yet (a
// dotfiles link before its first write), so the link is kept. A loop is an error.
func ResolveSymlinks(path string) (string, error) {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		return target, nil
	}
	p := path
	for range maxSymlinks {
		link, err := os.Readlink(p)
		if err != nil {
			return p, nil //nolint:nilerr // not a link (or missing): p is the file to write
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(p), link)
		}
		p = link
	}
	return path, fmt.Errorf("too many levels of symbolic links at %s", path)
}
