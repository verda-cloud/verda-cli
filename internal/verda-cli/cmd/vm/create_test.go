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
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

// The raw SNP fixtures contain OpenSSL-backed P-384 signatures over the ID block and its encoded ID key.
func readSNPFixture(t *testing.T, field string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "snp_"+field+".bin")) //nolint:gosec // The fixture path is fixed.
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkCreateBody(t *testing.T, body io.Reader, instanceType string, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.NewDecoder(body).Decode(&got); err != nil {
		t.Error(err)
	}
	if got["instance_type"] != instanceType || got["hostname"] != "cc-test" || got["location_code"] != verda.LocationFIN03 {
		t.Errorf("ordinary create fields or location default missing: %v", got)
	}
	security, present := got["launch_security"]
	if present != (len(want) > 0) || (present && !reflect.DeepEqual(security, want)) {
		t.Error("launch_security does not match the expected file contents and flags")
	}
}

func signedSNPIdentity(t *testing.T, policy uint64) (block, auth []byte) {
	t.Helper()
	block = make([]byte, snpIDBlockSize)
	binary.LittleEndian.PutUint64(block[0x58:], policy)
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha512.Sum384(block)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	auth = make([]byte, snpIDAuthSize)
	binary.LittleEndian.PutUint32(auth[:4], 1) // ECDSA P-384 with SHA-384
	putSNPInteger(auth[0x40:], r)
	putSNPInteger(auth[0x40+72:], s)
	binary.LittleEndian.PutUint32(auth[0x240:], 2) // curve P-384
	putSNPInteger(auth[0x244:], key.X)
	putSNPInteger(auth[0x244+72:], key.Y)
	return block, auth
}

func putSNPInteger(dst []byte, v *big.Int) {
	b := v.Bytes()
	slices.Reverse(b)
	copy(dst[:72], b)
}

func TestCreateLaunchSecurityWire(t *testing.T) {
	t.Parallel()

	type inputFile struct {
		flag, key string
		data      []byte
	}
	for _, tc := range []struct {
		name, instanceType string
		files              []inputFile
		authorKey          bool
	}{
		{"SNP", "8B300.240V.CC", []inputFile{
			{"--host-data-file", "host_data", bytes.Repeat([]byte{1}, 32)},
			{"--id-block-file", "id_block", readSNPFixture(t, "id_block")},
			{"--id-auth-file", "id_auth", readSNPFixture(t, "id_auth")},
		}, true},
		{"TDX", "8B200.240V.CC.INTEL", []inputFile{
			{"--mr-config-id-file", "mr_config_id", bytes.Repeat([]byte{1}, 48)},
			{"--mr-owner-file", "mr_owner", bytes.Repeat([]byte{2}, 48)},
			{"--mr-owner-config-file", "mr_owner_config", bytes.Repeat([]byte{3}, 48)},
		}, false},
		{"ordinary", "1V100.6V", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := []string{"--instance-type", tc.instanceType, "--kind", "gpu", "--hostname", "cc-test", "--os", "ubuntu-24.04", "--wait=false", "--location="}
			want := make(map[string]any)
			for _, file := range tc.files {
				path := filepath.Join(t.TempDir(), file.key+".bin")
				if err := os.WriteFile(path, file.data, 0o600); err != nil {
					t.Fatal(err)
				}
				args = append(args, file.flag, path)
				want[file.key] = base64.StdEncoding.EncodeToString(file.data)
			}
			if tc.authorKey {
				digest := sha512.Sum384([]byte("Verda CLI SNP test guest"))
				args = append(args, "--author-key-enabled", "--expected-launch-digest", strings.ToUpper(hex.EncodeToString(digest[:])))
				want["author_key_enabled"] = true
			}

			mux := baseMux()
			var creates atomic.Int32
			mux.HandleFunc("POST /instances", func(w http.ResponseWriter, r *http.Request) {
				creates.Add(1)
				if r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("bearer token missing")
				}
				checkCreateBody(t, r.Body, tc.instanceType, want)
				if tc.authorKey {
					w.WriteHeader(http.StatusAccepted)
					_, _ = io.WriteString(w, "cc-id")
					return
				}
				_, _ = io.WriteString(w, `{"id":"cc-id","hostname":"cc-test"}`)
			})
			mux.HandleFunc("GET /instances/cc-id", func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"id":"cc-id","hostname":"cc-test","status":"running"}`)
			})
			h := newTestHarness(t, mux)
			cmd := NewCmdCreate(launchTestFactory(h), h.IOStreams)
			if tc.authorKey {
				args = append(args, "--wait=true")
			}
			cmd.SetArgs(args)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var result verda.Instance
			if err := json.Unmarshal(h.Stdout.Bytes(), &result); err != nil || result.ID != "cc-id" || creates.Load() != 1 {
				t.Fatalf("expected one successful create, got %s (err %v)", h.Stdout, err)
			}
			log := h.Stderr.String()
			if strings.Count(h.Stdout.String()+log, result.ID) != 1 || strings.Count(log, `"instance_type"`) != 1 || strings.Count(log, "HTTP POST /instances ") != 1 {
				t.Fatalf("expected one result ID, one request payload and one create POST trace, got %s", log)
			}
			for _, file := range tc.files {
				if strings.Contains(h.Stderr.String(), want[file.key].(string)) {
					t.Errorf("debug output contains %s", file.flag)
				}
			}
		})
	}
}

func TestCreateRejectsInvalidLaunchFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name string, size int) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	host, block, auth, owner := write("host", 32), write("block", 96), write("auth", 4096), write("owner", 48)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"short", []string{"--mr-config-id-file", host}, host + " must contain exactly 48 raw bytes"},
		{"long", []string{"--host-data-file", owner}, "32 raw bytes"},
		{"unreadable", []string{"--host-data-file", filepath.Join(dir, "absent")}, "absent"},
		{"empty path", []string{"--host-data-file="}, "--host-data-file"},
		{"block only", []string{"--id-block-file", block}, "supplied together"},
		{"auth only", []string{"--id-auth-file", auth}, "supplied together"},
		{"author only", []string{"--author-key-enabled"}, "requires --id-block-file"},
		{"mixed", []string{"--host-data-file", host, "--mr-owner-file", owner}, "cannot be combined"},
		{"digest without block", []string{"--expected-launch-digest", strings.Repeat("00", 48)}, "requires --id-block-file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := baseMux()
			mux.HandleFunc("POST /instances", func(http.ResponseWriter, *http.Request) { t.Error("invalid request reached the API") })
			h := newTestHarness(t, mux)
			cmd := NewCmdCreate(h.Factory, h.IOStreams)
			cmd.SetArgs(append([]string{"--instance-type", "8B300.240V.CC", "--kind", "gpu", "--hostname", "cc-test", "--os", "ubuntu-24.04"}, tc.args...))
			err := cmd.Execute()
			var usage *cmdutil.UsageError
			if !errors.As(err, &usage) || !strings.Contains(usage.Message(), tc.want) {
				t.Fatalf("expected a usage error containing %q, got %v", tc.want, err)
			}
			if strings.Count(usage.Message(), dir) > 1 {
				t.Errorf("file path printed more than once: %s", usage.Message())
			}
			if classified := cmdutil.ClassifyError(err); classified.Code != "VALIDATION_ERROR" || classified.ExitCode != cmdutil.ExitBadArgs {
				t.Fatalf("unexpected agent error %+v", classified)
			}
		})
	}
}

func launchTestFactory(h *testHarness) cmdutil.Factory {
	opts := clioptions.NewOptions()
	opts.Debug, opts.Agent, opts.Output, opts.Server = true, true, "json", h.Server.URL
	opts.AuthOptions = &clioptions.AuthOptions{ClientID: "id", ClientSecret: "test", BearerToken: "test-token"}
	return cmdutil.NewFactory(opts, h.IOStreams)
}

func TestConfidentialCreateRedactsEchoInBothDebugLogs(t *testing.T) {
	t.Setenv("VERDA_DEBUG", "true")
	host := bytes.Repeat([]byte{0xff}, 32)
	encoded := base64.StdEncoding.EncodeToString(host)
	mux := baseMux()
	mux.HandleFunc("POST /instances", func(w http.ResponseWriter, r *http.Request) {
		checkCreateBody(t, r.Body, "8B300.240V.CC", map[string]any{"host_data": encoded})
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Error("missing authorization")
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"code":"invalid_launch","message":"invalid input: %s","details":["%s"]}`, encoded, strings.ReplaceAll(encoded, "/", `\/`))
	})
	h := newTestHarness(t, mux)
	client, err := launchTestFactory(h).InstanceCreateClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, quiet := client.Logger.(*verda.NoOpLogger); !quiet {
		t.Fatal("SDK logging also enabled for a CLI-managed launch")
	}
	req := createInstanceRequest{
		CreateInstanceRequest: verda.CreateInstanceRequest{InstanceType: "8B300.240V.CC", Image: "ubuntu-24.04", Hostname: "cc-test"},
		LaunchSecurity:        &launchSecurity{HostData: host},
	}
	_, err = req.create(t.Context(), client)
	var apiErr *verda.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest || apiErr.Code != "invalid_launch" ||
		apiErr.Message != "invalid input: <redacted>" || apiErr.Details != `["<redacted>"]` {
		t.Fatalf("lost create diagnostic: %v", err)
	}
	log := h.Stderr.String()
	if strings.Contains(err.Error()+log, encoded) || strings.Count(log, "HTTP POST /instances 400 Bad Request") != 1 || strings.Contains(log, "invalid input") {
		t.Fatal("expected logs and returned error to hide the launch input and retain the HTTP status")
	}
}

func TestCreateReportsIDWhenReadBackFails(t *testing.T) {
	t.Parallel()
	host := filepath.Join(t.TempDir(), "host")
	if err := os.WriteFile(host, make([]byte, 32), 0o600); err != nil {
		t.Fatal(err)
	}
	mux := baseMux()
	mux.HandleFunc("POST /instances", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "cc-id")
	})
	mux.HandleFunc("GET /instances/cc-id", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	})
	h := newTestHarness(t, mux)
	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	cmd.SetArgs([]string{"--instance-type", "8B300.240V.CC", "--kind", "gpu", "--hostname", "cc-test", "--os", "ubuntu-24.04", "--wait=false", "--host-data-file", host})
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "instance cc-id was created") {
		t.Fatalf("expected the error to carry the new instance ID, got %v", err)
	}
}

func TestCreateSNPIdentityChecks(t *testing.T) {
	t.Parallel()
	const badSignature = "ID block signature is invalid"
	const badAuthor = "author signature on the ID key is invalid"
	for _, tc := range []struct {
		name, changeFile string
		offset           uint64
		flags            []string
		wantError        string
		wantWarning      string
	}{
		{"signed ID block without reference", "", 0, nil, "", ""},
		{"different policy", "signed", 0x30001, nil, "", "guest policy 0x30001; Verda currently launches SEV-SNP guests with policy 0x30000"},
		{"changed block contents", "id_block", 0x30, nil, badSignature, ""},
		{"changed ID signature", "id_auth", 0x40, nil, badSignature, ""},
		{"wrong ID key algorithm", "id_auth", 0, nil, badSignature, ""},
		{"wrong ID curve", "id_auth", 0x240, nil, badSignature, ""},
		{"out of range ID coordinate", "id_auth", 0x244 + 48, nil, badSignature, ""},
		{"changed author signature", "id_auth", 0x680, []string{"--author-key-enabled"}, badAuthor, ""},
		{"author signature unused", "id_auth", 0x680, nil, "", ""},
		{"different reference digest", "", 0, []string{"--expected-launch-digest", strings.Repeat("ff", 48)}, "differs from --expected-launch-digest", ""},
		{"non-hex digest", "", 0, []string{"--expected-launch-digest", strings.Repeat("gg", 48)}, "96 hexadecimal digits", ""},
		{"short digest", "", 0, []string{"--expected-launch-digest", "aa"}, "96 hexadecimal digits", ""},
		{"empty digest", "", 0, []string{"--expected-launch-digest="}, "96 hexadecimal digits", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			paths := map[string]string{"id_block": "testdata/snp_id_block.bin", "id_auth": "testdata/snp_id_auth.bin"}
			switch tc.changeFile {
			case "":
			case "signed":
				block, auth := signedSNPIdentity(t, tc.offset)
				for name, data := range map[string][]byte{"id_block": block, "id_auth": auth} {
					paths[name] = filepath.Join(t.TempDir(), name)
					if err := os.WriteFile(paths[name], data, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			default:
				data := readSNPFixture(t, tc.changeFile)
				data[tc.offset] ^= 1
				path := filepath.Join(t.TempDir(), tc.changeFile)
				if err := os.WriteFile(path, data, 0o600); err != nil {
					t.Fatal(err)
				}
				paths[tc.changeFile] = path
			}
			var stderr bytes.Buffer
			cmd := NewCmdCreate(&cmdutil.TestFactory{}, cmdutil.IOStreams{Out: io.Discard, ErrOut: &stderr})
			cmd.SilenceErrors, cmd.SilenceUsage = true, true
			cmd.SetArgs(append([]string{"--id-block-file", paths["id_block"], "--id-auth-file", paths["id_auth"]}, tc.flags...))
			err := cmd.Execute()
			if tc.wantError == "" {
				if !errors.Is(err, cmdutil.ErrNoClient) {
					t.Fatalf("valid files should reach client setup, got %v", err)
				}
				if warned := strings.Contains(stderr.String(), "Warning: "); warned != (tc.wantWarning != "") || !strings.Contains(stderr.String(), tc.wantWarning) {
					t.Fatalf("expected warning %q, got %q", tc.wantWarning, stderr.String())
				}
				return
			}
			var usage *cmdutil.UsageError
			if !errors.As(err, &usage) || !strings.Contains(usage.Message(), tc.wantError) {
				t.Fatalf("expected a usage error containing %q, got %v", tc.wantError, err)
			}
			if classified := cmdutil.ClassifyError(err); classified.Code != "VALIDATION_ERROR" || classified.ExitCode != 2 {
				t.Fatalf("unexpected agent error %+v", classified)
			}
		})
	}
}

func TestCreateOptionsRequestDefaultsDescription(t *testing.T) {
	t.Parallel()

	opts := &createOptions{
		InstanceType: "1V100.6V",
		Image:        "ubuntu-24.04-cuda-12.8-open-docker",
		Hostname:     "gpu-runner",
		LocationCode: verda.LocationFIN01,
	}

	req, err := opts.request()
	if err != nil {
		t.Fatalf("request() returned error: %v", err)
	}

	if req.Description != opts.Hostname {
		t.Fatalf("expected description %q, got %q", opts.Hostname, req.Description)
	}
}

func TestCreateOptionsRequestBuildsOptionalFields(t *testing.T) {
	t.Parallel()

	opts := &createOptions{
		InstanceType:              "CPU.4V.16G",
		Image:                     "ubuntu-24.04",
		Hostname:                  "training-node",
		Description:               "batch worker",
		Kind:                      "cpu",
		LocationCode:              "FIN-03",
		Contract:                  "pay_as_go",
		Pricing:                   "FIXED_PRICE",
		SSHKeyIDs:                 []string{"ssh_key_1"},
		ExistingVolumes:           []string{"vol_1"},
		VolumeSpecs:               []string{"data:500:NVMe:FIN-03:move_to_trash"},
		IsSpot:                    true,
		Coupon:                    "COUPON42",
		StartupScriptID:           "script_1",
		OSVolumeSize:              100,
		OSVolumeOnSpotDiscontinue: verda.SpotDiscontinueDeletePermanent,
		StorageSize:               200,
	}

	req, err := opts.request()
	if err != nil {
		t.Fatalf("request() returned error: %v", err)
	}

	if req.StartupScriptID == nil || *req.StartupScriptID != "script_1" {
		t.Fatalf("expected startup script ID to be set")
	}
	if req.Coupon == nil || *req.Coupon != "COUPON42" {
		t.Fatalf("expected coupon to be set")
	}
	if req.Contract != "PAY_AS_YOU_GO" {
		t.Fatalf("expected contract to normalize to PAY_AS_YOU_GO, got %q", req.Contract)
	}
	if req.OSVolume == nil || req.OSVolume.Name != "training-node-os" || req.OSVolume.Size != 100 {
		t.Fatalf("expected OS volume to be populated")
	}
	if len(req.Volumes) != 2 || req.Volumes[0].OnSpotDiscontinue != verda.SpotDiscontinueMoveToTrash {
		t.Fatalf("expected parsed data volume and generated storage volume")
	}
}

func TestParseVolumeSpecRejectsSpotPolicyWithoutSpot(t *testing.T) {
	t.Parallel()

	if _, err := parseVolumeSpec("data:500:NVMe::move_to_trash", false); err == nil {
		t.Fatal("expected parseVolumeSpec to reject spot policy without --spot")
	}
}

func TestParseVolumeSpecRejectsBadFormat(t *testing.T) {
	t.Parallel()

	if _, err := parseVolumeSpec("data:not-a-size:NVMe", true); err == nil {
		t.Fatal("expected parseVolumeSpec to reject a non-numeric size")
	}
}

func TestNormalizeContractRejectsUnsupportedDurations(t *testing.T) {
	t.Parallel()

	if _, err := normalizeContract("1 year"); err == nil {
		t.Fatal("expected normalizeContract to reject long-term duration values")
	}
}

// ---------------------------------------------------------------------------
// Orchestration tests for runCreate
// ---------------------------------------------------------------------------

// TestRunCreate_AgentMode_MissingFlags verifies that runCreate returns a
// MissingFlagsError when required flags are omitted in agent mode.
func TestRunCreate_AgentMode_MissingFlags(t *testing.T) {
	t.Parallel()

	mux := baseMux()
	h := newTestHarness(t, mux)

	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	// Provide only --instance-type and --os, omit --hostname and --kind.
	cmd.SetArgs([]string{
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04-cuda-12.8-open-docker",
		"--wait=false",
	})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected an error for missing flags, got nil")
	}

	var agentErr *cmdutil.AgentError
	if !errors.As(err, &agentErr) {
		t.Fatalf("expected AgentError, got %T: %v", err, err)
	}

	if agentErr.Code != "MISSING_REQUIRED_FLAGS" {
		t.Errorf("expected code MISSING_REQUIRED_FLAGS, got %q", agentErr.Code)
	}

	missing, ok := agentErr.Details["missing"].([]string)
	if !ok {
		t.Fatalf("expected missing details to be []string, got %T", agentErr.Details["missing"])
	}

	missingSet := make(map[string]bool, len(missing))
	for _, m := range missing {
		missingSet[m] = true
	}
	if !missingSet["--kind"] {
		t.Error("expected --kind in missing flags")
	}
	if !missingSet["--hostname"] {
		t.Error("expected --hostname in missing flags")
	}
	if missingSet["--instance-type"] {
		t.Error("--instance-type was provided but listed as missing")
	}
	if missingSet["--os"] {
		t.Error("--os was provided but listed as missing")
	}
}

// TestRunCreate_AgentMode_AllFlags verifies the full runCreate flow in agent
// mode with all required flags, a mock API server, and JSON output.
func TestRunCreate_AgentMode_AllFlags(t *testing.T) {
	t.Parallel()

	mux := baseMux()
	mux.HandleFunc("POST /instances", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":             "inst-001",
			"hostname":       "gpu-runner",
			"status":         "new",
			"instance_type":  "1V100.6V",
			"image":          "ubuntu-24.04-cuda-12.8-open-docker",
			"location":       "FIN-01",
			"price_per_hour": 1.50,
		})
	})

	h := newTestHarness(t, mux)

	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	cmd.SetArgs([]string{
		"--kind", "gpu",
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04-cuda-12.8-open-docker",
		"--hostname", "gpu-runner",
		"--location", "FIN-01",
		"--wait=false",
	})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("cmd.Execute() returned error: %v", err)
	}

	// Parse JSON output
	var result map[string]any
	if err := json.Unmarshal(h.Stdout.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v\nOutput: %s", err, h.Stdout.String())
	}

	if got := result["id"]; got != "inst-001" {
		t.Errorf("expected id=inst-001, got %v", got)
	}
	if got := result["hostname"]; got != "gpu-runner" {
		t.Errorf("expected hostname=gpu-runner, got %v", got)
	}
}

// TestRunCreate_AgentMode_WithTemplate verifies that --from loads a template
// file and its values appear in the API request. Required flags are still
// provided on the CLI because the missing-flags check runs before template
// application; the template supplies values only for flags not passed
// (location here — no --location flag, so the template's FIN-03 applies).
func TestRunCreate_AgentMode_WithTemplate(t *testing.T) {
	t.Parallel()

	mux := baseMux()
	var capturedReq map[string]any
	mux.HandleFunc("POST /instances", func(w http.ResponseWriter, r *http.Request) {
		// Capture the request body for assertions.
		_ = json.NewDecoder(r.Body).Decode(&capturedReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":             "inst-tmpl-001",
			"hostname":       "from-template",
			"status":         "new",
			"instance_type":  "1V100.6V",
			"image":          "ubuntu-24.04-cuda-12.8-open-docker",
			"location":       "FIN-03",
			"price_per_hour": 1.50,
		})
	})

	h := newTestHarness(t, mux)

	// Create a template YAML in a temp directory.
	tmplDir := t.TempDir()
	tmplContent := `resource: vm
kind: gpu
instance_type: 1V100.6V
location: FIN-03
image: ubuntu-24.04-cuda-12.8-open-docker
hostname_pattern: from-template
`
	tmplPath := filepath.Join(tmplDir, "test-template.yaml")
	if err := os.WriteFile(tmplPath, []byte(tmplContent), 0o600); err != nil {
		t.Fatalf("failed to write template file: %v", err)
	}

	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	// Required flags must be passed because missingCreateFlags is checked
	// before the template is applied. No --location is passed, so the
	// template's FIN-03 fills the unset flag.
	cmd.SetArgs([]string{
		"--from", tmplPath,
		"--kind", "gpu",
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04-cuda-12.8-open-docker",
		"--hostname", "from-template",
		"--wait=false",
	})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("cmd.Execute() returned error: %v\nStderr: %s", err, h.Stderr.String())
	}

	// Verify JSON output
	var result map[string]any
	if err := json.Unmarshal(h.Stdout.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v\nOutput: %s", err, h.Stdout.String())
	}

	if got := result["id"]; got != "inst-tmpl-001" {
		t.Errorf("expected id=inst-tmpl-001, got %v", got)
	}

	// Verify the API received the template-overridden location (FIN-03).
	if capturedReq == nil {
		t.Fatal("expected API request to be captured")
	}
	if got := capturedReq["location_code"]; got != "FIN-03" {
		t.Errorf("expected location_code=FIN-03 (from template) in API request, got %v", got)
	}
	if got := capturedReq["hostname"]; got != "from-template" {
		t.Errorf("expected hostname=from-template in API request, got %v", got)
	}
}

// TestRunCreate_AgentMode_TemplateFlagOverride verifies the documented
// contract: an explicitly passed flag beats the template value
// (`vm create --from gpu-training --location FIN-03` must land in FIN-03).
func TestRunCreate_AgentMode_TemplateFlagOverride(t *testing.T) {
	t.Parallel()

	mux := baseMux()
	var capturedReq map[string]any
	mux.HandleFunc("POST /instances", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&capturedReq)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":             "inst-override-001",
			"hostname":       "from-flag",
			"status":         "new",
			"instance_type":  "1V100.6V",
			"image":          "ubuntu-24.04-cuda-12.8-open-docker",
			"location":       "FIN-03",
			"price_per_hour": 1.50,
		})
	})

	h := newTestHarness(t, mux)

	tmplDir := t.TempDir()
	tmplContent := `resource: vm
kind: cpu
instance_type: CPU.4V.16G
location: FIN-01
image: alpine
hostname_pattern: from-template-ignored
os_volume_size: 25
`
	tmplPath := filepath.Join(tmplDir, "test-template.yaml")
	if err := os.WriteFile(tmplPath, []byte(tmplContent), 0o600); err != nil {
		t.Fatalf("failed to write template file: %v", err)
	}

	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	cmd.SetArgs([]string{
		"--from", tmplPath,
		"--kind", "gpu",
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04-cuda-12.8-open-docker",
		"--hostname", "from-flag",
		"--location", "FIN-03",
		"--os-volume-size", "100",
		"--wait=false",
	})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("cmd.Execute() returned error: %v\nStderr: %s", err, h.Stderr.String())
	}

	if capturedReq == nil {
		t.Fatal("expected API request to be captured")
	}
	if got := capturedReq["location_code"]; got != "FIN-03" {
		t.Errorf("expected location_code=FIN-03 (flag beats template), got %v", got)
	}
	if got := capturedReq["instance_type"]; got != "1V100.6V" {
		t.Errorf("expected instance_type=1V100.6V (flag beats template), got %v", got)
	}
	if got := capturedReq["hostname"]; got != "from-flag" {
		t.Errorf("expected hostname=from-flag (flag beats template pattern), got %v", got)
	}
	if osVol, ok := capturedReq["os_volume"].(map[string]any); !ok || osVol["size"] != float64(100) {
		t.Errorf("expected os_volume.size=100 (flag beats template), got %v", capturedReq["os_volume"])
	}
}

// --from alone is not sufficient when the template would provide required
// values -- the missing-flags check fires before template application.
func TestRunCreate_AgentMode_TemplateMissingFlags(t *testing.T) {
	t.Parallel()

	mux := baseMux()
	h := newTestHarness(t, mux)

	tmplDir := t.TempDir()
	tmplContent := `resource: vm
kind: gpu
instance_type: 1V100.6V
location: FIN-03
image: ubuntu-24.04-cuda-12.8-open-docker
hostname_pattern: from-template
`
	tmplPath := filepath.Join(tmplDir, "test-template.yaml")
	if err := os.WriteFile(tmplPath, []byte(tmplContent), 0o600); err != nil {
		t.Fatalf("failed to write template file: %v", err)
	}

	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	// Only --from is provided; the template would fill all values, but the
	// missing-flags check runs before template application.
	cmd.SetArgs([]string{
		"--from", tmplPath,
		"--wait=false",
	})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected MissingFlagsError, got nil")
	}

	if !cmdutil.IsAgentError(err) {
		t.Fatalf("expected AgentError, got %T: %v", err, err)
	}
}

// TestRunCreate_AgentMode_NoWaitDefaultDoesNotPoll: --wait defaults to true at
// flag registration (AgentMode is not yet known there), so without a runtime
// override an agent-mode create would block polling until timeout. The override
// in runCreate must make the default agent create return after issuance with
// zero status polls.
func TestRunCreate_AgentMode_NoWaitDefaultDoesNotPoll(t *testing.T) {
	t.Parallel()

	var pollCalls atomic.Int32
	mux := newCreatePollMux(&pollCalls)

	h := newTestHarness(t, mux)
	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	cmd.SetArgs([]string{
		"--kind", "gpu",
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04-cuda-12.8-open-docker",
		"--hostname", "gpu-runner",
	})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("cmd.Execute() returned error: %v\nStderr: %s", err, h.Stderr.String())
	}

	if got := pollCalls.Load(); got != 0 {
		t.Fatalf("agent-mode create polled instance status %d times with default --wait; want 0", got)
	}

	var result map[string]any
	if err := json.Unmarshal(h.Stdout.Bytes(), &result); err != nil {
		t.Fatalf("failed to parse JSON output: %v\nOutput: %s", err, h.Stdout.String())
	}
	if got := result["id"]; got != "inst-001" {
		t.Errorf("expected id=inst-001, got %v", got)
	}
}

// TestRunCreate_AgentMode_ExplicitWaitPolls: an explicit --wait opts the agent
// back into status polling.
func TestRunCreate_AgentMode_ExplicitWaitPolls(t *testing.T) {
	t.Parallel()

	var pollCalls atomic.Int32
	mux := newCreatePollMux(&pollCalls)

	h := newTestHarness(t, mux)
	cmd := NewCmdCreate(h.Factory, h.IOStreams)
	cmd.SetArgs([]string{
		"--kind", "gpu",
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04-cuda-12.8-open-docker",
		"--hostname", "gpu-runner",
		"--wait",
		"--wait-timeout", "30s",
	})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("cmd.Execute() returned error: %v\nStderr: %s", err, h.Stderr.String())
	}

	if got := pollCalls.Load(); got == 0 {
		t.Fatal("explicit --wait in agent mode did not poll instance status")
	}
}

// newCreatePollMux serves instance creation and counts GetByID status polls;
// the instance reads terminal "running" on the first poll.
func newCreatePollMux(pollCalls *atomic.Int32) *http.ServeMux {
	mux := baseMux()
	mux.HandleFunc("POST /instances", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":             "inst-001",
			"hostname":       "gpu-runner",
			"status":         "new",
			"instance_type":  "1V100.6V",
			"image":          "ubuntu-24.04-cuda-12.8-open-docker",
			"location":       "FIN-01",
			"price_per_hour": 1.50,
		})
	})
	mux.HandleFunc("GET /instances/{id}", func(w http.ResponseWriter, _ *http.Request) {
		pollCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":             "inst-001",
			"hostname":       "gpu-runner",
			"status":         "running",
			"instance_type":  "1V100.6V",
			"image":          "ubuntu-24.04-cuda-12.8-open-docker",
			"location":       "FIN-01",
			"price_per_hour": 1.50,
		})
	})
	return mux
}

// TestRunCreate_AgentMode_NoClient verifies that runCreate returns an error
// when no credentials are configured.
func TestRunCreate_AgentMode_NoClient(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	f := &cmdutil.TestFactory{
		AgentModeOverride:    true,
		OutputFormatOverride: "json",
	}
	ioStreams := cmdutil.IOStreams{Out: &stdout, ErrOut: &stderr}

	cmd := NewCmdCreate(f, ioStreams)
	cmd.SetArgs([]string{
		"--kind", "gpu",
		"--instance-type", "1V100.6V",
		"--os", "ubuntu-24.04",
		"--hostname", "test-vm",
		"--wait=false",
	})

	err := cmd.Execute()
	if err == nil {
		t.Fatal("expected error when no client is configured, got nil")
	}

	// The error should be from VerdaClient() returning ErrNoClient.
	if err.Error() != cmdutil.ErrNoClient.Error() {
		t.Errorf("expected ErrNoClient error, got: %v", err)
	}
}

func TestValidateKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		kind, instanceType string
		wantErr            bool
	}{
		{"cpu", "CPU.4V.16G", false},
		{"cpu", "CPU-TURIN.4V.16G", false},
		{"cpu", "1H100.80S.30V", true},
		{"gpu", "1H100.80S.30V", false},
		{"gpu", "CPU.4V.16G", true},
		{"gpu", "CPU-TURIN.4V.16G", true},
		{"", "CPU-TURIN.4V.16G", false},
		{"tpu", "1H100.80S.30V", true},
	}
	for _, tt := range tests {
		err := validateKind(tt.kind, tt.instanceType)
		if (err != nil) != tt.wantErr {
			t.Errorf("validateKind(%q, %q) error = %v, wantErr %v", tt.kind, tt.instanceType, err, tt.wantErr)
		}
	}
}

func networkTestOptions(network, subnet, privateIP, publicIP string) *createOptions {
	return &createOptions{
		InstanceType: "1V100.6V",
		Image:        "ubuntu-24.04-cuda-12.8-open-docker",
		Hostname:     "gpu-runner",
		LocationCode: verda.LocationFIN01,
		Network:      network,
		Subnet:       subnet,
		PrivateIP:    privateIP,
		PublicIP:     publicIP,
	}
}

func TestCreateOptionsRequestNetworkUnsetIsUnchanged(t *testing.T) {
	t.Parallel()

	req, err := networkTestOptions("", "", "", "").request()
	if err != nil {
		t.Fatalf("request() returned error: %v", err)
	}
	if req.Network != "" || req.Subnet != "" || req.PrivateIP != nil || req.PublicIP != nil {
		t.Fatalf("expected no network fields, got %+v", req)
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"network", "subnet", "private_ip", "public_ip"} {
		if strings.Contains(string(body), `"`+key+`"`) {
			t.Fatalf("payload must not contain %q: %s", key, body)
		}
	}
}

func TestCreateOptionsRequestNetwork(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name                       string
		network, subnet, priv, pub string
		wantPriv, wantPub          string
		wantNetwork, wantSubnet    string
		wantErr                    string
	}{
		{name: "network defaults to auto", network: "pn_1", wantPriv: "auto", wantPub: "auto", wantNetwork: "pn_1"},
		{name: "subnet defaults to auto", subnet: "sn_1", wantPriv: "auto", wantPub: "auto", wantSubnet: "sn_1"},
		{name: "explicit private ip", network: "pn_1", subnet: "sn_1", priv: "10.0.0.5", pub: "auto", wantPriv: "10.0.0.5", wantPub: "auto", wantNetwork: "pn_1", wantSubnet: "sn_1"},
		{name: "no public ip", network: "pn_1", priv: "auto", pub: "none", wantPriv: "auto", wantPub: "none", wantNetwork: "pn_1"},
		{name: "classic ips only", priv: "none", pub: "auto", wantPriv: "none", wantPub: "auto"},
		{name: "spaces are trimmed", network: " pn_1 ", priv: " 10.0.0.5 ", pub: " none ", wantPriv: "10.0.0.5", wantPub: "none", wantNetwork: "pn_1"},
		{name: "bad private ip alone", priv: "10.0.0", wantErr: "invalid --private-ip"},
		{name: "bad private ip", network: "pn_1", priv: "10.0.0", pub: "auto", wantErr: "invalid --private-ip"},
		{name: "ipv6 public ip", network: "pn_1", priv: "auto", pub: "::1", wantErr: "invalid --public-ip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			req, err := networkTestOptions(tt.network, tt.subnet, tt.priv, tt.pub).request()
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("request() returned error: %v", err)
			}
			if req.PrivateIP == nil || string(*req.PrivateIP) != tt.wantPriv {
				t.Fatalf("private ip = %v, want %q", req.PrivateIP, tt.wantPriv)
			}
			if req.PublicIP == nil || string(*req.PublicIP) != tt.wantPub {
				t.Fatalf("public ip = %v, want %q", req.PublicIP, tt.wantPub)
			}
			if req.Network != tt.wantNetwork || req.Subnet != tt.wantSubnet {
				t.Fatalf("network/subnet = %q/%q, want %q/%q", req.Network, req.Subnet, tt.wantNetwork, tt.wantSubnet)
			}
		})
	}
}

func TestCreateNetworkErrorSuggestionsAreValid(t *testing.T) {
	t.Parallel()

	const (
		needPrivateIP = "--public-ip requires --private-ip, for example --private-ip auto"
		needPublicIP  = "--private-ip requires --public-ip, for example --public-ip auto"
		needAuto      = "--private-ip none requires --public-ip auto"
		conflict      = "--network and --subnet require a private address: use --private-ip auto or an IPv4 address, together with --public-ip"
	)
	type ips struct{ private, public string }
	for _, tt := range []struct {
		network, subnet string
		rejected        ips
		want            string
		corrected       ips
	}{
		{"", "", ips{"", "auto"}, needPrivateIP, ips{"auto", "auto"}},
		{"pn_1", "", ips{"", "none"}, needPrivateIP, ips{"auto", "none"}},
		{"", "sn_1", ips{"", "203.0.113.4"}, needPrivateIP, ips{"auto", "203.0.113.4"}},
		{"", "", ips{"auto", ""}, needPublicIP, ips{"auto", "auto"}},
		{"", "", ips{"none", ""}, needPublicIP, ips{"none", "auto"}},
		{"pn_1", "", ips{"10.0.0.5", ""}, needPublicIP, ips{"10.0.0.5", "auto"}},
		{"", "", ips{"none", "none"}, needAuto, ips{"none", "auto"}},
		{"", "", ips{"none", "203.0.113.4"}, needAuto, ips{"none", "auto"}},
		{"pn_1", "", ips{"none", ""}, conflict, ips{"auto", "auto"}},
		{"pn_1", "", ips{"none", "auto"}, conflict, ips{"10.0.0.5", "auto"}},
		{"", "sn_1", ips{"none", ""}, conflict, ips{"10.0.0.5", "none"}},
		{"", "sn_1", ips{"none", "none"}, conflict, ips{"auto", "none"}},
	} {
		if _, err := networkTestOptions(tt.network, tt.subnet, tt.rejected.private, tt.rejected.public).request(); err == nil || err.Error() != tt.want {
			t.Errorf("%+v: got error %v", tt, err)
		}
		if _, err := networkTestOptions(tt.network, tt.subnet, tt.corrected.private, tt.corrected.public).request(); err != nil {
			t.Errorf("%+v: corrected flags are rejected: %v", tt, err)
		}
	}
}

func networkCreateArgs(extra ...string) []string {
	return append([]string{
		"--kind", "gpu", "--instance-type", "1V100.6V", "--os", "ubuntu-24.04",
		"--hostname", "gpu-runner", "--wait=false",
	}, extra...)
}

func TestCreateNetworkFlagsWire(t *testing.T) {
	t.Parallel()

	tmplPath := filepath.Join(t.TempDir(), "net.yaml")
	if err := os.WriteFile(tmplPath, []byte("resource: vm\nlocation: FIN-03\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	network := []string{"--network", "pn_1", "--subnet", "sn_1", "--private-ip", "10.0.0.5", "--public-ip", "203.0.113.4"}
	for _, tc := range []struct {
		name, location string
		args           []string
	}{
		{"flags", "FIN-02", append([]string{"--location", "FIN-02"}, network...)},
		{"template", "FIN-03", append([]string{"--from", tmplPath}, network...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var got map[string]any
			mux := baseMux()
			mux.HandleFunc("POST /instances", func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewDecoder(r.Body).Decode(&got)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"inst-net"}`))
			})
			h := newTestHarness(t, mux)
			cmd := NewCmdCreate(h.Factory, h.IOStreams)
			cmd.SetArgs(networkCreateArgs(tc.args...))
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			for key, want := range map[string]string{
				"network": "pn_1", "subnet": "sn_1", "private_ip": "10.0.0.5", "public_ip": "203.0.113.4",
				"location_code": tc.location,
			} {
				if got[key] != want {
					t.Errorf("%s = %v, want %q", key, got[key], want)
				}
			}
		})
	}
}

func TestCreateRejectsInvalidNetworkFlags(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"blank network", []string{"--network", ""}, "--network: a value is required"},
		{"blank subnet", []string{"--network", "pn_1", "--subnet", " "}, "--subnet: a value is required"},
		{"blank private ip", []string{"--network", "pn_1", "--private-ip", ""}, "--private-ip: a value is required"},
		{"blank public ip", []string{"--network", "pn_1", "--public-ip", ""}, "--public-ip: a value is required"},
		{"checked before template", []string{"--from", "./absent.yaml", "--private-ip", "auto"}, "--private-ip requires --public-ip"},
		{"conflict checked before template", []string{"--from", "./absent.yaml", "--network", "pn_1", "--private-ip", "none", "--public-ip", "auto"}, "--network and --subnet require a private address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := baseMux()
			mux.HandleFunc("POST /instances", func(http.ResponseWriter, *http.Request) { t.Error("invalid request reached the API") })
			h := newTestHarness(t, mux)
			cmd := NewCmdCreate(h.Factory, h.IOStreams)
			cmd.SetArgs(networkCreateArgs(tc.args...))
			err := cmd.Execute()
			var usage *cmdutil.UsageError
			if !errors.As(err, &usage) || !strings.Contains(usage.Message(), tc.want) {
				t.Fatalf("expected a usage error containing %q, got %v", tc.want, err)
			}
			if classified := cmdutil.ClassifyError(err); classified.Code != "VALIDATION_ERROR" || classified.ExitCode != cmdutil.ExitBadArgs {
				t.Fatalf("unexpected agent error %+v", classified)
			}
		})
	}
}

func TestDeploymentSummaryShowsNetwork(t *testing.T) {
	t.Parallel()

	const network, subnet = "pn_x2k54mqk", "sn_x2k54mqk"
	for _, tt := range []struct {
		name string
		opts *createOptions
		want []string
	}{
		{"defaults", networkTestOptions(network, subnet, "", ""), []string{"FIN-01  " + network + " / " + subnet, "       private auto, public auto"}},
		{"addresses", networkTestOptions(network, subnet, "192.168.100.100", "203.100.113.104"), []string{"       private 192.168.100.100, public 203.100.113.104"}},
		{"network only", networkTestOptions(network, "", "auto", "none"), []string{"FIN-01  " + network, "public none"}},
		{"subnet only", networkTestOptions("", subnet, "", ""), []string{"FIN-01  " + subnet}},
		{"no ids", networkTestOptions("", "", "10.0.0.5", "auto"), []string{"       private 10.0.0.5, public auto"}},
	} {
		for _, keys := range [][]string{nil, {"key_1"}} {
			plain := networkTestOptions("", "", "", "")
			plain.SSHKeyIDs, tt.opts.SSHKeyIDs = keys, keys
			base := renderDeploymentSummary(plain, &apiCache{})
			summary := renderDeploymentSummary(tt.opts, &apiCache{})
			for _, want := range tt.want {
				if !strings.Contains(summary, want) {
					t.Errorf("%s: summary misses %q:\n%s", tt.name, want, summary)
				}
			}
			if strings.Contains(summary, " / ") != (tt.opts.Network != "" && tt.opts.Subnet != "") {
				t.Errorf("%s: separator needs both IDs:\n%s", tt.name, summary)
			}
			if added := strings.Count(summary, "\n") - strings.Count(base, "\n"); added > 1-len(keys) {
				t.Errorf("%s: %d keys: network flags add %d rows:\n%s", tt.name, len(keys), added, summary)
			}
			for line := range strings.Lines(summary) {
				if width := lipgloss.Width(strings.TrimSuffix(line, "\n")); width > 80 {
					t.Errorf("%s: line has %d columns: %q", tt.name, width, line)
				}
			}
			if strings.Contains(base, "IPs") {
				t.Errorf("summary must omit an unset network:\n%s", base)
			}
		}
	}
}
