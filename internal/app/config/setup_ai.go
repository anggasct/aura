package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	aiLocalTimeout          = 3 * time.Second
	aiLocalShowConcurrency  = 8
	aiCheckOnlineTimeout    = 30 * time.Second
	aiCheckLocalTimeout     = 180 * time.Second
	aiCheckRateLimitPerMin  = 10
	aiCheckCacheTTL         = 30 * time.Minute
	aiCheckCacheMaxEntries  = 64
	aiCheckReplyMaxRunes    = 500
	aiCheckSessionID        = "setup-check"
	ollamaDefaultHost       = "http://127.0.0.1:11434"
	ollamaMinContextNeeded  = 16384
	ollamaRecommendedCtxMin = 32768
	ollamaGiveMoreRoomMax   = 32768
	ollamaFallbackContext   = 4096
)

const (
	aiProblemKeyRejected       = "key_rejected"
	aiProblemNoCredit          = "no_credit"
	aiProblemBusy              = "busy"
	aiProblemUnreachable       = "unreachable"
	aiProblemBadAddress        = "bad_address"
	aiProblemAddressNotAllowed = "address_not_allowed"
	aiProblemLocalNotRunning   = "local_not_running"
	aiProblemLocalNoModel      = "local_no_model"
	aiProblemChooseModel       = "choose_model"
	aiProblemModelMissing      = "model_missing"
	aiProblemNoTools           = "no_tools"
	aiProblemLittleRoom        = "little_room"
	aiProblemNoAnswer          = "no_answer"
	aiProblemProviderError     = "provider_error"
)

type aiCheckCacheKey struct {
	deviceID  string
	provider  string
	protocol  string
	baseURL   string
	modelID   string
	apiKeySHA string
}

type aiCheckCacheEntry struct {
	expiresAt       time.Time
	inputBaseURL    string
	resolvedBaseURL string
	provider        string
	protocol        string
	modelID         string
	slug            string
	providerPreset  *model.ProviderPreset
	definition      model.Definition
	priceKnown      bool
	local           bool
	isLocalLiteral  bool
}

type aiCheckCoordinator struct {
	clock      func() time.Time
	running    atomic.Bool
	rateMu     sync.Mutex
	rateEvents map[string][]time.Time
	cacheMu    sync.Mutex
	passed     map[aiCheckCacheKey]*aiCheckCacheEntry
}

func newAICheckCoordinator(clock func() time.Time) *aiCheckCoordinator {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &aiCheckCoordinator{
		clock:      clock,
		rateEvents: make(map[string][]time.Time),
		passed:     make(map[aiCheckCacheKey]*aiCheckCacheEntry),
	}
}

func (c *aiCheckCoordinator) allowRate(deviceID string) bool {
	now := c.clock().UTC()
	cutoff := now.Add(-time.Minute)
	c.rateMu.Lock()
	defer c.rateMu.Unlock()
	if len(c.rateEvents) > 256 {
		for k, times := range c.rateEvents {
			pruned := pruneTimestamps(times, cutoff)
			if len(pruned) == 0 {
				delete(c.rateEvents, k)
			} else {
				c.rateEvents[k] = pruned
			}
		}
	}
	pruned := pruneTimestamps(c.rateEvents[deviceID], cutoff)
	if len(pruned) >= aiCheckRateLimitPerMin {
		c.rateEvents[deviceID] = pruned
		return false
	}
	c.rateEvents[deviceID] = append(pruned, now)
	return true
}

func pruneTimestamps(items []time.Time, cutoff time.Time) []time.Time {
	out := items[:0]
	for _, ts := range items {
		if ts.After(cutoff) {
			out = append(out, ts)
		}
	}
	return out
}

func (c *aiCheckCoordinator) putPassed(key *aiCheckCacheKey, entry *aiCheckCacheEntry) {
	now := c.clock().UTC()
	stored := *entry
	stored.expiresAt = now.Add(aiCheckCacheTTL)
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	for k, v := range c.passed {
		if !now.Before(v.expiresAt) {
			delete(c.passed, k)
		}
	}
	if len(c.passed) >= aiCheckCacheMaxEntries {
		var oldestKey aiCheckCacheKey
		var oldestTime time.Time
		first := true
		for k, v := range c.passed {
			if first || v.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.expiresAt
				first = false
			}
		}
		if !first {
			delete(c.passed, oldestKey)
		}
	}
	c.passed[*key] = &stored
}

func (c *aiCheckCoordinator) lookupPassed(deviceID, provider, protocol, baseURL, modelID, apiKeySHA string) (aiCheckCacheKey, *aiCheckCacheEntry, bool) {
	now := c.clock().UTC()
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	for k, v := range c.passed {
		if !now.Before(v.expiresAt) {
			delete(c.passed, k)
			continue
		}
		if k.deviceID != deviceID || k.provider != provider || k.protocol != protocol || k.modelID != modelID || k.apiKeySHA != apiKeySHA {
			continue
		}
		if k.baseURL == baseURL || v.inputBaseURL == baseURL || v.resolvedBaseURL == baseURL {
			cp := *v
			return k, &cp, true
		}
	}
	return aiCheckCacheKey{}, nil, false
}

func (c *aiCheckCoordinator) deletePassed(key *aiCheckCacheKey) {
	c.cacheMu.Lock()
	delete(c.passed, *key)
	c.cacheMu.Unlock()
}

func (s *ControlService) SetupProgress(ctx context.Context) (*appchannel.SetupProgressResponse, error) {
	s.mu.Lock()
	eff, _, err := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	_, _, hasModel := model.ResolveDefaultTarget(eff.Config.Models, eff.Config.ModelRoutes)
	approvalMode := strings.TrimSpace(string(eff.Config.Security.ApprovalMode))
	if approvalMode == "" {
		approvalMode = "auto_safe"
	}
	configFile := ""
	if eff.ConfigMode == ConfigModeGitOpsLocked {
		configFile = eff.BaseConfigPath
		if strings.TrimSpace(configFile) == "" {
			configFile = "config.yaml"
		}
	}
	locked := setupLockedEnvFields(eff)
	ownerName := ""
	timeZone := ""
	if eff.Config.Owner != nil {
		ownerName = eff.Config.Owner.Name
		timeZone = eff.Config.Owner.Timezone
	}
	return &appchannel.SetupProgressResponse{
		NeedsAI:      !hasModel,
		OwnerName:    ownerName,
		TimeZone:     timeZone,
		ApprovalMode: approvalMode,
		ConfigFile:   configFile,
		Locked:       locked,
	}, nil
}

func setupLockedEnvFields(eff *EffectiveConfig) []string {
	if eff == nil || len(eff.EnvPaths) == 0 {
		return []string{}
	}
	watched := map[string]bool{
		"owner.name":                true,
		"owner.timezone":            true,
		"usage.daily_budget_micros": true,
		"security.approval_mode":    true,
	}
	out := make([]string, 0, len(eff.EnvPaths))
	for p := range eff.EnvPaths {
		if watched[p] || strings.HasPrefix(p, "models.") || strings.HasPrefix(p, "model_routes.") {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

func hasEnvLockedModelField(eff *EffectiveConfig) bool {
	if eff == nil {
		return false
	}
	for p := range eff.EnvPaths {
		if strings.HasPrefix(p, "models.") || strings.HasPrefix(p, "model_routes.") {
			return true
		}
	}
	return false
}

func resolveLocalOllamaOrigin() string {
	raw := strings.TrimSpace(os.Getenv("OLLAMA_HOST"))
	if raw == "" {
		return ollamaDefaultHost
	}
	candidate := raw
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ollamaDefaultHost
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ollamaDefaultHost
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" {
		host = "127.0.0.1"
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" {
		return ollamaDefaultHost
	}
	addr = addr.Unmap()
	if !addr.IsLoopback() {
		return ollamaDefaultHost
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "11434"
		}
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 || strconv.Itoa(portNum) != port {
		return ollamaDefaultHost
	}
	return u.Scheme + "://" + net.JoinHostPort(addr.String(), port)
}

type ollamaTagEntry struct {
	id         string
	sizeBytes  int64
	modifiedAt time.Time
	contextLen int
}

type ollamaShowInfo struct {
	hasCapabilities bool
	tools           bool
	vision          bool
	contextMax      int
	numCtx          int
}

func (s *ControlService) AILocal(ctx context.Context) (*appchannel.AILocalResponse, error) {
	probeCtx, cancel := context.WithTimeout(ctx, aiLocalTimeout)
	defer cancel()

	origin := resolveLocalOllamaOrigin()
	ep, err := egress.ParseAICheckEndpoint(origin)
	if err != nil {
		return s.aiLocalNotRunning(), nil
	}
	client, err := s.buildAICheckHTTPClient(ep, true)
	if err != nil {
		return s.aiLocalNotRunning(), nil
	}

	tags, ok := fetchOllamaTags(probeCtx, client, origin)
	if !ok {
		return s.aiLocalNotRunning(), nil
	}
	if len(tags) == 0 {
		return &appchannel.AILocalResponse{
			State:       "running",
			Recommended: "",
			Models:      []appchannel.AILocalModel{},
		}, nil
	}

	resp, _ := buildOllamaLocalResponse(probeCtx, client, origin, tags)
	return resp, nil
}

func buildOllamaLocalResponse(
	ctx context.Context,
	client *http.Client,
	origin string,
	tags []ollamaTagEntry,
) (resp *appchannel.AILocalResponse, showCache map[string]*ollamaShowInfo) {
	showResults := make([]*ollamaShowInfo, len(tags))
	g, gCtx := errgroup.WithContext(ctx)
	g.SetLimit(aiLocalShowConcurrency)
	for i := range tags {
		idx := i
		modelID := tags[idx].id
		g.Go(func() error {
			info, showOK := fetchOllamaShow(gCtx, client, origin, modelID)
			if showOK {
				showResults[idx] = info
			}
			return nil
		})
	}
	_ = g.Wait()

	showCache = make(map[string]*ollamaShowInfo, len(tags))
	models := make([]appchannel.AILocalModel, 0, len(tags))
	type rankedModel struct {
		item       appchannel.AILocalModel
		modifiedAt time.Time
	}
	ranked := make([]rankedModel, 0, len(tags))
	for i := range tags {
		tag := &tags[i]
		info := showResults[i]
		if info != nil {
			showCache[tag.id] = info
		}
		var tools, vision bool
		ctxMax := tag.contextLen
		if info != nil && info.hasCapabilities {
			tools = info.tools
			vision = info.vision
		} else {
			tools = isToolsOllamaModel(strings.ToLower(tag.id))
			vision = isVisionOllamaModel(strings.ToLower(tag.id))
		}
		if info != nil && info.contextMax > 0 {
			ctxMax = info.contextMax
		}
		item := appchannel.AILocalModel{
			ID:         tag.id,
			SizeBytes:  tag.sizeBytes,
			Tools:      tools,
			Vision:     vision,
			ContextMax: ctxMax,
		}
		models = append(models, item)
		ranked = append(ranked, rankedModel{item: item, modifiedAt: tag.modifiedAt})
	}

	slices.SortFunc(ranked, func(a, b rankedModel) int {
		if !a.modifiedAt.Equal(b.modifiedAt) {
			if a.modifiedAt.After(b.modifiedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.item.ID, b.item.ID)
	})

	recommended := ""
	for i := range ranked {
		if ranked[i].item.Tools && ranked[i].item.ContextMax >= ollamaRecommendedCtxMin {
			recommended = ranked[i].item.ID
			break
		}
	}
	if recommended == "" {
		for i := range ranked {
			if ranked[i].item.Tools {
				recommended = ranked[i].item.ID
				break
			}
		}
	}

	return &appchannel.AILocalResponse{
		State:       "running",
		Recommended: recommended,
		Models:      models,
	}, showCache
}

func (s *ControlService) aiLocalNotRunning() *appchannel.AILocalResponse {
	state := "absent"
	if s.ollamaLookPath != nil {
		if _, err := s.ollamaLookPath("ollama"); err == nil {
			state = "installed"
		}
	}
	return &appchannel.AILocalResponse{
		State:       state,
		Recommended: "",
		Models:      []appchannel.AILocalModel{},
	}
}

func fetchOllamaTags(ctx context.Context, client *http.Client, origin string) ([]ollamaTagEntry, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, model.EndpointURL(origin, "/api/tags"), http.NoBody)
	if err != nil {
		return nil, false
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoverResponseBytes+1))
	if err != nil || len(raw) > maxDiscoverResponseBytes {
		return nil, false
	}
	var payload struct {
		Models []struct {
			Name          string `json:"name"`
			Model         string `json:"model"`
			Size          int64  `json:"size"`
			ModifiedAt    string `json:"modified_at"`
			ContextLength int    `json:"context_length"`
			RemoteHost    string `json:"remote_host"`
			RemoteModel   string `json:"remote_model"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil || payload.Models == nil {
		return nil, false
	}
	out := make([]ollamaTagEntry, 0, len(payload.Models))
	for i := range payload.Models {
		entry := &payload.Models[i]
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
		var modAt time.Time
		if ts := strings.TrimSpace(entry.ModifiedAt); ts != "" {
			if parsed, pErr := time.Parse(time.RFC3339Nano, ts); pErr == nil {
				modAt = parsed
			} else if parsed, pErr := time.Parse(time.RFC3339, ts); pErr == nil {
				modAt = parsed
			}
		}
		out = append(out, ollamaTagEntry{
			id:         id,
			sizeBytes:  entry.Size,
			modifiedAt: modAt,
			contextLen: entry.ContextLength,
		})
	}
	return out, true
}

func fetchOllamaShow(ctx context.Context, client *http.Client, origin, modelID string) (*ollamaShowInfo, bool) {
	bodyBytes, err := json.Marshal(map[string]string{
		"model": modelID,
		"name":  modelID,
	})
	if err != nil {
		return nil, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(origin, "/api/show"), bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, false
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoverResponseBytes+1))
	if err != nil || len(raw) > maxDiscoverResponseBytes {
		return nil, false
	}
	var payload struct {
		Capabilities *[]string      `json:"capabilities"`
		ModelInfo    map[string]any `json:"model_info"`
		Parameters   string         `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false
	}
	info := &ollamaShowInfo{
		numCtx: parseOllamaNumCtx(payload.Parameters),
	}
	if payload.Capabilities != nil {
		info.hasCapabilities = true
		for _, capName := range *payload.Capabilities {
			switch strings.ToLower(strings.TrimSpace(capName)) {
			case "tools":
				info.tools = true
			case "vision":
				info.vision = true
			}
		}
	}
	for k, v := range payload.ModelInfo {
		if strings.HasSuffix(strings.ToLower(k), ".context_length") {
			if n := parseJSONInt(v); n > info.contextMax {
				info.contextMax = n
			}
		}
	}
	return info, true
}

func parseJSONInt(v any) int {
	switch x := v.(type) {
	case float64:
		if x > 0 {
			return int(x)
		}
	case int64:
		if x > 0 {
			return int(x)
		}
	case int:
		if x > 0 {
			return x
		}
	case json.Number:
		if n, err := x.Int64(); err == nil && n > 0 {
			return int(n)
		}
	}
	return 0
}

func parseOllamaNumCtx(parameters string) int {
	for line := range strings.SplitSeq(parameters, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "num_ctx") {
			if n, err := strconv.Atoi(fields[1]); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

func fetchOllamaPSContext(ctx context.Context, client *http.Client, origin, modelID string) int {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, model.EndpointURL(origin, "/api/ps"), http.NoBody)
	if err != nil {
		return 0
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoverResponseBytes+1))
	if err != nil || len(raw) > maxDiscoverResponseBytes {
		return 0
	}
	var payload struct {
		Models []struct {
			Name          string `json:"name"`
			Model         string `json:"model"`
			ContextLength int    `json:"context_length"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return 0
	}
	for i := range payload.Models {
		entry := &payload.Models[i]
		if ollamaModelMatches(entry.Name, modelID) || ollamaModelMatches(entry.Model, modelID) {
			if entry.ContextLength > 0 {
				return entry.ContextLength
			}
		}
	}
	return 0
}

func ollamaModelMatches(candidate, target string) bool {
	c := strings.TrimSpace(candidate)
	t := strings.TrimSpace(target)
	if c == "" || t == "" {
		return false
	}
	if strings.EqualFold(c, t) {
		return true
	}
	if !strings.Contains(t, ":") && strings.EqualFold(c, t+":latest") {
		return true
	}
	if !strings.Contains(c, ":") && strings.EqualFold(c+":latest", t) {
		return true
	}
	return false
}

func isToolsOllamaModel(idLower string) bool {
	for _, token := range []string{"qwen2.5", "qwen3", "llama3.1", "llama3.2", "llama3.3", "mistral", "mixtral", "command-r", "firefunction", "deepseek-r1", "granite", "phi4", "gemma3"} {
		if strings.Contains(idLower, token) {
			return true
		}
	}
	return false
}

func sanitizeOllamaCopyName(baseModel string) string {
	var b strings.Builder
	b.WriteString("aura-")
	for _, r := range strings.TrimSpace(baseModel) {
		if r == '/' || r == ':' {
			b.WriteByte('-')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func createOllamaMoreRoomCopy(ctx context.Context, client *http.Client, origin, copyName, fromModel string, numCtx int) error {
	payload, err := json.Marshal(map[string]any{
		"model":  copyName,
		"name":   copyName,
		"from":   fromModel,
		"stream": false,
		"parameters": map[string]any{
			"num_ctx": numCtx,
		},
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, model.EndpointURL(origin, "/api/create"), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("ollama create failed: http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}

func isAllowedSetupProvider(provider string) bool {
	switch provider {
	case "ollama", "openai", "anthropic", "gemini", "openrouter", "opencode-go", "custom":
		return true
	default:
		return false
	}
}

func isAllowedChatProtocol(protocol string) bool {
	switch protocol {
	case model.ProtocolOpenAIChatCompat,
		model.ProtocolOpenAIResponses,
		model.ProtocolAnthropicMessages,
		model.ProtocolGeminiNative:
		return true
	default:
		return false
	}
}

func setupVaultSecretName(provider string) string {
	switch provider {
	case "custom":
		return "custom_provider_api_key"
	case "ollama":
		return ""
	default:
		return provider + "_api_key"
	}
}

func setupDefinitionSlug(provider, modelID string) string {
	raw := strings.ToLower(strings.TrimSpace(provider) + "_" + strings.TrimSpace(modelID))
	var b strings.Builder
	prevUnderscore := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
			continue
		}
		if !prevUnderscore && b.Len() > 0 {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	slug := strings.TrimRight(b.String(), "_")
	if slug == "" || slug[0] < 'a' || slug[0] > 'z' {
		slug = "m_" + slug
	}
	return slug
}

type setupDefInput struct {
	provider        string
	protocol        string
	baseURL         string
	modelID         string
	sessionBehavior string
	headers         map[string]string
	hasAPIKey       bool
	isLocalLiteral  bool
	isPlainHTTP     bool
	isRFC1918       bool
	contextTokens   int
	vision          bool
	reasoning       bool
	pricing         *appchannel.DiscoveredModelPricing
}

type builtSetupDefinition struct {
	slug           string
	providerPreset *model.ProviderPreset
	definition     model.Definition
	priceKnown     bool
	local          bool
	vaultName      string
}

func buildSetupModelDefinition(in *setupDefInput) builtSetupDefinition {
	slug := setupDefinitionSlug(in.provider, in.modelID)
	vaultName := ""
	var apiKeyRef secret.Ref
	if in.hasAPIKey {
		vaultName = setupVaultSecretName(in.provider)
		if vaultName == "" {
			vaultName = "custom_provider_api_key"
		}
		parsed, err := secret.ParseRef("vault://" + vaultName)
		if err == nil {
			apiKeyRef = parsed
		}
	}

	idLower := strings.ToLower(strings.TrimSpace(in.modelID))
	ctxTokens := in.contextTokens
	if ctxTokens <= 0 {
		switch {
		case in.provider == "ollama":
			ctxTokens = ollamaFallbackContext
		case in.protocol == model.ProtocolAnthropicMessages:
			ctxTokens = anthropicContextTokens
		default:
			ctxTokens = defaultContextTokens
		}
	}

	tokenizer := inferOpenAITokenizer(idLower)
	switch {
	case in.provider == "ollama":
		tokenizer = "heuristic"
	case in.protocol == model.ProtocolAnthropicMessages:
		tokenizer = "cl100k_base"
	case in.protocol == model.ProtocolGeminiNative:
		tokenizer = "heuristic"
	}

	caps := model.Capabilities{
		Streaming:        true,
		Tools:            true,
		StructuredOutput: true,
		UsageReporting:   true,
		Vision:           in.vision,
		Reasoning:        in.reasoning,
		ContextTokens:    ctxTokens,
		Tokenizer:        tokenizer,
	}

	priceKnown := false
	local := in.provider == "ollama" || in.isLocalLiteral
	if local {
		caps.EgressZone = model.EgressZoneLocal
		if in.isRFC1918 && in.isPlainHTTP {
			caps.AllowLANLocalHTTP = true
		}
	} else {
		caps.EgressZone = model.EgressZoneCloud
		var pricing *appchannel.DiscoveredModelPricing
		if in.pricing != nil {
			pricing = in.pricing
		} else {
			catalogProvider := model.CatalogProviderForTarget(in.provider, in.protocol, in.baseURL)
			if cp, ok := model.LookupCatalogPrice(catalogProvider, in.modelID); ok {
				pricing = &appchannel.DiscoveredModelPricing{
					MicrosPerMillionInputTokens:      cp.MicrosPerMillionInputTokens,
					MicrosPerMillionOutputTokens:     cp.MicrosPerMillionOutputTokens,
					MicrosPerMillionCacheTokens:      cp.MicrosPerMillionCacheTokens,
					MicrosPerMillionCacheWriteTokens: cp.MicrosPerMillionCacheWriteTokens,
					MicrosPerMillionReasoningTokens:  cp.MicrosPerMillionReasoningTokens,
				}
			}
		}
		if pricing != nil {
			caps.MicrosPerMillionInputTokens = pricing.MicrosPerMillionInputTokens
			caps.MicrosPerMillionOutputTokens = pricing.MicrosPerMillionOutputTokens
			caps.MicrosPerMillionCacheTokens = pricing.MicrosPerMillionCacheTokens
			caps.MicrosPerMillionCacheWriteTokens = pricing.MicrosPerMillionCacheWriteTokens
			caps.MicrosPerMillionReasoningTokens = pricing.MicrosPerMillionReasoningTokens
			priceKnown = true
		} else {
			caps.Unmetered = true
		}
	}

	if local {
		def := model.Definition{
			Protocol:     in.protocol,
			Model:        in.modelID,
			BaseURL:      in.baseURL,
			APIKeyRef:    apiKeyRef,
			Capabilities: caps,
		}
		return builtSetupDefinition{
			slug:       slug,
			definition: def,
			priceKnown: false,
			local:      true,
			vaultName:  vaultName,
		}
	}

	sessionBehavior := in.sessionBehavior
	if sessionBehavior == "" {
		sessionBehavior = model.ProviderSessionNone
	}
	preset := &model.ProviderPreset{
		Protocol:        in.protocol,
		BaseURL:         in.baseURL,
		AuthScheme:      model.ProviderAuthBearer,
		APIKeyRef:       apiKeyRef,
		Headers:         in.headers,
		SessionBehavior: sessionBehavior,
	}
	def := model.Definition{
		Provider:     in.provider,
		Model:        in.modelID,
		APIKeyRef:    apiKeyRef,
		Capabilities: caps,
	}
	return builtSetupDefinition{
		slug:           slug,
		providerPreset: preset,
		definition:     def,
		priceKnown:     priceKnown,
		local:          false,
		vaultName:      vaultName,
	}
}

func (s *ControlService) buildAICheckHTTPClient(ep egress.AICheckEndpoint, allowPrivate bool) (*http.Client, error) {
	if s.aiCheckClient != nil {
		return s.aiCheckClient(ep, allowPrivate)
	}
	return egress.NewAICheckClientWithTLS(ep, allowPrivate, s.egressResolver, s.aiCheckTLSRootCAs)
}

func (s *ControlService) AICheck(ctx context.Context, dev *appdevice.Device, req *appchannel.AICheckRequest) (*appchannel.AICheckResponse, error) {
	if req == nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "check request is required")
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if !isAllowedSetupProvider(provider) {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unsupported provider %q", req.Provider))
	}
	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	rawBaseURL := strings.TrimSpace(req.BaseURL)
	apiKey := strings.TrimSpace(req.APIKey)
	requestedModel := strings.TrimSpace(req.Model)

	if provider == "custom" {
		if !isAllowedChatProtocol(protocol) {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unsupported protocol %q", req.Protocol))
		}
		if rawBaseURL == "" {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "base_url is required for custom provider")
		}
	} else if protocol != "" || rawBaseURL != "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "protocol and base_url are allowed only for custom provider")
	}
	if provider == "ollama" && apiKey != "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "api_key is not allowed for ollama")
	}
	if provider != "ollama" && provider != "custom" && apiKey == "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "api_key is required")
	}
	if req.GiveMoreRoom && provider != "ollama" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "give_more_room is allowed only for ollama")
	}
	if req.UnlockProof != nil && !req.AllowPrivateEndpoint {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "allow_private_endpoint is required with unlock_proof")
	}

	deviceID := ""
	if dev != nil {
		deviceID = dev.ID
	}
	if !s.aiCheck.allowRate(deviceID) {
		return nil, fault.New(configcontrol.ErrorCodeRateLimited, "too many checks; wait a minute")
	}
	if !s.aiCheck.running.CompareAndSwap(false, true) {
		return nil, fault.New(configcontrol.ErrorCodeCheckRunning, "another AI check is already running")
	}
	defer s.aiCheck.running.Store(false)

	var (
		ep              egress.AICheckEndpoint
		baseURL         string
		inputBaseURL    string
		ollamaOrigin    string
		sessionBehavior string
		headers         map[string]string
		isLocalLiteral  bool
		isOllama        bool
	)

	switch provider {
	case "ollama":
		isOllama = true
		isLocalLiteral = true
		protocol = model.ProtocolOpenAIChatCompat
		ollamaOrigin = resolveLocalOllamaOrigin()
		var epErr error
		ep, epErr = egress.ParseAICheckEndpoint(ollamaOrigin)
		if epErr != nil {
			return &appchannel.AICheckResponse{OK: false, Problem: aiProblemLocalNotRunning, Models: []appchannel.AICheckModelItem{}, Local: true}, nil
		}
		baseURL = model.NormalizeBaseURL(protocol, ollamaOrigin)
		inputBaseURL = baseURL
	case "custom":
		var epErr error
		ep, epErr = egress.ParseAICheckEndpoint(rawBaseURL)
		if epErr != nil {
			return &appchannel.AICheckResponse{OK: false, Problem: aiProblemAddressNotAllowed, Models: []appchannel.AICheckModelItem{}}, nil
		}
		isLocalLiteral = ep.IsLoopback || ep.IsRFC1918
		if !isLocalLiteral && apiKey == "" {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "api_key is required for non-local endpoints")
		}
		if ep.RequiresPrivateConsent {
			if !req.AllowPrivateEndpoint || req.UnlockProof == nil {
				return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof and allow_private_endpoint are required for loopback or home-network addresses")
			}
			if err := s.verifyAICheckUnlock(ctx, dev, req); err != nil {
				return nil, err
			}
		} else if req.AllowPrivateEndpoint {
			if req.UnlockProof == nil {
				return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof is required when allow_private_endpoint is set")
			}
			if err := s.verifyAICheckUnlock(ctx, dev, req); err != nil {
				return nil, err
			}
		}
		baseURL = model.NormalizeBaseURL(protocol, ep.CanonicalURL())
		inputBaseURL = baseURL
	default:
		preset := model.BuiltinProviders()[provider]
		protocol = preset.Protocol
		baseURL = preset.BaseURL
		inputBaseURL = baseURL
		sessionBehavior = preset.SessionBehavior
		headers = preset.Headers
		var epErr error
		ep, epErr = egress.ParseAICheckEndpoint(baseURL)
		if epErr != nil {
			return &appchannel.AICheckResponse{OK: false, Problem: aiProblemAddressNotAllowed, Models: []appchannel.AICheckModelItem{}}, nil
		}
		if req.AllowPrivateEndpoint {
			if req.UnlockProof == nil {
				return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof is required when allow_private_endpoint is set")
			}
			if err := s.verifyAICheckUnlock(ctx, dev, req); err != nil {
				return nil, err
			}
		}
	}

	timeout := aiCheckOnlineTimeout
	if isOllama || isLocalLiteral {
		timeout = aiCheckLocalTimeout
	}
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	allowPrivateDial := isOllama || req.AllowPrivateEndpoint
	client, err := s.buildAICheckHTTPClient(ep, allowPrivateDial)
	if err != nil {
		if errors.Is(err, egress.ErrPrivateEndpointNotAllowed) {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof and allow_private_endpoint are required for private addresses")
		}
		return &appchannel.AICheckResponse{OK: false, Problem: aiProblemAddressNotAllowed, Models: []appchannel.AICheckModelItem{}, Local: isOllama || isLocalLiteral}, nil
	}

	var (
		checkModels     []appchannel.AICheckModelItem
		discoveredMap   = make(map[string]appchannel.DiscoveredModel)
		ollamaShowCache = make(map[string]*ollamaShowInfo)
		chosenModel     string
		listReturned404 bool
	)

	if isOllama {
		tags, ok := fetchOllamaTags(checkCtx, client, ollamaOrigin)
		if !ok {
			return &appchannel.AICheckResponse{OK: false, Problem: aiProblemLocalNotRunning, Models: []appchannel.AICheckModelItem{}, Local: true}, nil
		}
		if len(tags) == 0 {
			return &appchannel.AICheckResponse{OK: false, Problem: aiProblemLocalNoModel, Models: []appchannel.AICheckModelItem{}, Local: true}, nil
		}
		localInfo, showMap := buildOllamaLocalResponse(checkCtx, client, ollamaOrigin, tags)
		for k, v := range showMap {
			ollamaShowCache[k] = v
		}
		recommendedID := ""
		if localInfo != nil {
			recommendedID = localInfo.Recommended
			for _, m := range localInfo.Models {
				checkModels = append(checkModels, appchannel.AICheckModelItem{
					ID:          m.ID,
					Recommended: m.ID == recommendedID && recommendedID != "",
					PriceKnown:  false,
				})
				discoveredMap[m.ID] = appchannel.DiscoveredModel{
					ID:            m.ID,
					ContextTokens: m.ContextMax,
					Capabilities: appchannel.DiscoveredModelCapabilities{
						Streaming:        true,
						Tools:            m.Tools,
						StructuredOutput: true,
						Vision:           m.Vision,
						Reasoning:        isReasoningOllamaModel(strings.ToLower(m.ID)),
						Tokenizer:        "heuristic",
						EgressZone:       model.EgressZoneLocal,
					},
				}
			}
		}

		if requestedModel != "" {
			matched := ""
			for id := range discoveredMap {
				if ollamaModelMatches(id, requestedModel) {
					matched = id
					break
				}
			}
			if matched == "" {
				return &appchannel.AICheckResponse{
					OK:      false,
					Problem: aiProblemModelMissing,
					Model:   requestedModel,
					Models:  nonNilCheckModels(checkModels),
					Local:   true,
				}, nil
			}
			chosenModel = matched
		} else {
			if recommendedID == "" {
				return &appchannel.AICheckResponse{
					OK:      false,
					Problem: aiProblemChooseModel,
					Models:  nonNilCheckModels(checkModels),
					Local:   true,
				}, nil
			}
			chosenModel = recommendedID
		}

		if ollamaShowCache[chosenModel] == nil {
			if info, showOK := fetchOllamaShow(checkCtx, client, ollamaOrigin, chosenModel); showOK {
				ollamaShowCache[chosenModel] = info
			}
		}

		if req.GiveMoreRoom {
			info := ollamaShowCache[chosenModel]
			ctxMax := 0
			if info != nil {
				ctxMax = info.contextMax
			}
			if strings.HasPrefix(chosenModel, "aura-") || (ctxMax > 0 && ctxMax < ollamaMinContextNeeded) {
				canGive := false
				return &appchannel.AICheckResponse{
					OK:              false,
					Problem:         aiProblemLittleRoom,
					Model:           chosenModel,
					Models:          nonNilCheckModels(checkModels),
					ContextNeeded:   ollamaMinContextNeeded,
					CanGiveMoreRoom: &canGive,
					Local:           true,
				}, nil
			}
			targetCtx := ollamaGiveMoreRoomMax
			if ctxMax > 0 && ctxMax < targetCtx {
				targetCtx = ctxMax
			}
			copyName := sanitizeOllamaCopyName(chosenModel)
			if createErr := createOllamaMoreRoomCopy(checkCtx, client, ollamaOrigin, copyName, chosenModel, targetCtx); createErr != nil {
				return &appchannel.AICheckResponse{
					OK:              false,
					Problem:         aiProblemProviderError,
					ProviderMessage: sanitizeDiscoveryError(createErr.Error(), apiKey, "", s.vault),
					Model:           chosenModel,
					Models:          nonNilCheckModels(checkModels),
					Local:           true,
				}, nil
			}
			origDisc := discoveredMap[chosenModel]
			origDisc.ID = copyName
			discoveredMap[copyName] = origDisc
			chosenModel = copyName
			if info, showOK := fetchOllamaShow(checkCtx, client, ollamaOrigin, chosenModel); showOK {
				ollamaShowCache[chosenModel] = info
			} else {
				ollamaShowCache[chosenModel] = &ollamaShowInfo{
					hasCapabilities: true,
					tools:           origDisc.Capabilities.Tools,
					vision:          origDisc.Capabilities.Vision,
					contextMax:      ctxMax,
					numCtx:          targetCtx,
				}
			}
		}
	} else {
		listRes, workingBaseURL, err := s.aiCheckListModels(checkCtx, client, provider, protocol, baseURL, apiKey, headers)
		if err != nil {
			if errors.Is(err, egress.ErrPrivateEndpointNotAllowed) {
				return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof and allow_private_endpoint are required for private addresses")
			}
			if fault.HasCode(err, egress.ErrorCodeEgressDenied) {
				return &appchannel.AICheckResponse{OK: false, Problem: aiProblemAddressNotAllowed, Models: []appchannel.AICheckModelItem{}, Local: isLocalLiteral}, nil
			}
			return &appchannel.AICheckResponse{
				OK:              false,
				Problem:         classifyAICheckTransportError(err),
				ProviderMessage: sanitizeDiscoveryError(err.Error(), apiKey, "", s.vault),
				Models:          []appchannel.AICheckModelItem{},
				Local:           isLocalLiteral,
			}, nil
		}
		if workingBaseURL != "" {
			baseURL = workingBaseURL
		}
		if listRes.problem != "" {
			return &appchannel.AICheckResponse{
				OK:              false,
				Problem:         listRes.problem,
				ProviderMessage: sanitizeDiscoveryError(listRes.providerMessage, apiKey, "", s.vault),
				Models:          []appchannel.AICheckModelItem{},
				Local:           isLocalLiteral,
			}, nil
		}
		listReturned404 = listRes.notFound
		if listReturned404 && requestedModel == "" {
			return &appchannel.AICheckResponse{
				OK:      false,
				Problem: aiProblemBadAddress,
				Models:  []appchannel.AICheckModelItem{},
				Local:   isLocalLiteral,
			}, nil
		}

		catalogProvider := model.CatalogProviderForTarget(provider, protocol, baseURL)
		recommendedOrder := model.RecommendedModels(catalogProvider)
		recommendedSet := make(map[string]bool, len(recommendedOrder))
		for _, id := range recommendedOrder {
			recommendedSet[strings.ToLower(id)] = true
		}

		for i := range listRes.models {
			m := listRes.models[i]
			discoveredMap[m.ID] = m
			checkModels = append(checkModels, appchannel.AICheckModelItem{
				ID:          m.ID,
				DisplayName: m.DisplayName,
				Recommended: recommendedSet[strings.ToLower(m.ID)],
				PriceKnown:  m.PriceKnown,
			})
		}

		if requestedModel != "" {
			normReq := requestedModel
			if protocol == model.ProtocolGeminiNative {
				normReq = strings.TrimPrefix(normReq, "models/")
			}
			if len(listRes.models) > 0 {
				if _, ok := discoveredMap[normReq]; !ok {
					return &appchannel.AICheckResponse{
						OK:      false,
						Problem: aiProblemModelMissing,
						Model:   requestedModel,
						Models:  nonNilCheckModels(checkModels),
						Local:   isLocalLiteral,
					}, nil
				}
			}
			chosenModel = normReq
		} else {
			for _, recID := range recommendedOrder {
				if _, ok := discoveredMap[recID]; ok {
					chosenModel = recID
					break
				}
			}
			if chosenModel == "" {
				return &appchannel.AICheckResponse{
					OK:      false,
					Problem: aiProblemChooseModel,
					Models:  nonNilCheckModels(checkModels),
					Local:   isLocalLiteral,
				}, nil
			}
		}
	}

	disc := discoveredMap[chosenModel]
	buildInput := setupDefInput{
		provider:        provider,
		protocol:        protocol,
		baseURL:         baseURL,
		modelID:         chosenModel,
		sessionBehavior: sessionBehavior,
		headers:         headers,
		hasAPIKey:       apiKey != "",
		isLocalLiteral:  isLocalLiteral,
		isPlainHTTP:     ep.Scheme == "http",
		isRFC1918:       ep.IsRFC1918,
		contextTokens:   disc.ContextTokens,
		vision:          disc.Capabilities.Vision,
		reasoning:       disc.Capabilities.Reasoning,
		pricing:         disc.Pricing,
	}
	built := buildSetupModelDefinition(&buildInput)

	chatCtx := model.WithSessionID(checkCtx, aiCheckSessionID)
	adapter, err := model.NewCheckAdapter(&model.CheckAdapterOptions{
		Logger:          s.logger,
		Protocol:        protocol,
		Model:           chosenModel,
		BaseURL:         baseURL,
		APIKey:          apiKey,
		ProviderName:    provider,
		Headers:         headers,
		SessionBehavior: sessionBehavior,
		Capabilities:    built.definition.Capabilities,
		HTTPClient:      client,
		IdleTimeout:     timeout,
	})
	if err != nil {
		return &appchannel.AICheckResponse{
			OK:              false,
			Problem:         aiProblemProviderError,
			ProviderMessage: sanitizeDiscoveryError(err.Error(), apiKey, "", s.vault),
			Model:           chosenModel,
			Models:          nonNilCheckModels(checkModels),
			Local:           built.local,
		}, nil
	}

	reply, firstReplyMS, chatErr := runAICheckChat(chatCtx, adapter, chosenModel)
	if chatErr != nil && listReturned404 && isHTTP404Error(chatErr) {
		if withVer, changed := model.WithDefaultVersion(protocol, baseURL); changed {
			retryAdapter, rErr := model.NewCheckAdapter(&model.CheckAdapterOptions{
				Logger:          s.logger,
				Protocol:        protocol,
				Model:           chosenModel,
				BaseURL:         withVer,
				APIKey:          apiKey,
				ProviderName:    provider,
				Headers:         headers,
				SessionBehavior: sessionBehavior,
				Capabilities:    built.definition.Capabilities,
				HTTPClient:      client,
				IdleTimeout:     timeout,
			})
			if rErr == nil {
				retryReply, retryMS, retryErr := runAICheckChat(chatCtx, retryAdapter, chosenModel)
				if retryErr == nil {
					baseURL = withVer
					buildInput.baseURL = baseURL
					built = buildSetupModelDefinition(&buildInput)
					adapter = retryAdapter
					reply = retryReply
					firstReplyMS = retryMS
					chatErr = nil
				} else {
					chatErr = retryErr
				}
			}
		}
	}
	if chatErr != nil {
		if errors.Is(chatErr, egress.ErrPrivateEndpointNotAllowed) {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof and allow_private_endpoint are required for private addresses")
		}
		if fault.HasCode(chatErr, egress.ErrorCodeEgressDenied) {
			return &appchannel.AICheckResponse{OK: false, Problem: aiProblemAddressNotAllowed, Model: chosenModel, Models: nonNilCheckModels(checkModels), Local: built.local}, nil
		}
		problem, pMsg := classifyAICheckModelError(chatErr, provider)
		return &appchannel.AICheckResponse{
			OK:              false,
			Problem:         problem,
			ProviderMessage: sanitizeDiscoveryError(pMsg, apiKey, "", s.vault),
			Model:           chosenModel,
			Models:          nonNilCheckModels(checkModels),
			Local:           built.local,
		}, nil
	}
	reply = sanitizeReplyText(reply, apiKey, s.vault)
	if strings.TrimSpace(reply) == "" {
		return &appchannel.AICheckResponse{
			OK:           false,
			Problem:      aiProblemNoAnswer,
			Model:        chosenModel,
			Models:       nonNilCheckModels(checkModels),
			FirstReplyMS: firstReplyMS,
			Local:        built.local,
		}, nil
	}

	toolsOK, toolErr := runAICheckToolCall(chatCtx, adapter, chosenModel)
	if toolErr != nil {
		if errors.Is(toolErr, egress.ErrPrivateEndpointNotAllowed) {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "unlock_proof and allow_private_endpoint are required for private addresses")
		}
		if fault.HasCode(toolErr, egress.ErrorCodeEgressDenied) {
			return &appchannel.AICheckResponse{
				OK:           false,
				Problem:      aiProblemAddressNotAllowed,
				Model:        chosenModel,
				Models:       nonNilCheckModels(checkModels),
				Reply:        reply,
				FirstReplyMS: firstReplyMS,
				ToolsOK:      false,
				PriceKnown:   built.priceKnown,
				Local:        built.local,
			}, nil
		}
		if isToolsUnsupportedError(toolErr) {
			return &appchannel.AICheckResponse{
				OK:           false,
				Problem:      aiProblemNoTools,
				Model:        chosenModel,
				Models:       nonNilCheckModels(checkModels),
				Reply:        reply,
				FirstReplyMS: firstReplyMS,
				ToolsOK:      false,
				PriceKnown:   built.priceKnown,
				Local:        built.local,
			}, nil
		}
		problem, pMsg := classifyAICheckModelError(toolErr, provider)
		return &appchannel.AICheckResponse{
			OK:              false,
			Problem:         problem,
			ProviderMessage: sanitizeDiscoveryError(pMsg, apiKey, "", s.vault),
			Model:           chosenModel,
			Models:          nonNilCheckModels(checkModels),
			Reply:           reply,
			FirstReplyMS:    firstReplyMS,
			ToolsOK:         false,
			PriceKnown:      built.priceKnown,
			Local:           built.local,
		}, nil
	}
	if !toolsOK {
		return &appchannel.AICheckResponse{
			OK:           false,
			Problem:      aiProblemNoTools,
			Model:        chosenModel,
			Models:       nonNilCheckModels(checkModels),
			Reply:        reply,
			FirstReplyMS: firstReplyMS,
			ToolsOK:      false,
			PriceKnown:   built.priceKnown,
			Local:        built.local,
		}, nil
	}

	if isOllama {
		measuredCtx := fetchOllamaPSContext(checkCtx, client, ollamaOrigin, chosenModel)
		showInfo := ollamaShowCache[chosenModel]
		if measuredCtx <= 0 && showInfo != nil && showInfo.numCtx > 0 {
			measuredCtx = showInfo.numCtx
		}
		if measuredCtx <= 0 {
			measuredCtx = ollamaFallbackContext
		}
		buildInput.contextTokens = measuredCtx
		built = buildSetupModelDefinition(&buildInput)

		if measuredCtx < ollamaMinContextNeeded {
			ctxMax := 0
			if showInfo != nil {
				ctxMax = showInfo.contextMax
			}
			canGive := !strings.HasPrefix(chosenModel, "aura-") && ctxMax >= ollamaMinContextNeeded
			return &appchannel.AICheckResponse{
				OK:              false,
				Problem:         aiProblemLittleRoom,
				Model:           chosenModel,
				Models:          nonNilCheckModels(checkModels),
				Reply:           reply,
				FirstReplyMS:    firstReplyMS,
				ToolsOK:         true,
				PriceKnown:      false,
				ContextTokens:   measuredCtx,
				ContextNeeded:   ollamaMinContextNeeded,
				CanGiveMoreRoom: &canGive,
				Local:           true,
			}, nil
		}
	}

	keySHA := sha256HexString(apiKey)
	cacheKey := aiCheckCacheKey{
		deviceID:  deviceID,
		provider:  provider,
		protocol:  protocol,
		baseURL:   baseURL,
		modelID:   chosenModel,
		apiKeySHA: keySHA,
	}
	s.aiCheck.putPassed(&cacheKey, &aiCheckCacheEntry{
		inputBaseURL:    inputBaseURL,
		resolvedBaseURL: baseURL,
		provider:        provider,
		protocol:        protocol,
		modelID:         chosenModel,
		slug:            built.slug,
		providerPreset:  built.providerPreset,
		definition:      built.definition,
		priceKnown:      built.priceKnown,
		local:           built.local,
		isLocalLiteral:  isLocalLiteral,
	})

	return &appchannel.AICheckResponse{
		OK:            true,
		Model:         chosenModel,
		Models:        nonNilCheckModels(checkModels),
		Reply:         reply,
		FirstReplyMS:  firstReplyMS,
		ToolsOK:       true,
		PriceKnown:    built.priceKnown,
		ContextTokens: built.definition.Capabilities.ContextTokens,
		Local:         built.local,
	}, nil
}

func (s *ControlService) verifyAICheckUnlock(ctx context.Context, dev *appdevice.Device, req *appchannel.AICheckRequest) error {
	active, _, err := s.store.Active(ctx)
	if err != nil {
		return err
	}
	payloadSHA, err := appchannel.AICheckUnlockPayloadSHA256(req.Provider, req.Protocol, req.BaseURL, req.AllowPrivateEndpoint)
	if err != nil {
		return err
	}
	return s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionConfigApply, active.ActiveRevision, payloadSHA, req.UnlockProof)
}

type aiCheckListResult struct {
	models          []appchannel.DiscoveredModel
	notFound        bool
	problem         string
	providerMessage string
}

func (s *ControlService) aiCheckListModels(
	ctx context.Context,
	client *http.Client,
	provider string,
	protocol string,
	baseURL string,
	apiKey string,
	presetHeaders map[string]string,
) (aiCheckListResult, string, error) {
	headers := mergeDiscoveryHeaders(presetHeaders, nil)
	switch protocol {
	case model.ProtocolAnthropicMessages:
		headers["anthropic-version"] = anthropicAPIVersion
		if apiKey != "" {
			headers["x-api-key"] = apiKey
		}
	case model.ProtocolGeminiNative:
		if apiKey != "" {
			headers["x-goog-api-key"] = apiKey
		}
	default:
		if apiKey != "" {
			headers["Authorization"] = "Bearer " + apiKey
		}
	}

	doList := func(base string) (int, []byte, error) {
		endpoint := model.EndpointURL(base, "/models")
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Accept", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, nil, err
		}
		defer func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
		}()
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxDiscoverResponseBytes+1))
		if readErr != nil {
			return resp.StatusCode, nil, readErr
		}
		if len(raw) > maxDiscoverResponseBytes {
			return resp.StatusCode, nil, errors.New("model catalog response exceeded size limit")
		}
		return resp.StatusCode, raw, nil
	}

	workingBase := baseURL
	status, body, err := doList(workingBase)
	if err != nil {
		return aiCheckListResult{}, "", err
	}
	if status == http.StatusNotFound {
		if withVer, changed := model.WithDefaultVersion(protocol, workingBase); changed {
			rStatus, rBody, rErr := doList(withVer)
			if rErr == nil && rStatus >= 200 && rStatus < 300 {
				workingBase = withVer
				status = rStatus
				body = rBody
			} else if rErr == nil && rStatus != http.StatusNotFound {
				workingBase = withVer
				status = rStatus
				body = rBody
			}
		}
	}

	switch status {
	case http.StatusNotFound:
		return aiCheckListResult{notFound: true}, workingBase, nil
	case http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return aiCheckListResult{}, workingBase, nil
	}

	if status < 200 || status >= 300 {
		pe := parseAICheckHTTPFailure(status, body)
		problem, pMsg := classifyProviderError(pe, provider)
		return aiCheckListResult{problem: problem, providerMessage: pMsg}, workingBase, nil
	}

	parsed, ok := parseAICheckCatalog(protocol, provider, workingBase, body)
	if !ok {
		return aiCheckListResult{notFound: true}, workingBase, nil
	}
	return aiCheckListResult{models: parsed}, workingBase, nil
}

func parseAICheckCatalog(protocol, provider, workingBase string, body []byte) ([]appchannel.DiscoveredModel, bool) {
	var (
		parsed []appchannel.DiscoveredModel
		err    error
	)
	switch protocol {
	case model.ProtocolAnthropicMessages:
		parsed, err = parseAnthropicModelsResponse(body, provider, workingBase)
	case model.ProtocolGeminiNative:
		parsed, err = parseGeminiModelsResponse(body, provider, workingBase)
	default:
		parsed, err = parseOpenAIModelsResponse(body, provider, protocol, workingBase)
	}
	if err != nil {
		return nil, false
	}
	return parsed, true
}

func runAICheckChat(ctx context.Context, adapter llm.LLM, modelName string) (reply string, firstReplyMS int64, err error) {
	req := &llm.LLMRequest{
		Model: modelName,
		Contents: []*llm.Content{
			{
				Role:  "user",
				Parts: []*llm.Part{{Text: "Say hello in one sentence."}},
			},
		},
	}
	start := time.Now()
	var textBuf strings.Builder
	gotFirst := false
	for resp, iterErr := range adapter.GenerateContent(ctx, req, true) {
		if iterErr != nil {
			return "", time.Since(start).Milliseconds(), iterErr
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		chunk := extractVisibleText(resp.Content)
		if chunk != "" && !gotFirst {
			firstReplyMS = time.Since(start).Milliseconds()
			gotFirst = true
		}
		if resp.Partial {
			textBuf.WriteString(chunk)
		} else if chunk != "" {
			textBuf.Reset()
			textBuf.WriteString(chunk)
		}
	}
	if !gotFirst {
		firstReplyMS = time.Since(start).Milliseconds()
	}
	return strings.TrimSpace(textBuf.String()), firstReplyMS, nil
}

func runAICheckToolCall(ctx context.Context, adapter llm.LLM, modelName string) (bool, error) {
	toolDef := &llm.Tool{
		FunctionDeclarations: []*llm.FunctionDeclaration{
			{
				Name:        "setup_ping",
				Description: "Confirm tool calling works during setup.",
				ParametersJsonSchema: map[string]any{
					"type":                 "object",
					"properties":           map[string]any{},
					"additionalProperties": false,
				},
			},
		},
	}
	for attempt := range 2 {
		prompt := "Call the setup_ping tool now."
		if attempt == 1 {
			prompt = "You must call the setup_ping function tool with an empty object {}."
		}
		req := &llm.LLMRequest{
			Model: modelName,
			Contents: []*llm.Content{
				{
					Role:  "user",
					Parts: []*llm.Part{{Text: prompt}},
				},
			},
			Config: &llm.GenerateContentConfig{
				Tools: []*llm.Tool{toolDef},
			},
		}
		called := false
		for resp, iterErr := range adapter.GenerateContent(ctx, req, true) {
			if iterErr != nil {
				return false, iterErr
			}
			if resp == nil || resp.Content == nil {
				continue
			}
			for _, part := range resp.Content.Parts {
				if part != nil && part.FunctionCall != nil && part.FunctionCall.Name == "setup_ping" {
					called = true
				}
			}
		}
		if called {
			return true, nil
		}
	}
	return false, nil
}

func extractVisibleText(c *llm.Content) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	for _, p := range c.Parts {
		if p != nil && !p.Thought && p.Text != "" {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

func parseAICheckHTTPFailure(status int, body []byte) *model.ProviderError {
	pe := &model.ProviderError{Status: status}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return pe
	}
	var env struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return pe
	}
	if len(bytes.TrimSpace(env.Error)) > 0 {
		var errStr string
		if err := json.Unmarshal(env.Error, &errStr); err == nil {
			pe.Message = strings.TrimSpace(errStr)
			return pe
		}
		var obj struct {
			Code    json.RawMessage `json:"code"`
			Type    string          `json:"type"`
			Status  string          `json:"status"`
			Message string          `json:"message"`
			Details []struct {
				Reason string `json:"reason"`
			} `json:"details"`
		}
		if err := json.Unmarshal(env.Error, &obj); err == nil {
			var codeStr string
			if err := json.Unmarshal(obj.Code, &codeStr); err == nil {
				pe.Code = strings.TrimSpace(codeStr)
			} else {
				var codeNum int64
				if err := json.Unmarshal(obj.Code, &codeNum); err == nil {
					pe.Code = strconv.FormatInt(codeNum, 10)
				}
			}
			for _, d := range obj.Details {
				if r := strings.TrimSpace(d.Reason); r != "" {
					if pe.Code == "" || isNumericString(pe.Code) {
						pe.Code = r
					}
					break
				}
			}
			pe.Type = strings.TrimSpace(obj.Type)
			if pe.Type == "" {
				pe.Type = strings.TrimSpace(obj.Status)
			}
			pe.Message = strings.TrimSpace(obj.Message)
			return pe
		}
	}
	pe.Message = strings.TrimSpace(env.Message)
	return pe
}

func isNumericString(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isHTTP404Error(err error) bool {
	var pe *model.ProviderError
	return errors.As(err, &pe) && pe.Status == http.StatusNotFound
}

func isToolsUnsupportedError(err error) bool {
	var pe *model.ProviderError
	if !errors.As(err, &pe) {
		return false
	}
	if pe.Status != http.StatusBadRequest && pe.Status != http.StatusUnprocessableEntity {
		return false
	}
	msg := strings.ToLower(pe.Message)
	return strings.Contains(msg, "does not support tools") ||
		strings.Contains(msg, "tools are not supported") ||
		strings.Contains(msg, "tool use is not supported") ||
		strings.Contains(msg, "function calling is not supported")
}

func classifyAICheckTransportError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return aiProblemNoAnswer
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return aiProblemNoAnswer
	}
	return aiProblemUnreachable
}

func classifyAICheckModelError(err error, provider string) (problem, providerMsg string) {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, model.ErrStreamIdle) || errors.Is(err, model.ErrStreamTruncated) || fault.HasCode(err, model.ErrorCodeStreamInvalid) {
		return aiProblemNoAnswer, err.Error()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return aiProblemNoAnswer, err.Error()
	}
	var pe *model.ProviderError
	if errors.As(err, &pe) {
		return classifyProviderError(pe, provider)
	}
	if errors.Is(err, model.ErrConnectionFailed) || fault.HasCode(err, model.ErrorCodeConnectionFailed) {
		return aiProblemUnreachable, err.Error()
	}
	return aiProblemProviderError, err.Error()
}

func classifyProviderError(pe *model.ProviderError, provider string) (problem, providerMsg string) {
	if pe == nil {
		return aiProblemProviderError, ""
	}
	msg := pe.Message
	if msg == "" {
		msg = pe.Error()
	}
	codeLower := strings.ToLower(strings.TrimSpace(pe.Code))
	typeLower := strings.ToLower(strings.TrimSpace(pe.Type))
	msgLower := strings.ToLower(strings.TrimSpace(pe.Message))

	switch pe.Status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return aiProblemKeyRejected, msg
	case http.StatusPaymentRequired:
		return aiProblemNoCredit, msg
	case http.StatusTooManyRequests:
		if pe.IsQuotaError() {
			return aiProblemNoCredit, msg
		}
		return aiProblemBusy, msg
	case http.StatusServiceUnavailable, 529:
		return aiProblemBusy, msg
	case http.StatusBadRequest:
		if strings.EqualFold(pe.Code, "API_KEY_INVALID") {
			return aiProblemKeyRejected, msg
		}
		if provider == "anthropic" && typeLower == "invalid_request_error" && strings.Contains(msgLower, "credit balance") {
			return aiProblemNoCredit, msg
		}
		if codeLower == "model_not_found" || typeLower == "not_found_error" {
			return aiProblemModelMissing, msg
		}
		return aiProblemProviderError, msg
	case http.StatusNotFound:
		if isModelNotFoundProviderError(codeLower, typeLower, msgLower) {
			return aiProblemModelMissing, msg
		}
		return aiProblemBadAddress, msg
	default:
		if typeLower == "overloaded_error" {
			return aiProblemBusy, msg
		}
		return aiProblemProviderError, msg
	}
}

func isModelNotFoundProviderError(codeLower, typeLower, msgLower string) bool {
	if codeLower == "model_not_found" || typeLower == "not_found_error" || typeLower == "not_found" {
		return true
	}
	if strings.Contains(msgLower, "model") && (strings.Contains(msgLower, "not found") || strings.Contains(msgLower, "does not exist")) {
		return true
	}
	return false
}

func sanitizeReplyText(raw, apiKey string, vault *secret.Vault) string {
	cleaned := strings.TrimSpace(raw)
	if apiKey != "" {
		cleaned = strings.ReplaceAll(cleaned, apiKey, "[redacted]")
	}
	if vault != nil {
		cleaned = vault.Redact(cleaned)
	}
	if utf8.RuneCountInString(cleaned) <= aiCheckReplyMaxRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return strings.TrimSpace(string(runes[:aiCheckReplyMaxRunes]))
}

func nonNilCheckModels(items []appchannel.AICheckModelItem) []appchannel.AICheckModelItem {
	if items == nil {
		return []appchannel.AICheckModelItem{}
	}
	return items
}

func sha256HexString(raw string) string {
	if raw == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func (s *ControlService) SetupFinish(ctx context.Context, dev *appdevice.Device, req *appchannel.SetupFinishRequest) (*appchannel.SetupFinishResponse, error) {
	if req == nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "setup finish request is required")
	}
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if !isAllowedSetupProvider(provider) {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unsupported provider %q", req.Provider))
	}
	protocol := strings.ToLower(strings.TrimSpace(req.Protocol))
	rawBaseURL := strings.TrimSpace(req.BaseURL)
	modelID := strings.TrimSpace(req.Model)
	apiKey := strings.TrimSpace(req.APIKey)

	if modelID == "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "model is required")
	}
	if provider == "custom" {
		if !isAllowedChatProtocol(protocol) {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unsupported protocol %q", req.Protocol))
		}
		if rawBaseURL == "" {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "base_url is required for custom provider")
		}
	} else if protocol != "" || rawBaseURL != "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "protocol and base_url are allowed only for custom provider")
	}
	if provider == "ollama" && apiKey != "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "api_key is not allowed for ollama")
	}
	if req.DailyLimitMicros != nil && *req.DailyLimitMicros <= 0 {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "daily_limit_micros must be positive")
	}
	approvalMode := strings.TrimSpace(req.ApprovalMode)
	if approvalMode == "" {
		approvalMode = "auto_safe"
	}
	if approvalMode != "auto_safe" && approvalMode != "strict" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "approval_mode must be auto_safe or strict")
	}
	timeZone := strings.TrimSpace(req.TimeZone)
	if timeZone != "" {
		if _, err := time.LoadLocation(timeZone); err != nil {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "time_zone must be a valid IANA timezone")
		}
	}

	var lookupBaseURL string
	switch provider {
	case "ollama":
		protocol = model.ProtocolOpenAIChatCompat
		lookupBaseURL = model.NormalizeBaseURL(protocol, resolveLocalOllamaOrigin())
	case "custom":
		ep, epErr := egress.ParseAICheckEndpoint(rawBaseURL)
		if epErr != nil {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid base_url")
		}
		lookupBaseURL = model.NormalizeBaseURL(protocol, ep.CanonicalURL())
	default:
		preset := model.BuiltinProviders()[provider]
		protocol = preset.Protocol
		lookupBaseURL = preset.BaseURL
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	if _, _, hasModel := model.ResolveDefaultTarget(eff.Config.Models, eff.Config.ModelRoutes); hasModel {
		return nil, fault.New(configcontrol.ErrorCodeSetupAlreadyFinished, "setup is already finished")
	}
	if eff.ConfigMode == ConfigModeGitOpsLocked {
		return nil, appchannel.NewConfigLockedError(eff.BaseConfigPath, "settings are managed by a configuration file")
	}
	if hasEnvLockedModelField(eff) {
		return nil, appchannel.NewConfigLockedError("", "model settings are locked by environment variables")
	}
	if req.BaseRevision != active.ActiveRevision {
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", req.BaseRevision, active.ActiveRevision))
	}

	deviceID := ""
	if dev != nil {
		deviceID = dev.ID
	}
	lookupModel := modelID
	if protocol == model.ProtocolGeminiNative {
		lookupModel = strings.TrimPrefix(lookupModel, "models/")
	}
	cacheKey, passed, ok := s.aiCheck.lookupPassed(deviceID, provider, protocol, lookupBaseURL, lookupModel, sha256HexString(apiKey))
	if !ok {
		return nil, fault.New(configcontrol.ErrorCodeSetupCheckRequired, "run a matching AI check before finishing setup")
	}

	if req.DailyLimitMicros != nil && (passed.local || !passed.priceKnown) {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "daily_limit_micros is not allowed for local models or models with unknown price")
	}
	if req.UnlockProof == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required to finish setup")
	}

	vaultName := ""
	if apiKey != "" {
		vaultName = setupVaultSecretName(provider)
		if vaultName == "" {
			vaultName = "custom_provider_api_key"
		}
		if s.secrets == nil {
			return nil, fault.New(configcontrol.ErrorCodeUnavailable, "secret vault is unavailable")
		}
	}

	patch := buildSetupFinishPatch(eff, passed, req, approvalMode, timeZone)

	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	plan, err := ValidateAndClassifyPatch(eff, patch, domainOverrides)
	if err != nil {
		return nil, err
	}
	if len(plan.Tier3Fields) > 0 {
		return nil, fault.New(configcontrol.ErrorCodeTier3Bootstrap, "cannot modify Tier 3 bootstrap fields: "+strings.Join(plan.Tier3Fields, ", "))
	}
	if len(plan.LockedFields) > 0 {
		return nil, fault.New(configcontrol.ErrorCodeFieldLocked, "cannot modify locked fields: "+strings.Join(plan.LockedFields, ", "))
	}
	if !plan.Valid {
		msgs := make([]string, 0, len(plan.Errors))
		for _, fe := range plan.Errors {
			msgs = append(msgs, fe.Path+": "+fe.Message)
		}
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, strings.Join(msgs, "; "))
	}

	isolatedSecretLookup := func(name string) (string, error) {
		if vaultName != "" && name == vaultName {
			return apiKey, nil
		}
		if s.secrets != nil {
			if val, getErr := s.secrets.Get(ctx, name); getErr == nil {
				return val, nil
			}
		}
		if s.vault != nil {
			if raw := s.vault.Raw("vault:" + name); raw != "" {
				return raw, nil
			}
		}
		return "", fault.New(configcontrol.ErrorCodeSecretNotFound, fmt.Sprintf("vault secret %q not found", name))
	}
	if _, regErr := model.NewRegistry(ctx, &model.RegistryOptions{
		Logger:             s.logger,
		Models:             plan.ResultEffective.Config.Models,
		Routes:             plan.ResultEffective.Config.ModelRoutes,
		ResolveVaultSecret: isolatedSecretLookup,
	}); regErr != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "cannot build model registry from setup settings", regErr)
	}

	challengeSHA, err := appchannel.SetupFinishUnlockPayloadSHA256(req)
	if err != nil {
		return nil, err
	}
	patchBytes, err := configcontrol.CanonicalJSON(patch)
	if err != nil {
		return nil, err
	}
	snapBytes, err := configcontrol.CanonicalJSON(plan.MergedOverlayMap)
	if err != nil {
		return nil, err
	}

	actorPrincipal := "owner"
	actorDevice := ""
	actorSecret := "owner"
	if dev != nil {
		if dev.PrincipalID != "" {
			actorPrincipal = dev.PrincipalID
		} else if dev.OwnerID != "" {
			actorPrincipal = dev.OwnerID
		}
		actorDevice = dev.ID
		if dev.ID != "" {
			actorSecret = "device:" + dev.ID
		}
	}

	meshScope := configcontrol.MeshScopeGlobal
	if passed.isLocalLiteral {
		meshScope = configcontrol.MeshScopeNodeLocal
	}
	commitReq := configcontrol.CommitRequest{
		BaseRevision:        req.BaseRevision,
		MeshScope:           meshScope,
		PatchJSON:           string(patchBytes),
		SnapshotJSON:        string(snapBytes),
		TierApplied:         plan.TierRequired,
		RestartRequired:     true,
		RestartFields:       plan.RestartFields,
		Reason:              "first setup finish",
		ActorPrincipalID:    actorPrincipal,
		ActorDeviceID:       actorDevice,
		UnlockDevice:        dev,
		UnlockActionKind:    configcontrol.ActionConfigApply,
		UnlockPayloadSHA256: challengeSHA,
		UnlockProof:         req.UnlockProof,
	}

	var committed *configcontrol.Revision
	txErr := dbsqlite.RunInTx(ctx, s.store.DB(), func(txCtx context.Context) error {
		if vaultName != "" && apiKey != "" {
			if _, putErr := s.secrets.PutTx(txCtx, vaultName, apiKey, configcontrol.MeshScopeGlobal, actorSecret); putErr != nil {
				return putErr
			}
		}
		var commitErr error
		committed, _, commitErr = s.store.CommitRevision(txCtx, &commitReq)
		return commitErr
	})
	if txErr != nil {
		return nil, txErr
	}

	s.aiCheck.deletePassed(&cacheKey)

	if s.restartFunc != nil {
		if restartErr := s.restartFunc(ctx); restartErr != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "restart failed after setup finish", restartErr)
		}
	}

	return &appchannel.SetupFinishResponse{
		Revision:   committed.Revision,
		Model:      passed.modelID,
		Restarting: true,
	}, nil
}

func buildSetupFinishPatch(
	eff *EffectiveConfig,
	passed *aiCheckCacheEntry,
	req *appchannel.SetupFinishRequest,
	approvalMode string,
	timeZone string,
) map[string]any {
	defMap := definitionToPatchMap(&passed.definition)
	modelsMap := map[string]any{
		"definitions": map[string]any{
			passed.slug: defMap,
		},
		"routing": map[string]any{
			"agent":       "primary",
			"summarize":   "auxiliary",
			"title":       "auxiliary",
			"curation":    "auxiliary",
			"compression": "auxiliary",
			"profiling":   "auxiliary",
		},
	}
	if passed.providerPreset != nil {
		modelsMap["providers"] = map[string]any{
			passed.provider: providerPresetToPatchMap(passed.providerPreset),
		}
	}

	patch := map[string]any{
		"models": modelsMap,
		"model_routes": map[string]any{
			"default":   map[string]any{"candidates": []any{passed.slug}},
			"primary":   map[string]any{"candidates": []any{passed.slug}},
			"auxiliary": map[string]any{"candidates": []any{passed.slug}},
		},
	}

	usageMap := map[string]any{}
	if !eff.EnvPaths["usage.monthly_budget_micros"] {
		usageMap["monthly_budget_micros"] = int64(0)
	}
	if req.DailyLimitMicros != nil && !eff.EnvPaths["usage.daily_budget_micros"] {
		usageMap["daily_budget_micros"] = *req.DailyLimitMicros
	}
	if len(usageMap) > 0 {
		patch["usage"] = usageMap
	}

	ownerMap := map[string]any{}
	ownerName := strings.TrimSpace(req.OwnerName)
	if ownerName != "" && !eff.EnvPaths["owner.name"] {
		ownerMap["name"] = ownerName
	}
	if timeZone != "" && !eff.EnvPaths["owner.timezone"] {
		ownerMap["timezone"] = timeZone
	}
	if len(ownerMap) > 0 {
		patch["owner"] = ownerMap
	}

	if !eff.EnvPaths["security.approval_mode"] {
		patch["security"] = map[string]any{
			"approval_mode": approvalMode,
		}
	}

	return patch
}

func providerPresetToPatchMap(preset *model.ProviderPreset) map[string]any {
	m := map[string]any{
		"protocol":         preset.Protocol,
		"base_url":         preset.BaseURL,
		"auth_scheme":      preset.AuthScheme,
		"session_behavior": preset.SessionBehavior,
	}
	if !preset.APIKeyRef.IsZero() {
		m["api_key_ref"] = preset.APIKeyRef.String()
	}
	if len(preset.Headers) > 0 {
		h := make(map[string]any, len(preset.Headers))
		for k, v := range preset.Headers {
			h[k] = v
		}
		m["headers"] = h
	}
	return m
}

func definitionToPatchMap(def *model.Definition) map[string]any {
	caps := map[string]any{
		"streaming":         def.Capabilities.Streaming,
		"tools":             def.Capabilities.Tools,
		"structured_output": def.Capabilities.StructuredOutput,
		"vision":            def.Capabilities.Vision,
		"reasoning":         def.Capabilities.Reasoning,
		"context_tokens":    def.Capabilities.ContextTokens,
		"tokenizer":         def.Capabilities.Tokenizer,
		"usage_reporting":   def.Capabilities.UsageReporting,
		"egress_zone":       def.Capabilities.EffectiveEgressZone(),
	}
	if def.Capabilities.Unmetered {
		caps["unmetered"] = true
	}
	if def.Capabilities.AllowLANLocalHTTP {
		caps["allow_lan_local_http"] = true
	}
	if def.Capabilities.MicrosPerMillionInputTokens > 0 {
		caps["micros_per_million_input_tokens"] = def.Capabilities.MicrosPerMillionInputTokens
	}
	if def.Capabilities.MicrosPerMillionOutputTokens > 0 {
		caps["micros_per_million_output_tokens"] = def.Capabilities.MicrosPerMillionOutputTokens
	}
	if def.Capabilities.MicrosPerMillionCacheTokens > 0 {
		caps["micros_per_million_cache_tokens"] = def.Capabilities.MicrosPerMillionCacheTokens
	}
	if def.Capabilities.MicrosPerMillionCacheWriteTokens > 0 {
		caps["micros_per_million_cache_write_tokens"] = def.Capabilities.MicrosPerMillionCacheWriteTokens
	}
	if def.Capabilities.MicrosPerMillionReasoningTokens > 0 {
		caps["micros_per_million_reasoning_tokens"] = def.Capabilities.MicrosPerMillionReasoningTokens
	}

	m := map[string]any{
		"model":        def.Model,
		"capabilities": caps,
	}
	if def.Provider != "" {
		m["provider"] = def.Provider
	}
	if def.Protocol != "" {
		m["protocol"] = def.Protocol
	}
	if def.BaseURL != "" {
		m["base_url"] = def.BaseURL
	}
	if !def.APIKeyRef.IsZero() {
		m["api_key_ref"] = def.APIKeyRef.String()
	}
	return m
}
