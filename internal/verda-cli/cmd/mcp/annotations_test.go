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
	"encoding/json"
	"testing"
)

func TestEveryToolDeclaresAnnotations(t *testing.T) {
	t.Parallel()

	toolClass := map[string]string{
		"list_locations": "read", "list_instance_types": "read", "check_availability": "read",
		"vm_availability": "read", "list_images": "read", "list_vms": "read", "describe_vm": "read",
		"get_balance": "read", "estimate_cost": "read", "get_running_costs": "read",
		"list_ssh_keys": "read", "get_ssh_command": "read", "list_volumes": "read",
		"list_volumes_in_trash": "read", "list_serverless_compute": "read",
		"list_registry_credentials": "read", "list_secrets": "read", "list_containers": "read",
		"describe_container": "read", "list_container_replicas": "read", "get_container_env": "read",
		"list_batchjobs": "read", "describe_batchjob": "read", "registry_status": "read",
		"list_registry_repositories": "read", "list_registry_tags": "read",

		"add_ssh_key": "mutating", "create_volume": "mutating", "create_vm": "mutating",
		"create_container": "mutating", "create_batchjob": "mutating", "scale_container": "mutating",

		"vm_action": "destructive", "container_action": "destructive", "batchjob_action": "destructive",
		"delete_secret": "destructive", "delete_file_secret": "destructive",
		"delete_registry_credentials": "destructive", "unset_container_env": "destructive",
		"delete_registry_image": "destructive", "set_container_env": "destructive",
	}

	var list struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations struct {
				ReadOnly    *bool `json:"readOnlyHint"`
				Destructive *bool `json:"destructiveHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rpc(t, NewServer(nil), "tools/list", map[string]any{}), &list); err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		name, a := tool.Name, tool.Annotations
		class, ok := toolClass[name]
		if !ok {
			t.Errorf("unclassified or duplicate tool %q", name)
			continue
		}
		delete(toolClass, name)
		if a.ReadOnly == nil || a.Destructive == nil {
			t.Errorf("%s must advertise both readOnlyHint and destructiveHint", name)
			continue
		}
		wantRO, wantDestructive := class == "read", class == "destructive"
		if *a.ReadOnly != wantRO || *a.Destructive != wantDestructive {
			t.Errorf("%s (%s): readOnlyHint=%v destructiveHint=%v, want %v/%v",
				name, class, *a.ReadOnly, *a.Destructive, wantRO, wantDestructive)
		}
	}
	for name := range toolClass {
		t.Errorf("tool %q missing from tools/list", name)
	}
}
