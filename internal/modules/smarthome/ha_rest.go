package smarthome

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	maxTLSCAFileBytes    = 256 << 10
	maxConfigRespBytes   = 256 << 10
	maxStatesRespBytes   = 4 << 20
	maxEntityRespBytes   = 256 << 10
	maxServiceReqBytes   = 32 << 10
	maxServiceRespBytes  = 512 << 10
	maxErrorBodyDrainCap = 16 << 10
	defaultWSPongTimeout = 10 * time.Second
)

type HomeAssistantBridgeConfig struct {
	Config   Config
	Resolver egress.Resolver
	Vault    *secret.Vault
	Logger   *slog.Logger
	Now      func() time.Time
}

type HomeAssistantBridge struct {
	endpoint       egress.ServiceEndpoint
	httpClient     *http.Client
	token          string
	requestTimeout time.Duration
	wsPingInterval time.Duration
	wsReconnectMax time.Duration
	wsPongTimeout  time.Duration
	logger         *slog.Logger
	now            func() time.Time

	areaMu   sync.RWMutex
	areas    map[string]string
	entAreas map[string]string
}

func NewHomeAssistantBridge(deps *HomeAssistantBridgeConfig) (*HomeAssistantBridge, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "bridge config must not be nil")
	}
	cfg := deps.Config
	endpoint, err := parseConfiguredEndpoint(cfg.BaseURL, cfg.AllowPrivateEndpoint)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid smarthome base_url", err)
	}
	token, err := resolveBearerToken(cfg.TokenRef)
	if err != nil {
		return nil, err
	}
	if deps.Vault != nil {
		deps.Vault.Set("smarthome_token", token)
	}

	var rootCAs *x509.CertPool
	if strings.TrimSpace(cfg.TLSCAFile) != "" {
		rootCAs, err = loadPinnedCertPool(cfg.TLSCAFile)
		if err != nil {
			return nil, err
		}
	}

	client, err := buildBridgeHTTPClient(endpoint, cfg.AllowPrivateEndpoint, deps.Resolver, rootCAs)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "build smarthome http client", err)
	}

	reqTimeout := time.Duration(cfg.RequestTimeout)
	if reqTimeout <= 0 {
		reqTimeout = 10 * time.Second
	}
	pingInterval := time.Duration(cfg.WSPingInterval)
	if pingInterval <= 0 {
		pingInterval = 30 * time.Second
	}
	reconnectMax := time.Duration(cfg.WSReconnectMax)
	if reconnectMax <= 0 {
		reconnectMax = 60 * time.Second
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &HomeAssistantBridge{
		endpoint:       endpoint,
		httpClient:     client,
		token:          token,
		requestTimeout: reqTimeout,
		wsPingInterval: pingInterval,
		wsReconnectMax: reconnectMax,
		wsPongTimeout:  defaultWSPongTimeout,
		logger:         logger,
		now:            nowFn,
		areas:          make(map[string]string),
		entAreas:       make(map[string]string),
	}, nil
}

func resolveBearerToken(ref secret.Ref) (string, error) {
	if ref.IsZero() {
		return "", errorf(ErrorCodeInvalidArgument, "smarthome token_ref must be configured")
	}
	raw, err := ref.Reference().Resolve()
	if err != nil {
		return "", wrapError(ErrorCodeAuthFailed, "resolve smarthome token", err)
	}
	token := strings.TrimRight(raw, "\r\n")
	if token == "" {
		return "", errorf(ErrorCodeAuthFailed, "smarthome token must not be empty")
	}
	for _, r := range token {
		if r < 0x20 || r == 0x7f {
			return "", errorf(ErrorCodeAuthFailed, "smarthome token contains invalid control characters")
		}
	}
	return token, nil
}

func loadPinnedCertPool(caFile string) (*x509.CertPool, error) {
	cleaned := filepath.Clean(strings.TrimSpace(caFile))
	if !filepath.IsAbs(cleaned) {
		return nil, errorf(ErrorCodeInvalidArgument, "tls_ca_file must be an absolute path")
	}
	root, err := os.OpenRoot(filepath.Dir(cleaned))
	if err != nil {
		return nil, errorf(ErrorCodeInvalidArgument, "open tls_ca_file directory for %q", filepath.Base(cleaned))
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(filepath.Base(cleaned))
	if err != nil {
		return nil, errorf(ErrorCodeInvalidArgument, "open tls_ca_file %q", filepath.Base(cleaned))
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errorf(ErrorCodeInvalidArgument, "tls_ca_file %q must be a regular file", filepath.Base(cleaned))
	}
	data, err := io.ReadAll(io.LimitReader(f, maxTLSCAFileBytes+1))
	if err != nil {
		return nil, errorf(ErrorCodeInvalidArgument, "read tls_ca_file %q", filepath.Base(cleaned))
	}
	if len(data) > maxTLSCAFileBytes {
		return nil, errorf(ErrorCodeInvalidArgument, "tls_ca_file %q exceeds maximum size", filepath.Base(cleaned))
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(data) {
		return nil, errorf(ErrorCodeInvalidArgument, "tls_ca_file %q contains no valid PEM certificates", filepath.Base(cleaned))
	}
	return pool, nil
}

func buildBridgeHTTPClient(endpoint egress.ServiceEndpoint, allowPrivate bool, resolver egress.Resolver, rootCAs *x509.CertPool) (*http.Client, error) {
	if allowPrivate {
		return egress.NewPrivateServiceClientWithTLS(endpoint, resolver, rootCAs)
	}
	if endpoint.Loopback {
		if endpoint.Scheme == "https" {
			return egress.NewPrivateServiceClientWithTLS(endpoint, resolver, rootCAs)
		}
		client, err := egress.NewLoopbackClient(endpoint.Authority())
		if err != nil {
			return nil, err
		}
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		return client, nil
	}
	if rootCAs != nil {
		return egress.NewAPIClientWithTLS(resolver, rootCAs), nil
	}
	client := egress.NewAPIClient(resolver)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client, nil
}

func (b *HomeAssistantBridge) EndpointURL(suffix string) string {
	base := strings.TrimRight(b.endpoint.URL(), "/")
	return base + suffix
}

func (b *HomeAssistantBridge) Probe(ctx context.Context) (BridgeInfo, error) {
	if b == nil {
		return BridgeInfo{}, errorf(ErrorCodeUnavailable, "smarthome bridge is unavailable")
	}
	reqCtx, cancel := context.WithTimeout(ctx, b.requestTimeout)
	defer cancel()

	body, status, err := b.doJSON(reqCtx, http.MethodGet, "/api/config", nil, maxConfigRespBytes)
	if err != nil {
		return BridgeInfo{}, classifyReadError(status, err)
	}
	var raw struct {
		Version    string         `json:"version"`
		Timezone   string         `json:"time_zone"`
		UnitSystem map[string]any `json:"unit_system"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return BridgeInfo{}, wrapError(ErrorCodeUnavailable, "decode home assistant config response", err)
	}
	unitSys := ""
	if tempUnit, ok := raw.UnitSystem["temperature"].(string); ok {
		unitSys = SanitizeUntrustedText(tempUnit, 32)
	}
	return BridgeInfo{
		Version:    SanitizeUntrustedText(raw.Version, 64),
		UnitSystem: unitSys,
		Timezone:   SanitizeUntrustedText(raw.Timezone, 64),
	}, nil
}

func (b *HomeAssistantBridge) ListEntities(ctx context.Context) ([]EntitySnapshot, error) {
	if b == nil {
		return nil, errorf(ErrorCodeUnavailable, "smarthome bridge is unavailable")
	}
	reqCtx, cancel := context.WithTimeout(ctx, b.requestTimeout)
	defer cancel()

	body, status, err := b.doJSON(reqCtx, http.MethodGet, "/api/states", nil, maxStatesRespBytes)
	if err != nil {
		return nil, classifyReadError(status, err)
	}
	var rawStates []haStateObject
	if err := json.Unmarshal(body, &rawStates); err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "decode home assistant states response", err)
	}
	out := make([]EntitySnapshot, 0, len(rawStates))
	for i := range rawStates {
		snap, ok := b.decodeStateObject(&rawStates[i])
		if !ok {
			continue
		}
		out = append(out, snap)
	}
	return out, nil
}

func (b *HomeAssistantBridge) GetEntityState(ctx context.Context, entityID string) (EntitySnapshot, error) {
	if b == nil {
		return EntitySnapshot{}, errorf(ErrorCodeUnavailable, "smarthome bridge is unavailable")
	}
	if !IsValidEntityID(entityID) {
		return EntitySnapshot{}, errorf(ErrorCodeInvalidArgument, "invalid entity id %q", entityID)
	}
	reqCtx, cancel := context.WithTimeout(ctx, b.requestTimeout)
	defer cancel()

	body, status, err := b.doJSON(reqCtx, http.MethodGet, "/api/states/"+entityID, nil, maxEntityRespBytes)
	if err != nil {
		return EntitySnapshot{}, classifyReadError(status, err)
	}
	var raw haStateObject
	if err := json.Unmarshal(body, &raw); err != nil {
		return EntitySnapshot{}, wrapError(ErrorCodeUnavailable, "decode home assistant entity state", err)
	}
	snap, ok := b.decodeStateObject(&raw)
	if !ok {
		return EntitySnapshot{}, errorf(ErrorCodeUnavailable, "invalid home assistant entity state response")
	}
	return snap, nil
}

func (b *HomeAssistantBridge) CallService(ctx context.Context, call *ServiceCall) ([]EntitySnapshot, error) {
	if b == nil {
		return nil, operation.NotPerformed(ErrorCodeUnavailable, errorf(ErrorCodeUnavailable, "smarthome bridge is unavailable"))
	}
	if call == nil {
		return nil, operation.NotPerformed(ErrorCodeInvalidArgument, errorf(ErrorCodeInvalidArgument, "service call must not be nil"))
	}
	dom := strings.ToLower(strings.TrimSpace(call.Domain))
	svc := strings.ToLower(strings.TrimSpace(call.Service))
	if !IsValidDomain(dom) || !IsValidService(svc) || !IsValidEntityID(call.EntityID) {
		return nil, operation.NotPerformed(ErrorCodeInvalidArgument, errorf(ErrorCodeInvalidArgument, "invalid service call target"))
	}

	payload := make(map[string]any, len(call.Data)+1)
	for k, v := range call.Data {
		payload[k] = v
	}
	payload["entity_id"] = call.EntityID
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, operation.NotPerformed(ErrorCodeInvalidArgument, wrapError(ErrorCodeInvalidArgument, "marshal service call payload", err))
	}
	if len(encoded) > maxServiceReqBytes {
		return nil, operation.NotPerformed(ErrorCodeInvalidArgument, errorf(ErrorCodeInvalidArgument, "service call payload exceeds maximum size"))
	}

	reqCtx, cancel := context.WithTimeout(ctx, b.requestTimeout)
	defer cancel()

	body, status, err := b.doJSON(reqCtx, http.MethodPost, "/api/services/"+dom+"/"+svc, encoded, maxServiceRespBytes)
	if err != nil {
		return nil, classifyServiceError(status, err)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, nil
	}
	var rawStates []haStateObject
	if err := json.Unmarshal(body, &rawStates); err != nil {
		return nil, nil
	}
	out := make([]EntitySnapshot, 0, len(rawStates))
	for i := range rawStates {
		snap, ok := b.decodeStateObject(&rawStates[i])
		if !ok {
			continue
		}
		out = append(out, snap)
	}
	return out, nil
}

func (b *HomeAssistantBridge) doJSON(ctx context.Context, method, path string, reqBody []byte, maxRespBytes int64) (body []byte, status int, err error) {
	var bodyReader io.Reader = http.NoBody
	if len(reqBody) > 0 {
		bodyReader = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.EndpointURL(path), bodyReader)
	if err != nil {
		return nil, 0, errorf(ErrorCodeInvalidArgument, "construct home assistant request")
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Accept", "application/json")
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return nil, 0, sanitizeTransportError(err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyDrainCap))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, resp.StatusCode, errorf(ErrorCodePreEffectRefused, "home assistant redirect refused")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, resp.StatusCode, fmt.Errorf("home assistant returned status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxRespBytes+1))
	if err != nil {
		return nil, resp.StatusCode, sanitizeTransportError(err)
	}
	if int64(len(data)) > maxRespBytes {
		return nil, resp.StatusCode, errorf(ErrorCodeUnavailable, "home assistant response exceeded size limit")
	}
	return data, resp.StatusCode, nil
}

func sanitizeTransportError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	return errorf(ErrorCodeBridgeOffline, "home assistant transport request failed")
}

func classifyReadError(status int, err error) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errorf(ErrorCodeAuthFailed, "home assistant authentication failed (status %d)", status)
	case http.StatusNotFound:
		return errorf(ErrorCodeNotFound, "home assistant entity not found")
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return errorf(ErrorCodeInvalidArgument, "home assistant rejected request (status %d)", status)
	default:
		if status >= 300 && status < 400 {
			return errorf(ErrorCodePreEffectRefused, "home assistant redirect refused")
		}
		return wrapError(ErrorCodeBridgeOffline, "home assistant read failed", err)
	}
}

func classifyServiceError(status int, err error) error {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return operation.NotPerformed(ErrorCodeAuthFailed, errorf(ErrorCodeAuthFailed, "home assistant authentication failed (status %d)", status))
	case http.StatusNotFound:
		return operation.NotPerformed(ErrorCodeNotFound, errorf(ErrorCodeNotFound, "home assistant target not found"))
	case http.StatusBadRequest, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
		return operation.NotPerformed(ErrorCodePreEffectRefused, errorf(ErrorCodePreEffectRefused, "home assistant rejected service call (status %d)", status))
	default:
		if status >= 300 && status < 400 {
			return operation.NotPerformed(ErrorCodePreEffectRefused, errorf(ErrorCodePreEffectRefused, "home assistant redirect refused"))
		}
		return wrapError(ErrorCodeAmbiguousEffect, "home assistant service call outcome ambiguous", err)
	}
}

type haStateObject struct {
	EntityID    string         `json:"entity_id"`
	State       string         `json:"state"`
	Attributes  map[string]any `json:"attributes"`
	LastChanged string         `json:"last_changed"`
	LastUpdated string         `json:"last_updated"`
}

func (b *HomeAssistantBridge) decodeStateObject(raw *haStateObject) (EntitySnapshot, bool) {
	if raw == nil || !IsValidEntityID(raw.EntityID) {
		return EntitySnapshot{}, false
	}
	dom := entityDomain(raw.EntityID)
	cleanedAttrs, _ := SanitizeAttributesJSON(raw.Attributes)
	deviceClass, _ := cleanedAttrs["device_class"].(string)
	friendlyName, _ := cleanedAttrs["friendly_name"].(string)
	if friendlyName == "" {
		friendlyName = raw.EntityID
	}
	lastChanged, _ := time.Parse(time.RFC3339Nano, raw.LastChanged)
	lastUpdated, _ := time.Parse(time.RFC3339Nano, raw.LastUpdated)
	areaID, areaName := b.lookupArea(raw.EntityID)

	return EntitySnapshot{
		EntityID:      raw.EntityID,
		Domain:        dom,
		DeviceClass:   SanitizeUntrustedText(deviceClass, 64),
		AreaID:        areaID,
		AreaName:      areaName,
		FriendlyName:  SanitizeUntrustedText(friendlyName, maxFriendlyNameRunes),
		State:         SanitizeUntrustedText(raw.State, maxStateRunes),
		Attributes:    cleanedAttrs,
		LastChangedAt: lastChanged.UTC(),
		LastUpdatedAt: lastUpdated.UTC(),
	}, true
}

func (b *HomeAssistantBridge) updateAreaRegistry(areas, entAreas map[string]string) {
	b.areaMu.Lock()
	defer b.areaMu.Unlock()
	b.areas = areas
	b.entAreas = entAreas
}

func (b *HomeAssistantBridge) lookupArea(entityID string) (areaID, areaName string) {
	b.areaMu.RLock()
	defer b.areaMu.RUnlock()
	areaID = b.entAreas[entityID]
	if areaID != "" {
		areaName = b.areas[areaID]
	}
	return areaID, areaName
}
