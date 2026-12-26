package limitation

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/telemetry"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	repeatedRequestWindow      = 15 * time.Minute
	repeatedRequestHistory     = 5
	repeatedRequestMaxSessions = 256
	repeatedRequestMinChars    = 24
	repeatedRequestThreshold   = 0.80
)

type recentOwnerTurn struct {
	tokens    map[string]struct{}
	timestamp time.Time
}

type ModuleDeps struct {
	Store        *SQLiteStore
	Config       *Config
	Vault        *secret.Vault
	LearnChecker SessionLearnChecker
	Logger       *slog.Logger
	Telemetry    *telemetry.LimitationRecorder
	Now          func() time.Time
}

type Module struct {
	store        *SQLiteStore
	cfg          *Config
	vault        *secret.Vault
	learnChecker SessionLearnChecker
	logger       *slog.Logger
	telemetry    *telemetry.LimitationRecorder
	now          func() time.Time

	mu      sync.Mutex
	history map[string][]recentOwnerTurn
}

func NewModule(deps *ModuleDeps) (*Module, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "limitation module requires a store")
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = Default()
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Module{
		store:        deps.Store,
		cfg:          cfg,
		vault:        deps.Vault,
		learnChecker: deps.LearnChecker,
		logger:       logger,
		telemetry:    deps.Telemetry,
		now:          now,
		history:      map[string][]recentOwnerTurn{},
	}, nil
}

func (m *Module) Store() *SQLiteStore {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Module) Behaviors() []operation.Behavior {
	return Behaviors()
}

func (m *Module) ObserveTool(ctx context.Context, obs *toolbroker.Observation) {
	if m == nil || m.store == nil || m.cfg == nil || !m.cfg.Enabled || obs == nil {
		return
	}
	if !m.isSessionLearnEnabled(ctx, obs.SessionID) {
		return
	}
	if strings.HasPrefix(obs.OperationID, "limitations.") || strings.HasPrefix(obs.OperationID, "evals.") {
		return
	}
	if obs.Approval == toolbroker.ApprovalApproved {
		key := ""
		if obs.TurnID != "" || obs.IdempotencyKey != "" {
			key = fmt.Sprintf("approval:%s:%s:%s", obs.TurnID, obs.ToolName, obs.IdempotencyKey)
		}
		recorded, err := m.store.RecordApproval(ctx, &ApprovalInput{
			AgentID:        obs.AgentID,
			ToolName:       obs.ToolName,
			OperationID:    obs.OperationID,
			IdempotencyKey: key,
			Threshold:      m.cfg.ApprovalFrictionThreshold,
			Window:         time.Duration(m.cfg.ApprovalFrictionWindow),
			MaxOccurrences: m.cfg.MaxOccurrencesPerEntry,
		})
		if err != nil {
			m.logger.WarnContext(ctx, "limitation approval friction record failed", "component", "limitation", "error", err)
		} else if recorded {
			m.telemetry.RecordLimitation(ctx, OriginObserved, CategoryApprovalFriction, StatusOpen, false)
		}
	}

	in, ok := m.mapToolObservation(obs)
	if !ok {
		return
	}
	res, err := m.store.Record(ctx, in)
	if err != nil {
		m.logger.WarnContext(ctx, "limitation tool observation record failed", "component", "limitation", "error", err)
		return
	}
	if !res.Deduplicated {
		m.telemetry.RecordLimitation(ctx, OriginObserved, in.Category, res.Status, false)
	}
}

func (m *Module) RecordDependencyQuarantine(ctx context.Context, kind, id, reason string, epoch uint64) {
	if m == nil || m.store == nil || m.cfg == nil || !m.cfg.Enabled {
		return
	}
	safeKind := sanitizeMetaString(kind, 32)
	if safeKind == "" {
		safeKind = "dependency"
	}
	safeID := sanitizeMetaString(secret.RedactSensitive(id, m.vault), 64)
	if safeID == "" {
		safeID = "unknown"
	}
	redactedReason := sanitizeMetaString(secret.RedactSensitive(reason, m.vault), 96)
	if redactedReason == "" {
		redactedReason = "crash_loop"
	}
	res, err := m.store.Record(ctx, &RecordInput{
		Category:        CategoryToolFailure,
		CapabilityGroup: "runtime",
		SignalKind:      SignalToolError,
		SubjectKey:      sanitizeMetaString(fmt.Sprintf("dependency:%s:%s:quarantined", safeKind, safeID), MaxSubjectKeyBytes),
		Origin:          OriginObserved,
		Status:          StatusOpen,
		Severity:        SeverityHigh,
		Summary:         sanitizeMetaString(fmt.Sprintf("%s dependency %s quarantined after crash loop (%s)", safeKind, safeID, redactedReason), MaxSummaryBytes),
		PrincipalClass:  principal.ClassOwner,
		ErrorCode:       string(resilience.ErrCircuitOpen),
		IdempotencyKey:  sanitizeMetaString(fmt.Sprintf("resilience:quarantine:%s:%s:%d", safeKind, safeID, epoch), 256),
		MaxOccurrences:  m.cfg.MaxOccurrencesPerEntry,
	})
	if err != nil {
		m.logger.WarnContext(ctx, "limitation quarantine record failed", "component", "limitation", "dependency_kind", safeKind, "dependency_id", safeID, "error", err)
		return
	}
	if !res.Deduplicated {
		m.telemetry.RecordLimitation(ctx, OriginObserved, CategoryToolFailure, res.Status, false)
	}
}

type VerifierFailureInput struct {
	RunID       string
	SessionID   string
	AgentID     string
	Round       int
	ReasonCode  string
	Tainted     bool
	TaintSource string
}

func (m *Module) RecordVerifierFailure(ctx context.Context, in *VerifierFailureInput) {
	if m == nil || m.store == nil || m.cfg == nil || !m.cfg.Enabled || in == nil {
		return
	}
	if !m.isSessionLearnEnabled(ctx, in.SessionID) {
		return
	}
	reason := sanitizeMetaString(in.ReasonCode, 64)
	if reason == "" {
		reason = "invalid_format"
	}
	runID := sanitizeMetaString(in.RunID, 128)
	var idemKey string
	if runID != "" {
		idemKey = sanitizeMetaString(fmt.Sprintf("cc-verify-fail:%s:r%d", runID, in.Round), 256)
	}
	taintSource := ""
	if in.Tainted {
		taintSource = sanitizeMetaString(in.TaintSource, MaxTaintBytes)
		if taintSource == "" {
			taintSource = "command_center"
		}
	}
	res, err := m.store.Record(ctx, &RecordInput{
		Category:          CategoryToolFailure,
		CapabilityGroup:   "center",
		SignalKind:        SignalToolError,
		SubjectKey:        sanitizeMetaString("cc_verify_proposal:"+reason, MaxSubjectKeyBytes),
		Origin:            OriginObserved,
		Status:            StatusOpen,
		Severity:          SeverityMedium,
		Summary:           sanitizeMetaString(fmt.Sprintf("Command center verifier failed closed (%s)", reason), MaxSummaryBytes),
		OccurrenceTainted: in.Tainted,
		OccurrenceTaint:   taintSource,
		PrincipalClass:    principal.ClassOwner,
		AgentID:           sanitizeMetaString(in.AgentID, 64),
		SessionID:         in.SessionID,
		ToolName:          "cc_verify_proposal",
		ErrorCode:         reason,
		IdempotencyKey:    idemKey,
		MaxOccurrences:    m.cfg.MaxOccurrencesPerEntry,
	})
	if err != nil {
		m.logger.WarnContext(ctx, "limitation verifier failure record failed", "component", "limitation", "reason_code", reason, "error", err)
		return
	}
	if !res.Deduplicated {
		m.telemetry.RecordLimitation(ctx, OriginObserved, CategoryToolFailure, res.Status, false)
	}
}

type StaffCheckFailureInput struct {
	GroupID     string
	SessionID   string
	AgentID     string
	Round       int
	ReasonCode  string
	Tainted     bool
	TaintSource string
}

func (m *Module) RecordStaffCheckFailure(ctx context.Context, in *StaffCheckFailureInput) {
	if m == nil || m.store == nil || m.cfg == nil || !m.cfg.Enabled || in == nil {
		return
	}
	if !m.isSessionLearnEnabled(ctx, in.SessionID) {
		return
	}
	reason := sanitizeMetaString(in.ReasonCode, 64)
	if reason == "" {
		reason = "invalid_format"
	}
	groupID := sanitizeMetaString(in.GroupID, 128)
	var idemKey string
	if groupID != "" {
		idemKey = sanitizeMetaString(fmt.Sprintf("staff-check-fail:%s:r%d", groupID, in.Round), 256)
	}
	taintSource := ""
	if in.Tainted {
		taintSource = sanitizeMetaString(in.TaintSource, MaxTaintBytes)
		if taintSource == "" {
			taintSource = "staff_group"
		}
	}
	res, err := m.store.Record(ctx, &RecordInput{
		Category:          CategoryToolFailure,
		CapabilityGroup:   "staff",
		SignalKind:        SignalToolError,
		SubjectKey:        sanitizeMetaString("staff_check:"+reason, MaxSubjectKeyBytes),
		Origin:            OriginObserved,
		Status:            StatusOpen,
		Severity:          SeverityMedium,
		Summary:           sanitizeMetaString(fmt.Sprintf("Team work check unavailable (%s)", reason), MaxSummaryBytes),
		OccurrenceTainted: in.Tainted,
		OccurrenceTaint:   taintSource,
		PrincipalClass:    principal.ClassOwner,
		AgentID:           sanitizeMetaString(in.AgentID, 64),
		SessionID:         in.SessionID,
		ToolName:          "staff_check",
		ErrorCode:         reason,
		IdempotencyKey:    idemKey,
		MaxOccurrences:    m.cfg.MaxOccurrencesPerEntry,
	})
	if err != nil {
		m.logger.WarnContext(ctx, "limitation staff check failure record failed", "component", "limitation", "reason_code", reason, "error", err)
		return
	}
	if !res.Deduplicated {
		m.telemetry.RecordLimitation(ctx, OriginObserved, CategoryToolFailure, res.Status, false)
	}
}

func isIgnoredControlFlowError(code string) bool {
	switch code {
	case "operation_preview_stale", "operation_confirmation_invalid", "operation_rate_limited", "effect_in_progress", "exec_nonzero_exit":
		return true
	default:
		return false
	}
}

func (m *Module) mapToolObservation(obs *toolbroker.Observation) (*RecordInput, bool) {
	if obs.Class == toolbroker.ResultOK || obs.Class == toolbroker.ResultInvalidArgument {
		return nil, false
	}
	target := obs.OperationID
	if target == "" {
		target = obs.ToolName
	}
	if target == "" {
		target = "unknown"
	}
	group := inferCapabilityGroup(obs.OperationID, obs.ToolName)

	var category, signalKind, status, severity, subject, summary string
	switch {
	case obs.Class == toolbroker.ResultCapabilityUnavailable:
		category = CategoryMissingCapability
		signalKind = SignalCapabilityUnavailable
		status = StatusOpen
		severity = SeverityMedium
		subject = target
		summary = "Capability unavailable for " + target
	case obs.ErrorCode == "source_unsupported" || obs.ErrorCode == "model_capability_unsupported":
		category = CategoryUnsupportedSource
		signalKind = SignalUnsupportedSource
		status = StatusOpen
		severity = SeverityMedium
		subject = target + ":" + obs.ErrorCode
		summary = fmt.Sprintf("Unsupported source or capability for %s (%s)", target, obs.ErrorCode)
	case obs.Approval == toolbroker.ApprovalRejected:
		category = CategoryPolicyBlock
		signalKind = SignalApprovalDenied
		status = StatusByDesign
		severity = SeverityLow
		subject = target
		summary = "Owner denied approval for " + target
	case obs.Class == toolbroker.ResultPolicyDenied,
		obs.Class == toolbroker.ResultToolTierDenied,
		obs.Class == toolbroker.ResultUntrustedInputNoApprover,
		obs.Class == toolbroker.ResultUntrustedInputTrustGrant,
		obs.Class == toolbroker.ResultOwnerTurnRequired,
		obs.Class == toolbroker.ResultFreshApprovalRequired:
		category = CategoryPolicyBlock
		signalKind = SignalPolicyDenied
		status = StatusByDesign
		severity = SeverityLow
		subject = target + ":" + string(obs.Class)
		summary = fmt.Sprintf("Policy blocked %s (%s)", target, obs.Class)
	case obs.Class == toolbroker.ResultExecutionFailed || obs.Class == toolbroker.ResultDeadlineExceeded:
		if isIgnoredControlFlowError(obs.ErrorCode) {
			return nil, false
		}
		category = CategoryToolFailure
		signalKind = SignalToolError
		status = StatusOpen
		codeOrClass := obs.ErrorCode
		if codeOrClass == "" {
			codeOrClass = string(obs.Class)
		}
		switch {
		case obs.ErrorCode == string(resilience.ErrCircuitOpen) || obs.ErrorCode == string(resilience.ErrQuarantined):
			severity = SeverityHigh
			subject = target + ":dependency_circuit_open"
			safeDep := sanitizeMetaString(secret.RedactSensitive(obs.DependencyID, m.vault), 64)
			if safeDep == "" {
				safeDep = target
			}
			summary = fmt.Sprintf("Tool %s blocked by open dependency circuit (%s)", target, safeDep)
		case obs.RetryExhausted:
			severity = SeverityHigh
			subject = target + ":" + codeOrClass + ":retries_exhausted"
			summary = fmt.Sprintf("Tool %s failed after %d retries (%s)", target, obs.RetryAttempts, codeOrClass)
		default:
			severity = SeverityLow
			subject = target + ":" + codeOrClass
			summary = fmt.Sprintf("Tool %s failed (%s)", target, codeOrClass)
		}
	default:
		return nil, false
	}

	errOrClass := obs.ErrorCode
	if errOrClass == "" {
		errOrClass = string(obs.Class)
	}
	pClass := obs.PrincipalClass
	if pClass == "" {
		pClass = principal.ClassOwner
	}
	var idempotencyKey string
	if pClass == principal.ClassOwner {
		if obs.TurnID != "" {
			idempotencyKey = fmt.Sprintf("tool:%s:%s:%s", obs.TurnID, obs.ToolName, errOrClass)
		}
	} else {
		idempotencyKey = fmt.Sprintf("nonowner:%s:%s:%s:%d", obs.AgentID, obs.ToolName, obs.Class, m.now().UTC().Unix()/60)
	}

	var detail, excerpt string
	if pClass == principal.ClassOwner && !obs.Tainted && obs.Diagnostic != "" && diagnosticCategoryAllowed(category) {
		detail = SanitizeObservedText(obs.Diagnostic, MaxDetailBytes, m.vault)
		excerpt = SanitizeObservedText(obs.Diagnostic, MaxExcerptBytes, m.vault)
	}

	return &RecordInput{
		Category:          category,
		CapabilityGroup:   group,
		SignalKind:        signalKind,
		SubjectKey:        sanitizeMetaString(subject, MaxSubjectKeyBytes),
		Origin:            OriginObserved,
		Status:            status,
		Severity:          severity,
		Summary:           sanitizeMetaString(summary, MaxSummaryBytes),
		Detail:            detail,
		EntryTainted:      false,
		EntryTaintSource:  "",
		OccurrenceTainted: obs.Tainted,
		OccurrenceTaint:   sanitizeMetaString(obs.TaintSource, MaxTaintBytes),
		PrincipalClass:    pClass,
		AgentID:           sanitizeMetaString(obs.AgentID, 64),
		TurnOrigin:        sanitizeMetaString(string(obs.Origin), 64),
		SessionID:         obs.SessionID,
		TurnID:            obs.TurnID,
		ToolName:          sanitizeMetaString(obs.ToolName, 128),
		ErrorCode:         sanitizeMetaString(errOrClass, 64),
		Excerpt:           excerpt,
		IdempotencyKey:    sanitizeMetaString(idempotencyKey, 256),
		MaxOccurrences:    m.cfg.MaxOccurrencesPerEntry,
	}, true
}

func diagnosticCategoryAllowed(category string) bool {
	return category == CategoryToolFailure || category == CategoryMissingCapability || category == CategoryUnsupportedSource
}

func (m *Module) AfterTurnOutcome(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, events []turn.Event) error {
	if m == nil || m.store == nil || m.cfg == nil {
		return errorf(ErrorCodeInvalidArgument, "limitation module is not initialized")
	}
	if !m.cfg.Enabled || req == nil {
		return nil
	}
	if !m.isSessionLearnEnabled(ctx, req.SessionID) {
		return nil
	}
	if outcome.ErrorCode != "" {
		in, ok := m.mapTurnError(req, outcome.ErrorCode)
		if !ok {
			return nil
		}
		res, err := m.store.Record(ctx, in)
		if err != nil {
			m.logger.WarnContext(ctx, "limitation turn outcome record failed", "component", "limitation", "error", err)
			return nil
		}
		if !res.Deduplicated {
			m.telemetry.RecordLimitation(ctx, OriginObserved, in.Category, res.Status, false)
		}
		return nil
	}
	m.checkRepeatedRequest(ctx, req, events)
	return nil
}

func (m *Module) mapTurnError(req *turn.TurnRequest, code turn.ErrorCode) (*RecordInput, bool) {
	var category, signalKind, status, severity, summary string
	switch code {
	case turn.ErrorCodeBudgetExhausted, turn.ErrorCodeToolBudgetExhausted, turn.ErrorCodeContextBudgetExceeded:
		category = CategoryBudgetLimit
		signalKind = SignalBudgetExceeded
		status = StatusByDesign
		severity = SeverityLow
		summary = fmt.Sprintf("Turn hit budget limit (%s)", code)
	case turn.ErrorCodeModelCapabilityUnsupported:
		category = CategoryUnsupportedSource
		signalKind = SignalUnsupportedSource
		status = StatusOpen
		severity = SeverityMedium
		summary = fmt.Sprintf("Model capability unsupported (%s)", code)
	case turn.ErrorCodeSkillUnavailable:
		category = CategoryMissingCapability
		signalKind = SignalCapabilityUnavailable
		status = StatusOpen
		severity = SeverityMedium
		summary = fmt.Sprintf("Skill unavailable (%s)", code)
	case turn.ErrorCodeWebOnlyUnavailable:
		category = CategoryPolicyBlock
		signalKind = SignalPolicyDenied
		status = StatusByDesign
		severity = SeverityLow
		summary = fmt.Sprintf("Web-only mode unavailable (%s)", code)
	case turn.ErrorCodeTurnDeadlineExceeded:
		category = CategoryToolFailure
		signalKind = SignalTurnFailed
		status = StatusOpen
		severity = SeverityMedium
		summary = fmt.Sprintf("Turn deadline exceeded (%s)", code)
	case turn.ErrorCodeTurnCancelled, turn.ErrorCodeRuntimeOverloaded, turn.ErrorCodeStorageUnavailable, turn.ErrorCodeDeliveryFailed:
		return nil, false
	default:
		return nil, false
	}

	pClass := req.PrincipalClass
	if pClass == "" {
		pClass = principal.ClassOwner
	}
	var idempotencyKey string
	if pClass == principal.ClassOwner {
		if req.TurnID != "" {
			idempotencyKey = fmt.Sprintf("turn:%s:%s", req.TurnID, code)
		}
	} else {
		idempotencyKey = fmt.Sprintf("nonowner:%s:turn:%s:%d", req.AgentID, code, m.now().UTC().Unix()/60)
	}
	return &RecordInput{
		Category:          category,
		CapabilityGroup:   "general",
		SignalKind:        signalKind,
		SubjectKey:        sanitizeMetaString("turn:"+string(code), MaxSubjectKeyBytes),
		Origin:            OriginObserved,
		Status:            status,
		Severity:          severity,
		Summary:           sanitizeMetaString(summary, MaxSummaryBytes),
		Detail:            "",
		EntryTainted:      false,
		EntryTaintSource:  "",
		OccurrenceTainted: false,
		PrincipalClass:    pClass,
		AgentID:           sanitizeMetaString(req.AgentID, 64),
		TurnOrigin:        sanitizeMetaString(string(req.Origin), 64),
		SessionID:         req.SessionID,
		TurnID:            req.TurnID,
		ErrorCode:         sanitizeMetaString(string(code), 64),
		Excerpt:           "",
		IdempotencyKey:    sanitizeMetaString(idempotencyKey, 256),
		MaxOccurrences:    m.cfg.MaxOccurrencesPerEntry,
	}, true
}

func extractRequestText(req *turn.TurnRequest) string {
	var parts []string
	for i := range req.Parts {
		if text := strings.TrimSpace(req.Parts[i].Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func (m *Module) checkRepeatedRequest(ctx context.Context, req *turn.TurnRequest, events []turn.Event) {
	if req.PrincipalClass != principal.ClassOwner || req.SessionID == "" || !hasAssistantReply(events) {
		return
	}
	if !m.isSessionLearnEnabled(ctx, req.SessionID) {
		return
	}
	trimmed := extractRequestText(req)
	if len(trimmed) < repeatedRequestMinChars || strings.HasPrefix(trimmed, "/") {
		return
	}
	tokens := tokenize(trimmed)
	if len(tokens) == 0 {
		return
	}
	now := m.now().UTC()
	cutoff := now.Add(-repeatedRequestWindow)

	m.mu.Lock()
	for sid, entries := range m.history {
		if len(entries) == 0 || entries[len(entries)-1].timestamp.Before(cutoff) {
			delete(m.history, sid)
		}
	}
	prev := m.history[req.SessionID]
	kept := prev[:0]
	matched := false
	for _, entry := range prev {
		if entry.timestamp.Before(cutoff) {
			continue
		}
		kept = append(kept, entry)
		if jaccardSimilarity(tokens, entry.tokens) >= repeatedRequestThreshold {
			matched = true
		}
	}
	kept = append(kept, recentOwnerTurn{tokens: tokens, timestamp: now})
	if len(kept) > repeatedRequestHistory {
		kept = kept[len(kept)-repeatedRequestHistory:]
	}
	if len(m.history) >= repeatedRequestMaxSessions {
		if _, exists := m.history[req.SessionID]; !exists {
			var oldestSID string
			var oldestTime time.Time
			for sid, entries := range m.history {
				ts := entries[len(entries)-1].timestamp
				if oldestSID == "" || ts.Before(oldestTime) {
					oldestSID = sid
					oldestTime = ts
				}
			}
			if oldestSID != "" {
				delete(m.history, oldestSID)
			}
		}
	}
	m.history[req.SessionID] = kept
	m.mu.Unlock()

	if !matched {
		return
	}
	mark, admTainted := req.AdmissionTaint()
	isTainted := req.Tainted() || admTainted
	taintSource := ""
	if admTainted {
		taintSource = sanitizeMetaString(string(mark.Source), MaxTaintBytes)
	}
	excerpt := ""
	if !isTainted {
		excerpt = SanitizeObservedText(trimmed, MaxExcerptBytes, m.vault)
	}
	idempotencyKey := ""
	if req.TurnID != "" {
		idempotencyKey = "turn:" + req.TurnID + ":repeated_request"
	}
	agentID := sanitizeMetaString(req.AgentID, 64)
	if agentID == "" {
		agentID = "main"
	}
	res, err := m.store.Record(ctx, &RecordInput{
		Category:          CategoryOwnerCorrection,
		CapabilityGroup:   "general",
		SignalKind:        SignalRepeatedRequest,
		SubjectKey:        sanitizeMetaString("agent:"+agentID+":repeated_request", MaxSubjectKeyBytes),
		Origin:            OriginObserved,
		Status:            StatusOpen,
		Severity:          SeverityMedium,
		Summary:           "Owner repeated a similar request in the same session",
		OccurrenceTainted: isTainted,
		OccurrenceTaint:   taintSource,
		PrincipalClass:    principal.ClassOwner,
		AgentID:           sanitizeMetaString(req.AgentID, 64),
		TurnOrigin:        sanitizeMetaString(string(req.Origin), 64),
		SessionID:         req.SessionID,
		TurnID:            req.TurnID,
		Excerpt:           excerpt,
		IdempotencyKey:    sanitizeMetaString(idempotencyKey, 256),
		MaxOccurrences:    m.cfg.MaxOccurrencesPerEntry,
	})
	if err != nil {
		m.logger.WarnContext(ctx, "limitation repeated request record failed", "component", "limitation", "error", err)
		return
	}
	if !res.Deduplicated {
		m.telemetry.RecordLimitation(ctx, OriginObserved, CategoryOwnerCorrection, res.Status, false)
	}
}

func hasAssistantReply(events []turn.Event) bool {
	for i := range events {
		if events[i].Author == "assistant" || events[i].Author == "model" || events[i].Kind == turn.EventKindMessageCompleted || events[i].Kind == "turn.message" {
			return true
		}
	}
	return false
}

func tokenize(text string) map[string]struct{} {
	tokens := map[string]struct{}{}
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			tokens[b.String()] = struct{}{}
			b.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return tokens
}

func jaccardSimilarity(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func inferCapabilityGroup(operationID, toolName string) string {
	if operationID != "" {
		if group, _, ok := strings.Cut(operationID, "."); ok && groupPattern.MatchString(group) {
			return group
		}
	}
	switch {
	case strings.HasPrefix(toolName, "mcp_"):
		return "mcp"
	case strings.HasPrefix(toolName, "plugin_"):
		return "plugin"
	case strings.HasPrefix(toolName, "github_"):
		return "github"
	case strings.HasPrefix(toolName, "web_"):
		return "web"
	case strings.HasPrefix(toolName, "browser_"):
		return "browser"
	case toolName == "code_execute":
		return "codeexec"
	case toolName == "exec":
		return "shellexec"
	case toolName == "read_file" || toolName == "write_file" || toolName == "edit_file" || toolName == "delete_file" || toolName == "move_file" || toolName == "list_dir" || toolName == "grep_search" || toolName == "find_files":
		return "filesystem"
	case strings.HasPrefix(toolName, "email_"):
		return "email"
	case strings.HasPrefix(toolName, "workflow_"):
		return "workflow"
	case toolName == "spawn_child" || toolName == "wait_children" || toolName == "message_child":
		return "children"
	default:
		return "general"
	}
}
