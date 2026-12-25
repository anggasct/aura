package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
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
	discoverModelsTimeout       = 10 * time.Second
	maxDiscoverResponseBytes    = 2 << 20
	protocolOllama              = "ollama"
	anthropicAPIVersion         = "2023-06-01"
	maxDiscoveryErrorLen        = 240
	defaultContextTokens        = 128000
	anthropicContextTokens      = 200000
	ollamaContextTokens         = 131072
	microsPerMillionTokensScale = 1_000_000_000_000
)

var errDiscoveryNoCatalog = errors.New("provider response does not contain a model catalog")

type resolvedDiscoveryTarget struct {
	provider      string
	protocol      string
	baseURL       string
	proofBaseURL  string
	tagsOnly      bool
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

type rawDiscoveredModel struct {
	model             appchannel.DiscoveredModel
	hasExplicitCaps   bool
	hasExplicitVision bool
	hasExplicitTools  bool
	hasExplicitStruct bool
	hasExplicitReason bool
}

func (s *ControlService) DiscoverModels(
	ctx context.Context,
	dev *appdevice.Device,
	req *appchannel.DiscoverModelsRequest,
) (*appchannel.DiscoverModelsResponse, error) {
	if req == nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "discover models request is required")
	}

	s.mu.Lock()
	eff, active, err := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	target, err := resolveDiscoveryTarget(eff, req)
	if err != nil {
		return nil, err
	}

	parsedTarget, parseErr := url.Parse(target.baseURL)
	if parseErr != nil || parsedTarget.Hostname() == "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid target URL")
	}
	targetHost := strings.ToLower(parsedTarget.Hostname())
	transientCred := strings.TrimSpace(req.TransientCredential)
	explicitCredRef := strings.TrimSpace(req.CredentialRef)
	isCanonical := isCanonicalModelHost(targetHost)
	isCommitted := isCommittedProviderTarget(eff, target.protocol, target.baseURL, target.credRef)

	if transientCred == "" && target.credRef != "" {
		parsedRef, refErr := secret.ParseRef(target.credRef)
		if refErr != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid credential_ref", refErr)
		}
		if _, isVault := parsedRef.VaultName(); !isVault && !isCommitted {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "discover-models credential_ref must use vault:// scheme")
		}
	}

	usesStoredRef := explicitCredRef != "" || (transientCred == "" && target.credRef != "")
	requiresBiometric := (req.AllowPrivateEndpoint && !isCommitted) || (usesStoredRef && !isCanonical && !isCommitted)
	if requiresBiometric {
		if req.UnlockProof == nil {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required for private or uncommitted custom-host model discovery")
		}
		payloadSHA, shaErr := probeUnlockPayloadSHA256("discover_models", target.proofBaseURL, target.credRef, req.AllowPrivateEndpoint)
		if shaErr != nil {
			return nil, shaErr
		}
		if verifyErr := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionConfigApply, active.ActiveRevision, payloadSHA, req.UnlockProof); verifyErr != nil {
			return nil, verifyErr
		}
	}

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

	return s.executeModelDiscovery(discoverCtx, &target, resolvedCred, transientCred, req.AllowPrivateEndpoint)
}

func (s *ControlService) executeModelDiscovery(
	ctx context.Context,
	target *resolvedDiscoveryTarget,
	resolvedCred string,
	transientCred string,
	allowPrivateEndpoint bool,
) (*appchannel.DiscoverModelsResponse, error) {
	switch target.protocol {
	case model.ProtocolOpenAIChatCompat, model.ProtocolOpenAIResponses:
		return s.discoverOpenAIModels(ctx, target, resolvedCred, transientCred, allowPrivateEndpoint)
	case model.ProtocolAnthropicMessages:
		return s.discoverAnthropicModels(ctx, target, resolvedCred, transientCred, allowPrivateEndpoint)
	case model.ProtocolGeminiNative:
		return s.discoverGeminiModels(ctx, target, resolvedCred, transientCred, allowPrivateEndpoint)
	case protocolOllama:
		return s.discoverOllamaModels(ctx, target, resolvedCred, transientCred, allowPrivateEndpoint)
	default:
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unsupported protocol %q for model discovery", target.protocol))
	}
}

func probeUnlockPayloadSHA256(action, baseURL, credRef string, allowPrivate bool) (string, error) {
	return configcontrol.CanonicalSHA256(map[string]any{
		"action":                 strings.TrimSpace(action),
		"base_url":               strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		"credential_ref":         strings.TrimSpace(credRef),
		"allow_private_endpoint": allowPrivate,
	})
}

func isCanonicalModelHost(host string) bool {
	switch strings.ToLower(strings.TrimSpace(host)) {
	case "api.openai.com", "api.anthropic.com", "generativelanguage.googleapis.com", "openrouter.ai":
		return true
	default:
		return false
	}
}

func isCommittedProviderTarget(eff *EffectiveConfig, protocol, baseURL, credRef string) bool {
	if eff == nil || eff.Config == nil {
		return false
	}
	normBase := model.NormalizeBaseURL(protocol, baseURL)
	if normBase == "" {
		return false
	}
	normCred := strings.TrimSpace(credRef)
	for provName, preset := range eff.Config.Models.Providers {
		if model.NormalizeBaseURL(preset.Protocol, preset.BaseURL) != normBase {
			continue
		}
		if normCred == "" {
			return true
		}
		if !preset.APIKeyRef.IsZero() && preset.APIKeyRef.String() == normCred {
			return true
		}
		for defName := range eff.Config.Models.Definitions {
			def := eff.Config.Models.Definitions[defName]
			if strings.EqualFold(def.Provider, provName) && !def.APIKeyRef.IsZero() && def.APIKeyRef.String() == normCred {
				return true
			}
		}
	}
	for defName := range eff.Config.Models.Definitions {
		def := eff.Config.Models.Definitions[defName]
		resolved, err := eff.Config.Models.ResolveDefinition(&def)
		if err != nil {
			continue
		}
		if model.NormalizeBaseURL(resolved.Protocol, resolved.BaseURL) != normBase {
			continue
		}
		if normCred == "" || (!resolved.APIKeyRef.IsZero() && resolved.APIKeyRef.String() == normCred) {
			return true
		}
	}
	return false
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

	proofBase := strings.TrimRight(baseURL, "/")
	tagsOnly := protocol == protocolOllama && strings.HasSuffix(proofBase, "/api/tags")
	return resolvedDiscoveryTarget{
		provider:      providerLower,
		protocol:      protocol,
		baseURL:       model.NormalizeBaseURL(protocol, baseURL),
		proofBaseURL:  proofBase,
		tagsOnly:      tagsOnly,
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
	builtins := model.BuiltinProviders()
	switch protocol {
	case model.ProtocolOpenAIChatCompat, model.ProtocolOpenAIResponses:
		if providerLower == "openrouter" {
			return builtins["openrouter"].BaseURL
		}
		return builtins["openai"].BaseURL
	case model.ProtocolAnthropicMessages:
		return builtins["anthropic"].BaseURL
	case model.ProtocolGeminiNative:
		return builtins["gemini"].BaseURL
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
	if preset, _, ok := lookupConfiguredProvider(eff, providerName); ok && !preset.APIKeyRef.IsZero() {
		return preset.APIKeyRef.String()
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

func (s *ControlService) buildDiscoveryClient(ctx context.Context, targetURL string, allowLAN, allowPrivateEndpoint bool) (*http.Client, error) {
	if allowPrivateEndpoint {
		ep, err := egress.ParsePrivateServiceEndpoint(targetURL)
		if err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid private service endpoint", err)
		}
		client, err := egress.NewPrivateServiceClient(ep, s.egressResolver)
		if err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "cannot build private service client", err)
		}
		client.Timeout = discoverModelsTimeout
		return client, nil
	}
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
	allowPrivateEndpoint bool,
) (discoveryHTTPResult, error) {
	client, err := s.buildDiscoveryClient(ctx, targetURL, allowLAN, allowPrivateEndpoint)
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
	target *resolvedDiscoveryTarget,
	cred string,
	transientCred string,
	allowPrivateEndpoint bool,
) (*appchannel.DiscoverModelsResponse, error) {
	endpoint := model.EndpointURL(target.baseURL, "/models")
	headers := mergeDiscoveryHeaders(target.headers, nil)
	if cred != "" {
		headers["Authorization"] = "Bearer " + cred
	}

	res, err := s.doDiscoveryGET(ctx, endpoint, headers, target.allowLANLocal, allowPrivateEndpoint)
	if err != nil {
		return nil, err
	}

	if res.err == nil && (res.statusCode == http.StatusNotFound || res.statusCode == http.StatusMethodNotAllowed) {
		if withVer, changed := model.WithDefaultVersion(target.protocol, target.baseURL); changed {
			v1Endpoint := model.EndpointURL(withVer, "/models")
			v1Res, v1Err := s.doDiscoveryGET(ctx, v1Endpoint, headers, target.allowLANLocal, allowPrivateEndpoint)
			if v1Err == nil && v1Res.err == nil && !v1Res.tooLarge && v1Res.statusCode >= 200 && v1Res.statusCode < 300 {
				res = v1Res
			}
		}
	}

	if res.err == nil && res.statusCode == http.StatusNotFound && egress.IsLoopbackBaseURL(target.baseURL) {
		tagsURL := ollamaTagsEndpoint(target.baseURL)
		tagsRes, tagsErr := s.doDiscoveryGET(ctx, tagsURL, headers, target.allowLANLocal, allowPrivateEndpoint)
		if tagsErr == nil && tagsRes.err == nil && !tagsRes.tooLarge && tagsRes.statusCode >= 200 && tagsRes.statusCode < 300 {
			models, parseErr := parseOllamaTagsResponse(tagsRes.body, target.baseURL)
			if parseErr == nil {
				return &appchannel.DiscoverModelsResponse{
					OK:                 true,
					DiscoverySupported: true,
					Models:             models,
					LatencyMS:          res.latencyMS + tagsRes.latencyMS,
					Status:             tagsRes.statusCode,
				}, nil
			}
		}
	}

	if unsupported := checkDiscoveryUnsupportedStatus(res); unsupported != nil {
		return unsupported, nil
	}
	if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
		return failed, nil
	}
	return s.parseDiscoveryResponse(res, func(raw []byte) ([]appchannel.DiscoveredModel, error) {
		return parseOpenAIModelsResponse(raw, target.provider, target.protocol, target.baseURL)
	}, transientCred, cred), nil
}

func (s *ControlService) discoverAnthropicModels(
	ctx context.Context,
	target *resolvedDiscoveryTarget,
	cred string,
	transientCred string,
	allowPrivateEndpoint bool,
) (*appchannel.DiscoverModelsResponse, error) {
	endpoint := model.EndpointURL(target.baseURL, "/models")
	headers := mergeDiscoveryHeaders(target.headers, map[string]string{
		"anthropic-version": anthropicAPIVersion,
	})
	if cred != "" {
		headers["x-api-key"] = cred
	}

	res, err := s.doDiscoveryGET(ctx, endpoint, headers, target.allowLANLocal, allowPrivateEndpoint)
	if err != nil {
		return nil, err
	}
	if unsupported := checkDiscoveryUnsupportedStatus(res); unsupported != nil {
		return unsupported, nil
	}
	if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
		return failed, nil
	}
	return s.parseDiscoveryResponse(res, func(raw []byte) ([]appchannel.DiscoveredModel, error) {
		return parseAnthropicModelsResponse(raw, target.provider, target.baseURL)
	}, transientCred, cred), nil
}

func (s *ControlService) discoverGeminiModels(
	ctx context.Context,
	target *resolvedDiscoveryTarget,
	cred string,
	transientCred string,
	allowPrivateEndpoint bool,
) (*appchannel.DiscoverModelsResponse, error) {
	endpoint := model.EndpointURL(target.baseURL, "/models")
	headers := mergeDiscoveryHeaders(target.headers, nil)
	if cred != "" {
		headers["x-goog-api-key"] = cred
	}

	res, err := s.doDiscoveryGET(ctx, endpoint, headers, target.allowLANLocal, allowPrivateEndpoint)
	if err != nil {
		return nil, err
	}
	if unsupported := checkDiscoveryUnsupportedStatus(res); unsupported != nil {
		return unsupported, nil
	}
	if failed := s.checkDiscoveryHTTPFailure(res, transientCred, cred); failed != nil {
		return failed, nil
	}
	return s.parseDiscoveryResponse(res, func(raw []byte) ([]appchannel.DiscoveredModel, error) {
		return parseGeminiModelsResponse(raw, target.provider, target.baseURL)
	}, transientCred, cred), nil
}

func (s *ControlService) discoverOllamaModels(
	ctx context.Context,
	target *resolvedDiscoveryTarget,
	cred string,
	transientCred string,
	allowPrivateEndpoint bool,
) (*appchannel.DiscoverModelsResponse, error) {
	headers := mergeDiscoveryHeaders(target.headers, nil)
	if cred != "" {
		headers["Authorization"] = "Bearer " + cred
	}

	tagsURL := ollamaTagsEndpoint(target.baseURL)
	tagsRes, err := s.doDiscoveryGET(ctx, tagsURL, headers, target.allowLANLocal, allowPrivateEndpoint)
	if err != nil {
		return nil, err
	}
	if tagsRes.err == nil && !tagsRes.tooLarge && tagsRes.statusCode >= 200 && tagsRes.statusCode < 300 {
		if models, parseErr := parseOllamaTagsResponse(tagsRes.body, target.baseURL); parseErr == nil {
			return &appchannel.DiscoverModelsResponse{
				OK:                 true,
				DiscoverySupported: true,
				Models:             models,
				LatencyMS:          tagsRes.latencyMS,
				Status:             tagsRes.statusCode,
			}, nil
		}
	}

	if target.tagsOnly || tagsRes.tooLarge {
		if unsupported := checkDiscoveryUnsupportedStatus(tagsRes); unsupported != nil {
			return unsupported, nil
		}
		if failed := s.checkDiscoveryHTTPFailure(tagsRes, transientCred, cred); failed != nil {
			return failed, nil
		}
		return s.parseDiscoveryResponse(tagsRes, func(raw []byte) ([]appchannel.DiscoveredModel, error) {
			return parseOllamaTagsResponse(raw, target.baseURL)
		}, transientCred, cred), nil
	}

	if tagsRes.err != nil || (tagsRes.statusCode != http.StatusNotFound && tagsRes.statusCode != http.StatusMethodNotAllowed && tagsRes.statusCode != http.StatusNotImplemented && (tagsRes.statusCode < 200 || tagsRes.statusCode >= 300)) {
		if failed := s.checkDiscoveryHTTPFailure(tagsRes, transientCred, cred); failed != nil {
			return failed, nil
		}
	}

	v1URL := model.EndpointURL(target.baseURL, "/models")
	v1Res, v1Err := s.doDiscoveryGET(ctx, v1URL, headers, target.allowLANLocal, allowPrivateEndpoint)
	if v1Err != nil {
		return nil, v1Err
	}
	if unsupported := checkDiscoveryUnsupportedStatus(v1Res); unsupported != nil {
		unsupported.LatencyMS += tagsRes.latencyMS
		return unsupported, nil
	}
	if failed := s.checkDiscoveryHTTPFailure(v1Res, transientCred, cred); failed != nil {
		failed.LatencyMS += tagsRes.latencyMS
		return failed, nil
	}
	parsed := s.parseDiscoveryResponse(v1Res, func(raw []byte) ([]appchannel.DiscoveredModel, error) {
		return parseOpenAIModelsResponse(raw, protocolOllama, protocolOllama, target.baseURL)
	}, transientCred, cred)
	parsed.LatencyMS += tagsRes.latencyMS
	return parsed, nil
}

func checkDiscoveryUnsupportedStatus(res discoveryHTTPResult) *appchannel.DiscoverModelsResponse {
	if res.err != nil || res.tooLarge {
		return nil
	}
	switch res.statusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return &appchannel.DiscoverModelsResponse{
			OK:                 true,
			DiscoverySupported: false,
			DiscoveryNote:      "provider does not expose a model catalog endpoint; enter a custom model ID",
			Models:             []appchannel.DiscoveredModel{},
			LatencyMS:          res.latencyMS,
			Status:             res.statusCode,
		}
	default:
		return nil
	}
}

func (s *ControlService) parseDiscoveryResponse(
	res discoveryHTTPResult,
	parser func([]byte) ([]appchannel.DiscoveredModel, error),
	transientCred string,
	resolvedCred string,
) *appchannel.DiscoverModelsResponse {
	models, parseErr := parser(res.body)
	if parseErr != nil {
		return &appchannel.DiscoverModelsResponse{
			OK:                 true,
			DiscoverySupported: false,
			DiscoveryNote:      sanitizeDiscoveryError("provider returned a non-catalog response; enter a custom model ID", transientCred, resolvedCred, s.vault),
			Models:             []appchannel.DiscoveredModel{},
			LatencyMS:          res.latencyMS,
			Status:             res.statusCode,
		}
	}
	return &appchannel.DiscoverModelsResponse{
		OK:                 true,
		DiscoverySupported: true,
		Models:             models,
		LatencyMS:          res.latencyMS,
		Status:             res.statusCode,
	}
}

func (s *ControlService) checkDiscoveryHTTPFailure(
	res discoveryHTTPResult,
	transientCred string,
	resolvedCred string,
) *appchannel.DiscoverModelsResponse {
	if res.tooLarge {
		return &appchannel.DiscoverModelsResponse{
			OK:                 false,
			DiscoverySupported: false,
			Models:             []appchannel.DiscoveredModel{},
			LatencyMS:          res.latencyMS,
			Status:             res.statusCode,
			Error:              "provider response exceeded 2 MiB size limit",
		}
	}
	if res.err != nil {
		return &appchannel.DiscoverModelsResponse{
			OK:                 false,
			DiscoverySupported: false,
			Models:             []appchannel.DiscoveredModel{},
			LatencyMS:          res.latencyMS,
			Status:             res.statusCode,
			Error:              sanitizeDiscoveryError("provider request failed: "+res.err.Error(), transientCred, resolvedCred, s.vault),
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
			OK:                 false,
			DiscoverySupported: false,
			Models:             []appchannel.DiscoveredModel{},
			LatencyMS:          res.latencyMS,
			Status:             res.statusCode,
			Error:              sanitizeDiscoveryError(detail, transientCred, resolvedCred, s.vault),
		}
	}
	return nil
}

func ollamaTagsEndpoint(base string) string {
	return model.EndpointURL(model.OriginURL(base), "/api/tags")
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

func parseOpenAIModelsResponse(raw []byte, provider, protocol, baseURL string) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Data []struct {
			ID                  string   `json:"id"`
			Name                string   `json:"name"`
			DisplayName         string   `json:"display_name"`
			ContextLength       int      `json:"context_length"`
			ContextWindow       int      `json:"context_window"`
			MaxModelLen         int      `json:"max_model_len"`
			MaxOutputTokens     int      `json:"max_output_tokens"`
			MaxCompletionTokens int      `json:"max_completion_tokens"`
			OwnedBy             string   `json:"owned_by"`
			SupportedParameters []string `json:"supported_parameters"`
			Architecture        *struct {
				InputModalities []string `json:"input_modalities"`
			} `json:"architecture"`
			TopProvider *struct {
				ContextLength       int `json:"context_length"`
				MaxCompletionTokens int `json:"max_completion_tokens"`
			} `json:"top_provider"`
			Pricing *struct {
				Prompt     json.RawMessage `json:"prompt"`
				Completion json.RawMessage `json:"completion"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.Data == nil {
		return nil, errDiscoveryNoCatalog
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Data))
	for i := range payload.Data {
		entry := &payload.Data[i]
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
		if ctxTokens <= 0 && entry.TopProvider != nil {
			ctxTokens = entry.TopProvider.ContextLength
		}
		maxOut := entry.MaxOutputTokens
		if maxOut <= 0 {
			maxOut = entry.MaxCompletionTokens
		}
		if maxOut <= 0 && entry.TopProvider != nil {
			maxOut = entry.TopProvider.MaxCompletionTokens
		}

		rawItem := rawDiscoveredModel{
			model: appchannel.DiscoveredModel{
				ID:              id,
				DisplayName:     displayName,
				ContextTokens:   ctxTokens,
				MaxOutputTokens: maxOut,
				OwnedBy:         strings.TrimSpace(entry.OwnedBy),
			},
		}
		if entry.Architecture != nil && len(entry.Architecture.InputModalities) > 0 {
			rawItem.hasExplicitVision = true
			for _, mod := range entry.Architecture.InputModalities {
				if strings.EqualFold(strings.TrimSpace(mod), "image") {
					rawItem.model.Capabilities.Vision = true
					break
				}
			}
		}
		if len(entry.SupportedParameters) > 0 {
			rawItem.hasExplicitCaps = true
			rawItem.hasExplicitTools = true
			rawItem.hasExplicitStruct = true
			rawItem.hasExplicitReason = true
			for _, param := range entry.SupportedParameters {
				switch strings.ToLower(strings.TrimSpace(param)) {
				case "tools", "tool_choice":
					rawItem.model.Capabilities.Tools = true
				case "structured_outputs", "response_format":
					rawItem.model.Capabilities.StructuredOutput = true
				case "reasoning", "include_reasoning":
					rawItem.model.Capabilities.Reasoning = true
				}
			}
		}
		if entry.Pricing != nil {
			inMicros, okIn := parseUSDPerTokenMicrosPerMillion(entry.Pricing.Prompt)
			outMicros, okOut := parseUSDPerTokenMicrosPerMillion(entry.Pricing.Completion)
			if okIn || okOut {
				rawItem.model.Pricing = &appchannel.DiscoveredModelPricing{
					MicrosPerMillionInputTokens:  inMicros,
					MicrosPerMillionOutputTokens: outMicros,
				}
				rawItem.model.PriceKnown = true
			}
		}
		items = append(items, enrichDiscoveredModel(&rawItem, provider, protocol, baseURL))
	}
	return normalizeDiscoveredModels(items), nil
}

func parseAnthropicModelsResponse(raw []byte, provider, baseURL string) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Data []struct {
			ID              string `json:"id"`
			DisplayName     string `json:"display_name"`
			ContextTokens   int    `json:"context_tokens"`
			MaxInputTokens  int    `json:"max_input_tokens"`
			MaxTokens       int    `json:"max_tokens"`
			MaxOutputTokens int    `json:"max_output_tokens"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.Data == nil {
		return nil, errDiscoveryNoCatalog
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Data))
	for i := range payload.Data {
		entry := &payload.Data[i]
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		ctxTokens := entry.MaxInputTokens
		if ctxTokens <= 0 {
			ctxTokens = entry.ContextTokens
		}
		maxOut := entry.MaxTokens
		if maxOut <= 0 {
			maxOut = entry.MaxOutputTokens
		}
		rawItem := rawDiscoveredModel{
			model: appchannel.DiscoveredModel{
				ID:              id,
				DisplayName:     strings.TrimSpace(entry.DisplayName),
				ContextTokens:   ctxTokens,
				MaxOutputTokens: maxOut,
				OwnedBy:         "anthropic",
			},
		}
		items = append(items, enrichDiscoveredModel(&rawItem, provider, model.ProtocolAnthropicMessages, baseURL))
	}
	return normalizeDiscoveredModels(items), nil
}

func parseGeminiModelsResponse(raw []byte, provider, baseURL string) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Models []struct {
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			OutputTokenLimit           int      `json:"outputTokenLimit"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.Models == nil {
		return nil, errDiscoveryNoCatalog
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
		rawItem := rawDiscoveredModel{
			model: appchannel.DiscoveredModel{
				ID:              id,
				DisplayName:     strings.TrimSpace(entry.DisplayName),
				ContextTokens:   entry.InputTokenLimit,
				MaxOutputTokens: entry.OutputTokenLimit,
				OwnedBy:         "google",
			},
		}
		items = append(items, enrichDiscoveredModel(&rawItem, provider, model.ProtocolGeminiNative, baseURL))
	}
	return normalizeDiscoveredModels(items), nil
}

func parseOllamaTagsResponse(raw []byte, baseURL string) ([]appchannel.DiscoveredModel, error) {
	var payload struct {
		Models []struct {
			Name          string `json:"name"`
			Model         string `json:"model"`
			ContextLength int    `json:"context_length"`
			RemoteHost    string `json:"remote_host"`
			RemoteModel   string `json:"remote_model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	if payload.Models == nil {
		return nil, errDiscoveryNoCatalog
	}
	items := make([]appchannel.DiscoveredModel, 0, len(payload.Models))
	for _, entry := range payload.Models {
		if strings.TrimSpace(entry.RemoteHost) != "" || strings.TrimSpace(entry.RemoteModel) != "" {
			continue
		}
		id := strings.TrimSpace(entry.Name)
		if id == "" {
			id = strings.TrimSpace(entry.Model)
		}
		if id == "" {
			continue
		}
		rawItem := rawDiscoveredModel{
			model: appchannel.DiscoveredModel{
				ID:            id,
				ContextTokens: entry.ContextLength,
				OwnedBy:       "ollama",
			},
		}
		items = append(items, enrichDiscoveredModel(&rawItem, protocolOllama, protocolOllama, baseURL))
	}
	return normalizeDiscoveredModels(items), nil
}

func parseUSDPerTokenMicrosPerMillion(raw json.RawMessage) (int64, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return 0, false
	}
	var usd float64
	var err error
	if strings.HasPrefix(trimmed, `"`) {
		var s string
		if uErr := json.Unmarshal(raw, &s); uErr != nil {
			return 0, false
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		usd, err = strconv.ParseFloat(s, 64)
	} else {
		usd, err = strconv.ParseFloat(trimmed, 64)
	}
	if err != nil || math.IsNaN(usd) || math.IsInf(usd, 0) || usd < 0 {
		return 0, false
	}
	scaled := math.Round(usd * microsPerMillionTokensScale)
	if scaled < 0 || scaled > float64(math.MaxInt64/2) {
		return 0, false
	}
	return int64(scaled), true
}

func enrichDiscoveredModel(raw *rawDiscoveredModel, provider, protocol, baseURL string) appchannel.DiscoveredModel {
	m := raw.model
	idLower := strings.ToLower(strings.TrimSpace(m.ID))

	switch protocol {
	case protocolOllama:
		m.RecommendedProtocol = model.ProtocolOpenAIChatCompat
	case model.ProtocolAnthropicMessages, model.ProtocolGeminiNative, model.ProtocolOpenAIResponses, model.ProtocolOpenAIChatCompat:
		m.RecommendedProtocol = protocol
	default:
		m.RecommendedProtocol = model.ProtocolOpenAIChatCompat
	}

	if m.ContextTokens <= 0 {
		switch protocol {
		case protocolOllama:
			m.ContextTokens = ollamaContextTokens
		case model.ProtocolAnthropicMessages:
			m.ContextTokens = anthropicContextTokens
		default:
			m.ContextTokens = defaultContextTokens
		}
	}

	m.Capabilities.Streaming = true
	if protocol == protocolOllama || egress.IsLoopbackBaseURL(baseURL) || egress.IsLocalBaseURL(baseURL) {
		m.Capabilities.EgressZone = model.EgressZoneLocal
	} else {
		m.Capabilities.EgressZone = model.EgressZoneCloud
	}

	if m.Pricing != nil {
		m.PriceKnown = true
	} else if protocol != protocolOllama {
		catalogProvider := model.CatalogProviderForTarget(provider, protocol, baseURL)
		if cp, ok := model.LookupCatalogPrice(catalogProvider, m.ID); ok {
			m.Pricing = &appchannel.DiscoveredModelPricing{
				MicrosPerMillionInputTokens:      cp.MicrosPerMillionInputTokens,
				MicrosPerMillionOutputTokens:     cp.MicrosPerMillionOutputTokens,
				MicrosPerMillionCacheTokens:      cp.MicrosPerMillionCacheTokens,
				MicrosPerMillionCacheWriteTokens: cp.MicrosPerMillionCacheWriteTokens,
				MicrosPerMillionReasoningTokens:  cp.MicrosPerMillionReasoningTokens,
			}
			m.PriceKnown = true
		}
	}

	switch protocol {
	case model.ProtocolAnthropicMessages:
		m.Capabilities.Tokenizer = "cl100k_base"
		if !raw.hasExplicitTools {
			m.Capabilities.Tools = true
		}
		if !raw.hasExplicitStruct {
			m.Capabilities.StructuredOutput = true
		}
		if !raw.hasExplicitVision {
			m.Capabilities.Vision = true
		}
		if !raw.hasExplicitReason {
			m.Capabilities.Reasoning = isReasoningAnthropicModel(idLower)
		}
	case model.ProtocolGeminiNative:
		m.Capabilities.Tokenizer = "heuristic"
		if !raw.hasExplicitTools {
			m.Capabilities.Tools = true
		}
		if !raw.hasExplicitStruct {
			m.Capabilities.StructuredOutput = true
		}
		if !raw.hasExplicitVision {
			m.Capabilities.Vision = true
		}
		if !raw.hasExplicitReason {
			m.Capabilities.Reasoning = isReasoningGeminiModel(idLower)
		}
	case protocolOllama:
		m.Capabilities.Tokenizer = "heuristic"
		if !raw.hasExplicitTools {
			m.Capabilities.Tools = true
		}
		if !raw.hasExplicitStruct {
			m.Capabilities.StructuredOutput = true
		}
		if !raw.hasExplicitVision {
			m.Capabilities.Vision = isVisionOllamaModel(idLower)
		}
		if !raw.hasExplicitReason {
			m.Capabilities.Reasoning = isReasoningOllamaModel(idLower)
		}
	default:
		m.Capabilities.Tokenizer = inferOpenAITokenizer(idLower)
		if !raw.hasExplicitTools {
			m.Capabilities.Tools = true
		}
		if !raw.hasExplicitStruct {
			m.Capabilities.StructuredOutput = true
		}
		if !raw.hasExplicitVision {
			m.Capabilities.Vision = isVisionGenericModel(idLower)
		}
		if !raw.hasExplicitReason {
			m.Capabilities.Reasoning = isReasoningGenericModel(idLower)
		}
	}
	return m
}

func inferOpenAITokenizer(idLower string) string {
	for _, prefix := range []string{"gpt-4o", "gpt-4.1", "gpt-5", "o1", "o3", "o4", "openai/gpt-4o", "openai/gpt-4.1", "openai/gpt-5", "openai/o1", "openai/o3", "openai/o4"} {
		if strings.HasPrefix(idLower, prefix) {
			return "o200k_base"
		}
	}
	if strings.Contains(idLower, "gemini") || strings.Contains(idLower, "llama") || strings.Contains(idLower, "qwen") || strings.Contains(idLower, "mistral") || strings.Contains(idLower, "deepseek") {
		return "heuristic"
	}
	return "cl100k_base"
}

func isReasoningAnthropicModel(idLower string) bool {
	for _, token := range []string{"claude-3-7", "claude-3.7", "claude-4", "claude-sonnet-4", "claude-opus-4", "claude-haiku-4", "sonnet-4", "opus-4", "haiku-4"} {
		if strings.Contains(idLower, token) {
			return true
		}
	}
	return false
}

func isReasoningGeminiModel(idLower string) bool {
	return strings.Contains(idLower, "gemini-2.5") || strings.Contains(idLower, "gemini-3") || strings.Contains(idLower, "thinking")
}

func isVisionOllamaModel(idLower string) bool {
	for _, token := range []string{"llava", "qwen2.5vl", "qwen2.5-vl", "llama3.2-vision", "gemma3", "minicpm-v", "bakllava", "moondream", "pixtral"} {
		if strings.Contains(idLower, token) {
			return true
		}
	}
	return false
}

func isReasoningOllamaModel(idLower string) bool {
	for _, token := range []string{"deepseek-r1", "qwq", "qwen3"} {
		if strings.Contains(idLower, token) {
			return true
		}
	}
	return false
}

func isVisionGenericModel(idLower string) bool {
	for _, token := range []string{"gpt-4o", "gpt-4.1", "gpt-5", "claude-3", "claude-4", "claude-sonnet-4", "claude-opus-4", "gemini", "vision", "llava", "pixtral", "qwen2.5-vl", "qwen2.5vl"} {
		if strings.Contains(idLower, token) {
			return true
		}
	}
	return false
}

func isReasoningGenericModel(idLower string) bool {
	if isReasoningAnthropicModel(idLower) || isReasoningGeminiModel(idLower) || isReasoningOllamaModel(idLower) {
		return true
	}
	for _, token := range []string{"o1", "o3", "o4", "gpt-5", "r1", "reasoner"} {
		if strings.HasPrefix(idLower, token) || strings.Contains(idLower, "/"+token) || strings.Contains(idLower, "-"+token) {
			return true
		}
	}
	return false
}

func normalizeDiscoveredModels(items []appchannel.DiscoveredModel) []appchannel.DiscoveredModel {
	if len(items) == 0 {
		return []appchannel.DiscoveredModel{}
	}
	byID := make(map[string]appchannel.DiscoveredModel, len(items))
	for i := range items {
		item := items[i]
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
		if existing.MaxOutputTokens <= 0 && item.MaxOutputTokens > 0 {
			existing.MaxOutputTokens = item.MaxOutputTokens
		}
		if existing.OwnedBy == "" && item.OwnedBy != "" {
			existing.OwnedBy = item.OwnedBy
		}
		if existing.Pricing == nil && item.Pricing != nil {
			existing.Pricing = item.Pricing
			existing.PriceKnown = item.PriceKnown
		} else if !existing.PriceKnown && item.PriceKnown {
			existing.PriceKnown = true
		}
		byID[id] = existing
	}
	out := make([]appchannel.DiscoveredModel, 0, len(byID))
	for k := range byID {
		out = append(out, byID[k])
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
