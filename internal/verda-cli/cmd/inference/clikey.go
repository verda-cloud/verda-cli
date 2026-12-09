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
	"context"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// cliKeyResult is the verda CLI's own inference key (verda_inference_api_key in the profile).
type cliKeyResult struct {
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
	Label  string `json:"label,omitempty"`
	KeyID  string `json:"key_id,omitempty"`
	File   string `json:"file"`
}

func cliKeyLabel(host string) string {
	label := "verda-cli (" + host + ")"
	for utf8.RuneCountInString(label) > maxKeyLabel {
		r := []rune(host)
		host = string(r[:len(r)-1])
		label = "verda-cli (" + host + ")"
	}
	return label
}

func (r *setupRun) credentialsFile() string {
	if a := r.f.Options().AuthOptions; a != nil {
		return a.CredentialsFile
	}
	return ""
}

// planCLIKey: keep a stored key the API still lists; otherwise create one.
// Runs after buildPlans, which loaded the project's key ids.
func (r *setupRun) planCLIKey() {
	path := r.credentialsFile()
	if path == "" {
		return
	}
	res := &cliKeyResult{Action: keyActionCreate, Label: cliKeyLabel(r.env.hostname()), File: path}
	creds, err := clioptions.LoadSharedCredentialsForProfile(path, r.profile)
	if err == nil && creds.InferenceAPIKey != "" {
		switch {
		case creds.InferenceAPIKeyID == "" || r.keyIDs[creds.InferenceAPIKeyID]:
			res.Action, res.Label, res.KeyID = keyActionReuse, "", creds.InferenceAPIKeyID
		default:
			res.Action, res.Reason = keyActionReplace, "the stored key no longer exists"
		}
	}
	r.cliKey = res
}

func (r *setupRun) applyCLIKey(ctx context.Context) error {
	k := r.cliKey
	if k == nil || k.Action == keyActionReuse {
		return nil
	}
	req := verda.CreateInferenceAPIKeyRequest{Label: k.Label}
	cmdutil.DebugJSON(r.io.ErrOut, r.f.Debug(), "Create API key:", req)
	created, err := callAPI(ctx, r.f, "Creating the verda CLI inference key...", func(ctx context.Context) (*verda.CreatedInferenceAPIKey, error) {
		return r.client.Inference.CreateAPIKey(ctx, req)
	})
	if err != nil {
		return fmt.Errorf("creating the verda CLI inference key: %w", err)
	}
	if err := clioptions.WriteInferenceKeyToProfile(k.File, r.profile, created.Key, created.ID); err != nil {
		return errors.Join(fmt.Errorf("storing the verda CLI inference key: %w", err), r.deleteKey(ctx, created.ID))
	}
	k.KeyID, k.Label = created.ID, created.Label
	return nil
}

func cliKeyPlanLine(env *hostEnv, profile string, k *cliKeyResult) string {
	where := env.tildePath(k.File) + " [" + profile + "]"
	switch k.Action {
	case keyActionReuse:
		return "keep the inference key in " + where
	case keyActionReplace:
		return fmt.Sprintf("create inference key %q in %s (%s)", k.Label, where, k.Reason)
	}
	return fmt.Sprintf("create inference key %q in %s", k.Label, where)
}
