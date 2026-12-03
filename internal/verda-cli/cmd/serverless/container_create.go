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

package serverless

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/verda-cloud/verda-cli/pkg/tui/wizard"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	cmdutil "github.com/verda-cloud/verda-cli/internal/verda-cli/cmd/util"
)

// Queue-load presets map CLI names to ScalingTriggers.QueueLoad thresholds.
const (
	PresetInstant   = "instant"
	PresetBalanced  = "balanced"
	PresetCostSaver = "cost-saver"
	PresetCustom    = "custom"

	queueLoadInstant   = 1
	queueLoadBalanced  = 3
	queueLoadCostSaver = 6

	// Server-provisioned scratch at /data (size omitted). Runtime supplies /dev/shm.
	defaultGeneralStoragePath = "/data"

	defaultExposedPort     = 80
	defaultHealthcheckPath = "/health"
	defaultMaxReplicas     = 3
	defaultConcurrency     = 1
	defaultScaleDownDelay  = 300 * time.Second
	defaultRequestTTL      = 300 * time.Second
)

// queuePreset is a named queue-load threshold; PresetCustom is not one.
type queuePreset struct {
	name, label, description string
	threshold                int
}

var queuePresets = []queuePreset{
	{PresetInstant, "Instant", "Scale up as soon as any request arrives. Minimizes time in queue.", queueLoadInstant},
	{PresetBalanced, "Balanced", "Short queue wait before scaling up. Good for most APIs.", queueLoadBalanced},
	{PresetCostSaver, "Cost saver", "Fewer replicas; requests may wait longer in queue.", queueLoadCostSaver},
}

// ContainerCreateOptions holds flags/wizard state; Request() builds the SDK payload.
type ContainerCreateOptions struct {
	Name  string
	Image string

	Spot bool

	Compute     string
	ComputeSize int

	RegistryCreds string // empty = public

	Port            int
	HealthcheckOff  bool
	HealthcheckPort int
	HealthcheckPath string
	Env             []string // KEY=VALUE
	EnvSecret       []string // KEY=SECRET_NAME
	Entrypoint      []string
	Cmd             []string

	MinReplicas    int
	MaxReplicas    int
	Concurrency    int
	QueuePreset    string
	QueueLoad      int // custom override; 0 = use preset
	CPUUtil        int // 0 = off; >0 = enable + threshold
	GPUUtil        int // 0 = off; >0 = enable + threshold
	ScaleUpDelay   time.Duration
	ScaleDownDelay time.Duration
	RequestTTL     time.Duration

	SecretMounts []string // SECRET:PATH

	Yes bool
}

// NewContainerCreateOptions returns the CLI defaults; the MCP server starts from the same values.
func NewContainerCreateOptions() *ContainerCreateOptions {
	return &ContainerCreateOptions{
		ComputeSize:     1,
		Port:            defaultExposedPort,
		HealthcheckPath: defaultHealthcheckPath,
		MinReplicas:     0,
		MaxReplicas:     defaultMaxReplicas,
		Concurrency:     defaultConcurrency,
		QueuePreset:     PresetBalanced,
		ScaleUpDelay:    0,
		ScaleDownDelay:  defaultScaleDownDelay,
		RequestTTL:      defaultRequestTTL,
	}
}

func newCmdContainerCreate(f cmdutil.Factory, ioStreams cmdutil.IOStreams) *cobra.Command {
	opts := NewContainerCreateOptions()

	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a serverless container deployment",
		Long: cmdutil.LongDesc(`
			Create an always-on serverless container deployment. If --name,
			--image or --compute is missing (outside agent mode), an interactive
			wizard asks for the settings. With flags, builds the deployment
			request directly and submits it.

			Images must use a specific tag — ":latest" is rejected client-side.
		`),
		Example: cmdutil.Examples(`
			# Minimal flag-driven
			verda container create \
			  --name my-endpoint \
			  --image ghcr.io/ai-dock/comfyui:cpu-22.04 \
			  --compute "CPU Node" --compute-size 8

			# With env vars and scaling preset
			verda container create \
			  --name my-api --image ghcr.io/me/llm:v1.2 \
			  --compute H200 --compute-size 1 \
			  --env HF_HOME=/data/.huggingface \
			  --max-replicas 5 --queue-preset cost-saver
		`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runContainerCreate(cmd, f, ioStreams, opts)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.Name, flagName, "", "Deployment name (URL slug; immutable after create)")
	flags.StringVar(&opts.Image, flagImage, "", "Container image reference (must not be ':latest')")

	flags.BoolVar(&opts.Spot, flagSpot, false, "Use spot compute instead of on-demand")

	flags.StringVar(&opts.Compute, flagCompute, "", "Compute resource name, quoted if it has spaces (e.g. H200, \"CPU Node\", \"RTX PRO 6000\")")
	flags.IntVar(&opts.ComputeSize, flagComputeSize, 1, "Number of GPUs or vCPU cores per replica (CPU Node takes vCPU counts such as 8, 16 or 32)")

	flags.StringVar(&opts.RegistryCreds, flagRegistryCreds, "", "Registry credentials name (empty = public)")
	// No-op kept so existing scripts don't fail on an unknown flag; public is the default.
	flags.Bool(flagRegistryPublic, false, "Pull image anonymously (default)")
	_ = flags.MarkDeprecated(flagRegistryPublic, "a public image is already the default when --registry-creds is not set")

	flags.IntVar(&opts.Port, flagPort, opts.Port, "Exposed HTTP port")
	flags.BoolVar(&opts.HealthcheckOff, flagHealthcheckOff, false, "Disable healthcheck (default: on at /health)")
	flags.IntVar(&opts.HealthcheckPort, flagHealthcheckPort, 0, "Healthcheck HTTP port (defaults to --port)")
	flags.StringVar(&opts.HealthcheckPath, flagHealthcheckPath, opts.HealthcheckPath, "Healthcheck HTTP path")
	flags.StringArrayVar(&opts.Env, flagEnv, nil, "Environment variable KEY=VALUE (KEY uppercase); repeat for multiple")
	flags.StringArrayVar(&opts.EnvSecret, flagEnvSecret, nil, "Secret-backed env KEY=SECRET_NAME (KEY uppercase); repeat for multiple")
	flags.StringArrayVar(&opts.Entrypoint, flagEntrypoint, nil, "Override image ENTRYPOINT; repeat for multiple args")
	flags.StringArrayVar(&opts.Cmd, flagCmd, nil, "Override image CMD; repeat for multiple args")

	flags.IntVar(&opts.MinReplicas, flagMinReplicas, opts.MinReplicas, "Minimum replica count (0 = scale-to-zero)")
	flags.IntVar(&opts.MaxReplicas, flagMaxReplicas, opts.MaxReplicas, "Maximum replica count")
	flags.IntVar(&opts.Concurrency, flagConcurrency, opts.Concurrency, "Concurrent requests per replica")
	flags.StringVar(&opts.QueuePreset, flagQueuePreset, opts.QueuePreset, "Scaling preset: instant | balanced | cost-saver | custom")
	flags.IntVar(&opts.QueueLoad, flagQueueLoad, 0, "Custom queue-load threshold (1..1000); sets --queue-preset=custom when used")
	flags.IntVar(&opts.CPUUtil, flagCPUUtil, 0, fmt.Sprintf("CPU utilization trigger threshold %% (%d..%d); 0 = off", minUtilThreshold, maxUtilThreshold))
	flags.IntVar(&opts.GPUUtil, flagGPUUtil, 0, fmt.Sprintf("GPU utilization trigger threshold %% (%d..%d); 0 = off", minUtilThreshold, maxUtilThreshold))
	flags.DurationVar(&opts.ScaleUpDelay, flagScaleUpDelay, opts.ScaleUpDelay, "Delay before scaling up")
	flags.DurationVar(&opts.ScaleDownDelay, flagScaleDownDelay, opts.ScaleDownDelay, "Delay before scaling down")
	flags.DurationVar(&opts.RequestTTL, flagRequestTTL, opts.RequestTTL, "How long a pending request may live before deletion")

	flags.StringArrayVar(&opts.SecretMounts, flagSecretMount, nil, "Secret mount SECRET:MOUNT_PATH; repeat for multiple")

	flags.BoolVarP(&opts.Yes, flagYes, "y", false, "Skip the deploy confirmation (agent mode never prompts)")

	return cmd
}

func runContainerCreate(cmd *cobra.Command, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *ContainerCreateOptions) error {
	// In --agent, validate required flags before VerdaClient() so MISSING_REQUIRED_FLAGS beats auth errors.
	if f.AgentMode() {
		if missing := missingContainerCreateFlags(opts); len(missing) > 0 {
			return cmdutil.NewMissingFlagsError(missing)
		}
	} else if opts.Name == "" || opts.Image == "" || opts.Compute == "" {
		if err := runContainerWizard(cmd.Context(), f, ioStreams, opts); err != nil {
			return err
		}
	}

	client, err := f.VerdaClient()
	if err != nil {
		return err
	}

	req, err := opts.Request()
	if err != nil {
		return cmdutil.UsageErrorf(cmd, "%v", err)
	}

	cmdutil.DebugJSON(ioStreams.ErrOut, f.Debug(), "Request payload:", req)

	// Human confirm after summary; agent mode and --yes skip it.
	if !f.AgentMode() && !opts.Yes {
		renderContainerSummary(ioStreams.ErrOut, opts)
		confirmed, err := f.Prompter().Confirm(cmd.Context(), fmt.Sprintf("Deploy %s?", opts.Name))
		if err != nil && !isPromptCancel(err) {
			return err
		}
		if err != nil || !confirmed {
			_, _ = fmt.Fprintln(ioStreams.ErrOut, "Canceled.")
			return nil
		}
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), f.Options().Timeout)
	defer cancel()

	deployment, err := cmdutil.WithSpinner(ctx, f.Status(), "Creating container deployment...", func(ctx context.Context) (*verda.ContainerDeployment, error) {
		return client.ContainerDeployments.CreateDeployment(ctx, req)
	})
	if err != nil {
		return err
	}

	if wrote, werr := cmdutil.WriteStructured(ioStreams.Out, f.OutputFormat(), deployment); wrote {
		return werr
	}

	_, _ = fmt.Fprintf(ioStreams.Out, "Created deployment %q\n", deployment.Name)
	_, _ = fmt.Fprintf(ioStreams.Out, "Endpoint: %s\n", deployment.EndpointBaseURL)
	return nil
}

// runContainerWizard runs the interactive create flow into opts.
func runContainerWizard(ctx context.Context, f cmdutil.Factory, ioStreams cmdutil.IOStreams, opts *ContainerCreateOptions) error {
	flow := buildContainerCreateFlow(ctx, f.VerdaClient, opts)
	engine := wizard.NewEngine(f.Prompter(), f.Status(),
		wizard.WithOutput(ioStreams.ErrOut))
	return engine.Run(ctx, flow)
}

func missingContainerCreateFlags(opts *ContainerCreateOptions) []string {
	var missing []string
	if opts.Name == "" {
		missing = append(missing, "--name")
	}
	if opts.Image == "" {
		missing = append(missing, "--image")
	}
	if opts.Compute == "" {
		missing = append(missing, "--compute")
	}
	return missing
}

// validate checks opts; Request() performs assembly and SDK validation.
func (o *ContainerCreateOptions) validate() error {
	if err := validateDeploymentName(o.Name); err != nil {
		return err
	}
	if err := rejectLatestTag(o.Image); err != nil {
		return err
	}
	if o.ComputeSize < 1 {
		return errors.New("--compute-size must be >= 1")
	}
	if o.MinReplicas < 0 {
		return errors.New("--min-replicas must be >= 0")
	}
	if o.MaxReplicas < 1 || o.MaxReplicas < o.MinReplicas {
		return errors.New("--max-replicas must be >= max(1, --min-replicas)")
	}
	if o.Concurrency < 1 {
		return errors.New("--concurrency must be >= 1")
	}
	if o.Port < 1 || o.Port > 65535 {
		return errors.New("--port must be in 1..65535")
	}
	for _, err := range []error{
		checkMax("--compute-size", o.ComputeSize, maxComputeSize),
		checkMax("--min-replicas", o.MinReplicas, maxReplicas),
		checkMax("--max-replicas", o.MaxReplicas, maxReplicas),
		checkMax("--concurrency", o.Concurrency, maxConcurrency),
		checkUtilThreshold("--cpu-util", o.CPUUtil),
		checkUtilThreshold("--gpu-util", o.GPUUtil),
		checkDurationRange("--scale-up-delay", o.ScaleUpDelay, maxScalingDelay),
		checkDurationRange("--scale-down-delay", o.ScaleDownDelay, maxScalingDelay),
		checkDurationRange("--request-ttl", o.RequestTTL, maxContainerRequestTTL),
	} {
		if err != nil {
			return err
		}
	}
	return nil
}

// request builds CreateDeploymentRequest after validate(); runs ValidateCreateDeploymentRequest.
func (o *ContainerCreateOptions) Request() (*verda.CreateDeploymentRequest, error) {
	if err := o.validate(); err != nil {
		return nil, err
	}

	queueLoad, err := ResolveQueueLoad(o.QueuePreset, o.QueueLoad)
	if err != nil {
		return nil, err
	}

	env, err := BuildEnvVars(o.Env, o.EnvSecret)
	if err != nil {
		return nil, err
	}

	mounts, err := buildVolumeMounts(o.SecretMounts)
	if err != nil {
		return nil, err
	}

	healthcheck := (*verda.ContainerHealthcheck)(nil)
	if !o.HealthcheckOff {
		hcPort := o.HealthcheckPort
		if hcPort == 0 {
			hcPort = o.Port
		}
		healthcheck = &verda.ContainerHealthcheck{
			Enabled: true,
			Port:    hcPort,
			Path:    o.HealthcheckPath,
		}
	}

	entrypoint := (*verda.ContainerEntrypointOverrides)(nil)
	if len(o.Entrypoint) > 0 || len(o.Cmd) > 0 {
		entrypoint = &verda.ContainerEntrypointOverrides{
			Enabled:    true,
			Entrypoint: append([]string(nil), o.Entrypoint...),
			Cmd:        append([]string(nil), o.Cmd...),
		}
	}

	registry := verda.ContainerRegistrySettings{IsPrivate: false}
	if o.RegistryCreds != "" {
		registry = verda.ContainerRegistrySettings{
			IsPrivate:   true,
			Credentials: &verda.RegistryCredentialsRef{Name: o.RegistryCreds},
		}
	}

	req := &verda.CreateDeploymentRequest{
		Name:                      o.Name,
		IsSpot:                    o.Spot,
		Compute:                   verda.ContainerCompute{Name: o.Compute, Size: o.ComputeSize},
		ContainerRegistrySettings: registry,
		Scaling:                   buildContainerScaling(o, queueLoad),
		Containers: []verda.CreateDeploymentContainer{{
			Image:               o.Image,
			ExposedPort:         o.Port,
			Healthcheck:         healthcheck,
			EntrypointOverrides: entrypoint,
			Env:                 env,
			VolumeMounts:        mounts,
		}},
	}

	if err := verda.ValidateCreateDeploymentRequest(req); err != nil {
		return nil, err
	}
	return req, nil
}

// ResolveQueueLoad maps a preset name (or a custom override > 0) to the queue-load threshold.
func ResolveQueueLoad(preset string, custom int) (int, error) {
	if custom > 0 {
		if custom > maxQueueLoad {
			return 0, fmt.Errorf("--queue-load must be in %d..%d", minQueueLoad, maxQueueLoad)
		}
		return custom, nil
	}
	name := strings.ToLower(preset)
	switch name {
	case "":
		name = PresetBalanced
	case "cost_saver", "costsaver":
		name = PresetCostSaver
	case PresetCustom:
		return 0, errors.New("--queue-preset=custom requires --queue-load")
	}
	for _, p := range queuePresets {
		if p.name == name {
			return p.threshold, nil
		}
	}
	return 0, fmt.Errorf("invalid --queue-preset %q: expected instant, balanced, cost-saver, or custom", preset)
}

// BuildEnvVars parses KEY=VALUE and KEY=SECRET_NAME entries into typed env vars.
func BuildEnvVars(plain, secret []string) ([]verda.ContainerEnvVar, error) {
	total := len(plain) + len(secret)
	if total == 0 {
		return nil, nil
	}
	out := make([]verda.ContainerEnvVar, 0, total)
	for _, e := range plain {
		v, err := parseEnvFlag(e, envTypePlain)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	for _, e := range secret {
		v, err := parseEnvFlag(e, envTypeSecret)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// buildVolumeMounts: always scratch /data plus optional --secret-mount entries (/dev/shm implicit).
func buildVolumeMounts(secretMounts []string) ([]verda.ContainerVolumeMount, error) {
	mounts := []verda.ContainerVolumeMount{
		{Type: mountTypeScratch, MountPath: defaultGeneralStoragePath},
	}
	for _, entry := range secretMounts {
		m, err := parseSecretMountFlag(entry)
		if err != nil {
			return nil, err
		}
		mounts = append(mounts, m)
	}
	return mounts, nil
}

func buildContainerScaling(o *ContainerCreateOptions, queueLoad int) verda.ContainerScalingOptions {
	triggers := &verda.ScalingTriggers{
		QueueLoad: &verda.QueueLoadTrigger{Threshold: float64(queueLoad)},
	}
	if o.CPUUtil > 0 {
		triggers.CPUUtilization = &verda.UtilizationTrigger{Enabled: true, Threshold: o.CPUUtil}
	}
	if o.GPUUtil > 0 {
		triggers.GPUUtilization = &verda.UtilizationTrigger{Enabled: true, Threshold: o.GPUUtil}
	}
	return verda.ContainerScalingOptions{
		MinReplicaCount:              o.MinReplicas,
		MaxReplicaCount:              o.MaxReplicas,
		ScaleDownPolicy:              &verda.ScalingPolicy{DelaySeconds: int(o.ScaleDownDelay.Seconds())},
		ScaleUpPolicy:                &verda.ScalingPolicy{DelaySeconds: int(o.ScaleUpDelay.Seconds())},
		QueueMessageTTLSeconds:       int(o.RequestTTL.Seconds()),
		ConcurrentRequestsPerReplica: o.Concurrency,
		ScalingTriggers:              triggers,
	}
}
