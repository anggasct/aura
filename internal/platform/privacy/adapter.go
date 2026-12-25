package privacy

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"iter"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/tools"
)

type ToolLookup interface {
	Lookup(name string) (*tools.Definition, bool)
}

type MapToolLookup map[string]*tools.Definition

func (m MapToolLookup) Lookup(name string) (*tools.Definition, bool) {
	if m == nil {
		return nil, false
	}
	d, ok := m[name]
	return d, ok
}

type SinkApprover interface {
	ApproveSinkRehydration(ctx context.Context, toolName string, def *tools.Definition) (bool, error)
}

type ScrubObserver func(ctx context.Context, class string, count int)

type Stats struct {
	mu          sync.RWMutex
	classCounts map[string]int64
}

func NewStats() *Stats {
	return &Stats{classCounts: make(map[string]int64)}
}

func (s *Stats) Record(class string, count int) {
	if s == nil || count <= 0 {
		return
	}
	s.mu.Lock()
	s.classCounts[class] += int64(count)
	s.mu.Unlock()
}

func (s *Stats) Snapshot() map[string]int64 {
	if s == nil {
		return map[string]int64{}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]int64, len(s.classCounts))
	maps.Copy(out, s.classCounts)
	return out
}

type turnTaintedContextKey struct{}
type sinkApprovedContextKey struct{}
type privacyModeContextKey struct{}

func WithTurnTainted(ctx context.Context, tainted bool) context.Context {
	return context.WithValue(ctx, turnTaintedContextKey{}, tainted)
}

func TurnTaintedFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	tainted, _ := ctx.Value(turnTaintedContextKey{}).(bool)
	return tainted
}

func WithSinkRehydrationApproved(ctx context.Context, approved bool) context.Context {
	return context.WithValue(ctx, sinkApprovedContextKey{}, approved)
}

func SinkRehydrationApprovedFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	approved, _ := ctx.Value(sinkApprovedContextKey{}).(bool)
	return approved
}

func WithPrivacyMode(ctx context.Context, mode string) context.Context {
	return context.WithValue(ctx, privacyModeContextKey{}, mode)
}

func PrivacyModeFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	mode, _ := ctx.Value(privacyModeContextKey{}).(string)
	return mode
}

type ScrubbingAdapterOptions struct {
	Inner        llm.LLM
	Config       Config
	PersonaMode  string
	EgressZone   string
	SecretScreen secret.Screen
	SecretSource secret.Source
	EdgeAdapter  llm.LLM
	Tools        ToolLookup
	SinkApprover SinkApprover
	Stats        *Stats
	Observer     ScrubObserver
}

type ScrubbingAdapter struct {
	inner        llm.LLM
	cfg          Config
	scrubber     *Scrubber
	personaMode  string
	egressZone   string
	secretScreen secret.Screen
	secretSource secret.Source
	edgeAdapter  llm.LLM
	tools        ToolLookup
	sinkApprover SinkApprover
	stats        *Stats
	observer     ScrubObserver
	nonceSecret  [32]byte
}

func NewScrubbingAdapter(opts *ScrubbingAdapterOptions) (*ScrubbingAdapter, error) {
	if opts == nil || opts.Inner == nil {
		return nil, newError(ErrorCodeInvalidArgument, "scrubbing adapter requires an inner LLM")
	}
	zone := strings.ToLower(strings.TrimSpace(opts.EgressZone))
	if zone == "" {
		zone = model.EgressZoneCloud
	}
	var nonceSecret [32]byte
	if _, err := rand.Read(nonceSecret[:]); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "failed to initialize scrub nonce key", err)
	}
	return &ScrubbingAdapter{
		inner:        opts.Inner,
		cfg:          opts.Config,
		scrubber:     NewScrubber(&opts.Config),
		personaMode:  opts.PersonaMode,
		egressZone:   zone,
		secretScreen: opts.SecretScreen,
		secretSource: opts.SecretSource,
		edgeAdapter:  opts.EdgeAdapter,
		tools:        opts.Tools,
		sinkApprover: opts.SinkApprover,
		stats:        opts.Stats,
		observer:     opts.Observer,
		nonceSecret:  nonceSecret,
	}, nil
}

func (a *ScrubbingAdapter) newScrubMapForRequest(ctx context.Context, req *llm.LLMRequest) (*ScrubMap, error) {
	scopeKey := scrubScopeKey(ctx, req)
	if scopeKey == "" {
		return NewScrubMap()
	}
	mac := hmac.New(sha256.New, a.nonceSecret[:])
	_, _ = mac.Write([]byte(scopeKey))
	sum := mac.Sum(nil)
	return NewScrubMapWithNonce(hex.EncodeToString(sum[:nonceByteLength]))
}

func scrubScopeKey(ctx context.Context, req *llm.LLMRequest) string {
	if id := strings.TrimSpace(model.SessionIDFromContext(ctx)); id != "" {
		return "session:" + id
	}
	if req != nil && req.Config != nil {
		if key := strings.TrimSpace(req.Config.PromptCacheKey); key != "" {
			return "cache:" + key
		}
	}
	return ""
}

func (a *ScrubbingAdapter) Name() string {
	if a == nil || a.inner == nil {
		return ""
	}
	return a.inner.Name()
}

func (a *ScrubbingAdapter) Capabilities() (model.Capabilities, bool) {
	if a == nil || a.inner == nil {
		return model.Capabilities{}, false
	}
	if p, ok := a.inner.(interface {
		Capabilities() (model.Capabilities, bool)
	}); ok {
		return p.Capabilities()
	}
	return model.Capabilities{}, false
}

func (a *ScrubbingAdapter) SupportsVision() bool {
	if a == nil || a.inner == nil {
		return false
	}
	if p, ok := a.inner.(interface{ SupportsVision() bool }); ok {
		return p.SupportsVision()
	}
	return false
}

func (a *ScrubbingAdapter) GenerateContent(ctx context.Context, req *llm.LLMRequest, stream bool) iter.Seq2[*llm.LLMResponse, error] {
	return func(yield func(*llm.LLMResponse, error) bool) {
		if a.egressZone == model.EgressZoneLocal {
			for resp, err := range a.inner.GenerateContent(ctx, req, stream) {
				if !yield(resp, err) {
					return
				}
			}
			return
		}

		ctxMode := PrivacyModeFromContext(ctx)
		if ctxMode == "" {
			ctxMode = model.AdaptiveHintsFromContext(ctx).PrivacyMode
		}
		effectiveMode := ResolveEffectiveMode(a.cfg.EgressScrub, a.personaMode, ctxMode)
		if effectiveMode == ModeLocalOnly {
			yield(nil, newError(ErrorCodeLocalOnlyCloudBlocked, "local_only privacy_mode forbids cloud egress"))
			return
		}
		if effectiveMode == ModeHybrid {
			for resp, err := range a.inner.GenerateContent(ctx, req, stream) {
				if !yield(resp, err) {
					return
				}
			}
			return
		}

		vaultScreen, err := a.resolveSecretScreen(ctx)
		if err != nil {
			yield(nil, wrapError(ErrorCodeSecretBlocked, "secret screening unavailable", err))
			return
		}
		if err := screenRequestSecrets(req, vaultScreen); err != nil {
			yield(nil, err)
			return
		}

		if requestHasNonTextMedia(req) {
			yield(nil, newError(ErrorCodeMediaBlocked, "non-text media parts are blocked under scrub_cloud; route to a local multimodal model instead"))
			return
		}

		var nerTerms []string
		if a.cfg.LocalNEREnabled {
			nerTerms, err = a.extractLocalNERTerms(ctx, req)
			if err != nil {
				yield(nil, err)
				return
			}
		}

		scrubMap, err := a.newScrubMapForRequest(ctx, req)
		if err != nil {
			yield(nil, err)
			return
		}
		scrubbedReq := a.scrubRequest(req, scrubMap, nerTerms)
		for cls, count := range scrubMap.ClassCounts() {
			if a.stats != nil {
				a.stats.Record(cls, count)
			}
			if a.observer != nil {
				a.observer(ctx, cls, count)
			}
		}

		rehydrator := NewStreamRehydrator(scrubMap)
		emittedAnyPartial := false
		for resp, genErr := range a.inner.GenerateContent(ctx, scrubbedReq, stream) {
			if genErr != nil {
				if emittedAnyPartial {
					if flushed := rehydrator.Flush(); flushed != "" {
						_ = yield(&llm.LLMResponse{
							Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: flushed}}},
							Partial: true,
						}, nil)
					}
				}
				yield(nil, genErr)
				return
			}
			if resp == nil {
				continue
			}
			if resp.Partial {
				emittedAnyPartial = true
				rehydrated, hasContent := rehydratePartialResponse(resp, rehydrator)
				if !hasContent {
					continue
				}
				if !yield(rehydrated, nil) {
					return
				}
				continue
			}

			if emittedAnyPartial {
				if flushed := rehydrator.Flush(); flushed != "" {
					if !yield(&llm.LLMResponse{
						Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: flushed}}},
						Partial: true,
					}, nil) {
						return
					}
				}
			}

			rehydratedFinal, rErr := a.rehydrateFinalResponse(ctx, resp, scrubMap)
			if rErr != nil {
				yield(nil, rErr)
				return
			}
			if !yield(rehydratedFinal, nil) {
				return
			}
		}

		if emittedAnyPartial {
			if flushed := rehydrator.Flush(); flushed != "" {
				yield(&llm.LLMResponse{
					Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{Text: flushed}}},
					Partial: true,
				}, nil)
			}
		}
	}
}

type noopSecretScreen struct{}

func (noopSecretScreen) Contains(string) bool { return false }

func (a *ScrubbingAdapter) resolveSecretScreen(ctx context.Context) (secret.Screen, error) {
	if a.secretScreen != nil {
		return a.secretScreen, nil
	}
	if a.secretSource != nil {
		return a.secretSource.Snapshot(ctx)
	}
	return noopSecretScreen{}, nil
}

func screenRequestSecrets(req *llm.LLMRequest, vault secret.Screen) error {
	if req == nil {
		return nil
	}
	if req.Config != nil && req.Config.SystemInstruction != nil {
		if err := screenContentSecrets(req.Config.SystemInstruction, vault); err != nil {
			return err
		}
	}
	for _, c := range req.Contents {
		if err := screenContentSecrets(c, vault); err != nil {
			return err
		}
	}
	return nil
}

func screenContentSecrets(c *llm.Content, vault secret.Screen) error {
	if c == nil {
		return nil
	}
	for _, p := range c.Parts {
		if p == nil {
			continue
		}
		if p.Text != "" {
			if pattern, matched := secret.MatchSensitive(p.Text, vault); matched {
				return errorf(ErrorCodeSecretBlocked, "cloud egress blocked: secret detected (%s)", pattern)
			}
		}
		if p.FunctionCall != nil && p.FunctionCall.Args != nil {
			if err := screenValueSecrets(p.FunctionCall.Args, vault); err != nil {
				return err
			}
		}
		if p.FunctionResponse != nil && p.FunctionResponse.Response != nil {
			if err := screenValueSecrets(p.FunctionResponse.Response, vault); err != nil {
				return err
			}
		}
	}
	return nil
}

func screenValueSecrets(v any, vault secret.Screen) error {
	switch val := v.(type) {
	case string:
		if pattern, matched := secret.MatchSensitive(val, vault); matched {
			return errorf(ErrorCodeSecretBlocked, "cloud egress blocked: secret detected (%s)", pattern)
		}
	case []string:
		for _, elem := range val {
			if pattern, matched := secret.MatchSensitive(elem, vault); matched {
				return errorf(ErrorCodeSecretBlocked, "cloud egress blocked: secret detected (%s)", pattern)
			}
		}
	case map[string]string:
		for k, elem := range val {
			if pattern, matched := secret.MatchSensitive(k, vault); matched {
				return errorf(ErrorCodeSecretBlocked, "cloud egress blocked: secret detected (%s)", pattern)
			}
			if pattern, matched := secret.MatchSensitive(elem, vault); matched {
				return errorf(ErrorCodeSecretBlocked, "cloud egress blocked: secret detected (%s)", pattern)
			}
		}
	case map[string]any:
		for k, elem := range val {
			if pattern, matched := secret.MatchSensitive(k, vault); matched {
				return errorf(ErrorCodeSecretBlocked, "cloud egress blocked: secret detected (%s)", pattern)
			}
			if err := screenValueSecrets(elem, vault); err != nil {
				return err
			}
		}
	case []any:
		for _, elem := range val {
			if err := screenValueSecrets(elem, vault); err != nil {
				return err
			}
		}
	}
	return nil
}

func requestHasNonTextMedia(req *llm.LLMRequest) bool {
	if req == nil {
		return false
	}
	if req.Config != nil && req.Config.SystemInstruction != nil {
		if contentHasNonTextMedia(req.Config.SystemInstruction) {
			return true
		}
	}
	for _, c := range req.Contents {
		if contentHasNonTextMedia(c) {
			return true
		}
	}
	return false
}

func contentHasNonTextMedia(c *llm.Content) bool {
	if c == nil {
		return false
	}
	for _, p := range c.Parts {
		if p == nil {
			continue
		}
		if p.InlineData != nil || p.FileData != nil {
			return true
		}
	}
	return false
}

func (a *ScrubbingAdapter) extractLocalNERTerms(ctx context.Context, req *llm.LLMRequest) ([]string, error) {
	if a.edgeAdapter == nil {
		return nil, newError(ErrorCodeNERUnavailable, "local NER enabled but no edge_route adapter is configured")
	}
	nerCtx, cancel := context.WithTimeout(ctx, a.cfg.EffectiveLocalNERTimeout())
	defer cancel()
	nerCtx = model.EnsureSessionID(nerCtx, "bg:privacy-ner")

	var textBuf strings.Builder
	collectRequestText(req, &textBuf)
	if textBuf.Len() == 0 {
		return nil, nil
	}

	nerReq := &llm.LLMRequest{
		Model: a.edgeAdapter.Name(),
		Contents: []*llm.Content{
			llm.NewContentFromText(
				"Extract personal names, home addresses, and sensitive medical/financial entity strings from the following text. Return ONLY a JSON array of strings.\n\n"+textBuf.String(),
				llm.RoleUser,
			),
		},
	}

	var responseText strings.Builder
	var lastErr error
	for resp, err := range a.edgeAdapter.GenerateContent(nerCtx, nerReq, false) {
		if err != nil {
			lastErr = err
			break
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		for _, p := range resp.Content.Parts {
			if p != nil && p.Text != "" {
				responseText.WriteString(p.Text)
			}
		}
	}
	if lastErr != nil {
		return nil, wrapError(ErrorCodeNERUnavailable, "local NER pass failed", lastErr)
	}
	if err := nerCtx.Err(); err != nil {
		return nil, wrapError(ErrorCodeNERUnavailable, "local NER pass timed out", err)
	}
	raw := strings.TrimSpace(responseText.String())
	if raw == "" {
		return nil, newError(ErrorCodeNERUnavailable, "local NER returned empty response")
	}
	var entities []string
	if err := json.Unmarshal([]byte(raw), &entities); err != nil {
		return nil, wrapError(ErrorCodeNERUnavailable, "local NER returned invalid JSON array", err)
	}
	return entities, nil
}

func collectRequestText(req *llm.LLMRequest, out *strings.Builder) {
	if req == nil {
		return
	}
	if req.Config != nil && req.Config.SystemInstruction != nil {
		collectContentText(req.Config.SystemInstruction, out)
	}
	for _, c := range req.Contents {
		collectContentText(c, out)
	}
}

func collectContentText(c *llm.Content, out *strings.Builder) {
	if c == nil {
		return
	}
	for _, p := range c.Parts {
		if p == nil {
			continue
		}
		if p.Text != "" {
			out.WriteString(p.Text)
			out.WriteByte('\n')
		}
		if p.FunctionCall != nil && p.FunctionCall.Args != nil {
			collectValueText(p.FunctionCall.Args, out)
		}
		if p.FunctionResponse != nil && p.FunctionResponse.Response != nil {
			collectValueText(p.FunctionResponse.Response, out)
		}
	}
}

func collectValueText(v any, out *strings.Builder) {
	switch val := v.(type) {
	case string:
		if val != "" {
			out.WriteString(val)
			out.WriteByte('\n')
		}
	case []string:
		for _, elem := range val {
			if elem != "" {
				out.WriteString(elem)
				out.WriteByte('\n')
			}
		}
	case map[string]string:
		for _, k := range slices.Sorted(maps.Keys(val)) {
			if k != "" {
				out.WriteString(k)
				out.WriteByte('\n')
			}
			if val[k] != "" {
				out.WriteString(val[k])
				out.WriteByte('\n')
			}
		}
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(val)) {
			if k != "" {
				out.WriteString(k)
				out.WriteByte('\n')
			}
			collectValueText(val[k], out)
		}
	case []any:
		for _, elem := range val {
			collectValueText(elem, out)
		}
	}
}

func (a *ScrubbingAdapter) scrubRequest(req *llm.LLMRequest, m *ScrubMap, extraTerms []string) *llm.LLMRequest {
	if req == nil {
		return nil
	}
	cloned := *req
	if req.Config != nil {
		cfgCopy := *req.Config
		if req.Config.SystemInstruction != nil {
			cfgCopy.SystemInstruction = a.scrubContent(req.Config.SystemInstruction, m, extraTerms)
		}
		cloned.Config = &cfgCopy
	}
	if len(req.Contents) > 0 {
		cloned.Contents = make([]*llm.Content, len(req.Contents))
		for i, c := range req.Contents {
			cloned.Contents[i] = a.scrubContent(c, m, extraTerms)
		}
	}
	return &cloned
}

func (a *ScrubbingAdapter) scrubContent(c *llm.Content, m *ScrubMap, extraTerms []string) *llm.Content {
	if c == nil {
		return nil
	}
	out := &llm.Content{
		Role:  c.Role,
		Parts: make([]*llm.Part, len(c.Parts)),
	}
	for i, p := range c.Parts {
		if p == nil {
			continue
		}
		partCopy := *p
		if p.Text != "" {
			partCopy.Text = a.scrubber.ScrubText(p.Text, m, extraTerms...)
		}
		if p.FunctionCall != nil {
			fc := *p.FunctionCall
			if p.FunctionCall.Args != nil {
				fc.Args = a.scrubMapValues(p.FunctionCall.Args, m, extraTerms)
			}
			partCopy.FunctionCall = &fc
		}
		if p.FunctionResponse != nil {
			fr := *p.FunctionResponse
			if p.FunctionResponse.Response != nil {
				fr.Response = a.scrubMapValues(p.FunctionResponse.Response, m, extraTerms)
			}
			partCopy.FunctionResponse = &fr
		}
		out.Parts[i] = &partCopy
	}
	return out
}

func (a *ScrubbingAdapter) scrubMapValues(src map[string]any, m *ScrubMap, extraTerms []string) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	keys := slices.Sorted(maps.Keys(src))
	for _, k := range keys {
		scrubbedKey := a.scrubber.ScrubText(k, m, extraTerms...)
		out[scrubbedKey] = a.scrubAny(src[k], m, extraTerms)
	}
	return out
}

func (a *ScrubbingAdapter) scrubAny(v any, m *ScrubMap, extraTerms []string) any {
	switch val := v.(type) {
	case string:
		return a.scrubber.ScrubText(val, m, extraTerms...)
	case []string:
		out := make([]string, len(val))
		for i, elem := range val {
			out[i] = a.scrubber.ScrubText(elem, m, extraTerms...)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(val))
		for _, k := range slices.Sorted(maps.Keys(val)) {
			out[a.scrubber.ScrubText(k, m, extraTerms...)] = a.scrubber.ScrubText(val[k], m, extraTerms...)
		}
		return out
	case map[string]any:
		return a.scrubMapValues(val, m, extraTerms)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = a.scrubAny(elem, m, extraTerms)
		}
		return out
	default:
		return v
	}
}

func rehydratePartialResponse(resp *llm.LLMResponse, rehydrator *StreamRehydrator) (*llm.LLMResponse, bool) {
	if resp == nil || resp.Content == nil {
		return resp, true
	}
	cloned := *resp
	contentCopy := &llm.Content{
		Role:  resp.Content.Role,
		Parts: make([]*llm.Part, 0, len(resp.Content.Parts)),
	}
	hasContent := false
	for _, p := range resp.Content.Parts {
		if p == nil {
			continue
		}
		partCopy := *p
		if p.Text != "" {
			partCopy.Text = rehydrator.WriteChunk(p.Text)
			if partCopy.Text == "" {
				continue
			}
		}
		hasContent = true
		contentCopy.Parts = append(contentCopy.Parts, &partCopy)
	}
	cloned.Content = contentCopy
	return &cloned, hasContent
}

func (a *ScrubbingAdapter) rehydrateFinalResponse(ctx context.Context, resp *llm.LLMResponse, m *ScrubMap) (*llm.LLMResponse, error) {
	if resp == nil || resp.Content == nil {
		return resp, nil
	}
	cloned := *resp
	contentCopy := &llm.Content{
		Role:  resp.Content.Role,
		Parts: make([]*llm.Part, len(resp.Content.Parts)),
	}
	for i, p := range resp.Content.Parts {
		if p == nil {
			continue
		}
		partCopy := *p
		if p.Text != "" {
			partCopy.Text = RehydrateText(p.Text, m)
		}
		if p.FunctionCall != nil && p.FunctionCall.Args != nil {
			fc := *p.FunctionCall
			if containsPlaceholderAny(fc.Args, m) {
				if err := a.enforceSinkGuard(ctx, fc.Name); err != nil {
					return nil, err
				}
			}
			fc.Args = rehydrateMapValues(fc.Args, m)
			partCopy.FunctionCall = &fc
		}
		contentCopy.Parts[i] = &partCopy
	}
	cloned.Content = contentCopy
	return &cloned, nil
}

func (a *ScrubbingAdapter) enforceSinkGuard(ctx context.Context, toolName string) error {
	var def *tools.Definition
	var found bool
	if a.tools != nil {
		def, found = a.tools.Lookup(toolName)
	}
	isSink := !found || def == nil || def.ReachesNetwork || def.ExternalSink
	if !isSink {
		return nil
	}
	if TurnTaintedFromContext(ctx) {
		return errorf(ErrorCodeSinkRehydrationBlocked, "refused to re-hydrate PII placeholder into network/external sink tool %q during tainted turn", toolName)
	}
	if SinkRehydrationApprovedFromContext(ctx) {
		return nil
	}
	if a.sinkApprover != nil {
		approved, err := a.sinkApprover.ApproveSinkRehydration(ctx, toolName, def)
		if err != nil {
			return wrapError(ErrorCodeSinkApprovalRequired, "sink re-hydration approval failed", err)
		}
		if approved {
			return nil
		}
	}
	return errorf(ErrorCodeSinkApprovalRequired, "owner approval preview is required before re-hydrating PII into network/external sink tool %q", toolName)
}

func containsPlaceholderAny(v any, m *ScrubMap) bool {
	if m == nil || !m.HasPlaceholders() {
		return false
	}
	switch val := v.(type) {
	case string:
		return m.ContainsKnownPlaceholder(val)
	case []string:
		for _, elem := range val {
			if m.ContainsKnownPlaceholder(elem) {
				return true
			}
		}
	case map[string]string:
		for k, elem := range val {
			if m.ContainsKnownPlaceholder(k) || m.ContainsKnownPlaceholder(elem) {
				return true
			}
		}
	case map[string]any:
		for k, elem := range val {
			if m.ContainsKnownPlaceholder(k) || containsPlaceholderAny(elem, m) {
				return true
			}
		}
	case []any:
		for _, elem := range val {
			if containsPlaceholderAny(elem, m) {
				return true
			}
		}
	}
	return false
}

func rehydrateMapValues(src map[string]any, m *ScrubMap) map[string]any {
	if src == nil {
		return nil
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[RehydrateText(k, m)] = rehydrateAny(v, m)
	}
	return out
}

func rehydrateAny(v any, m *ScrubMap) any {
	switch val := v.(type) {
	case string:
		return RehydrateText(val, m)
	case []string:
		out := make([]string, len(val))
		for i, elem := range val {
			out[i] = RehydrateText(elem, m)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(val))
		for k, elem := range val {
			out[RehydrateText(k, m)] = RehydrateText(elem, m)
		}
		return out
	case map[string]any:
		return rehydrateMapValues(val, m)
	case []any:
		out := make([]any, len(val))
		for i, elem := range val {
			out[i] = rehydrateAny(elem, m)
		}
		return out
	default:
		return v
	}
}
