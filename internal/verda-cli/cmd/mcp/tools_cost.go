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
	"fmt"
	"math"
	"strings"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

func (s *Server) registerCostTools() {
	s.mcpServer.AddTool(
		mcp.NewTool("get_balance",
			readOnlyTool(),
			mcp.WithDescription("Check Verda Cloud account balance"),
		),
		s.handleGetBalance,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("estimate_cost",
			readOnlyTool(),
			mcp.WithDescription("Estimate hourly, daily, and monthly costs for an instance configuration"),
			mcp.WithString("instance_type", mcp.Required(), mcp.Description("Instance type, e.g. 1V100.6V")),
			mcp.WithNumber("os_volume_gb", mcp.Description("OS volume size in GiB")),
			mcp.WithNumber("storage_gb", mcp.Description("Additional storage size in GiB")),
			mcp.WithString("storage_type", mcp.Description("Storage type: NVMe or HDD (default NVMe)")),
			mcp.WithBoolean("spot", mcp.Description("Use spot pricing")),
		),
		s.handleEstimateCost,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("get_running_costs",
			readOnlyTool(),
			mcp.WithDescription("Show costs of currently running instances, including attached volumes"),
		),
		s.handleGetRunningCosts,
	)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleGetBalance(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	balance, err := client.Balance.Get(ctx)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(balance)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleEstimateCost(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)

	instanceType, err := requiredString(a, "instance_type")
	if err != nil {
		return toolErrorResult(err), nil
	}
	spot, err := optionalBool(a, "spot")
	if err != nil {
		return toolErrorResult(err), nil
	}
	osVolumeGB, err := optionalInt(a, "os_volume_gb")
	if err != nil {
		return toolErrorResult(err), nil
	}
	storageGB, err := optionalInt(a, "storage_gb")
	if err != nil {
		return toolErrorResult(err), nil
	}
	storageType, err := optionalString(a, "storage_type")
	if err != nil {
		return toolErrorResult(err), nil
	}
	if storageType == "" {
		storageType = verda.VolumeTypeNVMe
	}

	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	// Get instance type pricing by fetching all types and filtering.
	allTypes, err := client.InstanceTypes.Get(ctx, "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	var info *verda.InstanceTypeInfo
	for i := range allTypes {
		if allTypes[i].InstanceType == instanceType {
			info = &allTypes[i]
			break
		}
	}
	if info == nil {
		return mcp.NewToolResultError(fmt.Sprintf("instance type %q not found", instanceType)), nil
	}

	instanceHourly := info.PricePerHour.Float64()
	if spot {
		instanceHourly = info.SpotPrice.Float64()
	}

	// Get volume pricing (shared cmdutil helper: same formula as the CLI).
	var osVolumeHourly, storageHourly float64
	if osVolumeGB > 0 || storageGB > 0 {
		osVolumeHourly, storageHourly, err = volumeHourlyRates(ctx, client, osVolumeGB, storageGB, storageType)
		if err != nil {
			return toolErrorResult(err), nil
		}
	}

	totalHourly := instanceHourly + osVolumeHourly + storageHourly
	result := map[string]any{
		"instance_type": instanceType,
		"spot":          spot,
		"estimate": map[string]any{
			"hourly":  round4(totalHourly),
			"daily":   round4(totalHourly * 24),
			"monthly": round4(totalHourly * cmdutil.HoursInMonth),
			"breakdown": map[string]any{
				"instance":  round4(instanceHourly),
				"os_volume": round4(osVolumeHourly),
				"storage":   round4(storageHourly),
			},
		},
	}
	return jsonResult(result)
}

// volumeHourlyRates prices the OS volume (always NVMe) and extra storage from
// the API volume-type catalog. A type missing from the catalog fails loudly —
// pricing it $0 would lie about cost (mirrors the CLI's volumeCostItem).
func volumeHourlyRates(ctx context.Context, client *verda.Client, osVolumeGB, storageGB int, storageType string) (osHourly, storageHourly float64, err error) {
	volTypes, err := client.VolumeTypes.GetAllVolumeTypes(ctx)
	if err != nil {
		return 0, 0, err
	}
	vtMap := make(map[string]verda.VolumeType, len(volTypes))
	for _, vt := range volTypes {
		vtMap[vt.Type] = vt
	}

	if osVolumeGB > 0 {
		vt, ok := vtMap[verda.VolumeTypeNVMe]
		if !ok {
			return 0, 0, fmt.Errorf("volume type catalog has no %q entry; cannot price the OS volume (valid types: %s)",
				verda.VolumeTypeNVMe, strings.Join(cmdutil.ValidVolumeTypeNames(vtMap), ", "))
		}
		osHourly = cmdutil.VolumeHourlyPrice(vt.Price.PricePerMonthPerGB, osVolumeGB)
	}
	if storageGB > 0 {
		vt, ok := vtMap[storageType]
		if !ok {
			return 0, 0, invalidArgError("storage_type",
				fmt.Sprintf("unknown volume type %q (valid types: %s)", storageType, strings.Join(cmdutil.ValidVolumeTypeNames(vtMap), ", ")))
		}
		storageHourly = cmdutil.VolumeHourlyPrice(vt.Price.PricePerMonthPerGB, storageGB)
	}
	return osHourly, storageHourly, nil
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleGetRunningCosts(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	instances, err := client.Instances.List(ctx, &verda.ListInstancesOptions{Status: "running"})
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	// Volume pricing for attached-volume costs (mirrors `verda cost running`).
	volTypes, err := client.VolumeTypes.GetAllVolumeTypes(ctx)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	vtMap := make(map[string]verda.VolumeType, len(volTypes))
	for _, vt := range volTypes {
		vtMap[vt.Type] = vt
	}

	type instanceCost struct {
		ID           string  `json:"id"`
		Hostname     string  `json:"hostname"`
		InstanceType string  `json:"instance_type"`
		HourlyCost   float64 `json:"hourly_cost"`
		VolumeCount  int     `json:"volume_count"`
		VolumeGB     int     `json:"volume_gb"`
		VolumeHourly float64 `json:"volume_hourly"` // attached-volume share of hourly_cost
	}

	var totalHourly float64
	costs := make([]instanceCost, 0, len(instances))
	for i := range instances {
		instanceHourly := instances[i].PricePerHour.Float64()

		var volCount, volGB int
		var volHourly float64
		for _, volID := range cmdutil.UniqueVolumeIDs(&instances[i]) {
			vol, err := client.Volumes.GetVolume(ctx, volID)
			if err != nil {
				// Out of time: fail rather than report an understated total.
				if ctx.Err() != nil {
					return mcp.NewToolResultError(ctx.Err().Error()), nil
				}
				continue
			}
			volCount++
			volGB += vol.Size
			if vt, ok := vtMap[vol.Type]; ok {
				volHourly += cmdutil.VolumeHourlyPrice(vt.Price.PricePerMonthPerGB, vol.Size)
			}
		}

		hourly := instanceHourly + volHourly
		totalHourly += hourly
		costs = append(costs, instanceCost{
			ID:           instances[i].ID,
			Hostname:     instances[i].Hostname,
			InstanceType: instances[i].InstanceType,
			HourlyCost:   hourly,
			VolumeCount:  volCount,
			VolumeGB:     volGB,
			VolumeHourly: round4(volHourly),
		})
	}

	result := map[string]any{
		"instances":    costs,
		"total_hourly": round4(totalHourly),
	}
	return jsonResult(result)
}

func round4(f float64) float64 {
	return math.Round(f*10000) / 10000
}
