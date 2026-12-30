# verda vm -- Manage virtual machines

Parent command for creating and managing Verda Cloud VM instances (GPU and CPU).

## Commands

| Command | Description | Key Flags |
|---------|-------------|-----------|
| `verda vm create` | Create a VM instance | `--kind`, `--instance-type`, `--os`, `--hostname`, `--location`, `--is-spot`, `--contract`, `--ssh-key`, `--os-volume-size`, `--storage-size`, `--volume`, `--existing-volume`, `--startup-script`, `--coupon`, `--network`, `--subnet`, `--private-ip`, `--public-ip`, `--description`, `--pricing`, `--from`, `--host-data-file`, `--id-block-file`, `--id-auth-file`, `--author-key-enabled`, `--expected-launch-digest`, `--mr-config-id-file`, `--mr-owner-file`, `--mr-owner-config-file` |
| `verda vm list` | List VM instances | `--status`, `--location` |
| `verda vm describe` | Show instance details | _(positional ID or interactive picker)_ |
| `verda vm availability` | Show instance type pricing + availability | `--location`, `--type`, `--kind`, `--spot` |
| `verda vm action` | Perform actions on a VM instance | `--id` |
| `verda vm start` | Start an offline instance | `--all`, `--status`, `--hostname` |
| `verda vm shutdown` | Shutdown a running instance | `--all`, `--status`, `--hostname` |
| `verda vm hibernate` | Hibernate a running instance (deprecated) | `--all`, `--status`, `--hostname` |
| `verda vm delete` | Delete an instance | `--all`, `--status`, `--hostname`, `--with-volumes` |

Aliases: `verda instance`, `verda instances`

Hibernate is deprecated and will be removed in a future version. It discontinues compute and retains volumes. Retained volumes continue billing.

## Usage Examples

### Create

```bash
# Interactive (wizard launches when required fields are missing)
verda vm create

# From a saved template: no prompt or confirmation when the template and flags
# give instance type, OS, hostname and location; otherwise the wizard asks for
# what is missing, then asks to confirm
verda vm create --from gpu-training

# From a template, override specific fields with flags
verda vm create --from gpu-training --location FIN-03
verda vm create --from gpu-training --hostname my-vm --os-volume-size 200

# Pick template from list
verda vm create --from

# Non-interactive GPU instance
verda vm create \
  --kind gpu \
  --instance-type 1V100.6V \
  --location FIN-01 \
  --os ubuntu-24.04-cuda-12.8-open-docker \
  --os-volume-size 100 \
  --hostname gpu-runner \
  --description "GPU runner for batch jobs" \
  --ssh-key ssh_key_123

# Non-interactive CPU spot instance with additional storage
verda vm create \
  --kind cpu \
  --instance-type CPU.4V.16G \
  --location FIN-03 \
  --os ubuntu-24.04 \
  --os-volume-size 55 \
  --hostname training-node \
  --is-spot \
  --storage-size 500

# Attach an existing volume and a new inline volume
verda vm create \
  --instance-type 1V100.6V \
  --os ubuntu-24.04-cuda-12.8-open-docker \
  --hostname my-vm \
  --existing-volume vol_abc123 \
  --volume data:500:NVMe:FIN-03:move_to_trash --is-spot

# Confidential VM with customer launch inputs (AMD SEV-SNP); files hold raw bytes of the exact size
verda vm create \
  --instance-type 8B300.240V.CC \
  --os ubuntu-24.04 \
  --hostname cc-vm \
  --host-data-file host-data.bin \
  --id-block-file id-block.bin \
  --id-auth-file id-auth.bin \
  --author-key-enabled

# Intel TDX instance types take the three MR files instead
verda vm create --from tdx-vm --mr-config-id-file mrconfigid.bin --mr-owner-file mrowner.bin --mr-owner-config-file mrownerconfig.bin
```

### Private network

Attach the VM to a private network created with `verda network create` (beta).

```bash
# --private-ip and --public-ip default to auto when --network or --subnet is given
verda vm create --kind gpu --instance-type 1H200.141S.44V --os ubuntu-24.04-cuda-13.0-open-docker \
  --hostname bench-1 --location FIN-03 --ssh-key ssh_key_123 \
  --subnet sn_456

# Fixed private address, no public address
verda vm create --kind gpu --instance-type 1H200.141S.44V --os ubuntu-24.04-cuda-13.0-open-docker \
  --hostname bench-2 --location FIN-03 --ssh-key ssh_key_123 \
  --subnet sn_456 --private-ip 10.0.0.5 --public-ip none
```

The subnet must be in the VM's `--location` (default FIN-01). A literal `--public-ip` must be an address that the project reserved, and the API must have this feature enabled for the project. The API checks both.

Rules (the CLI checks the flags before the wizard and the API call):

- A flag that is passed must have a value.
- `--private-ip` and `--public-ip` go together. Each is `auto`, `none` or an IPv4 address.
- `--subnet` is enough: it identifies the network. The API rejects a `--network` that the subnet does not belong to.
- `--network` without `--subnet` uses the network's default subnet in the VM's location.
- With `--network` or `--subnet` and no IP flag, both default to `auto`.
- `--private-ip none` needs `--public-ip auto`, and cannot be used with `--network` or `--subnet`.
- `--private-ip auto` or an address without `--network` and `--subnet` puts the VM in the project's default network, in its default subnet for the VM's location.
- In a location that supports only private networks, the API attaches the VM to a private network even with `--private-ip none`.

`--output json` of `vm create`, `vm list` and `vm describe` shows `ip` (public), `private_ip`, `private_network_id` and `subnet_id`.

### Launch security files

Confidential-compute instance types only; the API rejects them for other types and for the wrong vendor.

| Flag | Bytes | Meaning |
|------|-------|---------|
| `--host-data-file` | 32 | SEV-SNP HOST_DATA, copied unchanged into every attestation report |
| `--id-block-file` + `--id-auth-file` | 96 + 4096 | SEV-SNP ID block (expected launch digest, policy, family/image id) and the signatures and keys over it; the firmware refuses a launch that does not match |
| `--author-key-enabled` | — | Also verify the author key signature carried in the ID auth block |
| `--expected-launch-digest` | 96 hex | Local check that the ID block's launch digest equals a digest you computed yourself |
| `--mr-config-id-file`, `--mr-owner-file`, `--mr-owner-config-file` | 48 each | Intel TDX MRCONFIGID / MROWNER / MROWNERCONFIG, reflected in the TD report |

The CLI checks the ID block signature (and author signature) locally and warns when the block's guest policy differs from the policy Verda currently launches with. The file contents never appear in `--debug` output.

### List

```bash
# Interactive list with instance selector
verda vm list

# Filter by status
verda vm list --status running
```

### Action / Shortcuts

```bash
# Interactive: select instance then action
verda vm action

# Specify instance ID directly
verda vm action --id abc-123

# Shortcut commands (batch-capable)
verda vm start
verda vm shutdown --all --status running
verda vm delete --all --hostname "gpu-*" --with-volumes
```

## Interactive vs Non-Interactive

### Create

The wizard launches automatically when any of `--instance-type`, `--os`, or `--hostname` are missing. The wizard walks through 13 steps:

1. Billing type (On-Demand or Spot)
2. Contract period (skipped for Spot)
3. Compute type (GPU or CPU)
4. Instance type (deploy mode: filtered by kind and availability; template mode: all types from instance-types API)
5. Datacenter location (deploy mode: filtered by instance type availability; template mode: all locations, optional)
6. OS image (cluster images excluded)
7. OS volume size (default: 50 GiB)
8. Storage -- add new volumes, attach existing detached volumes, or skip
9. SSH keys -- select existing or add new inline
10. Startup script -- select existing, add new (from file or paste), or skip
11. Hostname (auto-generated default based on location)
12. Description (defaults to hostname)
13. Deployment summary with cost breakdown and confirmation

When all three required flags are provided, the wizard is skipped entirely.

### List

Always interactive. Displays instances in a selectable list. Selecting an instance fetches fresh details (including volumes) and renders a styled card. Loop continues until "Exit" is chosen.

### Action

Interactive instance selector appears when `--id` is not provided. Available actions depend on instance status:

| Action | Available when |
|--------|---------------|
| Start | offline |
| Shutdown | running |
| Force shutdown | running |
| Hibernate (deprecated) | running |
| Delete instance | always |

Destructive actions (Shutdown, Force shutdown, Delete) show confirmation prompts with warnings. Delete has a sub-flow for selecting which attached volumes to also delete.

## Architecture Notes

### Files

- **vm.go** -- Parent command definition, registers subcommands and shortcut commands
- **create.go** -- `vm create` command, flag definitions, `createOptions` struct (with 5-stage mutation lifecycle), request building, contract normalization, volume spec parsing, kind validation
- **wizard.go** -- 13 wizard step definitions using the wizard engine; `clientFunc` lazy client pattern; `WizardMode` (Deploy vs Template); `RunTemplateWizard`; step Default functions for pre-selection
- **wizard_cache.go** -- `apiCache` struct for deduplicating API calls, `fetchLocations` (locations without availability), `loadAllLocations`/`loadAvailableLocations` (extracted location loaders), `ensurePricingCache`, instance type matching (`instanceUnits`, `matchesKind`, `formatGPU`, `formatMemory`) — volume price math lives in `cmdutil` (`VolumeHourlyPrice`/`VolumeMonthlyPrice`)
- **wizard_subflows.go** -- Interactive sub-flows for SSH key creation, startup script creation, storage volume management; choice builders for multi-select prompts
- **wizard_summary.go** -- `renderDeploymentSummary` with full cost breakdown (accepts `io.Writer`)
- **template_apply.go** -- `resolveCreateInputs` orchestration, `applyTemplate`, `resolveTemplateNames` (with warnings), `printTemplateSummary`, `pickTemplate`
- **list.go** -- `vm list` command with interactive instance selector, parallel volume fetching (bounded concurrency)
- **describe.go** -- `vm describe` with optional interactive picker
- **availability.go** -- `vm availability` with pricing table and spot price column
- **action.go** -- `vm action` command, `instanceAction` data-driven action definitions, status-filtered action menu, confirmation flows, delete sub-flow with volume selection
- **batch.go** -- Batch operations (`--all`, `--hostname` glob), per-instance error reporting, agent-mode structured JSON output
- **shortcuts.go** -- Generated shortcut commands (`vm start`, `vm shutdown`, `vm hibernate`, `vm delete`) from `shortcutDef` structs
- **instances.go** -- Shared `fetchInstances` helper with spinner and status filtering, `filterByStatus`
- **status_view.go** -- Instance card renderer, status-to-color mappings

### API Endpoints / SDK Methods

- `client.Instances.Create` -- Create instance
- `client.Instances.List` -- List instances (with optional status filter via `ListInstancesOptions`)
- `client.Instances.GetByID` -- Get instance details
- `client.Instances.Start` / `Shutdown` / `ForceShutdown` / `Hibernate` -- Instance lifecycle
- `client.Instances.Delete` -- Delete instance with optional volume IDs
- `client.Instances.Action` -- Bulk action on multiple instances
- `client.InstanceAvailability.GetAllAvailabilities` -- Location/instance type availability
- `client.InstanceTypes.Get` -- Instance type catalog with pricing
- `client.Images.Get` -- OS image catalog
- `client.Locations.Get` -- Datacenter locations
- `client.Volumes.GetVolume` / `ListVolumes` -- Volume details
- `client.VolumeTypes.GetAllVolumeTypes` -- Volume type pricing
- `client.SSHKeys.GetAllSSHKeys` / `AddSSHKey` -- SSH key management
- `client.StartupScripts.GetAllStartupScripts` / `AddStartupScript` -- Startup script management
- `client.LongTerm.GetInstancePeriods` -- Long-term contract periods

### Business Logic

- **Pricing**: `price_per_hour` from the API is the TOTAL instance price, not per-GPU. Per-unit price is derived by dividing by GPU count (or vCPU count for CPU instances).
- **Volume pricing**: Hourly = `ceil(monthlyPerGB * sizeGB / 730 * 10000) / 10000` (730 = hours in a month, matching the web frontend).
- **Spot policies**: OS volumes and storage volumes support `keep_detached`, `move_to_trash`, or `delete_permanently` on spot discontinue. Spot policies are rejected when `--is-spot` is false.
- **Contract normalization**: Accepts many variants (pay_as_go, pay-as-you-go, payg, etc.) and normalizes to API values. Long-term duration strings (1 month, 3 months, etc.) are rejected because the POST API does not accept them.
- **Kind validation**: `--kind cpu` requires a CPU instance type (name starts with `CPU`, e.g. `CPU.4V.16G`, `CPU-TURIN.4V.16G`); `--kind gpu` rejects them. The rule lives in `cmdutil.IsCPUInstanceType`.
- **Volume specs**: `--volume` flag uses `name:size:type[:location[:on-spot-discontinue]]` format.
- **Status polling**: After create or action, polls every 5s (up to 5 min timeout) with animated spinner showing elapsed time. Terminal statuses: running, offline, error, discontinued, not_found, no_capacity.
- **Parallel volume fetching**: `fetchInstanceVolumes` uses goroutines with bounded concurrency (max 5) instead of sequential N+1 queries.
