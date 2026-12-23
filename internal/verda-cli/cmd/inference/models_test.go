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
	"testing"

	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

func offer(list string, pct float64, until string) *verda.InferencePriceOffer {
	o := &verda.InferencePriceOffer{ListPrice: list, DiscountPercentage: pct}
	if until != "" {
		o.ValidUntil = &until
	}
	return o
}

func TestPriceSummary(t *testing.T) {
	t.Parallel()
	const glmEnd = "2026-12-15T21:59:00.000Z"
	tests := []struct {
		name       string
		pricing    verda.InferenceModelPricing
		wantPrices string
		wantOffer  string
	}{
		{
			name: "same offer on every meter is shown once",
			pricing: verda.InferenceModelPricing{
				Input: "0.00000098", Output: "0.00000308", CacheRead: "0.000000182",
				Offer: &verda.InferencePriceOffers{
					Input:     offer("0.0000014", 30, glmEnd),
					Output:    offer("0.0000044", 30, glmEnd),
					CacheRead: offer("0.00000026", 30, glmEnd),
				},
			},
			wantPrices: "input 0.98, cache read 0.182, output 3.08",
			wantOffer:  "-30% until 2026-12-15",
		},
		{
			name: "open-ended offer",
			pricing: verda.InferenceModelPricing{
				Input: "0.000000075", Output: "0.0000003", CacheRead: "0.000000003",
				Offer: &verda.InferencePriceOffers{
					Input:     offer("0.0000003", 75, ""),
					Output:    offer("0.0000012", 75, ""),
					CacheRead: offer("0.000000012", 75, ""),
				},
			},
			wantPrices: "input 0.075, cache read 0.003, output 0.3",
			wantOffer:  "-75%",
		},
		{
			name: "offers that differ are listed per meter",
			pricing: verda.InferenceModelPricing{
				Input: "0.0000019", Output: "0.00001", CacheRead: "0.00000018",
				Offer: &verda.InferencePriceOffers{
					Input:     offer("0.000002", 5, "2027-01-04T21:59:00.000Z"),
					CacheRead: offer("0.0000002", 10, ""),
				},
			},
			wantPrices: "input 1.9, cache read 0.18, output 10",
			wantOffer:  "input -5% until 2027-01-04, cache read -10%",
		},
		{
			name:       "no cache read and no offer",
			pricing:    verda.InferenceModelPricing{Input: "0.000002", Output: "0.000008"},
			wantPrices: "input 2, output 8",
		},
		{
			name:       "offer rate past ten decimals keeps full precision",
			pricing:    verda.InferenceModelPricing{Input: "0.00000009333333333", Output: "0"},
			wantPrices: "input 0.09333333333, output 0",
		},
		{
			name:       "precision past twelve decimals is not rounded",
			pricing:    verda.InferenceModelPricing{Input: "0.0000000933333333333", Output: "0.000001"},
			wantPrices: "input 0.0933333333333, output 1",
		},
		{
			name:       "non-terminating value is shown as sent",
			pricing:    verda.InferenceModelPricing{Input: "1/3"},
			wantPrices: "input 1/3",
		},
		{
			name:       "no prices",
			wantPrices: "-",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			prices, offers := priceSummary(&tt.pricing)
			if prices != tt.wantPrices {
				t.Errorf("prices = %q, want %q", prices, tt.wantPrices)
			}
			if offers != tt.wantOffer {
				t.Errorf("offer = %q, want %q", offers, tt.wantOffer)
			}
		})
	}
}
