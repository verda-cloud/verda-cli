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

package util

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

// --debug dumps request/response bodies; every secret-shaped value the SDK or
// API puts on the wire must be redacted (review H1).

func TestRedactSensitiveBody_JSON(t *testing.T) {
	t.Parallel()

	secretKeys := []string{
		"client_secret", "secret_access_key", "service_account_key",
		"value_or_reference_to_secret", "base64_content", "docker_config_json",
		"jupyter_token", "access_token", "refresh_token", "id_token",
		"password", "api_key", "key", "bearer", "authorization", "kubeconfig", "value", "script", "startup_script",
	}
	for _, key := range secretKeys {
		t.Run(key, func(t *testing.T) {
			t.Parallel()
			in := `{"` + key + `": "SUPERSECRET-VALUE", "ok": true}`
			got := redactSensitiveBody("application/json", in)
			if strings.Contains(got, "SUPERSECRET-VALUE") {
				t.Errorf("%q value leaked: %s", key, got)
			}
			if !strings.Contains(got, `"`+key+`": "<redacted>"`) {
				t.Errorf("%q not redacted in-place: %s", key, got)
			}
			if !strings.Contains(got, `"ok": true`) {
				t.Errorf("non-secret key mangled: %s", got)
			}
		})
	}

	t.Run("escaped quote inside value redacted whole", func(t *testing.T) {
		t.Parallel()
		in := `{"client_secret": "a\"b} tail"`
		got := redactSensitiveBody("application/json", in)
		if strings.Contains(got, `b} tail`) {
			t.Errorf("escaped-quote value leaked its remainder: %s", got)
		}
	})

	t.Run("unterminated or mixed-case values redacted", func(t *testing.T) {
		t.Parallel()
		for name, in := range map[string]string{
			"unterminated":    `{"id":"c-kc-1","kubeconfig":"apiVersion: v1\nclient-key-data: MARKER-KEY`,
			"trailing escape": `{"kubeconfig":"client-key-data: MARKER-KEY\`,
			"Kubeconfig":      `{"Kubeconfig":"MARKER-KEY","ok":true}`,
		} {
			if got := redactSensitiveBody("application/json", in); strings.Contains(got, "MARKER-KEY") {
				t.Errorf("%s: value leaked: %s", name, got)
			}
		}
	})

	t.Run("spacing variants", func(t *testing.T) {
		t.Parallel()
		in := "{ \"client_secret\":\"x\",  \"refresh_token\"\t:  \"y\" }"
		got := redactSensitiveBody("application/json", in)
		if strings.Contains(got, `"x"`) || strings.Contains(got, `"y"`) {
			t.Errorf("compact/spaced JSON secrets leaked: %s", got)
		}
	})
}

func TestDebugJSONRedactsSensitiveRequests(t *testing.T) {
	t.Parallel()
	const secret = `sensitive-"value`
	cases := []struct {
		name string
		v    any
	}{
		{"registry credentials", verda.CreateRegistryCredentialsRequest{Name: "keep-name", AccessToken: secret, ServiceAccountKey: secret, DockerConfigJson: secret, SecretAccessKey: secret}},
		{"file secret", verda.CreateFileSecretRequest{Name: "keep-name", Files: []verda.FileSecretFile{{Name: "key", Base64Content: secret}}}},
		{"environment", verda.ContainerEnvVarsRequest{ContainerName: "keep-name", Env: []verda.ContainerEnvVar{{Name: "TOKEN", ValueOrReferenceToSecret: secret}}}},
		{"startup script", verda.CreateStartupScriptRequest{Name: "keep-name", Script: secret}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			DebugJSON(&out, true, "request", tc.v)
			if strings.Contains(out.String(), "sensitive-") || strings.Contains(out.String(), "value\\\"") {
				t.Errorf("secret leaked in debug output: %s", out.String())
			}
			if !strings.Contains(out.String(), "keep-name") || !strings.Contains(out.String(), "<redacted>") {
				t.Errorf("missing safe context or redaction marker: %s", out.String())
			}
		})
	}
}

func TestDebugTransportStartupScriptBodies(t *testing.T) {
	t.Parallel()
	const secret = "SCRIPT-SECRET"
	var received string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = string(body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"init","script":"`+secret+`"}`)
	}))
	t.Cleanup(srv.Close)
	var out bytes.Buffer
	client := &http.Client{Transport: &debugTransport{base: http.DefaultTransport, out: &out, enabled: func() bool { return true }}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/scripts", strings.NewReader(`{"name":"init","script":"`+secret+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(received, secret) || !bytes.Contains(body, []byte(secret)) {
		t.Fatal("transport changed the request or response body")
	}
	if strings.Contains(out.String(), secret) || !strings.Contains(out.String(), "<omitted: startup script endpoint>") {
		t.Errorf("startup script not omitted from debug output: %s", out.String())
	}
}

func TestRedactSensitiveBody_Form(t *testing.T) {
	t.Parallel()

	// The SDK's form fallback shape: grant_type=client_credentials&client_id=…&client_secret=…
	in := "grant_type=client_credentials&client_id=my-id&client_secret=SUPERSECRET-VALUE" +
		"&refresh_token=REFRESH-SECRET&access_token=ACCESS-SECRET&password=PW-SECRET&token=TOK-SECRET"
	got := redactSensitiveBody("application/x-www-form-urlencoded", in)

	for _, leaked := range []string{"SUPERSECRET-VALUE", "REFRESH-SECRET", "ACCESS-SECRET", "PW-SECRET", "TOK-SECRET"} {
		if strings.Contains(got, leaked) {
			t.Errorf("form value %q leaked: %s", leaked, got)
		}
	}
	for _, marker := range []string{
		"client_secret=<redacted>", "refresh_token=<redacted>", "access_token=<redacted>",
		"password=<redacted>", "token=<redacted>",
	} {
		if !strings.Contains(got, marker) {
			t.Errorf("missing %q in: %s", marker, got)
		}
	}
	// Non-secret fields stay verbatim — debuggability is the whole point.
	for _, kept := range []string{"grant_type=client_credentials", "client_id=my-id"} {
		if !strings.Contains(got, kept) {
			t.Errorf("non-secret field %q mangled: %s", kept, got)
		}
	}
}

func TestRedactSensitiveBody_ContentTypeDispatch(t *testing.T) {
	t.Parallel()

	t.Run("form shape under json type stays as-is", func(t *testing.T) {
		t.Parallel()
		in := "client_secret=SUPERSECRET-VALUE"
		if got := redactSensitiveBody("application/json", in); got != in {
			t.Errorf("form body under JSON content type was mangled: %s", got)
		}
	})

	t.Run("json shape under form type stays as-is", func(t *testing.T) {
		t.Parallel()
		// Under-redaction is the security failure mode; mangling non-matching
		// bodies is the debuggability failure mode. The form pattern requires
		// key=value, which JSON never has, so the body passes through.
		in := `{"client_id": "my-id"}`
		if got := redactSensitiveBody("application/x-www-form-urlencoded", in); got != in {
			t.Errorf("json body under form content type was mangled: %s", got)
		}
	})

	t.Run("content type params and case tolerated", func(t *testing.T) {
		t.Parallel()
		in := "client_secret=SUPERSECRET-VALUE"
		got := redactSensitiveBody("Application/X-WWW-FORM-Urlencoded; charset=utf-8", in)
		if strings.Contains(got, "SUPERSECRET-VALUE") {
			t.Errorf("form body with params/case leaked: %s", got)
		}
	})

	t.Run("empty content type defaults to json", func(t *testing.T) {
		t.Parallel()
		in := `{"access_token": "TOK-SECRET"}`
		got := redactSensitiveBody("", in)
		if strings.Contains(got, "TOK-SECRET") {
			t.Errorf("json body with empty content type leaked: %s", got)
		}
	})
}

func TestRedactSensitiveBody_InferenceAPIKey(t *testing.T) {
	t.Parallel()

	created := `{"id":"k1","label":"ci","masked_key":"dcs_ab…yz","created_at":"2026-11-23T10:00:00Z","key":"dcs_fake-fixture-SECRET"}` // gitleaks:allow
	got := redactSensitiveBody("application/json", created)
	if strings.Contains(got, "SECRET") {
		t.Errorf("create response leaked the plaintext key: %s", got)
	}
	if !strings.Contains(got, `"masked_key":"dcs_ab…yz"`) {
		t.Errorf("masked key should stay readable: %s", got)
	}

	other := `{"note":"use dcs_fake-fixture-SECRET here"}` // gitleaks:allow
	if got := redactSensitiveBody("application/json", other); strings.Contains(got, "SECRET") {
		t.Errorf("dcs_ value under an unknown field leaked: %s", got)
	}
}

func TestRedactSensitiveBody_SandboxKeyPrefix(t *testing.T) {
	t.Parallel()
	got := redactSensitiveBody("application/json", `{"note":"use e2b_fake-sandbox-fixture-SECRET here"}`) // gitleaks:allow
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "e2b_<redacted>") {
		t.Errorf("e2b_ key leaked: %s", got)
	}
}

// Production issues dc_ keys and masks them as dc_7786...14a3.
func TestRedactSensitiveBody_ProductionInferenceKeyPrefix(t *testing.T) {
	t.Parallel()

	in := `{"note":"use dc_fake-production-fixture-SECRET here","masked_key":"dc_7786...14a3","region":"dc_eu"}` // gitleaks:allow
	got := redactSensitiveBody("application/json", in)
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "dc_<redacted>") {
		t.Errorf("dc_ key under an unknown field leaked: %s", got)
	}
	for _, keep := range []string{`"masked_key":"dc_7786...14a3"`, `"region":"dc_eu"`} {
		if !strings.Contains(got, keep) {
			t.Errorf("%s should stay readable: %s", keep, got)
		}
	}
	if got := redactSensitiveBody("application/json", `{"id":"x_dc_fake-production-fixture-SECRET"}`); !strings.Contains(got, "SECRET") { // gitleaks:allow
		t.Errorf("dc_ inside a longer identifier is not a key: %s", got)
	}
}

// A real debugTransport round trip: a /kubeconfigs body never reaches the
// debug log, and the caller still gets it.
func TestDebugTransport_KubeconfigBodies(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"x","kubeconfig":"MARKER-KEY"}`)
	}))
	t.Cleanup(srv.Close)
	var out bytes.Buffer
	client := &http.Client{Transport: &debugTransport{base: http.DefaultTransport, out: &out, enabled: func() bool { return true }}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/mk8sclusters/FIN-03/prod/kubeconfigs", strings.NewReader(`{"kubeconfig":"MARKER-KEY"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if !bytes.Contains(body, []byte("MARKER-KEY")) {
		t.Fatalf("caller must still receive the body: %s", body)
	}
	if strings.Contains(out.String(), "MARKER-KEY") || strings.Count(out.String(), "<omitted: kubeconfig endpoint>") != 2 {
		t.Errorf("debug output:\n%s", out.String())
	}
}
