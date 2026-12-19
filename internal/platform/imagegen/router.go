package imagegen

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
)

const (
	defaultMaxAttemptsPerCandidate = 3
	defaultRetryBaseDelay          = 250 * time.Millisecond
	defaultRetryMaxDelay           = 4 * time.Second
)

type Candidate struct {
	DefinitionID string
	Endpoint     string
	Protocol     Protocol
	EgressZone   string
	SupportsEdit bool
	Adapter      ImageGenerationPort
}

type RouterOptions struct {
	Candidates     []Candidate
	Circuits       *model.CircuitManager
	MaxAttempts    int
	BaseRetryDelay time.Duration
	MaxRetryDelay  time.Duration
	Logger         *slog.Logger
}

type Router struct {
	candidates     []Candidate
	circuits       *model.CircuitManager
	maxAttempts    int
	baseRetryDelay time.Duration
	maxRetryDelay  time.Duration
	logger         *slog.Logger
}

func NewRouter(opts *RouterOptions) (*Router, error) {
	if opts == nil {
		return nil, errNilArgument("router options")
	}
	maxAttempts := opts.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = defaultMaxAttemptsPerCandidate
	}
	baseDelay := opts.BaseRetryDelay
	if baseDelay <= 0 {
		baseDelay = defaultRetryBaseDelay
	}
	maxDelay := opts.MaxRetryDelay
	if maxDelay <= 0 {
		maxDelay = defaultRetryMaxDelay
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	cands := make([]Candidate, 0, len(opts.Candidates))
	for _, c := range opts.Candidates {
		if c.Adapter == nil || strings.TrimSpace(c.DefinitionID) == "" {
			continue
		}
		if opts.Circuits != nil {
			opts.Circuits.Register(c.DefinitionID, c.Endpoint, c.DefinitionID+"|"+string(c.Protocol), model.DefaultCircuitPolicy())
		}
		cands = append(cands, c)
	}
	return &Router{
		candidates:     cands,
		circuits:       opts.Circuits,
		maxAttempts:    maxAttempts,
		baseRetryDelay: baseDelay,
		maxRetryDelay:  maxDelay,
		logger:         logger,
	}, nil
}

func BuildCandidatesFromConfig(cfg *Config, modelsCfg *model.Config, resolver egress.Resolver) ([]Candidate, error) {
	if cfg == nil || modelsCfg == nil {
		return nil, nil
	}
	var genTemplate, editTemplate []byte
	if path := strings.TrimSpace(cfg.ComfyUIWorkflows.GenerateTemplateFile); path != "" {
		raw, err := readConfinedTemplateFile(path)
		if err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "load comfyui generate template", err)
		}
		genTemplate = raw
	}
	if path := strings.TrimSpace(cfg.ComfyUIWorkflows.EditTemplateFile); path != "" {
		raw, err := readConfinedTemplateFile(path)
		if err != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "load comfyui edit template", err)
		}
		editTemplate = raw
	}

	maxBody := cfg.MaxOutputBytes*int64(max(1, cfg.MaxImagesPerRequest)) + responseHeadroomBytes
	ids := cfg.CandidateIDs()
	candidates := make([]Candidate, 0, len(ids))
	for _, id := range ids {
		def, ok := modelsCfg.Definitions[id]
		if !ok || !def.Capabilities.ImageGeneration {
			continue
		}
		resolved, err := modelsCfg.ResolveDefinition(&def)
		if err != nil {
			return nil, wrapError(ErrorCodeCapabilityUnsupported, fmt.Sprintf("resolve model definition %q", id), err)
		}
		proto := resolveImageProtocol(resolved.Protocol)
		if proto == "" {
			continue
		}
		baseURL := strings.TrimSpace(resolved.BaseURL)
		if baseURL == "" {
			switch proto {
			case ProtocolGeminiImagen:
				baseURL = defaultGeminiBaseURL
			case ProtocolOpenAIImages:
				baseURL = defaultOpenAIBaseURL
			case ProtocolOpenAICompat, ProtocolComfyUI:
			}
		}
		egressZone := def.Capabilities.EffectiveEgressZone()
		httpClient, err := newProviderHTTPClient(baseURL, egressZone, def.Capabilities.AllowLANLocalHTTP, resolver)
		if err != nil {
			return nil, err
		}
		apiKey, err := resolveDefinitionSecret(&def, baseURL)
		if err != nil {
			return nil, err
		}
		var adapter ImageGenerationPort
		switch proto {
		case ProtocolGeminiImagen:
			adapter, err = NewGeminiAdapter(&GeminiAdapterOptions{
				BaseURL:      baseURL,
				Model:        def.Model,
				APIKey:       apiKey,
				ProviderName: resolved.ProviderName,
				SupportsEdit: def.Capabilities.ImageEdit,
				MaxBodyBytes: maxBody,
				HTTPClient:   httpClient,
				ExtraHeaders: resolved.Headers,
			})
		case ProtocolOpenAIImages, ProtocolOpenAICompat:
			adapter, err = NewOpenAIAdapter(&OpenAIAdapterOptions{
				Protocol:     proto,
				BaseURL:      baseURL,
				Model:        def.Model,
				APIKey:       apiKey,
				ProviderName: resolved.ProviderName,
				SupportsEdit: def.Capabilities.ImageEdit,
				MaxBodyBytes: maxBody,
				HTTPClient:   httpClient,
				ExtraHeaders: resolved.Headers,
			})
		case ProtocolComfyUI:
			adapter, err = NewComfyUIAdapter(&ComfyUIAdapterOptions{
				BaseURL:          baseURL,
				Model:            def.Model,
				APIKey:           apiKey,
				ProviderName:     resolved.ProviderName,
				GenerateTemplate: genTemplate,
				EditTemplate:     editTemplate,
				MaxBodyBytes:     maxBody,
				HTTPClient:       httpClient,
				ExtraHeaders:     resolved.Headers,
			})
		}
		if err != nil {
			return nil, err
		}
		candidates = append(candidates, Candidate{
			DefinitionID: id,
			Endpoint:     baseURL,
			Protocol:     proto,
			EgressZone:   egressZone,
			SupportsEdit: def.Capabilities.ImageEdit && adapter.SupportsEdit(),
			Adapter:      adapter,
		})
	}
	return candidates, nil
}

func resolveImageProtocol(p string) Protocol {
	switch p {
	case string(ProtocolGeminiImagen), model.ProtocolGeminiNative:
		return ProtocolGeminiImagen
	case string(ProtocolOpenAIImages), model.ProtocolOpenAIResponses:
		return ProtocolOpenAIImages
	case string(ProtocolOpenAICompat), model.ProtocolOpenAIChatCompat:
		return ProtocolOpenAICompat
	case string(ProtocolComfyUI):
		return ProtocolComfyUI
	default:
		return ""
	}
}

func resolveDefinitionSecret(def *model.Definition, baseURL string) (string, error) {
	source := def.APIKeyRef.Reference()
	if source.Env != "" {
		value, ok := os.LookupEnv(source.Env)
		if !ok || (value == "" && !egress.IsLoopbackBaseURL(baseURL) && def.Capabilities.EffectiveEgressZone() != model.EgressZoneLocal) {
			return "", errorf(ErrorCodeAuthFailed, "secret environment variable %q is unavailable", source.Env)
		}
		return value, nil
	}
	if source.File != "" {
		dir := filepath.Dir(source.File)
		base := filepath.Base(source.File)
		root, err := os.OpenRoot(dir)
		if err != nil {
			return "", errorf(ErrorCodeAuthFailed, "cannot open secret directory")
		}
		defer func() { _ = root.Close() }()
		data, err := root.ReadFile(base)
		if err != nil {
			return "", errorf(ErrorCodeAuthFailed, "cannot read secret file %q", base)
		}
		value := strings.TrimSpace(string(data))
		if value == "" {
			return "", errorf(ErrorCodeAuthFailed, "secret file %q is empty", base)
		}
		return value, nil
	}
	return "", nil
}

func (r *Router) EligibleCandidates(op OperationKind, routeOverride string, localOnly bool) []Candidate {
	if r == nil {
		return nil
	}
	override := strings.TrimSpace(routeOverride)
	eligible := make([]Candidate, 0, len(r.candidates))
	for _, c := range r.candidates {
		if override != "" && c.DefinitionID != override {
			continue
		}
		if op == OpEdit && (!c.SupportsEdit || !c.Adapter.SupportsEdit()) {
			continue
		}
		if localOnly && c.EgressZone != model.EgressZoneLocal {
			continue
		}
		eligible = append(eligible, c)
	}
	return eligible
}

func (r *Router) AvailableCandidates(op OperationKind, routeOverride string, localOnly bool) []Candidate {
	cands := r.EligibleCandidates(op, routeOverride, localOnly)
	available := make([]Candidate, 0, len(cands))
	for i := range cands {
		c := cands[i]
		if r.circuits != nil {
			key := model.FormatCircuitKey(c.DefinitionID, c.Endpoint)
			if !r.isCircuitCallable(key) {
				continue
			}
		}
		available = append(available, c)
	}
	return available
}

func (r *Router) HasAvailableCandidate(op OperationKind, routeOverride string, localOnly bool) (Candidate, bool) {
	available := r.AvailableCandidates(op, routeOverride, localOnly)
	if len(available) == 0 {
		return Candidate{}, false
	}
	return available[0], true
}

func (r *Router) isCircuitCallable(key string) bool {
	if r.circuits == nil {
		return true
	}
	statuses := r.circuits.Inspect()
	for i := range statuses {
		st := &statuses[i]
		if st.Key != key {
			continue
		}
		if st.State == model.CircuitStateOpen {
			if st.AuthFailed {
				return false
			}
			if st.OpenUntil != nil && time.Now().Before(*st.OpenUntil) {
				return false
			}
		}
		return true
	}
	return true
}

func (r *Router) Dispatch(
	ctx context.Context,
	op OperationKind,
	routeOverride string,
	localOnly bool,
	invoke func(ctx context.Context, cand Candidate) (*ProviderResponse, error),
) (Candidate, *ProviderResponse, error) {
	cands := r.EligibleCandidates(op, routeOverride, localOnly)
	if len(cands) == 0 {
		return Candidate{}, nil, errorf(ErrorCodeCapabilityUnsupported, "no eligible image generation provider is configured")
	}

	var lastErr error
	attempted := 0
	for i := range cands {
		cand := &cands[i]
		key := model.FormatCircuitKey(cand.DefinitionID, cand.Endpoint)
		if r.circuits != nil {
			allowed, _ := r.circuits.Allow(key)
			if !allowed {
				continue
			}
		}
		attempted++
		resp, err := r.invokeWithRetry(ctx, cand, key, invoke)
		if err == nil {
			if r.circuits != nil {
				r.circuits.RecordSuccess(ctx, key)
			}
			return *cand, resp, nil
		}
		lastErr = err
		if fault.HasCode(err, ErrorCodeTurnCancelled) || fault.HasCode(err, ErrorCodeContentRefused) {
			return Candidate{}, nil, err
		}
		var httpErr *providerHTTPError
		if errors.As(err, &httpErr) {
			if httpErr.AuthFailure {
				if r.circuits != nil {
					r.circuits.RecordFailure(ctx, key, model.ErrorClassAuth)
				}
				return Candidate{}, nil, wrapError(ErrorCodeAuthFailed, httpErr.Detail, err)
			}
			if !httpErr.Retryable {
				return Candidate{}, nil, wrapError(httpErr.Code, httpErr.Detail, err)
			}
		}
		if r.circuits != nil {
			r.circuits.RecordFailure(ctx, key, model.ErrorClassTransient)
		}
	}
	if attempted == 0 {
		return Candidate{}, nil, errorf(ErrorCodeCapabilityUnsupported, "all eligible image generation providers are circuit-open")
	}
	var httpErr *providerHTTPError
	if errors.As(lastErr, &httpErr) {
		return Candidate{}, nil, wrapError(httpErr.Code, httpErr.Detail, lastErr)
	}
	return Candidate{}, nil, lastErr
}

func (r *Router) invokeWithRetry(
	ctx context.Context,
	cand *Candidate,
	_ string,
	invoke func(ctx context.Context, cand Candidate) (*ProviderResponse, error),
) (*ProviderResponse, error) {
	var lastErr error
	for attempt := range r.maxAttempts {
		if ctx.Err() != nil {
			return nil, wrapError(ErrorCodeTurnCancelled, "image generation cancelled", ctx.Err())
		}
		resp, err := invoke(ctx, *cand)
		if err == nil {
			return resp, nil
		}
		lastErr = err
		var httpErr *providerHTTPError
		if !errors.As(err, &httpErr) || !httpErr.Retryable {
			return nil, err
		}
		if attempt+1 >= r.maxAttempts {
			return nil, err
		}
		delay := retryBackoff(attempt, r.baseRetryDelay, r.maxRetryDelay, httpErr.RetryAfter)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, wrapError(ErrorCodeTurnCancelled, "image generation cancelled", ctx.Err())
		case <-timer.C:
		}
	}
	return nil, lastErr
}

func retryBackoff(attempt int, base, maxDelay, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > maxDelay {
			return maxDelay
		}
		return retryAfter
	}
	delay := base << min(attempt, 6)
	if delay > maxDelay {
		delay = maxDelay
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		window := max(int64(1), int64(delay/4))
		jitter := time.Duration(int64(binary.LittleEndian.Uint64(b[:])&0x7FFFFFFFFFFFFFFF) % window)
		delay += jitter
	}
	if delay > maxDelay {
		return maxDelay
	}
	return delay
}
