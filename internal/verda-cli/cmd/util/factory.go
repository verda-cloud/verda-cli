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
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/verda-cloud/verda-cli/pkg/tui"
	_ "github.com/verda-cloud/verda-cli/pkg/tui/bubbletea" // registers bubbletea TUI backend
	"github.com/verda-cloud/verda-cli/pkg/version"
	"github.com/verda-cloud/verdacloud-sdk-go/pkg/verda"

	clioptions "github.com/verda-cloud/verda-cli/internal/verda-cli/options"
)

const (
	// retryMaxAttempts is the number of retries (additional attempts after the
	// initial request) for transient API failures: 429, 408, 5xx. The SDK
	// applies exponential backoff with jitter between attempts.
	retryMaxAttempts = 3
	// retryInitialDelay is the base delay before the first retry. Doubles
	// each attempt, capped at 30s by the SDK middleware.
	retryInitialDelay = 200 * time.Millisecond
)

// sensitiveJSONFieldRe matches "field": "value" JSON entries whose values must
// not appear in debug output (OAuth credentials, bearer tokens, provisioning
// secrets — the key list mirrors the SDK's struct tags plus the API payloads
// where verify-live testing saw them leak). Value pattern allows escaped
// quotes (\") so values containing them are redacted whole — a bare [^"]*
// would stop at the first escaped quote and leak the remainder while emitting
// malformed JSON. An unterminated value (a body cut short) is redacted to the
// end of the text instead of passing through.
var sensitiveJSONFieldRe = regexp.MustCompile(
	`("(?i:client_secret|secret_access_key|service_account_key|value_or_reference_to_secret|base64_content|docker_config_json|jupyter_token|access_token|refresh_token|id_token|password|api_key|key|bearer|authorization|kubeconfig|value|script|startup_script|host_data|id_block|id_auth|mr_config_id|mr_owner|mr_owner_config)")(\s*:\s*)"(?:[^"\\]|\\.)*\\?(?:"|$)`)

// sensitiveFormFieldRe matches name=value pairs in form-encoded bodies whose
// values are secrets. The SDK retries /oauth2/token form-encoded when the API
// rejects the JSON attempt with 400 — without this, --debug prints
// client_secret verbatim exactly when the user captures logs for a bug
// report (review H1).
var sensitiveFormFieldRe = regexp.MustCompile(
	`\b(client_secret|access_token|refresh_token|id_token|password|token)=[^&]*`)

// inferenceKeyRe catches inference API key plaintexts under any field name.
// Production issues dc_ keys; dcs_ is the prefix in older docs and local mocks.
// Masked keys (dc_7786...14a3) stay readable: the dots end the match early.
var inferenceKeyRe = regexp.MustCompile(`\b(dcs?_)[A-Za-z0-9_-]{16,}`)

func redactSensitiveJSON(s string) string {
	s = sensitiveJSONFieldRe.ReplaceAllString(s, `$1$2"<redacted>"`)
	return inferenceKeyRe.ReplaceAllString(s, "${1}<redacted>")
}

func redactSensitiveForm(s string) string {
	return sensitiveFormFieldRe.ReplaceAllString(s, `$1=<redacted>`)
}

// redactSensitiveBody picks a redactor by content type. Unknown types fall
// back to the JSON redactor: the API speaks JSON, and the JSON pattern
// harmlessly no-ops on non-JSON bytes.
func redactSensitiveBody(contentType, s string) string {
	if strings.HasPrefix(strings.ToLower(contentType), "application/x-www-form-urlencoded") {
		return redactSensitiveForm(s)
	}
	return redactSensitiveJSON(s)
}

// Factory provides shared resources that are created once in the root command
// and passed down to every subcommand. This pattern keeps commands testable
// and shared configuration in one place.
type Factory interface {
	// ServerAddr returns the configured API server address.
	ServerAddr() string
	// HTTPClient returns a shared HTTP client. It intentionally has no
	// client-level Timeout: that cap applies to whole-body reads and would
	// kill long transfers. Callers bound requests with a context instead
	// (control plane: WithTimeout(cmd.Context(), Options().Timeout); data
	// plane: cmd.Context()).
	HTTPClient() *http.Client
	// Options returns the underlying Options for advanced use.
	Options() *clioptions.Options
	// VerdaClient returns a configured Verda SDK client.
	VerdaClient() (*verda.Client, error)
	InstanceCreateClient() (*verda.Client, error)
	// Login authenticates and returns a bearer token.
	Login(ctx context.Context) (string, error)
	// Token resolves a bearer token using the best available method.
	Token(ctx context.Context) string
	// Prompter returns the interactive prompt interface.
	Prompter() tui.Prompter
	// Status returns the status/output display interface.
	Status() tui.Status
	// Debug returns true if --debug is enabled.
	Debug() bool
	// OutputFormat returns the configured output format (table, json, yaml).
	OutputFormat() string
	// AgentMode returns true if --agent mode is enabled.
	AgentMode() bool
}

type factoryImpl struct {
	opts     *clioptions.Options
	client   *http.Client
	prompter tui.Prompter
	status   tui.Status
	verda    *verda.Client
}

// userAgentString returns a User-Agent header value like "verda-cli/v1.2.3".
func userAgentString() string {
	return "verda-cli/" + version.Get().GitVersion
}

// userAgentTransport wraps an http.RoundTripper to inject a User-Agent header.
type userAgentTransport struct {
	base      http.RoundTripper
	userAgent string
}

func (t *userAgentTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", t.userAgent)
	}
	return t.base.RoundTrip(req)
}

// debugBody is the body text for the debug log. Kubeconfig endpoints carry a
// private key, so their bodies are never printed (the SDK logger skips them too).
func debugBody(path, contentType string, body []byte) string {
	if strings.Contains(path, "/kubeconfigs") {
		return "<omitted: kubeconfig endpoint>"
	}
	if path == "/scripts" || strings.HasSuffix(path, "/scripts") || strings.Contains(path, "/scripts/") {
		return "<omitted: startup script endpoint>"
	}
	return redactSensitiveBody(contentType, string(body))
}

// debugTransport logs HTTP request and response wire details to out when
// enabled() returns true. The Authorization header value is redacted.
type debugTransport struct {
	base       http.RoundTripper
	out        io.Writer
	enabled    func() bool
	statusOnly bool
}

func (t *debugTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.enabled == nil || !t.enabled() || t.out == nil {
		return t.base.RoundTrip(req)
	}
	if t.statusOnly {
		resp, err := t.base.RoundTrip(req)
		if resp != nil {
			operation := req.Method
			switch path := req.URL.Path; {
			case strings.HasSuffix(path, "/instances"):
				operation += " /instances"
			case strings.Contains(path, "/instances/"):
				operation += " /instances/{id}"
			case strings.HasSuffix(path, "/oauth2/token"):
				operation += " /oauth2/token"
			}
			_, _ = fmt.Fprintf(t.out, "DEBUG: HTTP %s %s\n", operation, resp.Status)
		}
		return resp, err
	}

	var reqBody []byte
	if req.Body != nil {
		b, rerr := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if rerr != nil {
			// Body already drained; sending a silently-truncated request would
			// be worse than failing. Surface the read error instead.
			_, _ = fmt.Fprintf(t.out, "DEBUG: error reading request body: %v\n", rerr)
			return nil, rerr
		}
		reqBody = b
		req.Body = io.NopCloser(bytes.NewReader(reqBody))
	}

	_, _ = fmt.Fprintf(t.out, "DEBUG: HTTP %s %s\n", req.Method, req.URL)
	keys := make([]string, 0, len(req.Header))
	for k := range req.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.EqualFold(k, "Authorization") {
			_, _ = fmt.Fprintf(t.out, "DEBUG:   %s: <redacted>\n", k)
			continue
		}
		_, _ = fmt.Fprintf(t.out, "DEBUG:   %s: %s\n", k, strings.Join(req.Header[k], ", "))
	}
	if len(reqBody) > 0 {
		_, _ = fmt.Fprintf(t.out, "DEBUG: request body: %s\n", debugBody(req.URL.Path, req.Header.Get("Content-Type"), reqBody))
	}

	resp, err := t.base.RoundTrip(req)
	if err != nil {
		_, _ = fmt.Fprintf(t.out, "DEBUG: HTTP error: %v\n", err)
		return resp, err
	}

	_, _ = fmt.Fprintf(t.out, "DEBUG: HTTP response %s\n", resp.Status)
	var respBody []byte
	if resp.Body != nil {
		b, rerr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if rerr != nil {
			// Body already drained; handing the SDK an empty body would decode
			// to a misleading "unexpected end of JSON". Surface the real error.
			_, _ = fmt.Fprintf(t.out, "DEBUG: error reading response body: %v\n", rerr)
			resp.Body = http.NoBody
			return resp, rerr
		}
		respBody = b
		resp.Body = io.NopCloser(bytes.NewReader(respBody))
	}
	if len(respBody) > 0 {
		_, _ = fmt.Fprintf(t.out, "DEBUG: response body: %s\n", debugBody(req.URL.Path, resp.Header.Get("Content-Type"), respBody))
	}
	return resp, nil
}

// NewFactory creates a Factory from the given Options. ioStreams wires all
// harness output: --debug dumps HTTP details to ErrOut, and prompt UI
// (select/confirm/text input, spinners) renders on ErrOut so stdout stays
// machine-consumable data (house rule; a bare tui.Default() rendered prompts
// to os.Stdout and polluted pipes — review MEDIUM "prompts honor IO").
//
// The client has no client-level Timeout (review H2): Client.Timeout covers
// the entire body read and silently clamped any request to opts.Timeout,
// killing multi-GB transfers. Dial/TLS bounds stay on http.DefaultTransport;
// per-call deadlines come from request contexts instead.
func NewFactory(opts *clioptions.Options, ioStreams IOStreams) Factory {
	f := &factoryImpl{opts: opts}
	var rt http.RoundTripper = &userAgentTransport{base: http.DefaultTransport, userAgent: userAgentString()}
	rt = &debugTransport{base: rt, out: ioStreams.ErrOut, enabled: f.Debug}
	f.client = &http.Client{Transport: rt}
	streamIO := func(s *tui.IO) {
		s.In, s.Out, s.ErrOut = ioStreams.In, ioStreams.Out, ioStreams.ErrOut
	}
	f.prompter = tui.Default(streamIO)
	f.status = tui.DefaultStatus(streamIO)
	return f
}

func (f *factoryImpl) ServerAddr() string           { return f.opts.Server }
func (f *factoryImpl) HTTPClient() *http.Client     { return f.client }
func (f *factoryImpl) Options() *clioptions.Options { return f.opts }

// Prompter resolves the prompt implementation at call time: the factory is
// built during command-tree construction, before flags are parsed and
// opts.Complete() runs, so opts.Agent is never reliable in NewFactory.
// In agent mode every prompt attempt must fail fast with a structured
// INTERACTIVE_PROMPT_BLOCKED error instead of blocking on stdin.
func (f *factoryImpl) Prompter() tui.Prompter {
	if f.opts.Agent {
		return &agentPrompter{}
	}
	return f.prompter
}

func (f *factoryImpl) Status() tui.Status {
	if f.opts.Agent || f.opts.Output != "table" {
		return nil
	}
	return f.status
}
func (f *factoryImpl) Debug() bool          { return f.opts.Debug }
func (f *factoryImpl) OutputFormat() string { return f.opts.Output }
func (f *factoryImpl) AgentMode() bool      { return f.opts.Agent }

// VerdaClient creates or reuses the shared Verda SDK client.
func (f *factoryImpl) VerdaClient() (*verda.Client, error) {
	if f.verda == nil {
		client, err := f.newVerdaClient(f.client, false)
		if err != nil {
			return nil, err
		}
		f.verda = client
	}
	return f.verda, nil
}

func (f *factoryImpl) InstanceCreateClient() (*verda.Client, error) {
	httpClient := *f.client
	if wire, ok := httpClient.Transport.(*debugTransport); ok {
		trace := *wire
		trace.statusOnly = true
		trace.enabled = func() bool { return f.Debug() || strings.EqualFold(os.Getenv("VERDA_DEBUG"), "true") }
		httpClient.Transport = &trace
	}
	return f.newVerdaClient(&httpClient, true)
}

func (f *factoryImpl) newVerdaClient(httpClient *http.Client, instanceCreate bool) (*verda.Client, error) {
	auth := f.opts.AuthOptions
	if auth.ClientID == "" || auth.ClientSecret == "" {
		return nil, errors.New("no credentials configured\n\n" +
			"Run \"verda auth login\" to set up your credentials, or provide them via:\n" +
			"  --auth.client-id / VERDA_CLIENT_ID\n" +
			"  --auth.client-secret / VERDA_CLIENT_SECRET")
	}

	options := []verda.ClientOption{
		verda.WithBaseURL(f.opts.Server),
		verda.WithClientID(auth.ClientID),
		verda.WithClientSecret(auth.ClientSecret),
		verda.WithHTTPClient(httpClient),
		verda.WithUserAgent(userAgentString()),
	}
	if auth.BearerToken != "" {
		options = append(options, verda.WithAuthBearerToken(auth.BearerToken))
	}

	client, err := verda.NewClient(options...)
	if err != nil {
		return nil, err
	}
	if instanceCreate {
		// VERDA_DEBUG installs a second wire logger in the SDK, including on follow-up reads.
		client.Logger = &verda.NoOpLogger{}
		client.Middleware = verda.NewDefaultMiddlewareWithUserAgent(client.Logger, client.UserAgent)
	}

	// SDK v1.10.0 runs this middleware around a no-op handler, so nothing is retried today.
	// A later SDK that retries would also retry POST creates (shouldRetry ignores the method).
	client.AddRequestMiddleware(verda.ExponentialBackoffRetryMiddleware(
		retryMaxAttempts, retryInitialDelay, client.Logger,
	))

	return client, nil
}

// Login performs authentication against the API server.
func (f *factoryImpl) Login(ctx context.Context) (string, error) {
	client, err := f.VerdaClient()
	if err != nil {
		return "", err
	}

	token, err := client.Auth.GetBearerTokenContext(ctx)
	if err != nil {
		return "", err
	}

	return strings.TrimPrefix(token, "Bearer "), nil
}

// Token resolves a bearer token using the best available method.
func (f *factoryImpl) Token(ctx context.Context) string {
	auth := f.opts.AuthOptions
	if auth.BearerToken != "" {
		return auth.BearerToken
	}
	if auth.ClientID != "" && auth.ClientSecret != "" {
		token, _ := f.Login(ctx)
		return token
	}
	return ""
}
