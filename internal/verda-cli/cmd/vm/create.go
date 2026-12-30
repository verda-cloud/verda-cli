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
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"

	"github.com/verda-cloud/verda-cli/pkg/tui/wizard"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"
)

var validSpotPolicies = map[string]struct{}{
	"":                                   {},
	verda.SpotDiscontinueKeepDetached:    {},
	verda.SpotDiscontinueMoveToTrash:     {},
	verda.SpotDiscontinueDeletePermanent: {},
}

// createOptions holds all configuration for vm create. Fields are populated
// in a defined sequence — each stage may read fields set by prior stages:
//
// Stage 1 — Flag parsing (cobra):
//
//	Sets all public fields from CLI flags. LocationCode defaults to FIN-01.
//
// Stage 2 — Template application (applyTemplate):
//
//	Fills fields the user did not pass explicitly (cobra Flags().Changed is
//	the authority — flags always beat template values). Sets billingTypeSet,
//	locationSet, storageSkip, startupScriptSkip coordination flags.
//	Expands HostnamePattern into Hostname (the location step re-expands
//	{location} against the effective location if the wizard runs).
//
// Stage 3 — Name resolution (resolveTemplateNames):
//
//	Resolves sshKeyNames → SSHKeyIDs, startupScriptName → StartupScriptID
//	via API calls. On failure, leaves IDs empty for wizard to prompt.
//
// Stage 4 — Wizard (buildCreateFlow steps):
//
//	Fills remaining gaps interactively. Steps check IsSet to skip pre-filled
//	values. Steps 8/9/10 (storage, ssh-keys, startup-script) manage state
//	directly via their Loader closures.
//
// Stage 5 — Request building (request()):
//
//	Reads all fields to assemble CreateInstanceRequest. Auto-sets
//	Contract="SPOT" when IsSpot && Contract is empty.
type createOptions struct {
	InstanceType string
	Image        string
	Hostname     string
	Description  string
	Kind         string
	From         string // --from template name or path

	SSHKeyIDs       []string
	LocationCode    string
	Contract        string
	Pricing         string
	StartupScriptID string
	launchSecurity  launchSecurity
	ExistingVolumes []string
	VolumeSpecs     []string
	IsSpot          bool
	Coupon          string

	Network   string
	Subnet    string
	PrivateIP string
	PublicIP  string

	OSVolumeName              string
	OSVolumeSize              int
	OSVolumeOnSpotDiscontinue string
	StorageName               string
	StorageSize               int
	StorageType               string
	StorageOnSpotDiscontinue  string

	Wait cmdutil.WaitOptions

	// Internal flags for template/wizard coordination.
	sshKeyNames         []string // names corresponding to SSHKeyIDs (for template saving)
	startupScriptName   string   // name corresponding to StartupScriptID (for template saving)
	billingTypeSet      bool     // true when billing type was pre-filled
	locationSet         bool     // true when location was pre-filled
	storageSkip         bool     // true when storage was explicitly skipped
	startupScriptSkip   bool     // true when startup script was explicitly skipped
	imageName           string   // human-readable image name (for template saving)
	hostnamePattern     string   // template-mode only: hostname pattern
	templateDescription string   // template-mode only: user description
}

// NewCmdCreate creates the vm create cobra command.
func NewCmdCreate(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	opts := &createOptions{
		LocationCode: verda.LocationFIN01,
		StorageType:  verda.VolumeTypeNVMe,
	}

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a VM instance",
		Long: cmdutil.LongDesc(`
			Create a Verda VM instance. Without flags, launches an interactive
			wizard. Use --from to pre-fill settings from a saved template.
			Flags passed alongside --from override the template values.

			Templates are created with "verda template create" and stored
			as YAML files under ~/.verda/templates/vm/.
		`),
		Example: cmdutil.Examples(`
			# Interactive wizard
			verda vm create

			# From a saved template. When the template and flags supply instance type,
			# OS, hostname and location, this deploys with no prompt or confirmation;
			# otherwise the wizard asks for what is missing, then asks to confirm.
			verda vm create --from gpu-training
			verda vm create --from gpu-training --hostname my-vm

			# Pick template from list
			verda vm create --from

			# From a template file
			verda vm create --from ./my-template.yaml

			# From a template, override specific fields with flags
			verda vm create --from gpu-training --location FIN-03
			verda vm create --from gpu-training --hostname my-vm --os-volume-size 200

			# Non-interactive with all flags
			verda vm create \
			  --kind gpu \
			  --instance-type 1V100.6V \
			  --location FIN-01 \
			  --os ubuntu-24.04-cuda-13.0-open-docker \
			  --os-volume-size 100 \
			  --hostname gpu-runner \
			  --ssh-key ssh_key_123

			# Attach to a private network; the subnet must be in the VM's location
			# (private and public IP default to auto)
			verda vm create --kind gpu --instance-type 1H200.141S.44V \
			  --os ubuntu-24.04-cuda-13.0-open-docker --hostname bench-1 \
			  --location FIN-03 --ssh-key ssh_key_123 \
			  --subnet sn_456

			# Create a confidential VM from a template, with raw SEV-SNP launch files
			verda vm create --from snp-vm --host-data-file host-data.bin \
			  --id-block-file id-block.bin --id-auth-file id-auth.bin
		`),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			// --from with NoOptDefVal: "verda vm create --from gpu-training"
			// leaves "gpu-training" as a positional arg. Recombine it.
			if cmd.Flags().Changed("from") && strings.TrimSpace(opts.From) == "" && len(args) == 1 {
				opts.From = args[0]
			} else if len(args) > 0 {
				return cmdutil.UsageErrorf(cmd, "unexpected argument %q", args[0])
			}
			return runCreate(cmd, f, ioStreams, opts)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.Kind, "kind", "", "Compute class: gpu or cpu")
	flags.StringVar(&opts.InstanceType, "instance-type", "", "Instance type, for example 1V100.6V")
	flags.StringVar(&opts.InstanceType, "type", "", "Alias of --instance-type")
	flags.StringVar(&opts.Image, "os", "", "OS image slug or an existing detached OS volume ID")
	flags.StringVar(&opts.Image, "image", "", "Alias of --os")
	flags.StringVar(&opts.Hostname, "hostname", "", "Hostname for the new VM")
	// No length limit documented: the API enforces none at 101 characters.
	flags.StringVar(&opts.Description, "description", "", "Human-readable description; defaults to the hostname")
	flags.StringSliceVar(&opts.SSHKeyIDs, "ssh-key", nil, "SSH key ID to inject into the instance; repeat the flag for multiple keys")
	flags.StringSliceVar(&opts.SSHKeyIDs, "ssh-key-id", nil, "Alias of --ssh-key")
	flags.StringVar(&opts.LocationCode, "location", opts.LocationCode, "Location code, for example FIN-01")
	flags.StringVar(&opts.Contract, "contract", "", "Billing contract: pay_as_go, long_term, or spot. Long-term durations are not exposed by POST /v1/instances.")
	flags.StringVar(&opts.Pricing, "pricing", "", "Pricing mode string accepted by the API, for example FIXED_PRICE")
	flags.StringVar(&opts.StartupScriptID, "startup-script", "", "Startup script ID to attach")
	flags.StringVar(&opts.StartupScriptID, "startup-script-id", "", "Alias of --startup-script")
	opts.launchSecurity.addFlags(cmd)
	flags.StringSliceVar(&opts.ExistingVolumes, "existing-volume", nil, "Existing volume ID to attach; repeat the flag for multiple volumes")
	flags.StringArrayVar(&opts.VolumeSpecs, "volume", nil, "Create and attach a new volume using name:size:type[:location[:on-spot-discontinue]]")
	flags.BoolVar(&opts.IsSpot, "is-spot", false, "Request a spot instance")
	flags.BoolVar(&opts.IsSpot, "spot", false, "Alias of --is-spot")
	flags.StringVar(&opts.Coupon, "coupon", "", "Coupon code to apply to the instance creation")
	flags.StringVar(&opts.Network, "network", "", "Private network ID (pn_...); uses its default subnet in the VM's --location; not needed with --subnet; defaults --private-ip and --public-ip to auto")
	flags.StringVar(&opts.Subnet, "subnet", "", "Private network subnet ID (sn_...); must be in the VM's --location; defaults --private-ip and --public-ip to auto")
	flags.StringVar(&opts.PrivateIP, "private-ip", "", "Private IP: auto, none, or an IPv4 address; must be paired with --public-ip")
	flags.StringVar(&opts.PublicIP, "public-ip", "", "Public IP: auto, none, or an IPv4 address reserved by the project (if this feature is enabled for it); must be paired with --private-ip")
	flags.StringVar(&opts.OSVolumeName, "os-volume-name", "", "Name of the OS volume to create; requires --os-volume-size")
	flags.IntVar(&opts.OSVolumeSize, "os-volume-size", 0, "Size of the OS volume in GiB; required if any other --os-volume-* flag is set")
	flags.StringVar(&opts.OSVolumeOnSpotDiscontinue, "os-volume-on-spot-discontinue", "", "Spot discontinue policy for the OS volume: keep_detached, move_to_trash, or delete_permanently; requires --os-volume-size and --is-spot")
	flags.StringVar(&opts.StorageName, "storage-name", "", "Name of the optional additional storage volume; defaults to <hostname>-storage")
	flags.IntVar(&opts.StorageSize, "storage-size", 0, "Size of the optional additional storage volume in GiB")
	flags.StringVar(&opts.StorageType, "storage-type", opts.StorageType, "Type of the optional additional storage volume")
	flags.StringVar(&opts.StorageOnSpotDiscontinue, "storage-on-spot-discontinue", "", "Spot discontinue policy for the optional additional storage volume")
	flags.StringVar(&opts.From, "from", "", "Create from a saved template; use alone to pick from list")
	flags.Lookup("from").NoOptDefVal = " " // allow --from without value (shows picker)
	_ = flags.MarkHidden("type")
	_ = flags.MarkHidden("image")
	_ = flags.MarkHidden("ssh-key-id")
	_ = flags.MarkHidden("startup-script-id")
	_ = flags.MarkHidden("spot")
	opts.Wait.AddFlags(flags, true)

	return cmd
}

func runCreate(cmd *cobra.Command, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *createOptions) error {
	security, warnings, err := opts.launchSecurity.forRequest(cmd)
	if err != nil {
		return cmdutil.UsageErrorf(cmd, "%v", err)
	}
	for _, w := range warnings {
		_, _ = fmt.Fprintf(ioStreams.ErrOut, "Warning: %s\n", w)
	}
	if err := opts.validateNetworkFlags(cmd.Flags().Changed); err != nil {
		return cmdutil.UsageErrorf(cmd, "%v", err)
	}
	client, err := f.InstanceCreateClient()
	if err != nil {
		return err
	}

	if missing := missingCreateFlags(opts); f.AgentMode() && len(missing) > 0 {
		return cmdutil.NewMissingFlagsError(missing)
	}

	if done, err := resolveCreateInputs(cmd, f, ioStreams, client, opts); done || err != nil {
		return err
	}

	base, err := opts.request()
	if err != nil {
		return cmdutil.UsageErrorf(cmd, "%v", err)
	}
	req := createInstanceRequest{CreateInstanceRequest: base, LaunchSecurity: security}

	cmdutil.DebugJSON(ioStreams.ErrOut, f.Debug(), "Request payload:", req)

	// Apply the agent default here because --agent is parsed after flag registration.
	wait := opts.Wait.Wait && (!f.AgentMode() || cmd.Flags().Changed("wait"))

	createCtx, createCancel := context.WithTimeout(cmd.Context(), f.Options().Timeout)
	defer createCancel()

	instance, err := cmdutil.WithSpinner(createCtx, f.Status(), "Creating VM instance...", func(ctx context.Context) (*verda.Instance, error) {
		return req.create(ctx, client)
	})
	if err != nil {
		return err
	}

	if wrote, werr := cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), cmdutil.NewInstanceView(instance)); wrote {
		if werr != nil {
			return werr
		}
		if wait {
			_, err = cmdutil.PollInstanceStatus(cmd.Context(), nil, client, instance.ID, opts.Wait)
			return err
		}
		return nil
	}

	if !wait {
		_, _ = fmt.Fprintf(ioStreams.Out, "Created instance: %s (%s)\n", instance.Hostname, instance.ID)
		return nil
	}
	inst, err := cmdutil.PollInstanceStatus(cmd.Context(), ioStreams.ErrOut, client, instance.ID, opts.Wait)
	if err != nil {
		return err
	}
	if inst != nil {
		volumes := fetchInstanceVolumes(cmd.Context(), client, inst)
		_, _ = fmt.Fprint(ioStreams.Out, renderInstanceCard(inst, volumes...))
	}
	return nil
}

func missingCreateFlags(opts *createOptions) []string {
	var missing []string
	if opts.Kind == "" {
		missing = append(missing, "--kind")
	}
	if opts.InstanceType == "" {
		missing = append(missing, "--instance-type")
	}
	if opts.Image == "" {
		missing = append(missing, "--os")
	}
	if opts.Hostname == "" {
		missing = append(missing, "--hostname")
	}
	return missing
}

func runWizard(ctx context.Context, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *createOptions, client *verda.Client) error {
	flow := buildCreateFlow(ctx, func() (*verda.Client, error) { return client, nil }, opts, WizardModeDeploy)
	engine := wizard.NewEngine(f.Prompter(), f.Status(), wizard.WithOutput(ioStreams.ErrOut))
	return engine.Run(ctx, flow)
}

func (o *createOptions) request() (verda.CreateInstanceRequest, error) {
	contract, err := normalizeContract(o.Contract)
	if err != nil {
		return verda.CreateInstanceRequest{}, err
	}
	if o.IsSpot && contract == "" {
		contract = "SPOT"
	}
	if _, ok := validSpotPolicies[o.OSVolumeOnSpotDiscontinue]; !ok {
		return verda.CreateInstanceRequest{}, fmt.Errorf("invalid --os-volume-on-spot-discontinue %q", o.OSVolumeOnSpotDiscontinue)
	}
	if o.OSVolumeOnSpotDiscontinue != "" && !o.IsSpot {
		return verda.CreateInstanceRequest{}, errors.New("--os-volume-on-spot-discontinue requires --is-spot")
	}
	if err := validateKind(o.Kind, o.InstanceType); err != nil {
		return verda.CreateInstanceRequest{}, err
	}
	if err := cmdutil.ValidateHostname(o.Hostname); err != nil {
		return verda.CreateInstanceRequest{}, fmt.Errorf("invalid --hostname: %w", err)
	}

	volumes, err := parseVolumeSpecs(o.VolumeSpecs, o.IsSpot)
	if err != nil {
		return verda.CreateInstanceRequest{}, err
	}
	volumes, err = appendStorageVolume(volumes, o)
	if err != nil {
		return verda.CreateInstanceRequest{}, err
	}

	req := verda.CreateInstanceRequest{
		InstanceType:    o.InstanceType,
		Image:           o.Image,
		Hostname:        o.Hostname,
		Description:     o.descriptionValue(),
		SSHKeyIDs:       append([]string(nil), o.SSHKeyIDs...),
		LocationCode:    o.LocationCode,
		Contract:        contract,
		Pricing:         o.Pricing,
		ExistingVolumes: append([]string(nil), o.ExistingVolumes...),
		Volumes:         volumes,
		IsSpot:          o.IsSpot,
	}

	if o.StartupScriptID != "" {
		req.StartupScriptID = new(o.StartupScriptID)
	}
	if o.Coupon != "" {
		req.Coupon = new(o.Coupon)
	}
	if o.OSVolumeName != "" || o.OSVolumeSize > 0 || o.OSVolumeOnSpotDiscontinue != "" {
		if o.OSVolumeSize <= 0 {
			return verda.CreateInstanceRequest{}, errors.New("--os-volume-size must be positive when OS volume options are provided")
		}
		name := o.OSVolumeName
		if name == "" {
			name = o.Hostname + "-os"
		}
		req.OSVolume = &verda.OSVolumeCreateRequest{
			Name:              name,
			Size:              o.OSVolumeSize,
			OnSpotDiscontinue: o.OSVolumeOnSpotDiscontinue,
		}
	}

	if err := o.applyNetwork(&req); err != nil {
		return verda.CreateInstanceRequest{}, err
	}

	if err := req.Validate(); err != nil {
		return verda.CreateInstanceRequest{}, err
	}

	return req, nil
}

// validateNetworkFlags runs before the template and wizard; neither sets these fields.
func (o *createOptions) validateNetworkFlags(changed func(string) bool) error {
	for _, flag := range []struct{ name, value string }{
		{"network", o.Network},
		{"subnet", o.Subnet},
		{"private-ip", o.PrivateIP},
		{"public-ip", o.PublicIP},
	} {
		if changed(flag.name) && strings.TrimSpace(flag.value) == "" {
			return fmt.Errorf("--%s: a value is required", flag.name)
		}
	}
	return o.applyNetwork(&verda.CreateInstanceRequest{})
}

// applyNetwork leaves req unchanged when no network flag is set.
func (o *createOptions) applyNetwork(req *verda.CreateInstanceRequest) error {
	network := strings.TrimSpace(o.Network)
	subnet := strings.TrimSpace(o.Subnet)
	private := verda.IPAllocation(strings.TrimSpace(o.PrivateIP))
	public := verda.IPAllocation(strings.TrimSpace(o.PublicIP))
	attached := network != "" || subnet != ""

	if private == "" && public == "" {
		if !attached {
			return nil
		}
		private, public = verda.IPAllocAuto, verda.IPAllocAuto
	}
	if err := validateIPFlags(attached, private, public); err != nil {
		return err
	}

	req.Network = network
	req.Subnet = subnet
	req.PrivateIP = &private
	req.PublicIP = &public
	return nil
}

func validateIPFlags(attached bool, private, public verda.IPAllocation) error {
	// First, so that a missing --public-ip is not reported for a pair that can never be valid.
	if attached && private == verda.IPAllocNone {
		return errors.New("--network and --subnet require a private address: use --private-ip auto or an IPv4 address, together with --public-ip")
	}
	if private != "" {
		if err := private.Validate(); err != nil {
			return fmt.Errorf("invalid --private-ip: %w", err)
		}
	}
	if public != "" {
		if err := public.Validate(); err != nil {
			return fmt.Errorf("invalid --public-ip: %w", err)
		}
	}
	switch {
	case private == "":
		return errors.New("--public-ip requires --private-ip, for example --private-ip auto")
	case public == "":
		return errors.New("--private-ip requires --public-ip, for example --public-ip auto")
	case private == verda.IPAllocNone && public != verda.IPAllocAuto:
		return errors.New("--private-ip none requires --public-ip auto")
	}
	return nil
}

func (o *createOptions) descriptionValue() string {
	if strings.TrimSpace(o.Description) != "" {
		return o.Description
	}
	return o.Hostname
}

func normalizeContract(value string) (string, error) {
	normalized := strings.TrimSpace(strings.ToLower(value))
	switch normalized {
	case "":
		return "", nil
	case "pay_as_go", "pay-as-go", "pay_as_you_go", "pay-as-you-go", "payg", "pay as go", "pay as you go":
		return contractPayAsYouGo, nil
	case "spot":
		return contractSpot, nil
	case "long_term", "long-term", "long term":
		return contractLongTerm, nil
	case "1 month", "3 months", "6 months", "1 year", "2 years", "1_month", "3_months", "6_months", "1_year", "2_years":
		return "", errors.New("the current POST /v1/instances public API does not accept long-term duration values on instance creation; use --contract long_term only if your backend supports it")
	default:
		return "", fmt.Errorf("invalid --contract %q", value)
	}
}

func validateKind(kind, instanceType string) error {
	if kind == "" {
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(kind)) {
	case kindCPU:
		if !cmdutil.IsCPUInstanceType(instanceType) {
			return fmt.Errorf("--kind cpu does not match --instance-type %q", instanceType)
		}
	case kindGPU:
		if cmdutil.IsCPUInstanceType(instanceType) {
			return fmt.Errorf("--kind gpu does not match --instance-type %q", instanceType)
		}
	default:
		return fmt.Errorf("invalid --kind %q: expected cpu or gpu", kind)
	}

	return nil
}

func parseVolumeSpecs(specs []string, isSpot bool) ([]verda.VolumeCreateRequest, error) {
	volumes := make([]verda.VolumeCreateRequest, 0, len(specs))
	for _, spec := range specs {
		volume, err := parseVolumeSpec(spec, isSpot)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, volume)
	}
	return volumes, nil
}

func parseVolumeSpec(spec string, isSpot bool) (verda.VolumeCreateRequest, error) {
	parts := strings.Split(spec, ":")
	if len(parts) < 3 || len(parts) > 5 {
		return verda.VolumeCreateRequest{}, fmt.Errorf("invalid --volume %q: expected name:size:type[:location[:on-spot-discontinue]]", spec)
	}

	size, err := strconv.Atoi(parts[1])
	if err != nil || size <= 0 {
		return verda.VolumeCreateRequest{}, fmt.Errorf("invalid --volume %q: size must be a positive integer", spec)
	}

	volume := verda.VolumeCreateRequest{
		Name: parts[0],
		Size: size,
		Type: parts[2],
	}
	if len(parts) >= 4 && parts[3] != "" {
		volume.LocationCode = parts[3]
	}
	if len(parts) == 5 && parts[4] != "" {
		if !isSpot {
			return verda.VolumeCreateRequest{}, fmt.Errorf("invalid --volume %q: on-spot-discontinue requires --is-spot", spec)
		}
		if _, ok := validSpotPolicies[parts[4]]; !ok {
			return verda.VolumeCreateRequest{}, fmt.Errorf("invalid --volume %q: unknown on-spot-discontinue policy %q", spec, parts[4])
		}
		volume.OnSpotDiscontinue = parts[4]
	}

	if err := volume.Validate(); err != nil {
		return verda.VolumeCreateRequest{}, fmt.Errorf("invalid --volume %q: %w", spec, err)
	}

	return volume, nil
}

func appendStorageVolume(volumes []verda.VolumeCreateRequest, o *createOptions) ([]verda.VolumeCreateRequest, error) {
	storageType := o.StorageType
	if storageType == "" {
		storageType = verda.VolumeTypeNVMe
	}

	if _, ok := validSpotPolicies[o.StorageOnSpotDiscontinue]; !ok {
		return nil, fmt.Errorf("invalid --storage-on-spot-discontinue %q", o.StorageOnSpotDiscontinue)
	}
	if o.StorageOnSpotDiscontinue != "" && !o.IsSpot {
		return nil, errors.New("--storage-on-spot-discontinue requires --is-spot")
	}

	if o.StorageSize == 0 && o.StorageName == "" && o.StorageOnSpotDiscontinue == "" {
		return volumes, nil
	}
	if o.StorageSize <= 0 {
		return nil, errors.New("--storage-size must be positive when storage options are provided")
	}

	name := o.StorageName
	if name == "" {
		name = o.Hostname + "-storage"
	}

	volume := verda.VolumeCreateRequest{
		Name:              name,
		Size:              o.StorageSize,
		Type:              storageType,
		LocationCode:      o.LocationCode,
		OnSpotDiscontinue: o.StorageOnSpotDiscontinue,
	}
	if err := volume.Validate(); err != nil {
		return nil, fmt.Errorf("invalid --storage options: %w", err)
	}

	return append(volumes, volume), nil
}
