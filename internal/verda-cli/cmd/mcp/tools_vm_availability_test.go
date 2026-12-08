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

package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

func TestVMAvailabilityGPULabelHasSingleCount(t *testing.T) {
	t.Parallel()

	types := `[
		{"instance_type":"1B200.30V","gpu":{"description":"1x B200 180GB","number_of_gpus":1},"price_per_hour":4.9},
		{"instance_type":"8H100.80S.176V","gpu":{"description":"H100 SXM5 80GB","number_of_gpus":8},"price_per_hour":20}
	]`
	avail := `[{"location_code":"FIN-01","availabilities":["1B200.30V","8H100.80S.176V"]}]`

	mux := http.NewServeMux()
	mux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "test-token", "token_type": "Bearer"})
	})
	mux.HandleFunc("GET /instance-types", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(types))
	})
	mux.HandleFunc("GET /instance-availability", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(avail))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, err := verda.NewClient(verda.WithBaseURL(srv.URL), verda.WithClientID("id"), verda.WithClientSecret("secret"))
	if err != nil {
		t.Fatalf("creating client: %v", err)
	}
	s := NewServer(client)

	res, err := s.handleVMAvailability(context.Background(), callReq("vm_availability", nil))
	if err != nil {
		t.Fatalf("handleVMAvailability: %v", err)
	}
	var rows []availableInstance
	if err := json.Unmarshal([]byte(resultText(t, res)), &rows); err != nil {
		t.Fatalf("decode result: %v\n%s", err, resultText(t, res))
	}
	want := map[string]string{
		"1B200.30V":      "1x B200 180GB",
		"8H100.80S.176V": "8x H100 SXM5 80GB",
	}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d: %+v", len(rows), len(want), rows)
	}
	for _, r := range rows {
		if r.GPU != want[r.InstanceType] {
			t.Errorf("%s GPU = %q, want %q", r.InstanceType, r.GPU, want[r.InstanceType])
		}
	}
}
