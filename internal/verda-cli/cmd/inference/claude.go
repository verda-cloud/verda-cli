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
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const claudeWrapperName = "claude-verda"

func claudeCodeSettingsPath(env *hostEnv) string {
	return filepath.Join(env.agentsDir(), agentClaudeCode+".json")
}

// claudeWrapperDir is where Claude Code's native installer puts `claude`, so it
// is usually on PATH already.
func claudeWrapperDir(env *hostEnv) string { return filepath.Join(env.Home, ".local", "bin") }

func claudeWrapperPath(env *hostEnv) string {
	return filepath.Join(claudeWrapperDir(env), claudeWrapperName)
}

func onPath(env *hostEnv, dir string) bool {
	return slices.ContainsFunc(filepath.SplitList(env.Getenv("PATH")), func(p string) bool {
		return filepath.Clean(p) == filepath.Clean(dir)
	})
}

type claudeCodeSettings struct {
	Env         map[string]string      `json:"env"`
	Permissions *claudeCodePermissions `json:"permissions,omitempty"`
}

// claudeManualMode: from 2027-02-16 auto mode needs Anthropic's server-side check, which no Verda model gives.
const claudeManualMode = "default"

type claudeCodePermissions struct {
	DefaultMode string `json:"defaultMode"`
}

// writeClaudeCode: a --settings file of our own plus a claude-verda wrapper;
// ~/.claude/settings.json is never touched.
func writeClaudeCode(c *agentContext) ([]fileChange, error) {
	model := c.primaryModel().EndpointModel
	s := claudeCodeSettings{Env: map[string]string{
		"ANTHROPIC_BASE_URL":                     c.baseURL,
		"ANTHROPIC_AUTH_TOKEN":                   c.key,
		"ANTHROPIC_MODEL":                        model,
		"ANTHROPIC_DEFAULT_OPUS_MODEL":           model,
		"ANTHROPIC_DEFAULT_SONNET_MODEL":         model,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":          model,
		"CLAUDE_CODE_SUBAGENT_MODEL":             model,
		"CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS": "1",
	}, Permissions: &claudeCodePermissions{DefaultMode: claudeManualMode}}
	// Claude Code does not know Verda model ids; without these it assumes a 1M window and warns on every start.
	if m := c.primaryModel(); m.ContextLength != nil {
		s.Env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.FormatInt(*m.ContextLength, 10)
	}
	if m := c.primaryModel(); m.MaxOutputLength != nil {
		s.Env["CLAUDE_CODE_MAX_OUTPUT_TOKENS"] = strconv.FormatInt(*m.MaxOutputLength, 10)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	settings, err := ownedChange(c, claudeCodeSettingsPath(c.env), append(data, '\n'))
	if err != nil {
		return nil, err
	}
	script, err := claudeWrapperScript(c.env)
	if err != nil {
		return nil, err
	}
	wrapper, err := ownedChange(c, claudeWrapperPath(c.env), []byte(script))
	if err != nil {
		return nil, err
	}
	wrapper.Mode = 0o755
	if !onPath(c.env, claudeWrapperDir(c.env)) && c.warn != nil {
		c.warn(c.env.tildePath(claudeWrapperDir(c.env)) + " is not on PATH; add it to start " + claudeWrapperName + " by name")
	}
	return []fileChange{settings, wrapper}, nil
}

func claudeWrapperScript(env *hostEnv) (string, error) {
	settings, err := shellPath(env, claudeCodeSettingsPath(env))
	if err != nil {
		return "", err
	}
	return strings.Join([]string{
		"#!/bin/sh",
		"# Managed by `verda inference setup`; removed by `verda inference remove claude-code`.",
		"# Runs Claude Code on Verda models; your own ~/.claude settings stay as they are.",
		`exec claude --settings ` + settings + ` "$@"`,
		"",
	}, "\n"), nil
}

func claudeCodeKey(c *agentContext) (string, error) {
	data, exists, err := readFileIfExists(claudeCodeSettingsPath(c.env))
	if err != nil || !exists {
		return "", errors.Join(err, errors.New("claude code settings missing"))
	}
	var s claudeCodeSettings
	if err := json.Unmarshal(data, &s); err != nil {
		return "", err
	}
	if s.Env["ANTHROPIC_AUTH_TOKEN"] == "" {
		return "", errors.New("ANTHROPIC_AUTH_TOKEN missing")
	}
	return s.Env["ANTHROPIC_AUTH_TOKEN"], nil
}

func claudeCodeHints(_ *agentContext) []string {
	return []string{claudeWrapperName, claudeWrapperName + ` -p "hello"`}
}
