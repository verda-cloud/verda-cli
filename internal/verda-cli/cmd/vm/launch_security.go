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

package vm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

// encoding/json encodes each byte slice as standard padded base64.
type launchSecurity struct {
	HostData         []byte `json:"host_data,omitempty"`
	IDBlock          []byte `json:"id_block,omitempty"`
	IDAuth           []byte `json:"id_auth,omitempty"`
	AuthorKeyEnabled bool   `json:"author_key_enabled,omitempty"`
	MRConfigID       []byte `json:"mr_config_id,omitempty"`
	MROwner          []byte `json:"mr_owner,omitempty"`
	MROwnerConfig    []byte `json:"mr_owner_config,omitempty"`

	expectedLaunchDigest *string
}

func (s *launchSecurity) addFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	for _, input := range []struct {
		flag        string
		description string
		size        int64
		value       *[]byte
	}{
		{"host-data-file", "AMD SEV-SNP HOST_DATA", 32, &s.HostData},
		{"id-block-file", "AMD SEV-SNP ID block (requires --id-auth-file)", snpIDBlockSize, &s.IDBlock},
		{"id-auth-file", "AMD SEV-SNP ID authentication block (requires --id-block-file)", snpIDAuthSize, &s.IDAuth},
		{"mr-config-id-file", "Intel TDX MRCONFIGID", 48, &s.MRConfigID},
		{"mr-owner-file", "Intel TDX MROWNER", 48, &s.MROwner},
		{"mr-owner-config-file", "Intel TDX MROWNERCONFIG", 48, &s.MROwnerConfig},
	} {
		flags.Func(input.flag, fmt.Sprintf("%s from a raw %d-byte `file`", input.description, input.size), func(path string) error {
			file, err := os.Open(path) //nolint:gosec // The user supplies the launch file path.
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			data, err := io.ReadAll(io.LimitReader(file, input.size+1))
			if err != nil {
				return err
			}
			if int64(len(data)) != input.size {
				return fmt.Errorf("%s must contain exactly %d raw bytes", path, input.size)
			}
			*input.value = data
			return nil
		})
		_ = cmd.MarkFlagFilename(input.flag)
	}
	flags.BoolVar(&s.AuthorKeyEnabled, "author-key-enabled", false, "Verify the AMD SEV-SNP author key supplied in the ID authentication block")
	flags.Func("expected-launch-digest", "Compare the signed SNP ID block with an independently computed launch digest (96 hex digits, checked locally)", func(value string) error {
		s.expectedLaunchDigest = &value
		return nil
	})
}

func (s *launchSecurity) forRequest() (*launchSecurity, error) {
	if (s.IDBlock == nil) != (s.IDAuth == nil) {
		return nil, errors.New("--id-block-file and --id-auth-file must be supplied together")
	}
	if s.AuthorKeyEnabled && s.IDAuth == nil {
		return nil, errors.New("--author-key-enabled requires --id-block-file and --id-auth-file")
	}
	snp := s.HostData != nil || s.IDBlock != nil
	tdx := s.MRConfigID != nil || s.MROwner != nil || s.MROwnerConfig != nil
	if snp && tdx {
		return nil, errors.New("AMD SEV-SNP and Intel TDX launch files cannot be combined")
	}
	if s.expectedLaunchDigest != nil && s.IDBlock == nil {
		return nil, errors.New("--expected-launch-digest requires --id-block-file and --id-auth-file")
	}
	if s.IDBlock != nil {
		if err := s.validateSNPIdentity(); err != nil {
			return nil, err
		}
	}
	if !snp && !tdx {
		return nil, nil
	}
	return s, nil
}

type createInstanceRequest struct {
	verda.CreateInstanceRequest
	LaunchSecurity *launchSecurity `json:"launch_security,omitempty"`
}

func (r *createInstanceRequest) create(ctx context.Context, client *verda.Client) (*verda.Instance, error) {
	if r.LaunchSecurity == nil {
		return client.Instances.Create(ctx, r.CreateInstanceRequest)
	}
	// SDK v1.10's typed Create omits launch_security. Post the extended body through the same authenticated client.
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	req, err := client.NewRequest(ctx, http.MethodPost, "/instances", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	// Do normally decodes JSON and closes the body. Capture Nest's plain-text ID in middleware scoped to this POST.
	scoped := *client
	scoped.Middleware = verda.NewMiddleware(client.Middleware.Snapshot())
	var response []byte
	scoped.AddResponseMiddleware(func(next verda.ResponseHandler) verda.ResponseHandler {
		return func(res *verda.ResponseContext) error {
			response = bytes.TrimSpace(res.Body)
			return next(res)
		}
	})
	if _, err := scoped.Do(req, nil); err != nil {
		return nil, err
	}
	if len(response) == 0 {
		return nil, errors.New("VM create returned an empty response")
	}
	if response[0] == '{' {
		var instance verda.Instance
		if err := json.Unmarshal(response, &instance); err != nil {
			return nil, err
		}
		return &instance, nil
	}
	id := string(response)
	if response[0] == '"' {
		if err := json.Unmarshal(response, &id); err != nil {
			return nil, err
		}
	}
	return client.Instances.GetByID(ctx, id)
}
