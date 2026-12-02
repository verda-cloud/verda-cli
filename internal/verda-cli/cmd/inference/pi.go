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
	"path/filepath"
)

const (
	agentPi = "pi"

	piSchema   = "https://pi.dev/schemas/models.schema.json"
	piSkeleton = "{\n  \"$schema\": \"" + piSchema + "\"\n}\n"
)

var piProviderPath = []string{"providers", providerID}

type piModel struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow *int64 `json:"contextWindow,omitempty"`
	MaxTokens     *int64 `json:"maxTokens,omitempty"`
}

type piProvider struct {
	Name    string    `json:"name"`
	BaseURL string    `json:"baseUrl"`
	API     string    `json:"api"`
	APIKey  string    `json:"apiKey"`
	Models  []piModel `json:"models"`
}

func piAgentDir(env *hostEnv) string {
	if dir := env.Getenv("PI_CODING_AGENT_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(env.Home, ".pi", "agent")
}

func piModelsPath(env *hostEnv) string { return filepath.Join(piAgentDir(env), "models.json") }

// writePi adds providers.verda to models.json; pi runs the "!" apiKey through
// the shell on each request, so the key stays in our own 0600 file.
func writePi(c *agentContext) ([]fileChange, error) {
	keyPath, err := shellPath(c.env, c.env.keyFile(agentPi))
	if err != nil {
		return nil, err
	}
	path := piModelsPath(c.env)
	old, exists, err := readFileIfExists(path)
	if err != nil {
		return nil, err
	}
	src := old
	if !exists {
		src = []byte(piSkeleton)
	}
	doc, err := parseJSONC(path, src)
	if err != nil {
		return nil, err
	}
	p := piProvider{Name: "Verda", BaseURL: c.openAIBaseURL(), API: "openai-completions", APIKey: "!cat " + keyPath}
	for i := range c.models {
		m := &c.models[i]
		p.Models = append(p.Models, piModel{ID: m.EndpointModel, Name: m.Name, ContextWindow: m.ContextLength, MaxTokens: m.MaxOutputLength})
	}
	if err := setJSONCPath(doc, piProviderPath, p); err != nil {
		return nil, err
	}
	return []fileChange{{
		Path: path, Kind: fileKindPatched, Old: old, Exists: exists, New: doc.Pack(),
		Mode: 0o600, Created: c.created(path, exists),
	}}, nil
}

func cleanPi(c *agentContext) ([]fileChange, error) {
	path := piModelsPath(c.env)
	old, exists, err := readFileIfExists(path)
	if err != nil || !exists {
		return nil, err
	}
	doc, err := parseJSONC(path, old)
	if err != nil {
		return nil, err
	}
	removeJSONCPath(doc, piProviderPath)
	out := doc.Pack()
	ch := fileChange{Path: path, Kind: fileKindPatched, Old: old, Exists: true, New: out, Mode: 0o600}
	if c.created(path, true) && string(out) == piSkeleton {
		ch.Delete = true
	}
	return []fileChange{ch}, nil
}

func piHints(c *agentContext) []string {
	m := c.primaryModel()
	return []string{
		"pi --provider " + providerID + " --model " + m.EndpointModel,
		"pi, then /model and pick a Verda model",
	}
}
