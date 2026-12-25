package model

import (
	"errors"
	"fmt"
	"github.com/anggasct/aura/internal/platform/llm"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/usage"
)

func withoutPath(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	return err
}

var knownTasks = map[string]bool{
	"agent":       true,
	"summarize":   true,
	"vision":      true,
	"title":       true,
	"curation":    true,
	"compression": true,
	"profiling":   true,
}

var defaultTaskRouting = map[string]string{
	"agent":       "primary",
	"summarize":   "auxiliary",
	"title":       "auxiliary",
	"curation":    "auxiliary",
	"compression": "auxiliary",
	"profiling":   "auxiliary",
}

const (
	defaultRequestTimeout       = 120 * time.Second
	defaultStreamingIdleTimeout = 60 * time.Second
)

type Router struct {
	primary     llm.LLM
	auxiliary   llm.LLM
	routing     map[string]string
	routes      map[string]llm.LLM
	circuits    *CircuitManager
	definitions map[string]Definition
	components  struct {
		adapters map[string]llm.LLM
		routes   map[string]llm.LLM
	}
}

func NewRouter(primary, auxiliary llm.LLM, routing map[string]string) (*Router, error) {
	r := &Router{primary: primary, auxiliary: auxiliary, routing: map[string]string{}}
	for task, role := range defaultTaskRouting {
		r.routing[task] = role
	}
	for task, role := range routing {
		if !knownTasks[task] {
			return nil, newError(ErrorCodeNotFound, "", "", fmt.Sprintf("model: unknown task %q in models.routing", task))
		}
		if role != "primary" && role != "auxiliary" {
			return nil, newError(ErrorCodeProtocolInvalid, "", "", fmt.Sprintf("model: invalid role %q for task %q in models.routing (must be primary or auxiliary)", role, task))
		}
		r.routing[task] = role
	}
	return r, nil
}

func BuildRouter(logger *slog.Logger, models Config) (*Router, error) {
	return BuildRouterWithRoutes(logger, models, nil, nil)
}

type VisionWiring struct {
	Policy *VisionPolicy
	Blobs  VisionBlobReader
}

func firstVisionWiring(wiring []VisionWiring) VisionWiring {
	if len(wiring) == 0 {
		return VisionWiring{}
	}
	return wiring[0]
}

func BuildComponents(logger *slog.Logger, models Config, routes map[string]ModelRoute, checkpoint CircuitCheckpointStore, prices *usage.PriceRegistry, wiring ...VisionWiring) (adapters map[string]llm.LLM, circuits *CircuitManager, err error) {
	_ = prices
	return buildComponentsWithSecrets(logger, models, routes, checkpoint, nil, wiring...)
}

func buildComponentsWithSecrets(logger *slog.Logger, models Config, routes map[string]ModelRoute, checkpoint CircuitCheckpointStore, resolveVault func(string) (string, error), wiring ...VisionWiring) (adapters map[string]llm.LLM, circuits *CircuitManager, err error) {
	if err := validateRoutingCapabilities(models); err != nil {
		return nil, nil, err
	}
	timeout := time.Duration(models.RequestTimeout)
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	idleTimeout := time.Duration(models.StreamingIdleTimeout)
	if idleTimeout <= 0 {
		idleTimeout = defaultStreamingIdleTimeout
	}

	vw := firstVisionWiring(wiring)
	adapters = make(map[string]llm.LLM, len(models.Definitions))
	for name := range models.Definitions {
		spec := models.Definitions[name]
		adapter, configured, err := newAdapterWithSecrets(logger, name, &spec, models.Providers, timeout, idleTimeout, resolveVault, vw)
		if err != nil {
			return nil, nil, err
		}
		if configured {
			adapters[name] = adapter
		}
	}

	circuits = NewCircuitManager(time.Now, checkpoint).WithLogger(logger)
	for name := range models.Definitions {
		spec := models.Definitions[name]
		resolved, err := models.ResolveDefinition(&spec)
		if err != nil {
			return nil, nil, newError(ErrorCodeProviderInvalid, name, "", resolveDetail(err))
		}
		digest := ComputeConfigDigest(&spec, &resolved)
		policy := DefaultCircuitPolicy()
		for _, r := range routes {
			for _, c := range r.Candidates {
				if c == name && r.Circuit.FailureThreshold > 0 {
					policy = CircuitPolicy{
						FailureThreshold: r.Circuit.FailureThreshold,
						OpenDuration:     time.Duration(r.Circuit.OpenDuration),
						MaxOpenDuration:  time.Duration(r.Circuit.MaxOpenDuration),
					}
				}
			}
		}
		circuits.Register(name, resolved.BaseURL, digest, policy)
	}

	for name, route := range routes {
		if err := ValidateRoute(name, route, models.Definitions, nil); err != nil {
			return nil, nil, err
		}
	}
	return adapters, circuits, nil
}

func BuildRouterWithRoutes(logger *slog.Logger, models Config, routes map[string]ModelRoute, store CircuitCheckpointStore, wiring ...VisionWiring) (*Router, error) {
	vw := firstVisionWiring(wiring)
	adapters, circuits, err := BuildComponents(logger, models, routes, store, nil, vw)
	if err != nil {
		return nil, err
	}

	routeAdapters := make(map[string]llm.LLM, len(routes))
	for name, route := range routes {
		fb := NewFallbackAdapter(name, route, models.Definitions, circuits, MapAdapterResolver(adapters)).WithLogger(logger).WithVisionPolicy(vw.Policy).WithProviders(models.Providers)
		routeAdapters[name] = fb
	}

	primary := routeAdapters["primary"]
	if primary == nil {
		primary = adapters["primary"]
	}
	if primary == nil {
		if defID, target, ok := ResolveDefaultTarget(models, routes); ok {
			if adapter := routeAdapters[target]; adapter != nil {
				primary = adapter
			} else if adapter := adapters[defID]; adapter != nil {
				primary = adapter
			}
		}
	}
	auxiliary := routeAdapters["auxiliary"]
	if auxiliary == nil {
		auxiliary = adapters["auxiliary"]
	}

	r := &Router{
		primary:     primary,
		auxiliary:   auxiliary,
		routing:     make(map[string]string),
		routes:      routeAdapters,
		circuits:    circuits,
		definitions: models.Definitions,
	}
	r.components.adapters = adapters
	r.components.routes = routeAdapters
	for task, role := range defaultTaskRouting {
		r.routing[task] = role
	}
	for task, role := range models.Routing {
		if !knownTasks[task] {
			return nil, newError(ErrorCodeNotFound, "", "", fmt.Sprintf("model: unknown task %q in models.routing", task))
		}
		if role != "primary" && role != "auxiliary" {
			return nil, newError(ErrorCodeProtocolInvalid, "", "", fmt.Sprintf("model: invalid role %q for task %q in models.routing (must be primary or auxiliary)", role, task))
		}
		r.routing[task] = role
	}
	return r, nil
}

func BuildRouterComponents(r *Router) (adapters, routes map[string]llm.LLM) {
	if r == nil {
		return nil, nil
	}
	return r.components.adapters, r.components.routes
}

func validateRoutingCapabilities(models Config) error {
	routing := make(map[string]string, len(defaultTaskRouting)+len(models.Routing))
	for task, role := range defaultTaskRouting {
		routing[task] = role
	}
	for task, role := range models.Routing {
		if knownTasks[task] {
			routing[task] = role
		}
	}
	for task, capability := range map[string]string{"vision": "vision"} {
		role := routing[task]
		if role == "" {
			continue
		}
		definition := models.Definitions[role]
		if definition.Protocol == "" {
			continue
		}
		if !modelHasCapability(&definition.Capabilities, capability) {
			return newError(ErrorCodeCapabilityUnsupported, role, capability, fmt.Sprintf("task %q requires capability %q", task, capability))
		}
	}
	return nil
}

func modelHasCapability(capabilities *Capabilities, name string) bool {
	if capabilities == nil {
		return false
	}
	switch name {
	case "streaming":
		return capabilities.Streaming
	case "tools":
		return capabilities.Tools
	case "deferred_tools":
		return capabilities.DeferredTools
	case "structured_output":
		return capabilities.StructuredOutput
	case "vision":
		return capabilities.Vision
	case "audio":
		return capabilities.Audio
	case "reasoning":
		return capabilities.Reasoning
	case "usage_reporting":
		return capabilities.UsageReporting
	default:
		return false
	}
}

func (r *Router) For(task string) (llm.LLM, error) {
	role, ok := r.routing[task]
	if !ok {
		if task == "" || task == "turn" || task == "primary" {
			role = "primary"
		} else {
			return nil, newError(ErrorCodeNotFound, "", "", fmt.Sprintf("model: unknown task %q", task))
		}
	}
	if r.routes != nil {
		if adapter, exists := r.routes[role]; exists && adapter != nil {
			return adapter, nil
		}
	}
	switch role {
	case "primary":
		if r.primary == nil {
			return nil, newError(ErrorCodeNotFound, "", "", "model: no primary model is configured")
		}
		return r.primary, nil
	default:
		if r.auxiliary == nil {
			return nil, newError(ErrorCodeNotFound, "", "", "model: no auxiliary model is configured")
		}
		return r.auxiliary, nil
	}
}

func (r *Router) ForRoute(route string) (llm.LLM, error) {
	if r.routes != nil {
		if adapter, exists := r.routes[route]; exists && adapter != nil {
			return adapter, nil
		}
	}
	switch route {
	case "primary":
		if r.primary != nil {
			return r.primary, nil
		}
	case "auxiliary":
		if r.auxiliary != nil {
			return r.auxiliary, nil
		}
	}
	return nil, newError(ErrorCodeNotFound, "", "", fmt.Sprintf("model: route %q not found", route))
}

func (r *Router) Circuits() *CircuitManager {
	return r.circuits
}

func (r *Router) Definitions() map[string]Definition {
	return r.definitions
}
func newAdapter(logger *slog.Logger, name string, spec *Definition, providers map[string]ProviderPreset, timeout, idleTimeout time.Duration) (adapter llm.LLM, configured bool, err error) {
	return newAdapterWithSecrets(logger, name, spec, providers, timeout, idleTimeout, nil)
}

func newAdapterWithSecrets(logger *slog.Logger, name string, spec *Definition, providers map[string]ProviderPreset, timeout, idleTimeout time.Duration, resolveVault func(string) (string, error), wiring ...VisionWiring) (adapter llm.LLM, configured bool, err error) {
	if spec == nil {
		return nil, false, newError(ErrorCodeProtocolInvalid, name, "", "model: definition is missing")
	}
	resolved, err := Config{Providers: providers}.ResolveDefinition(spec)
	if err != nil {
		return nil, false, newError(ErrorCodeProviderInvalid, name, "", resolveDetail(err))
	}
	if resolved.Protocol == "" || spec.Model == "" {
		return nil, false, nil
	}
	if IsImageProtocol(resolved.Protocol) {
		return nil, false, nil
	}
	if spec.Capabilities.EffectiveEgressZone() == EgressZoneLocal {
		if err := egress.ValidateLocalBaseURL(resolved.BaseURL, spec.Capabilities.AllowLANLocalHTTP); err != nil {
			return nil, false, newError(ErrorCodeProtocolInvalid, name, "", fmt.Sprintf("invalid local base_url: %v", err))
		}
	} else if err := egress.ValidateBaseURL(resolved.BaseURL); err != nil {
		return nil, false, newError(ErrorCodeProtocolInvalid, name, "", fmt.Sprintf("invalid base_url: %v", err))
	}
	switch resolved.Protocol {
	case ProtocolAnthropicMessages, ProtocolOpenAIChatCompat, ProtocolOpenAIResponses, ProtocolGeminiNative:
	default:
		return nil, false, newError(ErrorCodeProtocolInvalid, name, "", fmt.Sprintf("unsupported protocol %q", resolved.Protocol))
	}
	effective := *spec
	effective.Protocol = resolved.Protocol
	effective.BaseURL = resolved.BaseURL
	effective.APIKeyRef = resolved.APIKeyRef
	apiKey, err := resolveSecretWithLookup(name, &effective, resolveVault)
	if err != nil {
		return nil, false, err
	}
	vw := firstVisionWiring(wiring)
	wire := visionWiring{
		policy:          vw.Policy,
		blobs:           vw.Blobs,
		capSet:          true,
		visionSupported: spec.Capabilities.Vision,
	}
	if wire.policy != nil {
		wire.detail = wire.policy.DetailFor(resolved.Protocol)
	}
	switch resolved.Protocol {
	case ProtocolAnthropicMessages:
		return newAnthropicAdapter(logger, spec.Model, resolved.BaseURL, apiKey, timeout, idleTimeout, wire).withProvider(&resolved).withStreaming(spec.Capabilities.Streaming).withDeferredTools(spec.Capabilities.DeferredTools).withCapabilities(&spec.Capabilities), true, nil
	case ProtocolOpenAIChatCompat:
		return newOpenAIAdapter(logger, spec.Model, resolved.BaseURL, apiKey, timeout, idleTimeout, wire).withProvider(&resolved).withStreaming(spec.Capabilities.Streaming).withCapabilities(&spec.Capabilities), true, nil
	case ProtocolOpenAIResponses:
		return newOpenAIResponsesAdapter(logger, spec.Model, resolved.BaseURL, apiKey, timeout, idleTimeout, wire).withProvider(&resolved).withStreaming(spec.Capabilities.Streaming).withDeferredTools(spec.Capabilities.DeferredTools).withCapabilities(&spec.Capabilities), true, nil
	case ProtocolGeminiNative:
		return newGeminiAdapter(logger, spec.Model, resolved.BaseURL, apiKey, timeout, idleTimeout, wire).withProvider(&resolved).withStreaming(spec.Capabilities.Streaming).withCapabilities(&spec.Capabilities), true, nil
	}
	return nil, false, newError(ErrorCodeProtocolInvalid, name, "", fmt.Sprintf("unsupported protocol %q", resolved.Protocol))
}

func resolveDetail(err error) string {
	var coded *fault.Error[ErrorCode]
	if !errors.As(err, &coded) {
		return err.Error()
	}
	var field *configkit.FieldError
	if errors.As(err, &field) && field.Path != "" {
		return field.Path + " " + coded.Detail
	}
	return coded.Detail
}

func resolveSecret(name string, spec *Definition) (string, error) {
	return resolveSecretWithLookup(name, spec, nil)
}

func resolveSecretWithLookup(name string, spec *Definition, resolveVault func(string) (string, error)) (string, error) {
	source := spec.APIKeyRef.Reference()
	if source.Env != "" {
		value, ok := os.LookupEnv(source.Env)
		if !ok || (value == "" && !egress.IsLoopbackBaseURL(spec.BaseURL)) {
			return "", newError(ErrorCodeSecretInvalid, name, "", fmt.Sprintf("secret environment variable %q is unavailable", source.Env))
		}
		return value, nil
	}
	if source.File != "" {
		data, err := os.ReadFile(source.File)
		if err != nil {
			return "", newError(ErrorCodeSecretInvalid, name, "", fmt.Sprintf("cannot read secret file %q: %v", filepath.Base(source.File), withoutPath(err)))
		}
		value := strings.TrimSpace(string(data))
		if value == "" {
			return "", newError(ErrorCodeSecretInvalid, name, "", "secret file is empty")
		}
		return value, nil
	}
	if source.Vault != "" {
		var (
			value string
			err   error
		)
		if resolveVault != nil {
			value, err = resolveVault(source.Vault)
		} else {
			value, err = source.Resolve()
		}
		if err != nil {
			return "", newError(ErrorCodeSecretInvalid, name, "", fmt.Sprintf("cannot resolve vault secret %q: %v", source.Vault, err))
		}
		value = strings.TrimSpace(value)
		if value == "" && !egress.IsLoopbackBaseURL(spec.BaseURL) {
			return "", newError(ErrorCodeSecretInvalid, name, "", fmt.Sprintf("vault secret %q is empty", source.Vault))
		}
		return value, nil
	}
	if !egress.IsLoopbackBaseURL(spec.BaseURL) &&
		!egress.IsUnixBaseURL(spec.BaseURL) &&
		spec.Capabilities.EffectiveEgressZone() != EgressZoneLocal {
		return "", newError(ErrorCodeSecretInvalid, name, "", "api_key_ref is required for a non-loopback endpoint")
	}
	return "", nil
}

func rejectCrossOriginRedirect(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	previous := via[len(via)-1].URL
	if redirectOrigin(previous) != redirectOrigin(req.URL) {
		return errors.New("cross-origin redirect rejected")
	}
	return nil
}

func redirectOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		}
	}
	return u.Scheme + "://" + u.Hostname() + ":" + port
}
