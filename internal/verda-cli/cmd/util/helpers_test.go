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
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/verda-cloud/verda-cli/pkg/tui"
	tuitesting "github.com/verda-cloud/verda-cli/pkg/tui/testing"
	"github.com/verda-cloud/verda-cli/pkg/tui/wizard"
)

// The predicates in helpers.go are the single classification point main.go
// uses to map a user cancel to a silent exit 0. The wizard engine returns
// wrapping sentinels (ErrCancelled + low-level cause); this matrix pins that
// every shape of clean cancel classifies exactly one way, and real failures
// do not classify at all.
func TestPromptCancelClassification(t *testing.T) {
	stubFlow := func() *wizard.Flow {
		return &wizard.Flow{
			Name:  "test",
			Steps: []wizard.Step{{Name: "only", Prompt: wizard.TextInputPrompt, Required: true}},
		}
	}
	runWizard := func(result wizard.TestResult) error {
		engine := wizard.NewEngine(tuitesting.New(), nil, wizard.WithTestResults(result))
		return engine.Run(context.Background(), stubFlow())
	}

	ctrlC := runWizard(wizard.ExitResult())
	escFirst := runWizard(wizard.BackResult())
	boom := errors.New("api unreachable")

	tests := []struct {
		name                    string
		err                     error
		wantInterrupt, wantBack bool
	}{
		{"prompter Ctrl+C", tui.ErrInterrupted, true, false},
		{"prompter Esc", context.Canceled, false, true},
		{"wizard Ctrl+C", ctrlC, true, false},
		{"wizard Esc at first step", escFirst, false, true},
		// Ctrl+C during a wizard loader arrives wrapped in the step prefix.
		{"wizard loader ctx cancel", fmt.Errorf("step %q: %w", "x", context.Canceled), false, true},
		{"real failure", boom, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsPromptInterrupt(tt.err); got != tt.wantInterrupt {
				t.Errorf("IsPromptInterrupt(%v) = %v, want %v", tt.err, got, tt.wantInterrupt)
			}
			if got := IsPromptBack(tt.err); got != tt.wantBack {
				t.Errorf("IsPromptBack(%v) = %v, want %v", tt.err, got, tt.wantBack)
			}
			wantCancel := tt.wantInterrupt || tt.wantBack
			if got := IsPromptCancel(tt.err); got != wantCancel {
				t.Errorf("IsPromptCancel(%v) = %v, want %v", tt.err, got, wantCancel)
			}
		})
	}
}

func TestIsCPUInstanceType(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		want bool
	}{
		{"CPU.4V.16G", true},
		{"cpu.4v.16g", true},
		{"CPU-TURIN.4V.16G", true},
		{"cpu-turin.4v.16g", true},
		{"1B200.30V", false},
		{"1V100.6V", false},
		{"", false},
		{"CPUX.4V", false},
	}
	for _, tt := range tests {
		if got := IsCPUInstanceType(tt.name); got != tt.want {
			t.Errorf("IsCPUInstanceType(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestGPULabel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		count int
		desc  string
		want  string
	}{
		{1, "1x B200 180GB", "1x B200 180GB"},
		{1, "B200 180GB", "1x B200 180GB"},
		{8, "8x H100 SXM5 80GB", "8x H100 SXM5 80GB"},
		{8, "1x H100", "8x 1x H100"},
	}
	for _, tt := range tests {
		if got := GPULabel(tt.count, tt.desc); got != tt.want {
			t.Errorf("GPULabel(%d, %q) = %q, want %q", tt.count, tt.desc, got, tt.want)
		}
	}
}

func TestReadSecretFromStdin(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"s3cret\n":   "s3cret",
		"s3cret\r\n": "s3cret",
		" s3cret ":   " s3cret ",
		"":           "",
	} {
		got, err := ReadSecretFromStdin(strings.NewReader(in))
		if err != nil || got != want {
			t.Errorf("ReadSecretFromStdin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ReadSecretFromStdin(nil); err == nil {
		t.Error("ReadSecretFromStdin(nil) should fail")
	}
}
