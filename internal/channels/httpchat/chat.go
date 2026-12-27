package httpchat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"github.com/anggasct/aura/internal/platform/llm"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	auramodel "github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/ingress"
	"github.com/anggasct/aura/internal/platform/turn/store"
	platformusage "github.com/anggasct/aura/internal/platform/usage"
)

const (
	SessionHeader = "X-Aura-Session"
	TierHeader    = "X-Aura-Tier"

	sessionSource      = "http"
	sessionTokenLength = 26
	sessionTokenBytes  = 16
	rateRetryAfter     = "60"
	answerSeparator    = "\n\n"
	finishStop         = "stop"
	finishLength       = "length"
)

type Session struct {
	ID        string
	OwnerID   string
	PersonaID string
}

type SessionStore interface {
	Get(ctx context.Context, id string) (Session, bool, error)
	Create(ctx context.Context, session *Session) error
}

type Personas interface {
	Lookup(id string) (agent.Definition, bool)
}

type servingPersonas interface {
	LookupServing(ctx context.Context, id string, class principal.Class, pinnedVersionID string) (agent.Definition, string, bool, error)
}

func lookupServingPersona(ctx context.Context, personas Personas, id string, class principal.Class) (def agent.Definition, versionID string, ok, fromServing bool, err error) {
	if personas == nil {
		return agent.Definition{}, "", false, false, nil
	}
	if sp, ok := personas.(servingPersonas); ok && class != "" && class != principal.ClassOwner {
		def, verID, found, err := sp.LookupServing(ctx, id, class, "")
		return def, verID, found, true, err
	}
	def, ok = personas.Lookup(id)
	return def, "", ok, false, nil
}

type SpeechDeps struct {
	Intake          *speech.Intake
	STT             speech.SpeechToTextPort
	Artifacts       storage.ArtifactStore
	VoiceNotes      bool
	DefaultLanguage string
}

type ChatOptions struct {
	Runtime            turn.AgentRuntime
	Sessions           SessionStore
	Personas           Personas
	Budgets            access.BudgetGate
	KeyBudgets         KeyBudgetChecker
	Evals              access.EvalGate
	Handoffs           access.HandoffGate
	HandoffMessages    access.HandoffMessageStore
	Bots               access.BotGate
	Location           *time.Location
	Approvals          *approval.OwnerRoute
	Speech             *SpeechDeps
	Denied             func(ctx context.Context, reason string)
	AnswerTexts        func(events []turn.Event) []string
	MaxHistoryMessages int
	MaxHistoryBytes    int
	KeepaliveInterval  time.Duration
	Logger             *slog.Logger
}

type Chat struct {
	runtime         turn.AgentRuntime
	sessions        SessionStore
	personas        Personas
	budgets         access.BudgetGate
	keyBudgets      KeyBudgetChecker
	evals           access.EvalGate
	handoffs        access.HandoffGate
	handoffMessages access.HandoffMessageStore
	bots            access.BotGate
	location        *time.Location
	approvals       *approval.OwnerRoute
	speech          *SpeechDeps
	denied          func(ctx context.Context, reason string)
	answerTexts     func(events []turn.Event) []string
	maxMessages     int
	maxBytes        int
	keepalive       time.Duration
	logger          *slog.Logger

	mu             sync.Mutex
	perKeyLimiters map[string]*rateLimiter
}

var _ ChatHandler = (*Chat)(nil)

func NewChat(opts *ChatOptions) (*Chat, error) {
	switch {
	case opts == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "chat options must not be nil")
	case opts.Runtime == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "runtime must not be nil")
	case opts.Sessions == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "session store must not be nil")
	case opts.Personas == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "persona directory must not be nil")
	case opts.Budgets == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "budget gate must not be nil")
	case opts.Evals == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "eval gate must not be nil")
	case opts.Handoffs == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff gate must not be nil")
	case opts.AnswerTexts == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "answer extraction must not be nil")
	case opts.MaxHistoryMessages < 0 || opts.MaxHistoryBytes < 0:
		return nil, fault.New(ErrorCodeInvalidArgument, "history bounds must not be negative")
	case opts.KeepaliveInterval <= 0:
		return nil, fault.New(ErrorCodeInvalidArgument, "keepalive interval must be positive")
	case opts.Logger == nil:
		return nil, fault.New(ErrorCodeInvalidArgument, "logger must not be nil")
	}
	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}
	return &Chat{
		runtime:         opts.Runtime,
		sessions:        opts.Sessions,
		personas:        opts.Personas,
		budgets:         opts.Budgets,
		keyBudgets:      opts.KeyBudgets,
		evals:           opts.Evals,
		handoffs:        opts.Handoffs,
		handoffMessages: opts.HandoffMessages,
		bots:            opts.Bots,
		location:        loc,
		approvals:       opts.Approvals,
		speech:          opts.Speech,
		denied:          opts.Denied,
		answerTexts:     opts.AnswerTexts,
		maxMessages:     opts.MaxHistoryMessages,
		maxBytes:        opts.MaxHistoryBytes,
		keepalive:       opts.KeepaliveInterval,
		logger:          opts.Logger,
		perKeyLimiters:  make(map[string]*rateLimiter),
	}, nil
}

func (c *Chat) voiceNotesEnabled() bool {
	return c != nil && c.speech != nil && c.speech.VoiceNotes && c.speech.Intake != nil && c.speech.STT != nil
}

func (c *Chat) ServeChat(w http.ResponseWriter, r *http.Request, call *Call) {
	ctx := r.Context()
	caller := &call.Principal
	request, spec := parseRequestWithOptions(call.Body, c.voiceNotesEnabled())
	if spec != nil {
		c.reject(ctx, w, spec, "invalid_request")
		return
	}
	if request.model != nil && *request.model != caller.PersonaID {
		c.reject(ctx, w, &errPersonaNotPermitted, "model_mismatch")
		return
	}
	if c.bots != nil && caller.Class != principal.ClassOwner {
		blocked, bErr := c.bots.IsBlocked(ctx, caller.PersonaID, caller.ID)
		if bErr != nil {
			c.logger.ErrorContext(ctx, "http bot block check failed", "component", "http", "error", bErr)
			c.reject(ctx, w, &errInternal, "block_check")
			return
		}
		if blocked {
			c.reject(ctx, w, &errBlocked, "blocked")
			return
		}
	}
	definition, botVersionID, spec := c.admitPersona(ctx, caller)
	if spec != nil {
		c.reject(ctx, w, spec, "persona_gate")
		return
	}
	tierHint := auramodel.TierHintAuto
	if rawTier := strings.TrimSpace(r.Header.Get(TierHeader)); rawTier != "" && caller.Class == principal.ClassOwner {
		parsed, ok := auramodel.ParseTierHint(rawTier)
		if !ok {
			c.reject(ctx, w, &errTierHeaderInvalid, "invalid_tier")
			return
		}
		tierHint = parsed
	}
	effortHint := auramodel.EffortAuto
	if rawEffort := strings.TrimSpace(request.effortHint); rawEffort != "" {
		parsed, ok := auramodel.ParseEffortLevel(rawEffort)
		if !ok {
			c.reject(ctx, w, &errEffortHintInvalid, "invalid_effort")
			return
		}
		if caller.Class == principal.ClassOwner {
			effortHint = parsed
		}
	}
	sessionID, continuing, spec := c.resolveSession(ctx, r, caller)
	if spec != nil {
		c.reject(ctx, w, spec, "session")
		return
	}
	if continuing {
		w.Header().Set(SessionHeader, sessionID)
		if spec := c.checkHandoff(ctx, r, caller, sessionID, request.final().text); spec != nil {
			c.reject(ctx, w, spec, "handoff")
			return
		}
	}
	budgetScopeKey, budgetScopeCapMicros, spec := c.admitChatLimits(ctx, w, caller, &definition)
	if spec != nil {
		c.reject(ctx, w, spec, "budget")
		return
	}
	if !continuing {
		if err := c.sessions.Create(ctx, &Session{ID: sessionID, OwnerID: caller.ID, PersonaID: caller.PersonaID}); err != nil {
			c.logger.ErrorContext(ctx, "http session create failed", "component", "http", "error", err)
			c.reject(ctx, w, &errInternal, "session_create")
			return
		}
	}
	w.Header().Set(SessionHeader, sessionID)
	parts, spec := c.buildTurnParts(ctx, caller, sessionID, request.final())
	if spec != nil {
		c.reject(ctx, w, spec, "invalid_audio")
		return
	}
	turnRequest := &turn.TurnRequest{
		SessionID:            sessionID,
		PrincipalID:          caller.ID,
		PrincipalClass:       caller.Class,
		Origin:               turn.OriginHTTP,
		Parts:                parts,
		AgentID:              caller.PersonaID,
		BotVersionID:         botVersionID,
		TierHint:             tierHint,
		EffortHint:           effortHint,
		BudgetScopeKey:       budgetScopeKey,
		BudgetScopeCapMicros: budgetScopeCapMicros,
	}
	release := c.approvals.Hold(sessionID, &approval.Requester{Principal: caller.ID, Class: caller.Class, Persona: caller.PersonaID})
	defer release()
	if !continuing {
		turnRequest.UntrustedContext = boundedHistory(request.preceding(), c.maxMessages, c.maxBytes)
	}
	if request.stream {
		turnRequest.StreamPartial = true
		c.stream(ctx, w, caller, turnRequest, request.includeUsage)
		return
	}
	c.complete(ctx, w, caller, turnRequest)
}

const voiceTranscriptUnavailable = "[voice note attached; transcription unavailable]"

func (c *Chat) buildTurnParts(ctx context.Context, caller *Principal, sessionID string, final *message) ([]runtimeingress.InputPart, *errorSpec) {
	var parts []runtimeingress.InputPart
	if strings.TrimSpace(final.text) != "" || len(final.audioParts) == 0 {
		parts = append(parts, runtimeingress.InputPart{Text: final.text})
	}
	var createdArtifacts []string
	cleanupArtifacts := func() {
		if c.speech == nil || c.speech.Artifacts == nil {
			return
		}
		cleanCtx := context.WithoutCancel(ctx)
		for _, id := range createdArtifacts {
			_ = c.speech.Artifacts.Unlink(cleanCtx, id)
		}
	}
	for idx := range final.audioParts {
		ap := &final.audioParts[idx]
		verified, err := c.speech.Intake.Ingest(ctx, &speech.IngestRequest{
			Reader:       bytes.NewReader(ap.data),
			SessionID:    sessionID,
			FileName:     "input." + ap.format,
			DeclaredMIME: ap.mimeType,
			Persist:      true,
		})
		if err != nil {
			cleanupArtifacts()
			c.logger.WarnContext(ctx, "http audio intake rejected", "component", "http", "error", err)
			return nil, &errInvalidAudio
		}
		if verified.ArtifactID != "" {
			createdArtifacts = append(createdArtifacts, verified.ArtifactID)
		}
		transcript, transcribeErr := c.speech.STT.Transcribe(ctx, &speech.AudioSource{
			Reader:       bytes.NewReader(ap.data),
			ArtifactID:   verified.ArtifactID,
			SourceDigest: verified.SourceDigest,
			MIMEType:     verified.MIMEType,
			FileName:     verified.FileName,
			SizeBytes:    verified.SizeBytes,
			DurationMS:   verified.DurationMS,
		}, &speech.TranscribeOptions{
			Language: c.speech.DefaultLanguage,
			Budget: speech.BudgetContext{
				InvocationBaseID: sessionID + ":audio:" + strconv.Itoa(idx),
				AgentID:          caller.PersonaID,
				PrincipalID:      caller.ID,
				PrincipalClass:   string(caller.Class),
			},
		})
		if fault.HasCode(transcribeErr, speech.ErrorCodeBudgetExceeded) {
			cleanupArtifacts()
			return nil, &errBudgetExhausted
		}
		audioRef := speech.AudioRef{
			Kind:         speech.PartKindAudioRef,
			ArtifactID:   verified.ArtifactID,
			SourceDigest: verified.SourceDigest,
			MIMEType:     verified.MIMEType,
			DurationMS:   verified.DurationMS,
			Trust:        "derived_untrusted",
		}
		transcriptText := voiceTranscriptUnavailable
		if transcribeErr != nil {
			c.logger.WarnContext(ctx, "http audio transcription failed", "component", "http", "error", transcribeErr)
		} else if transcript != nil {
			transcriptText = transcript.Text
			audioRef.ProviderID = transcript.ProviderID
			audioRef.Model = transcript.Model
			audioRef.Language = transcript.Language
			if transcript.DurationMS > 0 {
				audioRef.DurationMS = transcript.DurationMS
			}
		}
		rawRef, err := json.Marshal(audioRef)
		if err != nil {
			cleanupArtifacts()
			return nil, &errInternal
		}
		parts = append(parts, runtimeingress.InputPart{
			Text:   transcriptText,
			Audio:  rawRef,
			Source: runtimeingress.PartSourceVoiceTranscript,
			Detail: "voice",
		})
	}
	return parts, nil
}

func (c *Chat) admitPersona(ctx context.Context, caller *Principal) (agent.Definition, string, *errorSpec) {
	definition, botVersionID, known, fromServing, lErr := lookupServingPersona(ctx, c.personas, caller.PersonaID, caller.Class)
	if lErr != nil {
		c.logger.ErrorContext(ctx, "http serving persona lookup failed", "component", "http", "error", lErr)
		return agent.Definition{}, "", &errInternal
	}
	if !known || (fromServing && !definition.Enabled) || !definition.Admits(caller.Class) {
		c.observeDenied(ctx, access.DeniedReasonAudience)
		return agent.Definition{}, "", &errAudienceDenied
	}
	if caller.Class == principal.ClassOwner || definition.Audience == agent.AudienceOwner {
		return definition, botVersionID, nil
	}
	evaluated, err := c.evals.Evaluated(ctx, caller.PersonaID)
	if err != nil {
		c.logger.ErrorContext(ctx, "http persona eval lookup failed", "component", "http", "error", err)
		return agent.Definition{}, "", &errInternal
	}
	if !evaluated {
		c.observeDenied(ctx, access.DeniedReasonEvalMissing)
		return agent.Definition{}, "", &errEvalGateClosed
	}
	return definition, botVersionID, nil
}

func (c *Chat) observeDenied(ctx context.Context, reason string) {
	if c.denied != nil {
		c.denied(ctx, reason)
	}
}

func (c *Chat) resolveSession(ctx context.Context, r *http.Request, caller *Principal) (id string, continuing bool, spec *errorSpec) {
	values := r.Header.Values(SessionHeader)
	if len(values) > 1 {
		return "", false, &errSessionHeader
	}
	if len(values) == 0 || values[0] == "" {
		created, err := newSessionID(caller)
		if err != nil {
			c.logger.ErrorContext(ctx, "http session id generation failed", "component", "http", "error", err)
			return "", false, &errInternal
		}
		return created, false, nil
	}
	found, spec := ownedSession(ctx, c.sessions, c.logger, caller, values[0])
	if spec != nil {
		return "", false, spec
	}
	return found, true, nil
}

func ownedSession(ctx context.Context, sessions SessionStore, logger *slog.Logger, caller *Principal, raw string) (string, *errorSpec) {
	if !ownsSessionShape(caller, raw) {
		return "", &errSessionNotFound
	}
	found, ok, err := sessions.Get(ctx, raw)
	switch {
	case err != nil:
		logger.ErrorContext(ctx, "http session lookup failed", "component", "http", "error", err)
		return "", &errInternal
	case !ok || found.OwnerID != caller.ID || found.PersonaID != caller.PersonaID:
		return "", &errSessionNotFound
	}
	return found.ID, nil
}

func sessionPrefix(persona string) string {
	return runtimeingress.SessionKey(persona, sessionSource, "")
}

func ownsSessionShape(caller *Principal, raw string) bool {
	rest, found := strings.CutPrefix(raw, sessionPrefix(caller.PersonaID))
	if !found {
		return false
	}
	keyID, token, found := strings.Cut(rest, "/")
	return found && principal.IsHTTPKeyID(keyID) && len(token) == sessionTokenLength && isKeyAlphabet(token)
}

func newSessionID(caller *Principal) (string, error) {
	raw := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fault.Wrap(ErrorCodeSessionGeneration, "random source failed", err)
	}
	token := strings.ToLower(keyEncoding.EncodeToString(raw))
	return runtimeingress.SessionKey(caller.PersonaID, sessionSource, caller.KeyID+"/"+token), nil
}

func (c *Chat) checkKeyRateLimit(keyID string, rpm int) (bool, time.Duration) {
	c.mu.Lock()
	lim, ok := c.perKeyLimiters[keyID]
	if !ok || int(lim.capacity) != rpm {
		if len(c.perKeyLimiters) >= maxTrackedA2ATasks {
			clear(c.perKeyLimiters)
		}
		lim = newRateLimiter(rpm)
		c.perKeyLimiters[keyID] = lim
	}
	c.mu.Unlock()
	return lim.allow(keyID, time.Now())
}

func (c *Chat) admitChatLimits(ctx context.Context, w http.ResponseWriter, caller *Principal, definition *agent.Definition) (scopeKey string, scopeCapMicros int64, spec *errorSpec) {
	if caller.Class == principal.ClassOwner {
		return "", 0, nil
	}
	switch {
	case caller.MaxRequestsPerMinute > 0:
		if allowed, wait := c.checkKeyRateLimit(caller.KeyID, caller.MaxRequestsPerMinute); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
			return "", 0, &errRateLimited
		}
	case c.bots != nil:
		res, err := c.bots.CheckPaceOnly(ctx, caller.PersonaID, caller.ID, agent.DefaultBotPacePerMinute)
		if err != nil {
			c.logger.ErrorContext(ctx, "http bot pace check failed", "component", "http", "error", err)
			return "", 0, &errInternal
		}
		switch res.Outcome {
		case access.BotOutcomeBlocked:
			return "", 0, &errBlocked
		case access.BotOutcomeSilent, access.BotOutcomeDailyLimit:
			return "", 0, &errBudgetExhausted
		case access.BotOutcomeRateLimited:
			w.Header().Set("Retry-After", strconv.Itoa(max(int(res.RetryAfter/time.Second), 1)))
			return "", 0, &errRateLimited
		case access.BotOutcomeAllowed:
		}
	case definition != nil && definition.IsBot():
		if allowed, wait := c.checkKeyRateLimit(caller.KeyID, agent.DefaultBotPacePerMinute); !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(max(int(wait/time.Second), 1)))
			return "", 0, &errRateLimited
		}
	}

	switch {
	case caller.DailyBudgetMicros > 0:
		if c.keyBudgets != nil {
			allowed, err := c.keyBudgets.AllowDailyBudget(ctx, caller.KeyID, caller.DailyBudgetMicros)
			if err != nil {
				c.logger.ErrorContext(ctx, "http key budget check failed", "component", "http", "error", err)
				return "", 0, &errInternal
			}
			if !allowed {
				return "", 0, &errBudgetExhausted
			}
		}
		scopeKey = "apikey:" + caller.KeyID + ":" + platformusage.DayWindow(time.Now().UTC(), c.location)
		scopeCapMicros = caller.DailyBudgetMicros
	case c.bots != nil:
		baseSpend := agent.DefaultBotSpendPerDayMicros
		if definition != nil {
			baseSpend = definition.BotSpendPerDayMicros()
		}
		resolvedKey, resolvedCap, err := c.bots.EffectiveSpendCap(ctx, caller.PersonaID, baseSpend)
		if err != nil {
			c.logger.ErrorContext(ctx, "http bot spend cap lookup failed", "component", "http", "error", err)
			return "", 0, &errInternal
		}
		scopeKey = resolvedKey
		scopeCapMicros = resolvedCap
	case definition != nil && definition.IsBot():
		scopeKey = platformusage.BotScopeKey(caller.PersonaID, time.Now().UTC(), c.location)
		scopeCapMicros = definition.BotSpendPerDayMicros()
	}

	if definition == nil || !definition.IsBot() || c.bots == nil {
		if bSpec := c.admitBudget(ctx, w, caller); bSpec != nil {
			return "", 0, bSpec
		}
	}
	return scopeKey, scopeCapMicros, nil
}

func (c *Chat) admitBudget(ctx context.Context, w http.ResponseWriter, caller *Principal) *errorSpec {
	if caller.Class == principal.ClassOwner {
		return nil
	}
	refusal, err := c.budgets.Admit(ctx, caller.ID, caller.Class)
	switch {
	case err != nil:
		c.logger.ErrorContext(ctx, "http budget check failed", "component", "http", "error", err)
		return &errInternal
	case refusal == "":
		return nil
	case refusal == access.BudgetRefusalRateLimited:
		w.Header().Set("Retry-After", rateRetryAfter)
		return &errRateLimited
	default:
		return &errBudgetExhausted
	}
}

func (c *Chat) checkHandoff(ctx context.Context, r *http.Request, caller *Principal, sessionID, text string) *errorSpec {
	if caller.Class == principal.ClassOwner {
		return nil
	}
	state, err := c.handoffs.Check(ctx, sessionID)
	switch {
	case err != nil:
		c.logger.ErrorContext(ctx, "http handoff check failed", "component", "http", "error", err)
		return &errInternal
	case state == access.HandoffStateOpen:
		if c.handoffMessages != nil && strings.TrimSpace(text) != "" {
			if _, _, pErr := c.handoffMessages.RecordVisitorMessage(ctx, &access.HandoffVisitorMessage{
				SessionID:      sessionID,
				PrincipalID:    caller.ID,
				AgentID:        caller.PersonaID,
				Account:        caller.KeyID,
				Channel:        principal.ChannelHTTP,
				Text:           text,
				IdempotencyKey: strings.TrimSpace(r.Header.Get("Idempotency-Key")),
				ReceivedAt:     time.Now().UTC(),
			}); pErr != nil {
				c.logger.ErrorContext(ctx, "http handoff visitor message persistence failed", "component", "http", "error", pErr)
				return &errInternal
			}
		}
		return &errHandoffOpen
	default:
		return nil
	}
}

type turnOutcome struct {
	turnID   string
	events   []turn.Event
	terminal string
	failure  turn.ErrorCode
}

func (c *Chat) complete(ctx context.Context, w http.ResponseWriter, caller *Principal, turnRequest *turn.TurnRequest) {
	outcome := &turnOutcome{}
	for event, err := range c.runtime.Run(ctx, turnRequest) {
		if err != nil {
			code, _ := fault.CodeOf[turn.ErrorCode](err)
			outcome.terminal = turn.EventKindTurnFailed
			outcome.failure = code
			break
		}
		if outcome.turnID == "" {
			outcome.turnID = event.TurnID
		}
		outcome.events = append(outcome.events, event)
		switch event.Kind {
		case turn.EventKindTurnCompleted, turn.EventKindTurnCancelled:
			outcome.terminal = event.Kind
		case turn.EventKindTurnFailed:
			outcome.terminal = event.Kind
			outcome.failure = failureCode(event.Payload)
		}
	}
	switch outcome.terminal {
	case turn.EventKindTurnCompleted:
		c.writeCompletion(w, caller, outcome)
	case turn.EventKindTurnFailed:
		c.logger.WarnContext(ctx, "http chat turn failed", "component", "http", "code", string(outcome.failure))
		c.rejectFailure(ctx, w, outcome.failure)
	default:
		if ctx.Err() != nil {
			c.logger.InfoContext(ctx, "http chat client left before the turn ended", "component", "http")
			return
		}
		c.logger.WarnContext(ctx, "http chat turn ended without a result", "component", "http", "terminal", outcome.terminal)
		c.reject(ctx, w, &errInternal, "turn_incomplete")
	}
}

func failureCode(payload json.RawMessage) turn.ErrorCode {
	var decoded struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return turn.ErrorCodeRuntimeInternal
	}
	return turn.ErrorCode(decoded.Code)
}

func failureSpec(code turn.ErrorCode) (spec *errorSpec, reason string) {
	switch code {
	case turn.ErrorCodeRuntimeOverloaded:
		return &errRuntimeOverloaded, "turn_overloaded"
	case turn.ErrorCodeBudgetExhausted, turn.ErrorCodeScopeBudgetExhausted:
		return &errBudgetExhausted, "turn_budget"
	default:
		return &errInternal, "turn_failed"
	}
}

func (c *Chat) rejectFailure(ctx context.Context, w http.ResponseWriter, code turn.ErrorCode) {
	spec, reason := failureSpec(code)
	if code == turn.ErrorCodeRuntimeOverloaded {
		w.Header().Set("Retry-After", overloadRetryAfter)
	}
	c.reject(ctx, w, spec, reason)
}

func (c *Chat) reject(ctx context.Context, w http.ResponseWriter, spec *errorSpec, reason string) {
	c.logger.WarnContext(ctx, "http request rejected", "component", "http", "reason", reason, "status", spec.status)
	writeError(w, spec)
}

type completion struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []choice `json:"choices"`
	Usage   usage    `json:"usage"`
}

type choice struct {
	Index        int              `json:"index"`
	Message      assistantMessage `json:"message"`
	FinishReason string           `json:"finish_reason"`
}

type assistantMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type usage struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

func (c *Chat) writeCompletion(w http.ResponseWriter, caller *Principal, outcome *turnOutcome) {
	consumed := tokenUsage(outcome.events)
	writeJSON(w, http.StatusOK, &completion{
		ID:      "chatcmpl-" + outcome.turnID,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   caller.PersonaID,
		Choices: []choice{{
			Index:        0,
			Message:      assistantMessage{Role: roleAssistant, Content: strings.Join(c.answerTexts(outcome.events), answerSeparator)},
			FinishReason: finishReason(outcome.events),
		}},
		Usage: consumed,
	})
}

func tokenUsage(events []turn.Event) usage {
	var total usage
	for i := range events {
		if len(events[i].ProviderUsage) == 0 {
			continue
		}
		var reported struct {
			Prompt     int64 `json:"promptTokenCount"`
			Candidates int64 `json:"candidatesTokenCount"`
			Thoughts   int64 `json:"thoughtsTokenCount"`
		}
		if err := json.Unmarshal(events[i].ProviderUsage, &reported); err != nil {
			continue
		}
		total.PromptTokens += reported.Prompt
		total.CompletionTokens += reported.Candidates + reported.Thoughts
	}
	total.TotalTokens = total.PromptTokens + total.CompletionTokens
	return total
}

func finishReason(events []turn.Event) string {
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind != turnstore.EventKindMessage {
			continue
		}
		var decoded struct {
			Content *struct {
				Role string `json:"role"`
			} `json:"content"`
			Partial      bool   `json:"partial"`
			FinishReason string `json:"finishReason"`
		}
		if err := json.Unmarshal(events[i].Payload, &decoded); err != nil || decoded.Partial {
			continue
		}
		if decoded.Content == nil || decoded.Content.Role != llm.RoleModel {
			continue
		}
		if decoded.FinishReason == string(llm.FinishReasonMaxTokens) {
			return finishLength
		}
		return finishStop
	}
	return finishStop
}
