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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

type launchSecurity struct {
	HostData         []byte `json:"host_data,omitempty"`
	IDBlock          []byte `json:"id_block,omitempty"`
	IDAuth           []byte `json:"id_auth,omitempty"`
	AuthorKeyEnabled bool   `json:"author_key_enabled,omitempty"`
	MRConfigID       []byte `json:"mr_config_id,omitempty"`
	MROwner          []byte `json:"mr_owner,omitempty"`
	MROwnerConfig    []byte `json:"mr_owner_config,omitempty"`

	files                []launchFile
	expectedLaunchDigest *string
}

type launchFile struct {
	flag  string
	size  int64
	path  string
	value *[]byte
}

func (s *launchSecurity) addFlags(cmd *cobra.Command) {
	flags := cmd.Flags()
	s.files = []launchFile{
		{flag: "host-data-file", size: 32, value: &s.HostData},
		{flag: "id-block-file", size: snpIDBlockSize, value: &s.IDBlock},
		{flag: "id-auth-file", size: snpIDAuthSize, value: &s.IDAuth},
		{flag: "mr-config-id-file", size: 48, value: &s.MRConfigID},
		{flag: "mr-owner-file", size: 48, value: &s.MROwner},
		{flag: "mr-owner-config-file", size: 48, value: &s.MROwnerConfig},
	}
	descriptions := map[string]string{
		"host-data-file":       "AMD SEV-SNP HOST_DATA",
		"id-block-file":        "AMD SEV-SNP ID block (requires --id-auth-file)",
		"id-auth-file":         "AMD SEV-SNP ID authentication block (requires --id-block-file)",
		"mr-config-id-file":    "Intel TDX MRCONFIGID",
		"mr-owner-file":        "Intel TDX MROWNER",
		"mr-owner-config-file": "Intel TDX MROWNERCONFIG",
	}
	for i := range s.files {
		file := &s.files[i]
		flags.StringVar(&file.path, file.flag, "", fmt.Sprintf("%s from a raw %d-byte `file`", descriptions[file.flag], file.size))
		_ = cmd.MarkFlagFilename(file.flag)
	}
	flags.BoolVar(&s.AuthorKeyEnabled, "author-key-enabled", false, "Verify the AMD SEV-SNP author key supplied in the ID authentication block")
	flags.Func("expected-launch-digest", "Compare the signed SNP ID block with an independently computed launch digest (96 hex digits, checked locally)", func(value string) error {
		s.expectedLaunchDigest = &value
		return nil
	})
}

func (s *launchSecurity) readFiles(cmd *cobra.Command) error {
	for _, file := range s.files {
		if !cmd.Flags().Changed(file.flag) {
			continue
		}
		data, err := readExactly(file.path, file.size)
		if err != nil {
			return fmt.Errorf("--%s: %w", file.flag, err)
		}
		*file.value = data
	}
	return nil
}

func readExactly(path string, size int64) ([]byte, error) {
	if path == "" {
		return nil, errors.New("a file path is required")
	}
	file, err := os.Open(path) //nolint:gosec // The user supplies the launch file path.
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != size {
		return nil, fmt.Errorf("%s must contain exactly %d raw bytes", path, size)
	}
	return data, nil
}

func (s *launchSecurity) forRequest(cmd *cobra.Command) (*launchSecurity, []string, error) {
	if err := s.readFiles(cmd); err != nil {
		return nil, nil, err
	}
	if (s.IDBlock == nil) != (s.IDAuth == nil) {
		return nil, nil, errors.New("--id-block-file and --id-auth-file must be supplied together")
	}
	if s.AuthorKeyEnabled && s.IDAuth == nil {
		return nil, nil, errors.New("--author-key-enabled requires --id-block-file and --id-auth-file")
	}
	snp := s.HostData != nil || s.IDBlock != nil
	tdx := s.MRConfigID != nil || s.MROwner != nil || s.MROwnerConfig != nil
	if snp && tdx {
		return nil, nil, errors.New("AMD SEV-SNP and Intel TDX launch files cannot be combined")
	}
	if s.expectedLaunchDigest != nil && s.IDBlock == nil {
		return nil, nil, errors.New("--expected-launch-digest requires --id-block-file and --id-auth-file")
	}
	var warnings []string
	if s.IDBlock != nil {
		var err error
		if warnings, err = s.validateSNPIdentity(); err != nil {
			return nil, nil, err
		}
	}
	if !snp && !tdx {
		return nil, warnings, nil
	}
	return s, warnings, nil
}

type createInstanceRequest struct {
	verda.CreateInstanceRequest
	LaunchSecurity *launchSecurity `json:"launch_security,omitempty"`
}

func (r *createInstanceRequest) create(ctx context.Context, client *verda.Client) (*verda.Instance, error) {
	if r.LaunchSecurity == nil {
		return client.Instances.Create(ctx, r.CreateInstanceRequest)
	}
	// Use the raw POST until the pinned SDK supports launch_security.
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if r.LocationCode == "" && r.InstanceGroupID == "" {
		r.LocationCode = verda.LocationFIN03
	}
	if r.SSHKeyIDs == nil && r.InstanceGroupID == "" {
		r.SSHKeyIDs = []string{}
	}
	body, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	req, err := client.NewRequest(ctx, http.MethodPost, "/instances", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}

	// Capture the plain-text ID before Do closes the response body.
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
		var apiErr *verda.APIError
		if errors.As(err, &apiErr) {
			r.LaunchSecurity.redactError(apiErr)
		}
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
	instance, err := client.Instances.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("instance %s was created but could not be read back: %w", id, err)
	}
	return instance, nil
}

func (s *launchSecurity) redactError(err *verda.APIError) {
	var replacements []string
	for _, value := range [][]byte{s.IDAuth, s.IDBlock, s.MRConfigID, s.MROwner, s.MROwnerConfig, s.HostData} {
		if len(value) > 0 {
			replacements = append(replacements, base64.StdEncoding.EncodeToString(value), "<redacted>")
		}
	}
	mask := strings.NewReplacer(replacements...)
	for _, field := range []*string{&err.Code, &err.Message, &err.Details} {
		text := *field
		// The SDK represents structured error details as JSON text, which may contain escaped base64.
		if strings.ContainsRune(text, '\\') && json.Valid([]byte(text)) {
			decoder := json.NewDecoder(strings.NewReader(text))
			decoder.UseNumber()
			var v any
			if decoder.Decode(&v) == nil {
				if normalized, marshalErr := json.Marshal(v); marshalErr == nil {
					text = string(normalized)
				}
			}
		}
		if safe := mask.Replace(text); safe != text {
			*field = safe
		}
	}
}
