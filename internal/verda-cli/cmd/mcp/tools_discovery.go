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

	"github.com/mark3labs/mcp-go/mcp"
)

func (s *Server) registerDiscoveryTools() {
	s.mcpServer.AddTool(
		mcp.NewTool("list_locations",
			readOnlyTool(),
			mcp.WithDescription("List available Verda Cloud datacenter locations"),
		),
		s.handleListLocations,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("list_instance_types",
			readOnlyTool(),
			mcp.WithDescription("List available instance types with specs and pricing"),
			mcp.WithBoolean("gpu_only", mcp.Description("Show only GPU instance types")),
			mcp.WithBoolean("cpu_only", mcp.Description("Show only CPU instance types")),
			mcp.WithBoolean("spot", mcp.Description("Show spot pricing")),
		),
		s.handleListInstanceTypes,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("check_availability",
			readOnlyTool(),
			mcp.WithDescription("Check instance type availability by location"),
			mcp.WithString("location", mcp.Description("Location code, e.g. FIN-01")),
			mcp.WithString("instance_type", mcp.Description("Instance type, e.g. 1V100.6V")),
			mcp.WithBoolean("spot", mcp.Description("Check spot availability")),
		),
		s.handleCheckAvailability,
	)

	s.mcpServer.AddTool(
		mcp.NewTool("list_images",
			readOnlyTool(),
			mcp.WithDescription("List available OS images. Optionally filter by instance type or category"),
			mcp.WithString("instance_type", mcp.Description("Filter images compatible with this instance type")),
			mcp.WithString("category", mcp.Description("Filter by category, e.g. ubuntu, pytorch")),
		),
		s.handleListImages,
	)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleListLocations(ctx context.Context, _ mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	locations, err := client.Locations.Get(ctx)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(locations)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleListInstanceTypes(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	gpuOnly, err := optionalBool(a, "gpu_only")
	if err != nil {
		return toolErrorResult(err), nil
	}
	cpuOnly, err := optionalBool(a, "cpu_only")
	if err != nil {
		return toolErrorResult(err), nil
	}

	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	types, err := client.InstanceTypes.Get(ctx, "")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	if gpuOnly || cpuOnly {
		filtered := types[:0]
		for i := range types {
			t := &types[i]
			isGPU := t.GPU.NumberOfGPUs > 0
			if gpuOnly && isGPU {
				filtered = append(filtered, *t)
			} else if cpuOnly && !isGPU {
				filtered = append(filtered, *t)
			}
		}
		types = filtered
	}

	return jsonResult(types)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleCheckAvailability(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	a := args(req)
	location, err := optionalString(a, "location")
	if err != nil {
		return toolErrorResult(err), nil
	}
	instanceType, err := optionalString(a, "instance_type")
	if err != nil {
		return toolErrorResult(err), nil
	}
	spot, err := optionalBool(a, "spot")
	if err != nil {
		return toolErrorResult(err), nil
	}

	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	// If checking a specific instance type, use the targeted API.
	if instanceType != "" {
		available, err := client.InstanceAvailability.GetInstanceTypeAvailability(ctx, instanceType, spot, location)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result := map[string]any{
			"instance_type": instanceType,
			"location":      location,
			"spot":          spot,
			"available":     available,
		}
		return jsonResult(result)
	}

	// Otherwise, return the full availability matrix.
	avail, err := client.InstanceAvailability.GetAllAvailabilities(ctx, spot, location)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return jsonResult(avail)
}

//nolint:gocritic // hugeParam: handler signature defined by mcp-go.
func (s *Server) handleListImages(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	instanceType, err := optionalString(args(req), "instance_type")
	if err != nil {
		return toolErrorResult(err), nil
	}

	client, err := s.verdaClient()
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	ctx, cancel := s.apiContext(ctx)
	defer cancel()

	var images any

	if instanceType != "" {
		images, err = client.Images.GetImagesByInstanceType(ctx, instanceType)
	} else {
		images, err = client.Images.Get(ctx)
	}
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	// TODO: filter by category if provided (API doesn't support it natively)
	return jsonResult(images)
}
