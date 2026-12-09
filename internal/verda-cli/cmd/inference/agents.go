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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

const (
	agentOpenCode   = "opencode"
	agentKimi       = "kimi"
	agentCodex      = "codex"
	agentClaudeCode = "claude-code"

	providerID = "verda"

	actionCreate    = "create"
	actionUpdate    = "update"
	actionDelete    = "delete"
	actionRestore   = "restore"
	actionUnchanged = "unchanged"
)

// fileChange is one file setup/remove would write; Old/Exists describe the
// file before the change so dry-run and backups need no second read.
type fileChange struct {
	Path   string
	Kind   string
	Old    []byte
	Exists bool
	New    []byte
	Delete bool
	// RestoreFrom: on delete, put this backup back instead.
	RestoreFrom string
	Mode        fs.FileMode
	// Secret files are always 0600, even when they already exist.
	Secret  bool
	Created bool
}

func (c *fileChange) action() string {
	switch {
	case c.Delete && c.RestoreFrom != "":
		return actionRestore
	case c.Delete && !c.Exists:
		return actionUnchanged
	case c.Delete:
		return actionDelete
	case !c.Exists:
		return actionCreate
	case bytes.Equal(c.Old, c.New):
		return actionUnchanged
	}
	return actionUpdate
}

type agentContext struct {
	ctx     context.Context
	env     *hostEnv
	baseURL string
	models  []verda.InferenceModel
	key     string
	prev    *agentRecord
	warn    func(string)
	// openCodeV2 is set by writeOpenCode for the start hints.
	openCodeV2 bool
}

func (c *agentContext) openAIBaseURL() string { return c.baseURL + "/v1" }

// primaryModel: agents that take a single model use the first selected one.
func (c *agentContext) primaryModel() *verda.InferenceModel { return &c.models[0] }

func (c *agentContext) created(path string, exists bool) bool {
	if !exists {
		return true
	}
	if rec := c.prev.file(path); rec != nil {
		return rec.Created
	}
	return false
}

type agentDef struct {
	Name    string
	Display string
	Binary  string
	Aliases []string
	// Experimental agents need /v1/responses (Global Router).
	Experimental bool
	// KeyInFile: the key lives in ~/.verda/agents/<name>.key; else inline in a config.
	KeyInFile bool

	// ready reports why the agent cannot be set up on this machine yet; nil = ready.
	ready func(env *hostEnv) error
	// detect finds an install without Binary on PATH (e.g. a desktop app); it returns a note or "".
	detect func(env *hostEnv) string
	write  func(c *agentContext) ([]fileChange, error)
	// unpatch strips our entries from the agent's patched config at path; nil when setup patches none.
	unpatch    func(c *agentContext, path string) ([]fileChange, error)
	inlineKey  func(c *agentContext) (string, error)
	startHints func(c *agentContext) []string
	alias      func(c *agentContext) (string, error)
}

var agentDefs = []*agentDef{
	{
		Name: agentClaudeCode, Display: "Claude Code", Binary: "claude", Aliases: []string{"claude"},
		write: writeClaudeCode, inlineKey: claudeCodeKey, startHints: claudeCodeHints,
	},
	{
		Name: agentOpenCode, Display: "OpenCode", Binary: "opencode", KeyInFile: true,
		write: writeOpenCode, unpatch: cleanOpenCode, startHints: openCodeHints,
	},
	{
		Name: agentPi, Display: "pi", Binary: "pi", KeyInFile: true,
		write: writePi, unpatch: cleanPi, startHints: piHints,
	},
	{
		Name: agentKimi, Display: "Kimi Code", Binary: "kimi",
		ready: kimiReady, detect: kimiDesktopDetect, write: writeKimi, unpatch: cleanKimi, inlineKey: kimiKey, startHints: kimiHints,
	},
	{
		Name: agentCodex, Display: "Codex", Binary: "codex", Experimental: true, KeyInFile: true,
		write: writeCodex, unpatch: cleanCodex, startHints: codexHints, alias: codexAlias,
	},
}

// found reports how the agent is installed on this machine: "installed", a detect note, or "".
func (d *agentDef) found(env *hostEnv) string {
	if env.installed(d.Binary) {
		return "installed"
	}
	if d.detect != nil {
		return d.detect(env)
	}
	return ""
}

func lookupAgent(name string) *agentDef {
	for _, d := range agentDefs {
		if d.Name == name || slices.Contains(d.Aliases, name) {
			return d
		}
	}
	return nil
}

func agentNames(experimental bool) []string {
	var names []string
	for _, d := range agentDefs {
		if !d.Experimental || experimental {
			names = append(names, d.Name)
		}
	}
	return names
}

// readKey recovers the plaintext key a previous setup stored for this agent.
func (d *agentDef) readKey(c *agentContext) (string, error) {
	if d.KeyInFile {
		data, exists, err := readFileIfExists(c.env.keyFile(d.Name))
		if err != nil || !exists {
			return "", errors.Join(err, errors.New("key file missing"))
		}
		return strings.TrimSpace(string(data)), nil
	}
	return d.inlineKey(c)
}

// changes is every file setup writes for this agent, key file included.
func (d *agentDef) changes(c *agentContext) ([]fileChange, error) {
	var out []fileChange
	if d.KeyInFile {
		kc, err := ownedChange(c, c.env.keyFile(d.Name), []byte(c.key))
		if err != nil {
			return nil, err
		}
		out = append(out, kc)
	}
	rest, err := d.write(c)
	if err != nil {
		return nil, err
	}
	return append(out, rest...), nil
}

// cleanChanges undoes setup from its record (c.prev) alone: the recorded
// paths, wherever the environment points now, and no file setup did not
// write, so a verda entry the user wrote is never stripped as ours.
func (d *agentDef) cleanChanges(c *agentContext) ([]fileChange, error) {
	if c.prev == nil {
		return nil, nil
	}
	out := make([]fileChange, 0, len(c.prev.Files))
	for _, fr := range c.prev.Files {
		switch {
		case fr.Kind == fileKindOwned:
			ch, err := deleteOwnedChange(c, fr.Path)
			if err != nil {
				return nil, err
			}
			out = append(out, ch)
		case fr.Kind == fileKindPatched && d.unpatch != nil:
			chs, err := d.unpatch(c, fr.Path)
			if err != nil {
				return nil, err
			}
			out = append(out, chs...)
		default:
			return nil, fmt.Errorf("%s: unexpected %q file in the state file", fr.Path, fr.Kind)
		}
	}
	return out, nil
}

func ownedChange(c *agentContext, path string, content []byte) (fileChange, error) {
	old, exists, err := readFileIfExists(path)
	if err != nil {
		return fileChange{}, err
	}
	return fileChange{
		Path: path, Kind: fileKindOwned, Old: old, Exists: exists, New: content,
		Mode: 0o600, Secret: true, Created: c.created(path, exists),
	}, nil
}

// warnReplaced: setup is about to overwrite a verda entry it did not write.
func (c *agentContext) warnReplaced(agent, entry, path string, exists bool) {
	if !exists || c.prev.file(path) != nil || c.warn == nil {
		return
	}
	c.warn(fmt.Sprintf("%s: replacing the existing %s entry in %s; the original is kept in %s and `verda inference remove %s` puts it back",
		agent, entry, c.env.tildePath(path), c.env.tildePath(resolveWritePath(path)+backupSuffix), agent))
}

// cleanPatched strips our entries from a file setup patched. When the rest of
// the file is unchanged since setup, the backup goes back verbatim instead,
// which also restores any verda entry of the user's that setup replaced.
func cleanPatched(c *agentContext, path string, strip func([]byte) ([]byte, error), empty func([]byte) bool) ([]fileChange, error) {
	old, exists, err := readFileIfExists(path)
	if err != nil || !exists {
		return nil, err
	}
	out, err := strip(old)
	if err != nil {
		return nil, err
	}
	ch := fileChange{Path: path, Kind: fileKindPatched, Old: old, Exists: true, New: out, Mode: 0o600}
	if rec := c.prev.file(path); rec != nil && rec.Backup != "" {
		bak, ok, _ := readFileIfExists(rec.Backup)
		if ok {
			stripped, err := strip(bak)
			switch {
			case err != nil:
			case bytes.Equal(stripped, out):
				ch.Delete, ch.RestoreFrom = true, rec.Backup
				return []fileChange{ch}, nil
			case !bytes.Equal(stripped, bak) && c.warn != nil:
				c.warn(fmt.Sprintf("%s changed since setup, so only the verda entries were removed; the verda entries it had before setup are in %s",
					c.env.tildePath(path), c.env.tildePath(rec.Backup)))
			}
		}
	}
	if c.created(path, true) && empty(out) {
		ch.Delete = true
	}
	return []fileChange{ch}, nil
}

func deleteOwnedChange(c *agentContext, path string) (fileChange, error) {
	old, exists, err := readFileIfExists(path)
	if err != nil {
		return fileChange{}, err
	}
	ch := fileChange{Path: path, Kind: fileKindOwned, Old: old, Exists: exists, Delete: true}
	if rec := c.prev.file(path); rec != nil && rec.Backup != "" {
		ch.RestoreFrom = rec.Backup
	}
	return ch, nil
}

// applyChanges writes changes in order; a pre-existing file is backed up the
// first time verda modifies it. On error the caller rolls back with the
// returned undo, which covers every file touched so far.
func applyChanges(changes []fileChange, prev *agentRecord) ([]fileRecord, fileUndo, error) {
	recs := make([]fileRecord, 0, len(changes))
	var undo fileUndo
	for i := range changes {
		c := &changes[i]
		if c.Delete {
			if err := applyDelete(c, &undo); err != nil {
				return recs, undo, err
			}
			continue
		}
		rec := fileRecord{Path: c.Path, Kind: c.Kind, Created: c.Created}
		prevRec := prev.file(c.Path)
		if prevRec != nil {
			rec.Backup = prevRec.Backup
		}
		if err := applyWrite(c, prevRec, &rec, &undo); err != nil {
			return recs, undo, err
		}
		recs = append(recs, rec)
	}
	return recs, undo, nil
}

func applyWrite(c *fileChange, prevRec, rec *fileRecord, undo *fileUndo) error {
	if c.action() == actionUnchanged {
		if c.Secret {
			return ensureMode(c.Path, 0o600)
		}
		return nil
	}
	if c.Exists && prevRec == nil && !c.Created {
		err := undo.change(resolveWritePath(c.Path)+backupSuffix, func() (err error) {
			rec.Backup, err = backupOnce(c.Path, c.Old)
			return err
		})
		if err != nil {
			return err
		}
	}
	return undo.change(c.Path, func() error { return writeFileAtomic(c.Path, c.New, c.Mode, c.Secret) })
}

func applyDelete(c *fileChange, undo *fileUndo) error {
	if c.RestoreFrom == "" {
		return undo.change(c.Path, func() error { return removeFileIfExists(c.Path) })
	}
	data, exists, err := readFileIfExists(c.RestoreFrom)
	if err != nil {
		return err
	}
	if !exists {
		return undo.change(c.Path, func() error { return removeFileIfExists(c.Path) })
	}
	mode := fs.FileMode(0o600)
	if st, err := os.Stat(c.RestoreFrom); err == nil {
		mode = st.Mode().Perm()
	}
	if err := undo.change(c.Path, func() error { return writeFileAtomic(c.Path, data, mode, true) }); err != nil {
		return err
	}
	return undo.change(c.RestoreFrom, func() error { return removeFileIfExists(c.RestoreFrom) })
}

// shellPath quotes path for use inside a single-quoted alias.
func shellPath(env *hostEnv, path string) (string, error) {
	if strings.ContainsAny(path, "'\"$`\\\n") {
		return "", fmt.Errorf("cannot build a shell alias for path %q: it contains shell metacharacters", path)
	}
	if rel, err := filepath.Rel(env.Home, path); err == nil && !strings.HasPrefix(rel, "..") {
		return `"$HOME/` + filepath.ToSlash(rel) + `"`, nil
	}
	return `"` + path + `"`, nil
}

func modelCodes(models []verda.InferenceModel) []string {
	codes := make([]string, len(models))
	for i := range models {
		codes[i] = models[i].Code
	}
	return codes
}
