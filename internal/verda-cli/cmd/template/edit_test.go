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

package template

import "testing"

func TestMatchKind(t *testing.T) {
	t.Parallel()

	tests := []struct {
		instanceType string
		kind         string
		want         bool
	}{
		{"CPU-TURIN.4V.16G", "cpu", true},
		{"CPU-TURIN.4V.16G", "gpu", false},
		{"CPU.4V.16G", "cpu", true},
		{"CPU.4V.16G", "gpu", false},
		{"1B200.30V", "cpu", false},
		{"1B200.30V", "gpu", true},
		{"1B200.30V", "", true},
	}
	for _, tt := range tests {
		if got := matchKind(tt.instanceType, tt.kind); got != tt.want {
			t.Errorf("matchKind(%q, %q) = %v, want %v", tt.instanceType, tt.kind, got, tt.want)
		}
	}
}
