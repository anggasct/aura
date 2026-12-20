package config

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	discoverModelsTimeout    = 10 * time.Second
	maxDiscoverResponseBytes = 2 << 20
	protocolOllama           = "ollama"
	anthropicAPIVersion      = "2023-06-01"
	maxDiscoveryErrorLen     = 240
)

type resolvedDiscoveryTarget struct {
	protocol      string
	baseURL       string
	credRef       string
	headers       map[string]string
	allowLANLocal bool
}

type discoveryHTTPResult struct {
	statusCode int
	body       []byte
	latencyMS  int64
	tooLarge   bool
	err        error
}

func (s *ControlService) DiscoverModels(
	ctx context.Context,
	_ *appdevice.Device,
	req *appchannel.DiscoverModelsRequest,
) (*appchannel.DiscoverModelsResponse, error) {
	if req == nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "discover models request is required")
	}

	s.mu.Lock()
	eff, _, err := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	target, err := resolveDiscoveryTarget(eff, req)
	if err != nil {
		return nil, err
	}

	transientCred := strings.TrimSpace(req.TransientCredential)
	resolvedCred := transientCred
	if resolvedCred == "" && target.credRef != "" {
		resolved, credErr := s.resolveDiscoveryCredential(ctx, target.credRef)
		if credErr != nil {
			return nil, fault.New(
				configcontrol.ErrorCodeInvalidArgument,
				sanitizeDiscoveryError(credErr.Error(), transientCred, "", s.vault),
			)
		}
		resolvedCred = resolved
	}

	discoverCtx, cancel := context.WithTimeout(ctx, discoverModelsTimeout)
	defer cancel()

	switch target.protocol {
	case model.ProtocolOpenAIChatCompat, model.ProtocolOpenAIResponses:
		return s.discoverOpenAIModels(discoverCtx, target, resolvedCred, transientCred)
	case model.ProtocolAnthropicMessages:
		return s.discoverAnthropicModels(discoverCtx, target, resolvedCred, transientCred)
	case model.ProtocolGeminiNative:
		return s.discoverGeminiModels(discoverCtx, target, resolvedCred, transientCred)
	case protocolOllama:
		return s.discoverOllamaModels(discoverCtx, target, resolvedCred, transientCred)
	default:
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unsupported protocol %q for model discovery", target.protocol))
	}
}

func resolveDiscoveryTarget(eff *EffectiveConfig, req *appchannel.DiscoverModelsRequest) (resolvedDiscoveryTarget, error) {
	providerRaw := strings.TrimSpace(req.Provider)
	providerLower := strings.ToLower(providerRaw)
	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	baseURL := strings.TrimSpace(req.BaseURL)
	credRef := strings.TrimSpace(req.CredentialRef)

	var headers map[string]string
	var allowLAN bool

	if providerRaw != "" {
		preset, matchedName, foundConfigured := lookupConfiguredProvider(eff, providerRaw)
		switch {
		case foundConfigured:
			if protocol == "" {
				protocol = strings.ToLower(strings.TrimSpace(preset.Protocol))
			}
			if baseURL == "" {
				baseURL = strings.TrimSpace(preset.BaseURL)
			}
			if len(preset.Headers) > 0 {
				headers = maps.Clone(preset.Headers)
			}
			if credRef == "" && strings.TrimSpace(req.TransientCredential) == "" {
				credRef = lookupProviderCredentialRef(eff, matchedName)
			}
			allowLAN = providerAllowsLANLocal(eff, matchedName)
		case providerLower == protocolOllama:
			if protocol == "" {
				protocol = protocolOllama
			}
			if baseURL == "" {
				baseURL = "http://127.0.0.1:11434"
			}
		default:
			if builtin, ok := model.BuiltinProviders()[providerLower]; ok {
				if protocol == "" {
					protocol = strings.ToLower(strings.TrimSpace(builtin.Protocol))
				}
				if baseURL == "" {
					baseURL = strings.TrimSpace(builtin.BaseURL)
				}
				if len(builtin.Headers) > 0 {
					headers = maps.Clone(builtin.Headers)
				}
				if credRef == "" && strings.TrimSpace(req.TransientCredential) == "" {
					credRef = lookupProviderCredentialRef(eff, providerLower)
				}
				allowLAN = providerAllowsLANLocal(eff, providerLower)
			} else if baseURL == "" {
				return resolvedDiscoveryTarget{}, fault.New(
					configcontrol.ErrorCodeInvalidArgument,
					fmt.Sprintf("unknown provider %q and no base_url specified", providerRaw),
				)
			}
		}
	}

	if protocol == "" {
		if baseURL == "" {
			return resolvedDiscoveryTarget{}, fault.New(
				configcontrol.ErrorCodeInvalidArgument,
				"provider, protocol, or base_url is required",
			)
		}
		if isLikelyOllamaURL(baseURL) {
			protocol = protocolOllama
		} else {
			protocol = model.ProtocolOpenAIChatCompat
		}
	}

	if !isSupportedDiscoveryProtocol(protocol) {
		return resolvedDiscoveryTarget{}, fault.New(
			configcontrol.ErrorCodeInvalidArgument,
			fmt.Sprintf("unsupported discovery protocol %q", protocol),
		)
	}

	if baseURL == "" {
		baseURL = defaultDiscoveryBaseURL(protocol, providerLower)
	}
	if baseURL == "" {
		return resolvedDiscoveryTarget{}, fault.New(configcontrol.ErrorCodeInvalidArgument, "base_url is required")
	}

	return resolvedDiscoveryTarget{
		protocol:      protocol,
		baseURL:       strings.TrimRight(baseURL, "/"),
		credRef:       credRef,
		headers:       headers,
		allowLANLocal: allowLAN,
	}, nil
}

func isSupportedDiscoveryProtocol(protocol string) bool {
	switch protocol {
	case model.ProtocolOpenAIChatCompat,
		model.ProtocolOpenAIResponses,
		model.ProtocolAnthropicMessages,
		model.ProtocolGeminiNative,
		protocolOllama:
		return true
	default:
		return false
	}
}

func defaultDiscoveryBaseURL(protocol, providerLower string) string {
	switch protocol {
	case model.ProtocolOpenAIChatCompat, model.ProtocolOpenAIResponses:
		if providerLower == "openrouter" {
			return "https://openrouter.ai/api/v1"
		}
		return "https://api.openai.com/v1"
	case model.ProtocolAnthropicMessages:
		return "https://api.anthropic.com"
	case model.ProtocolGeminiNative:
		return "https://generativelanguage.googleapis.com"
	case protocolOllama:
		return "http://127.0.0.1:11434"
	default:
		return ""
	}
}

func isLikelyOllamaURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Port() == "11434" {
		return true
	}
	return strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/api/tags")
}

func lookupConfiguredProvider(eff *EffectiveConfig, name string) (model.ProviderPreset, string, bool) {
	if eff == nil || eff.Config == nil || len(eff.Config.Models.Providers) == 0 {
		return model.ProviderPreset{}, "", false
	}
	if preset, ok := eff.Config.Models.Providers[name]; ok {
		return preset, name, true
	}
	for _, k := range slices.Sorted(maps.Keys(eff.Config.Models.Providers)) {
		if strings.EqualFold(k, name) {
			return eff.Config.Models.Providers[k], k, true
		}
	}
	return model.ProviderPreset{}, "", false
}

func lookupProviderCredentialRef(eff *EffectiveConfig, providerName string) string {
	if eff == nil {
		return ""
	}
	if eff.EffectiveMap != nil {
		if modelsMap, ok := eff.EffectiveMap["models"].(map[string]any); ok {
			if providersMap, ok := modelsMap["providers"].(map[string]any); ok {
				if pObj, ok := providersMap[providerName].(map[string]any); ok {
					if rawRef, ok := pObj["api_key_ref"].(string); ok && strings.TrimSpace(rawRef) != "" {
						return strings.TrimSpace(rawRef)
					}
				}
			}
		}
	}
	if eff.Config == nil {
		return ""
	}
	for _, defKey := range slices.Sorted(maps.Keys(eff.Config.Models.Definitions)) {
		def := eff.Config.Models.Definitions[defKey]
		if strings.EqualFold(def.Provider, providerName) && !def.APIKeyRef.IsZero() {
			return def.APIKeyRef.String()
		}
	}
	return ""
}

func providerAllowsLANLocal(eff *EffectiveConfig, providerName string) bool {
	if eff == nil || eff.Config == nil {
		return false
	}
	for defKey := range eff.Config.Models.Definitions {
		def := eff.Config.Models.Definitions[defKey]
		if strings.EqualFold(def.Provider, providerName) &&
			def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal &&
			def.Capabilities.AllowLANLocalHTTP {
			return true
		}
	}
	return false
}

func (s *ControlService) resolveDiscoveryCredential(ctx context.Context, credRef string) (string, error) {
	parsed, err := secret.ParseRef(credRef)
	if err != nil {
		return "", fmt.Errorf("invalid credential_ref: %w", err)
	}
	if vaultName, isVault := parsed.VaultName(); isVault {
		if s.secrets != nil {
			val, getErr := s.secrets.Get(ctx, vaultName)
			if getErr == nil && strings.TrimSpace(val) != "" {
				return val, nil
			}
		}
		if s.vault != nil {
			if raw := s.vault.Raw(vaultName); strings.TrimSpace(raw) != "" {
				return raw, nil
			}
		}
		resolved, resErr := parsed.Reference().Resolve()
		if resErr != nil {
			return "", fmt.Errorf("cannot resolve vault credential_ref: %w", resErr)
		}
		return resolved, nil
	}
	resolved, err := parsed.Reference().Resolve()
	if err != nil {
		return "", fmt.Errorf("cannot resolve credential_ref: %w", err)
	}
	return resolved, nil
}

func (s *ControlService) buildDiscoveryClient(ctx context.Context, targetURL string, allowLAN bool) (*http.Client, error) {
	if egress.IsLoopbackBaseURL(targetURL) || (allowLAN && egress.IsLocalBaseURL(targetURL)) {
		if err := egress.ValidateLocalBaseURL(targetURL, allowLAN); err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "egress policy rejected local target URL", err)
		}
		transport := &http.Transport{
			Proxy:       nil,
			DialContext: egress.NewLocalDialContext(allowLAN, s.egressResolver),
		}
		return &http.Client{
			Transport: transport,
			Timeout:   discoverModelsTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}, nil
	}
	if _, err := egress.Validate(ctx, targetURL, s.egressResolver); err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "egress policy rejected target URL", err)
	}
	client := egress.NewAPIClient(s.egressResolver)
	client.Timeout = discoverModelsTimeout
	return client, nil
}

func (s *ControlService) doDiscoveryGET(
	ctx context.Context,
	targetURL string,
	headers map[string]string,
	allowLAN bool,
) (discoveryHTTPResult, error) {
	client, err := s.buildDiscoveryClient(ctx, targetURL, allowLAN)
	if err != nil {
		return discoveryHTTPResult{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, http.NoBody)
	if err != nil {
		return discoveryHTTPResult{}, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid discovery request URL", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	for k, v := range headers {
		httpReq.Header.Set(k, v)
	}

	start := time.Now()
	resp, doErr := client.Do(httpReq)
	latency := time.Since(start).Milliseconds()
	if doErr != nil {
		return discoveryHTTPResult{latencyMS: latency, err: doErr}, nil
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDiscoverResponseBytes+1))
	if readErr != nil {
		return discoveryHTTPResult{
			statusCode: resp.StatusCode,
			latencyMS:  latency,
			err:        readErr,
		}, nil
	}
	if len(raw) > maxDiscoverResponseBytes {
		return discoveryHTTPResult{
			statusCode: resp.StatusCode,
			latencyMS:  latency,
			tooLarge:   true,
		}, nil
	}
	return discoveryHTTPResult{
		statusCode: resp.StatusCode,
		body:       raw,
		latencyMS:  latency,
	}, nil
}

func (s *ControlService) discoverOpenAIModels(
	ctx context.Context,
	target resolvedDiscoveryTarget,
	cred string,
	transientCred string,
) (*appchannel.DiscoverModelsResponse, error) {
	endpoint := openAIModelsEndpoint(target.baseURL)
	headers := mergeDiscoveryHeaders(target.headers, nil)
	if cred != "" {
		headers["Authorization"] = "Bearer " + cred
	}

	res, err := s.doDiscoveryGET(ctx, endpoint, headers, target.allowLANLocal)
	if err != nil {
		return nil, err
	}

	if res.err == nil && res.statusCode == http.StatusNotFound && egress.IsLoopbackBaseURL(target.baseURL) {
		tagsURL := ollamaTagsEndpoint(target.baseURL)
		tagsRes, tagsErr := s.doDiscoveryGET(ctx, tagsURL, headers, target.allowLANLocal)
		if tagsErr == nil && tagsRes.err == nil && !tagsRes.tooLarge && tagsRes.statusCode >= 200 && tagsRes.statusCode < 300 {
			models, parseErr := parseOllamaTagsResponse(tagsRes.body)
			if parseErr == nil {
				return &appchannel.DiscoverModelsResponse{
					OK:        true,
					Models:    models,
					LatencyMS: res.latencyMS + tagsRes.latencyMS,
					Status:    tagsRes.statusCode,
				}, nil
			}
		}
	}

	if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
		return failed, nil
	}
	return s.parseDiscoveryResponse(res, parseOpenAIModelsResponse, "failed to parse OpenAI models response", transientCred, cred), nil
}

func (s *ControlService) discoverAnthropicModels(
	ctx context.Context,
	target resolvedDiscoveryTarget,
	cred string,
	transientCred string,
) (*appchannel.DiscoverModelsResponse, error) {
	endpoint := anthropicModelsEndpoint(target.baseURL)
	headers := mergeDiscoveryHeaders(target.headers, map[string]string{
		"anthropic-version": anthropicAPIVersion,
	})
	if cred != "" {
		headers["x-api-key"] = cred
	}

	res, err := s.doDiscoveryGET(ctx, endpoint, headers, target.allowLANLocal)
	if err != nil {
		return nil, err
	}
	if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
		return failed, nil
	}
	return s.parseDiscoveryResponse(res, parseAnthropicModelsResponse, "failed to parse Anthropic models response", transientCred, cred), nil
}

func (s *ControlService) discoverGeminiModels(
	ctx context.Context,
	target resolvedDiscoveryTarget,
	cred string,
	transientCred string,
) (*appchannel.DiscoverModelsResponse, error) {
	endpoint := geminiModelsEndpoint(target.baseURL)
	headers := mergeDiscoveryHeaders(target.headers, nil)
	if cred != "" {
		headers["x-goog-api-key"] = cred
	}

	res, err := s.doDiscoveryGET(ctx, endpoint, headers, target.allowLANLocal)
	if err != nil {
		return nil, err
	}
	if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
		return failed, nil
	}
	return s.parseDiscoveryResponse(res, parseGeminiModelsResponse, "failed to parse Gemini models response", transientCred, cred), nil
}

func (s *ControlService) discoverOllamaModels(
	ctx context.Context,
	target resolvedDiscoveryTarget,
	cred string,
	transientCred string,
) (*appchannel.DiscoverModelsResponse, error) {
	headers := mergeDiscoveryHeaders(target.headers, nil)
	if cred != "" {
		headers["Authorization"] = "Bearer " + cred
	}

	if strings.HasSuffix(target.baseURL, "/api/tags") {
		res, err := s.doDiscoveryGET(ctx, target.baseURL, headers, target.allowLANLocal)
		if err != nil {
			return nil, err
		}
		if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
			return failed, nil
		}
		return s.parseDiscoveryResponse(res, parseOllamaTagsResponse, "failed to parse Ollama tags response", transientCred, cred), nil
	}

	v1URL := ollamaV1ModelsEndpoint(target.baseURL)
	v1Res, err := s.doDiscoveryGET(ctx, v1URL, headers, target.allowLANLocal)
	if err != nil {
		return nil, err
	}
	if v1Res.err == nil && !v1Res.tooLarge && v1Res.statusCode >= 200 && v1Res.statusCode < 300 {
		if models, parseErr := parseOpenAIModelsResponse(v1Res.body); parseErr == nil {
			return &appchannel.DiscoverModelsResponse{
				OK:        true,
				Models:    models,
				LatencyMS: v1Res.latencyMS,
				Status:    v1Res.statusCode,
			}, nil
		}
	}

	if v1Res.tooLarge {
		return s.checkDiscoveryHTTPFailure(v1Res, transientCred, cred), nil
	}

	tagsURL := ollamaTagsEndpoint(target.baseURL)
	tagsRes, tagsErr := s.doDiscoveryGET(ctx, tagsURL, headers, target.allowLANLocal)
	if tagsErr != nil {
		return nil, tagsErr
	}
	if failed := s.checkDiscoveryHTTPFailure(tagsRes, transientCred, cred); failed != nil {
		failed.LatencyMS += v1Res.latencyMS
		return failed, nil
	}
	parsed := s.parseDiscoveryResponse(tagsRes, parseOllamaTagsResponse, "failed to parse Ollama tags response", transientCred, cred)
	parsed.LatencyMS += v1Res.latencyMS
	return parsed, nil
}

func (s *ControlService) parseDiscoveryResponse(
	res discoveryHTTPResult,
	parser func([]byte) ([]appchannel.DiscoveredModel, error),
	parseFailMsg string,
	transientCred string,
	resolvedCred string,
) *appchannel.DiscoverModelsResponse {
	models, parseErr := parser(res.body)
	if parseErr != nil {
		return &appchannel.DiscoverModelsResponse{
			OK:        false,
			Models:    []appchannel.DiscoveredModel{},
			LatencyMS: res.latencyMS,
			Status:    res.statusCode,
			Error:     sanitizeDiscoveryError(parseFailMsg, transientCred, resolvedCred, s.vault),
		}
	}
	return &appchannel.DiscoverModelsResponse{
		OK:        true,
		Models:    models,
		LatencyMS: res.latencyMS,
		Status:    res.statusCode,
	}
}

func (s *ControlService) checkDiscoveryHTTPFailure(
	res discoveryHTTPResult,
	transientCred string,
	resolvedCred string,
) *appchannel.DiscoverModelsResponse {
	if res.tooLarge {
		return &appchannel.DiscoverModelsResponse{
			OK:        false,
			Models:    []appchannel.DiscoveredModel{},
			LatencyMS: res.latencyMS,
			Status:    res.statusCode,
			Error:     "provider response exceeded 2 MiB size limit",
		}
	}
	if res.err != nil {
		return &appchannel.DiscoverModelsResponse{
			OK:        false,
			Models:    []appchannel.DiscoveredModel{},
			LatencyMS: res.latencyMS,
			Status:    res.statusCode,
			Error:     sanitizeDiscoveryError("provider request failed: "+res.err.Error(), transientCred, resolvedCred, s.vault),
		}
	}
	if res.statusCode < 200 || res.statusCode >= 300 {
		detail := extractUpstreamErrorMessage(res.body)
		if detail == "" {
			detail = http.StatusText(res.statusCode)
		}
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", res.statusCode)
		}
		return &appchannel.DiscoverModelsResponse{
			OK:        false,
			Models:    []appchannel.DiscoveredModel{},
			LatencyMS: res.latencyMS,
			Status:    res.statusCode,
			Error:     sanitizeDiscoveryError(detail, transientCred, resolvedCred, s.vault),
		}
	}
	return nil
}

func openAIModelsEndpoint(base string) string {
	trimmed := strings.TrimRight(base, "/")
	if strings.HasSuffix(trimmed, "/models") {
		return trimmed
	}
	return trimmed + "/models"
}

func anthropicModelsEndpoint(base string) string {
	trimmed := strings.TrimRight(base, "/")
	switch {
	case strings.HasSuffix(trimmed, "/v1/models"):
		return trimmed
	case strings.HasSuffix(trimmed, "/v1"):
		return trimmed + "/models"
	default:
		return trimmed + "/v1/models"
	}
}

func geminiModelsEndpoint(base string) string {
	trimmed := strings.TrimRight(base, "/")
	switch {
	case strings.HasSuffix(trimmed, "/v1beta/models"):
		return trimmed
	case strings.HasSuffix(trimmed, "/v1beta"):
		return trimmed + "/models"
	default:
		return trimmed + "/v1beta/models"
	}
}

func ollamaV1ModelsEndpoint(base string) string {
	trimmed := strings.TrimRight(base, "/")
	switch {
	case strings.HasSuffix(trimmed, "/v1/models"):
		return trimmed
	case strings.HasSuffix(trimmed, "/v1"):
		return trimmed + "/models"
	default:
		return trimmed + "/v1/models"
	}
}

func ollamaTagsEndpoint(base string) string {
	trimmed := strings.TrimRight(base, "/")
	for _, suffix := range []string{"/v1/models", "/v1", "/api/tags"} {
		if strings.HasSuffix(trimmed, suffix) {
			trimmed = strings.TrimSuffix(trimmed, suffix)
			break
		}
	}
	return strings.TrimRight(trimmed, "/") + "/api/tags"
}

func mergeDiscoveryHeaders(presetHeaders, extra map[string]string) map[string]string {
	out := make(map[string]string, len(presetHeaders)+len(extra)+2)
	for k, v := range presetHeaders {
		lower := strings.ToLower(strings.TrimSpace(k))
		if lower == "" || lower == "authorization" || lower == "content-type" || lower == "x-api-key" || lower == "x-goog-api-key" {
			continue
		}
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func parseOpenAIModelsResponse(raw []byte) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			DisplayName   string `json:"display_name"`
			ContextLength int    `json:"context_length"`
			ContextWindow int    `json:"context_window"`
			MaxModelLen   int    `json:"max_model_len"`
			OwnedBy       string `json:"owned_by"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Data))
	for _, entry := range payload.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		displayName := strings.TrimSpace(entry.Name)
		if displayName == "" {
			displayName = strings.TrimSpace(entry.DisplayName)
		}
		ctxTokens := entry.ContextLength
		if ctxTokens <= 0 {
			ctxTokens = entry.ContextWindow
		}
		if ctxTokens <= 0 {
			ctxTokens = entry.MaxModelLen
		}
		items = append(items, appchannel.DiscoveredModel{
			ID:            id,
			DisplayName:   displayName,
			ContextTokens: ctxTokens,
			OwnedBy:       strings.TrimSpace(entry.OwnedBy),
		})
	}
	return normalizeDiscoveredModels(items), nil
}

func parseAnthropicModelsResponse(raw []byte) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Data []struct {
			ID            string `json:"id"`
			DisplayName   string `json:"display_name"`
			ContextTokens int    `json:"context_tokens"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Data))
	for _, entry := range payload.Data {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		items = append(items, appchannel.DiscoveredModel{
			ID:            id,
			DisplayName:   strings.TrimSpace(entry.DisplayName),
			ContextTokens: entry.ContextTokens,
			OwnedBy:       "anthropic",
		})
	}
	return normalizeDiscoveredModels(items), nil
}

func parseGeminiModelsResponse(raw []byte) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Models))
	for _, entry := range payload.Models {
		if len(entry.SupportedGenerationMethods) > 0 && !slices.Contains(entry.SupportedGenerationMethods, "generateContent") {
			continue
		}
		id := strings.TrimPrefix(strings.TrimSpace(entry.Name), "models/")
		if id == "" {
			continue
		}
		items = append(items, appchannel.DiscoveredModel{
			ID:            id,
			DisplayName:   strings.TrimSpace(entry.DisplayName),
			ContextTokens: entry.InputTokenLimit,
			OwnedBy:       "google",
		})
	}
	return normalizeDiscoveredModels(items), nil
}

func parseOllamaTagsResponse(raw []byte) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Models))
	for _, entry := range payload.Models {
		id := strings.TrimSpace(entry.Name)
		if id == "" {
			id = strings.TrimSpace(entry.Model)
		}
		if id == "" {
			continue
		}
		items = append(items, appchannel.DiscoveredModel{
			ID:      id,
			OwnedBy: "ollama",
		})
	}
	return normalizeDiscoveredModels(items), nil
}

func normalizeDiscoveredModels(items []appchannel.DiscoveredModel) []appchannel.DiscoveredModel {
	if len(items) == 0 {
		return []appchannel.DiscoveredModel{}
	}
	byID := make(map[string]appchannel.DiscoveredModel, len(items))
	for _, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		item.ID = id
		existing, exists := byID[id]
		if !exists {
			byID[id] = item
			continue
		}
		if existing.DisplayName == "" && item.DisplayName != "" {
			existing.DisplayName = item.DisplayName
		}
		if existing.ContextTokens <= 0 && item.ContextTokens > 0 {
			existing.ContextTokens = item.ContextTokens
		}
		if existing.OwnedBy == "" && item.OwnedBy != "" {
			existing.OwnedBy = item.OwnedBy
		}
		byID[id] = existing
	}
	out := make([]appchannel.DiscoveredModel, 0, len(byID))
	for _, item := range byID {
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b appchannel.DiscoveredModel) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func extractUpstreamErrorMessage(raw []byte) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	var env struct {
		Error any    `json:"error"`
		Msg   string `json:"message"`
	}
	if err := json.Unmarshal(raw, &env); err == nil {
		switch e := env.Error.(type) {
		case string:
			if strings.TrimSpace(e) != "" {
				return strings.TrimSpace(e)
			}
		case map[string]any:
			if m, ok := e["message"].(string); ok && strings.TrimSpace(m) != "" {
				return strings.TrimSpace(m)
			}
		}
		if strings.TrimSpace(env.Msg) != "" {
			return strings.TrimSpace(env.Msg)
		}
	}
	return ""
}

func sanitizeDiscoveryError(msg, transientCred, resolvedCred string, vault *secret.Vault) string {
	cleaned := strings.TrimSpace(msg)
	if transientCred != "" {
		cleaned = strings.ReplaceAll(cleaned, transientCred, "[redacted]")
	}
	if resolvedCred != "" {
		cleaned = strings.ReplaceAll(cleaned, resolvedCred, "[redacted]")
	}
	if vault != nil {
		cleaned = vault.Redact(cleaned)
	}
	cleaned = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, cleaned)
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) > maxDiscoveryErrorLen {
		cleaned = cleaned[:maxDiscoveryErrorLen] + "..."
	}
	return cleaned
}
