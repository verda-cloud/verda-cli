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

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

// pathEnvVars are the variables agent paths are resolved from; keep in sync
// with the Getenv calls that build write paths.
var pathEnvVars = []string{"XDG_CONFIG_HOME", "KIMI_CODE_HOME", "PI_CODING_AGENT_DIR", "CODEX_HOME", "ZDOTDIR"}

// checkOwnership refuses to work in directories another user controls. setup
// and remove follow symlinks and trust the state file, so a process with more
// rights than the directory owner (sudo keeping HOME) could be made to write or
// delete arbitrary files. files are other paths it writes, checked by directory.
func (e *hostEnv) checkOwnership(files ...string) error {
	if e.Euid == nil || e.FileOwner == nil {
		return nil
	}
	euid := e.Euid()
	if euid < 0 { // Windows
		return nil
	}
	roots := []string{e.Home, e.VerdaDir}
	for _, name := range pathEnvVars {
		roots = append(roots, e.Getenv(name))
	}
	for _, f := range files {
		if f != "" {
			roots = append(roots, filepath.Dir(f))
		}
	}
	for _, root := range roots {
		if root == "" {
			continue
		}
		if err := e.checkDirOwner(root, euid); err != nil {
			return err
		}
	}
	return nil
}

func (e *hostEnv) checkDirOwner(root string, euid int) error {
	dir, st, err := nearestExisting(root)
	if err != nil {
		return err
	}
	return e.checkDir(dir, st, euid, false)
}

// checkPaths checks every directory above each path setup or remove writes,
// deletes or restores, and above the file a symlink there points to: each
// must be owned by euid or root and not world-writable, except a sticky one
// (like /tmp) above the nearest existing directory. Races with a concurrent
// owner of these directories are out of scope.
func (e *hostEnv) checkPaths(paths ...string) error {
	if e.Euid == nil || e.FileOwner == nil {
		return nil
	}
	euid := e.Euid()
	if euid < 0 {
		return nil
	}
	for _, p := range paths {
		if p == "" {
			continue
		}
		for _, f := range []string{p, resolveWritePath(p)} {
			if err := e.checkTraversal(filepath.Dir(f), euid); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkTraversal walks dir's nearest existing directory up to /, both as
// written and with symlinks resolved.
func (e *hostEnv) checkTraversal(dir string, euid int) error {
	dir, _, err := nearestExisting(dir)
	if err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	for _, d := range []string{dir, resolved} {
		for nearest := true; ; nearest = false {
			st, err := os.Stat(d)
			if err != nil {
				return err
			}
			if err := e.checkDir(d, st, euid, !nearest); err != nil {
				return err
			}
			parent := filepath.Dir(d)
			if parent == d {
				break
			}
			d = parent
		}
	}
	return nil
}

func (e *hostEnv) checkDir(dir string, st fs.FileInfo, euid int, allowSticky bool) error {
	uid, ok := e.FileOwner(dir, st)
	if !ok {
		return nil
	}
	var msg string
	switch {
	case uid != euid && uid != 0:
		msg = fmt.Sprintf("%s is owned by uid %d, but verda runs as uid %d; run verda as the user who owns it, without sudo", dir, uid, euid)
	case st.Mode().Perm()&0o002 != 0 && (!allowSticky || st.Mode()&fs.ModeSticky == 0):
		msg = fmt.Sprintf("%s is writable by every user; remove that access (chmod o-w %s) or use another directory", dir, dir)
	default:
		return nil
	}
	return &cmdutil.AgentError{
		Code:     "UNSAFE_DIRECTORY",
		Message:  msg,
		Details:  map[string]any{"path": dir, "owner_uid": uid, "euid": euid},
		ExitCode: cmdutil.ExitGeneral,
	}
}

// nearestExisting returns path, or its closest existing parent when setup
// would still have to create it.
func nearestExisting(path string) (string, fs.FileInfo, error) {
	path = filepath.Clean(path)
	for {
		st, err := os.Stat(path)
		if err == nil {
			return path, st, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", nil, err
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", nil, err
		}
		path = parent
	}
}
