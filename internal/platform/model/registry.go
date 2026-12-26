package model

import (
	"context"
	"errors"
	"fmt"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/usage"
)

type RegistryOptions struct {
	Logger             *slog.Logger
	Models             Config
	Routes             map[string]ModelRoute
	Checkpoint         CircuitCheckpointStore
	Prices             *usage.PriceRegistry
	Vision             VisionWiring
	HaltGate           halt.Gate
	ResolveVaultSecret func(name string) (string, error)
}

type registryEntry struct {
	shared          aurallm.LLM
	build           func() (aurallm.LLM, error)
	capabilities    Capabilities
	hasCapabilities bool
	visionSupported bool
}

type registrySnapshot struct {
	routes      map[string]registryEntry
	definitions map[string]registryEntry
	models      map[string]registryEntry
	circuits    *CircuitManager
	haltGate    halt.Gate
}

func (s *registrySnapshot) lookup(name string) (registryEntry, bool) {
	if s == nil {
		return registryEntry{}, false
	}
	if entry, ok := s.routes[name]; ok {
		return entry, true
	}
	if entry, ok := s.definitions[name]; ok {
		return entry, true
	}
	if entry, ok := s.models[name]; ok {
		return entry, true
	}
	return registryEntry{}, false
}

type Registry struct {
	snap atomic.Pointer[registrySnapshot]
}

func NewRegistry(ctx context.Context, opts *RegistryOptions) (*Registry, error) {
	snap, err := buildRegistrySnapshot(ctx, opts)
	if err != nil {
		return nil, err
	}
	reg := &Registry{}
	reg.snap.Store(snap)
	return reg, nil
}

func (r *Registry) Reload(ctx context.Context, opts *RegistryOptions) error {
	if r == nil {
		return newError(ErrorCodeInvalidArgument, "", "", "registry must not be nil")
	}
	effOpts := opts
	if opts != nil && opts.HaltGate == nil {
		if prev := r.snapshot(); prev != nil && prev.haltGate != nil {
			copied := *opts
			copied.HaltGate = prev.haltGate
			effOpts = &copied
		}
	}
	snap, err := buildRegistrySnapshot(ctx, effOpts)
	if err != nil {
		return err
	}
	r.snap.Store(snap)
	return nil
}

func buildRegistrySnapshot(ctx context.Context, opts *RegistryOptions) (*registrySnapshot, error) {
	if opts == nil {
		return nil, newError(ErrorCodeInvalidArgument, "", "", "registry options must not be nil")
	}
	logger, models, routes, checkpoint, vw := opts.Logger, opts.Models, opts.Routes, opts.Checkpoint, opts.Vision
	prices := opts.Prices
	if prices == nil {
		prices = usage.NewPriceRegistry()
	}
	defPrices := make([]usage.Price, 0, len(models.Definitions))
	for _, name := range slices.Sorted(maps.Keys(models.Definitions)) {
		def := models.Definitions[name]
		if price, ok := PriceFromCapabilities(name, &def.Capabilities); ok {
			defPrices = append(defPrices, *price)
		}
	}

	adapters, circuits, err := buildComponentsWithSecrets(logger, models, routes, checkpoint, opts.ResolveVaultSecret, vw)
	if err != nil {
		return nil, err
	}
	if circuits != nil && checkpoint != nil {
		if err := circuits.LoadCheckpoints(ctx); err != nil {
			return nil, err
		}
	}

	routeAdapters := make(map[string]aurallm.LLM, len(routes))
	for name, route := range routes {
		fb := NewFallbackAdapter(name, route, models.Definitions, circuits, MapAdapterResolver(adapters)).WithLogger(logger).WithPrices(prices).WithVisionPolicy(vw.Policy).WithProviders(models.Providers)
		routeAdapters[name] = fb
	}

	timeout := time.Duration(models.RequestTimeout)
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	idleTimeout := time.Duration(models.StreamingIdleTimeout)
	if idleTimeout <= 0 {
		idleTimeout = defaultStreamingIdleTimeout
	}

	routeEntries := make(map[string]registryEntry, len(routeAdapters))
	defEntries := make(map[string]registryEntry, len(models.Definitions))
	modelEntries := make(map[string]registryEntry, len(models.Definitions))
	vaultLookup := opts.ResolveVaultSecret
	for _, role := range slices.Sorted(maps.Keys(models.Definitions)) {
		spec := models.Definitions[role]
		_, configured, err := newAdapterWithSecrets(logger, role, &spec, models.Providers, timeout, idleTimeout, vaultLookup, vw)
		if err != nil {
			return nil, err
		}
		if !configured {
			continue
		}
		if _, taken := modelEntries[spec.Model]; taken {
			return nil, newError(ErrorCodeProtocolInvalid, role, "", fmt.Sprintf("model %q is already registered", spec.Model))
		}
		definitionID := role
		caps := spec.Capabilities
		entry := registryEntry{
			build: func() (aurallm.LLM, error) {
				adapter, _, err := newAdapterWithSecrets(logger, definitionID, &spec, models.Providers, timeout, idleTimeout, vaultLookup, vw)
				return adapter, err
			},
			capabilities:    caps,
			hasCapabilities: caps.ContextTokens > 0 || caps.EgressZone != "",
			visionSupported: caps.Vision,
		}
		defEntries[definitionID] = entry
		modelEntries[spec.Model] = entry
	}
	for _, name := range slices.Sorted(maps.Keys(routeAdapters)) {
		if _, taken := modelEntries[name]; taken {
			return nil, newError(ErrorCodeProtocolInvalid, name, "", fmt.Sprintf("model %q is already registered", name))
		}
		caps, hasCaps := routeCapabilities(routes[name], models.Definitions)
		routeEntries[name] = registryEntry{
			shared:          routeAdapters[name],
			capabilities:    caps,
			hasCapabilities: hasCaps,
			visionSupported: routeSupportsVision(routes[name], models.Definitions),
		}
	}
	if err := prices.ReplaceDefinitionPrices(defPrices); err != nil {
		return nil, err
	}
	return &registrySnapshot{
		routes:      routeEntries,
		definitions: defEntries,
		models:      modelEntries,
		circuits:    circuits,
		haltGate:    opts.HaltGate,
	}, nil
}

func (r *Registry) snapshot() *registrySnapshot {
	if r == nil {
		return nil
	}
	return r.snap.Load()
}

func (r *Registry) Circuits() *CircuitManager {
	snap := r.snapshot()
	if snap == nil {
		return nil
	}
	return snap.circuits
}

func (r *Registry) LLM(ctx context.Context, name string) (aurallm.LLM, error) {
	snap := r.snapshot()
	if snap == nil {
		return nil, newError(ErrorCodeNotFound, name, "", fmt.Sprintf("model %q is not registered", name))
	}
	if snap.haltGate != nil {
		if err := halt.Check(ctx, snap.haltGate, principal.OwnerID); err != nil {
			return nil, err
		}
	}
	entry, ok := snap.lookup(name)
	if !ok {
		return nil, newError(ErrorCodeNotFound, name, "", fmt.Sprintf("model %q is not registered", name))
	}
	var out aurallm.LLM
	if entry.build == nil {
		out = entry.shared
	} else {
		var err error
		out, err = entry.build()
		if err != nil {
			return nil, err
		}
	}
	if snap.haltGate != nil && out != nil {
		return halt.WrapLLM(out, snap.haltGate, principal.OwnerID), nil
	}
	return out, nil
}

func (r *Registry) Capabilities(name string) (Capabilities, bool) {
	snap := r.snapshot()
	if snap == nil {
		return Capabilities{}, false
	}
	entry, ok := snap.lookup(name)
	if !ok || !entry.hasCapabilities {
		return Capabilities{}, false
	}
	return entry.capabilities, true
}

func (r *Registry) SupportsVision(name string) bool {
	snap := r.snapshot()
	if snap == nil {
		return false
	}
	entry, ok := snap.lookup(name)
	if !ok {
		return false
	}
	return entry.visionSupported
}

type Set map[string]aurallm.LLM

func (s Set) LLM(_ context.Context, name string) (aurallm.LLM, error) {
	llm, ok := s[name]
	if !ok {
		return nil, newError(ErrorCodeNotFound, name, "", fmt.Sprintf("model %q is not registered", name))
	}
	return llm, nil
}

func PriceFromCapabilities(modelDefinitionID string, caps *Capabilities) (*usage.Price, bool) {
	if caps == nil {
		return nil, false
	}
	isLocal := caps.EffectiveEgressZone() == EgressZoneLocal
	hasRates := caps.MicrosPerMillionInputTokens > 0 ||
		caps.MicrosPerMillionOutputTokens > 0 ||
		caps.MicrosPerMillionCacheTokens > 0 ||
		caps.MicrosPerMillionCacheWriteTokens > 0 ||
		caps.MicrosPerMillionReasoningTokens > 0 ||
		caps.MicrosPerImage > 0
	if !hasRates && !isLocal && !caps.Unmetered {
		return nil, false
	}
	source := "config"
	if !hasRates {
		if isLocal {
			source = "operator_local"
		} else {
			source = "operator_unmetered"
		}
	}
	return &usage.Price{
		ModelDefinitionID:                modelDefinitionID,
		Currency:                         "USD",
		MicrosPerMillionInputTokens:      caps.MicrosPerMillionInputTokens,
		MicrosPerMillionOutputTokens:     caps.MicrosPerMillionOutputTokens,
		MicrosPerMillionCacheTokens:      caps.MicrosPerMillionCacheTokens,
		MicrosPerMillionCacheWriteTokens: caps.MicrosPerMillionCacheWriteTokens,
		MicrosPerMillionReasoningTokens:  caps.MicrosPerMillionReasoningTokens,
		MicrosPerImage:                   caps.MicrosPerImage,
		EffectiveFrom:                    time.Unix(0, 0),
		MaxReservationRate:               100,
		Source:                           source,
	}, true
}

func isImageOnlyDefinition(models Config, def *Definition) bool {
	if def == nil || strings.TrimSpace(def.Model) == "" {
		return true
	}
	resolved, err := models.ResolveDefinition(def)
	if err == nil {
		return IsImageProtocol(resolved.Protocol)
	}
	return IsImageProtocol(def.Protocol)
}

func ResolveDefaultTarget(models Config, routes map[string]ModelRoute) (definitionID, targetName string, ok bool) {
	checkRole := func(role string) (string, string, bool) {
		role = strings.TrimSpace(role)
		if role == "" {
			return "", "", false
		}
		if r, exists := routes[role]; exists && len(r.Candidates) > 0 {
			for _, rawCandidate := range r.Candidates {
				candidate := strings.TrimSpace(rawCandidate)
				if candidate == "" {
					continue
				}
				if def, defExists := models.Definitions[candidate]; defExists {
					if isImageOnlyDefinition(models, &def) {
						continue
					}
					return candidate, role, true
				}
				if len(models.Definitions) == 0 {
					return candidate, role, true
				}
			}
		}
		if def, exists := models.Definitions[role]; exists && !isImageOnlyDefinition(models, &def) {
			return role, def.Model, true
		}
		return "", "", false
	}
	for _, candidate := range []string{models.Routing["agent"], "primary", "default", "auxiliary"} {
		if defID, target, found := checkRole(candidate); found {
			return defID, target, true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(routes)) {
		if defID, target, found := checkRole(name); found {
			return defID, target, true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(models.Definitions)) {
		if defID, target, found := checkRole(name); found {
			return defID, target, true
		}
	}
	return "", "", false
}

func ResolveRouteTarget(models Config, routes map[string]ModelRoute, route string) (definitionID, targetName string, err error) {
	trimmed := strings.TrimSpace(route)
	if trimmed != "" {
		if r, ok := routes[trimmed]; ok && len(r.Candidates) > 0 {
			candidate := strings.TrimSpace(r.Candidates[0])
			if candidate != "" {
				return candidate, trimmed, nil
			}
			return trimmed, trimmed, nil
		}
		if def, ok := models.Definitions[trimmed]; ok && !isImageOnlyDefinition(models, &def) {
			return trimmed, def.Model, nil
		}
		if mapped := strings.TrimSpace(models.Routing[trimmed]); mapped != "" {
			if r, ok := routes[mapped]; ok && len(r.Candidates) > 0 {
				candidate := strings.TrimSpace(r.Candidates[0])
				if candidate != "" {
					return candidate, mapped, nil
				}
				return mapped, mapped, nil
			}
			if def, ok := models.Definitions[mapped]; ok && !isImageOnlyDefinition(models, &def) {
				return mapped, def.Model, nil
			}
		}
		if len(models.Definitions) == 0 && len(routes) == 0 {
			return "", "", NoModelConfiguredError()
		}
		return "", "", fmt.Errorf("unknown model route %q", trimmed)
	}
	defID, target, ok := ResolveDefaultTarget(models, routes)
	if !ok {
		return "", "", NoModelConfiguredError()
	}
	return defID, target, nil
}

func RouteModelDefinition(models Config, routes map[string]ModelRoute, route string) (definitionID, modelName string, err error) {
	if r, ok := routes[route]; ok && len(r.Candidates) > 0 {
		candidate := strings.TrimSpace(r.Candidates[0])
		if def, ok := models.Definitions[candidate]; ok && def.Model != "" {
			return candidate, def.Model, nil
		}
		return route, route, nil
	}
	if route == "" {
		if defID, target, ok := ResolveDefaultTarget(models, routes); ok {
			if def, exists := models.Definitions[defID]; exists && def.Model != "" {
				return defID, def.Model, nil
			}
			return defID, target, nil
		}
		return "", "", errors.New("no default model is configured")
	}
	if def, ok := models.Definitions[route]; ok && def.Model != "" {
		return route, def.Model, nil
	}
	return "", "", fmt.Errorf("unknown model route %q", route)
}

func RouteModelName(models Config, routes map[string]ModelRoute, defaultModel string) (func(route string) (string, error), error) {
	if defaultModel == "" {
		_, target, ok := ResolveDefaultTarget(models, routes)
		if !ok {
			return nil, errors.New("model: no primary model is configured")
		}
		defaultModel = target
	}
	resolver := func(route string) (string, error) {
		if r, ok := routes[route]; ok && len(r.Candidates) > 0 {
			return route, nil
		}
		if route == "" {
			if defaultModel == "" {
				return "", errors.New("no default model is configured")
			}
			return defaultModel, nil
		}
		if definition, ok := models.Definitions[route]; ok && definition.Model != "" {
			return definition.Model, nil
		}
		if route == "primary" && defaultModel != "" {
			return defaultModel, nil
		}
		return "", fmt.Errorf("unknown model route %q", route)
	}
	return resolver, nil
}
