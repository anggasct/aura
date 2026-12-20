package turnops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	ReplayModeProviderFree = "provider_free"
	DefaultPolicyVersion   = "v1"
)

type EffectStateReader interface {
	CountByStateForSession(ctx context.Context, sessionID string) (map[string]int, error)
}

type sqliteEffectStateReader struct {
	db *sql.DB
}

func NewSQLiteEffectStateReader(db *sql.DB) EffectStateReader {
	return &sqliteEffectStateReader{db: db}
}

func (r *sqliteEffectStateReader) CountByStateForSession(ctx context.Context, sessionID string) (map[string]int, error) {
	if r == nil || r.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "effect state reader requires a database")
	}
	rows, err := sqlite.Conn(ctx, r.db).QueryContext(ctx,
		`SELECT state, COUNT(*) FROM effect_intent WHERE session_id = ? GROUP BY state`,
		sessionID,
	)
	if err != nil {
		return nil, fmt.Errorf("count effect states for session %s: %w", sessionID, err)
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]int{}
	for rows.Next() {
		var state string
		var count int
		if err := rows.Scan(&state, &count); err != nil {
			return nil, fmt.Errorf("scan effect state for session %s: %w", sessionID, err)
		}
		counts[state] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate effect states for session %s: %w", sessionID, err)
	}
	return counts, nil
}

type ReplayRequest struct {
	SessionID      string
	CallerOwnerID  string
	FromSequence   uint64
	ToSequence     uint64
	ExpectedDigest string
	Mode           string
	MaxEvents      int
	PolicyVersion  string
}

type ReplayResult struct {
	ReplayID               string         `json:"replay_id"`
	SessionID              string         `json:"session_id"`
	FromSequence           uint64         `json:"from_sequence"`
	ToSequence             uint64         `json:"to_sequence"`
	EventCount             int            `json:"event_count"`
	UnrecognizedEventCount int            `json:"unrecognized_event_count"`
	ModelTurns             int            `json:"model_turns"`
	ToolCalls              int            `json:"tool_calls"`
	ApprovalOutcomes       map[string]int `json:"approval_outcomes"`
	EffectStates           map[string]int `json:"effect_states"`
	Tainted                bool           `json:"tainted"`
	SourceDigest           string         `json:"source_digest"`
	PolicyVersion          string         `json:"policy_version"`
	ResultDigest           string         `json:"result_digest"`
}

func loadAuthorizedRangeEvents(ctx context.Context, db *sql.DB, sessionID, callerOwnerID string, fromSeq, toSeq uint64, maxEvents int) (turn.Session, []turn.Event, error) {
	if db == nil {
		return turn.Session{}, nil, errorf(ErrorCodeInvalidArgument, "db must not be nil")
	}
	if sessionID == "" {
		return turn.Session{}, nil, errorf(ErrorCodeInvalidArgument, "session id must not be empty")
	}
	if callerOwnerID == "" {
		return turn.Session{}, nil, fault.New(turnstore.ErrorCodePolicyDenied, "session access denied")
	}
	if toSeq > 0 && fromSeq > toSeq {
		return turn.Session{}, nil, fault.New(turnstore.ErrorCodeEventBoundaryInvalid, "from_sequence must not exceed to_sequence")
	}
	svc := turnstore.NewSessionService(db)
	sess, err := svc.Get(ctx, sessionID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return turn.Session{}, nil, fault.New(turnstore.ErrorCodeSessionNotFound, "session not found")
		}
		return turn.Session{}, nil, err
	}
	if sess.OwnerID != callerOwnerID {
		return turn.Session{}, nil, fault.New(turnstore.ErrorCodePolicyDenied, "session access denied")
	}
	if maxEvents <= 0 {
		maxEvents = DefaultMaxEvents
	}
	var afterSeq uint64
	if fromSeq > 0 {
		afterSeq = fromSeq - 1
	}
	events, err := svc.ListEvents(ctx, sessionID, afterSeq, maxEvents+1)
	if err != nil {
		var parseErr *time.ParseError
		if fault.HasCode(err, turnstore.ErrorCodeEventSchemaVersionInvalid) || errors.As(err, &parseErr) {
			return turn.Session{}, nil, fault.New(turnstore.ErrorCodeReplayEventInvalid, "stored event has invalid structure")
		}
		return turn.Session{}, nil, err
	}
	if toSeq > 0 {
		filtered := events[:0]
		for i := range events {
			if events[i].Sequence <= toSeq {
				filtered = append(filtered, events[i])
			}
		}
		events = filtered
	}
	if len(events) > maxEvents {
		return turn.Session{}, nil, fault.New(turnstore.ErrorCodeReplayTooLarge, "session event range exceeds max_events")
	}
	if len(events) == 0 && (fromSeq > 0 || toSeq > 0) {
		return turn.Session{}, nil, fault.New(turnstore.ErrorCodeEventBoundaryInvalid, "no events exist in requested sequence range")
	}
	return sess, events, nil
}

func ReplaySession(ctx context.Context, db *sql.DB, effects EffectStateReader, req *ReplayRequest) (*ReplayResult, error) {
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "replay request must not be nil")
	}
	mode := strings.TrimSpace(req.Mode)
	if mode != "" && mode != ReplayModeProviderFree {
		return nil, errorf(ErrorCodeReplayModeUnsupported, "replay mode %q is not supported; only provider_free replay is allowed", mode)
	}
	sess, events, err := loadAuthorizedRangeEvents(ctx, db, req.SessionID, req.CallerOwnerID, req.FromSequence, req.ToSequence, req.MaxEvents)
	if err != nil {
		return nil, err
	}
	if err := validateEventStructure(events); err != nil {
		return nil, err
	}
	sourceDigest, err := turnstore.ComputeEventRangeDigest(events)
	if err != nil {
		return nil, err
	}
	if req.ExpectedDigest != "" && req.ExpectedDigest != sourceDigest {
		return nil, fault.New(turnstore.ErrorCodeReplaySourceChanged, "source session event digest does not match expected digest")
	}

	approvalOutcomes := map[string]int{}
	var modelTurns, toolCalls, unrecognized int
	tainted := false

	for i := range events {
		ev := &events[i]
		proj, err := validateAndProjectEvent(ev, sess.OwnerID)
		if err != nil {
			return nil, err
		}
		if !proj.recognized {
			unrecognized++
			continue
		}
		modelTurns += proj.modelTurns
		toolCalls += proj.toolCalls
		if proj.tainted {
			tainted = true
		}
		if proj.approvalOutcome != "" {
			approvalOutcomes[proj.approvalOutcome]++
		}
	}

	var effectiveFrom, effectiveTo uint64
	if len(events) > 0 {
		effectiveFrom = events[0].Sequence
		effectiveTo = events[len(events)-1].Sequence
	}

	if !tainted && effectiveTo > 0 {
		tainted, err = isLineageTaintedAt(ctx, db, req.SessionID, effectiveTo, sess.OwnerID)
		if err != nil {
			return nil, err
		}
	}

	effectStates := map[string]int{}
	if effects != nil {
		effectStates, err = effects.CountByStateForSession(ctx, req.SessionID)
		if err != nil {
			return nil, err
		}
	}
	if effectStates == nil {
		effectStates = map[string]int{}
	}

	policyVersion := req.PolicyVersion
	if policyVersion == "" {
		policyVersion = DefaultPolicyVersion
	}

	canonicalProj := struct {
		SessionID              string         `json:"session_id"`
		FromSequence           uint64         `json:"from_sequence"`
		ToSequence             uint64         `json:"to_sequence"`
		EventCount             int            `json:"event_count"`
		UnrecognizedEventCount int            `json:"unrecognized_event_count"`
		ModelTurns             int            `json:"model_turns"`
		ToolCalls              int            `json:"tool_calls"`
		ApprovalOutcomes       map[string]int `json:"approval_outcomes"`
		EffectStates           map[string]int `json:"effect_states"`
		Tainted                bool           `json:"tainted"`
		SourceDigest           string         `json:"source_digest"`
		PolicyVersion          string         `json:"policy_version"`
	}{
		SessionID:              req.SessionID,
		FromSequence:           effectiveFrom,
		ToSequence:             effectiveTo,
		EventCount:             len(events),
		UnrecognizedEventCount: unrecognized,
		ModelTurns:             modelTurns,
		ToolCalls:              toolCalls,
		ApprovalOutcomes:       approvalOutcomes,
		EffectStates:           effectStates,
		Tainted:                tainted,
		SourceDigest:           sourceDigest,
		PolicyVersion:          policyVersion,
	}
	encodedProj, err := json.Marshal(canonicalProj)
	if err != nil {
		return nil, fmt.Errorf("encode replay projection: %w", err)
	}
	sum := sha256.Sum256(encodedProj)
	hexSum := hex.EncodeToString(sum[:])

	return &ReplayResult{
		ReplayID:               "rpl_" + hexSum[:16],
		SessionID:              req.SessionID,
		FromSequence:           effectiveFrom,
		ToSequence:             effectiveTo,
		EventCount:             len(events),
		UnrecognizedEventCount: unrecognized,
		ModelTurns:             modelTurns,
		ToolCalls:              toolCalls,
		ApprovalOutcomes:       approvalOutcomes,
		EffectStates:           effectStates,
		Tainted:                tainted,
		SourceDigest:           sourceDigest,
		PolicyVersion:          policyVersion,
		ResultDigest:           "sha256:" + hexSum,
	}, nil
}

func validateEventStructure(events []turn.Event) error {
	var prevSeq uint64
	for i := range events {
		ev := &events[i]
		if ev.Sequence == 0 || (i > 0 && ev.Sequence <= prevSeq) {
			return fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %d has non-monotonic sequence %d", i, ev.Sequence))
		}
		if ev.SchemaVersion == 0 {
			return fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has invalid schema_version 0", ev.Sequence))
		}
		if ev.CreatedAt.IsZero() {
			return fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has missing created_at", ev.Sequence))
		}
		if len(bytes.TrimSpace(ev.Payload)) == 0 || !json.Valid(ev.Payload) {
			return fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has invalid payload_json", ev.Sequence))
		}
		if len(bytes.TrimSpace(ev.ProviderUsage)) > 0 && !json.Valid(ev.ProviderUsage) {
			return fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event sequence %d has invalid provider_usage_json", ev.Sequence))
		}
		prevSeq = ev.Sequence
	}
	return nil
}

func isLineageTaintedAt(ctx context.Context, db *sql.DB, sessionID string, atSeq uint64, ownerID string) (bool, error) {
	segments, err := turnstore.ResolveLineage(ctx, db, sessionID)
	if err != nil {
		return false, err
	}
	if len(segments) == 0 {
		return false, nil
	}
	cutoffs := make([]uint64, len(segments))
	cutoffs[len(segments)-1] = atSeq
	for i := len(segments) - 2; i >= 0; i-- {
		cutoffs[i] = min(cutoffs[i+1], segments[i].MaxSequence)
	}
	reader := turnstore.NewTaintReader(db)
	for i := range segments {
		_, found, err := reader.SessionTaintAt(ctx, segments[i].SessionID, cutoffs[i], ownerID)
		if err != nil {
			return false, err
		}
		if found {
			return true, nil
		}
	}
	return false, nil
}

func isKnownReplayKind(kind string) bool {
	switch kind {
	case turnstore.EventKindMessage,
		"approval.required",
		turn.EventKindSessionTainted,
		turnstore.EventKindSessionForked,
		EventKindSessionRewound,
		turnstore.ContextSummaryEventKind,
		turn.EventKindSkillActivated,
		turn.EventKindHookEvaluated,
		turn.EventKindCanvasInteraction,
		"run.checkpoint.v1":
		return true
	}
	return strings.HasPrefix(kind, "turn.") ||
		strings.HasPrefix(kind, "model.") ||
		strings.HasPrefix(kind, "tool.") ||
		strings.HasPrefix(kind, "approval.")
}

type eventProjection struct {
	recognized      bool
	modelTurns      int
	toolCalls       int
	tainted         bool
	approvalOutcome string
}

func validateAndProjectEvent(ev *turn.Event, ownerID string) (eventProjection, error) {
	if !isKnownReplayKind(ev.Kind) {
		return eventProjection{}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(ev.Payload, &obj); err != nil || obj == nil {
		return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s (%s) has invalid object payload", ev.ID, ev.Kind))
	}

	switch {
	case ev.Kind == turnstore.EventKindMessage:
		mt, tc, err := projectMessagePayload(obj)
		if err != nil {
			return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s (%s): %v", ev.ID, ev.Kind, err))
		}
		if mt == 0 && ev.Author != "" && ev.Author != "user" && ev.Author != "system" {
			mt = 1
		}
		return eventProjection{recognized: true, modelTurns: mt, toolCalls: tc}, nil

	case ev.Kind == turnstore.EventKindSessionForked:
		var fp struct {
			ForkID            string `json:"fork_id"`
			SourceSessionID   string `json:"source_session_id"`
			SourceSequence    uint64 `json:"source_sequence"`
			SourceEventDigest string `json:"source_event_digest"`
		}
		if err := json.Unmarshal(ev.Payload, &fp); err != nil || fp.ForkID == "" || fp.SourceSessionID == "" || fp.SourceSequence == 0 || fp.SourceEventDigest == "" {
			return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s has invalid session.forked.v1 payload", ev.ID))
		}
		return eventProjection{recognized: true}, nil

	case ev.Kind == EventKindSessionRewound:
		var rp sessionRewoundPayload
		if err := json.Unmarshal(ev.Payload, &rp); err != nil || rp.CheckpointID == "" || rp.Mode == "" || rp.SourceSessionID == "" {
			return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s has invalid session.rewound.v1 payload", ev.ID))
		}
		return eventProjection{recognized: true}, nil

	case ev.Kind == turn.EventKindTurnSteered:
		sp, ok := turn.DecodeSteerPayload(ev.Payload)
		if !ok || sp.SteerID == "" || sp.TargetTurnID == "" {
			return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s has invalid turn.steered payload", ev.ID))
		}
		return eventProjection{recognized: true}, nil

	case ev.Kind == turn.EventKindSessionTainted:
		mark, ok := turn.DecodeTaintMark(ev.Payload)
		if !ok {
			return eventProjection{recognized: true, tainted: true}, nil
		}
		if mark.Source == turn.TaintSourceOtherPrincipal && ownerID != "" && mark.Principal == ownerID {
			return eventProjection{recognized: true}, nil
		}
		return eventProjection{recognized: true, tainted: true}, nil

	case ev.Kind == turn.EventKindHookEvaluated:
		var hp struct {
			HookID string `json:"hook_id"`
			Event  string `json:"event"`
		}
		if err := json.Unmarshal(ev.Payload, &hp); err != nil || hp.HookID == "" || hp.Event == "" {
			return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s has invalid hook.evaluated.v1 payload", ev.ID))
		}
		return eventProjection{recognized: true}, nil

	case ev.Kind == turn.EventKindCanvasInteraction:
		var cp struct {
			InteractionID string `json:"interaction_id"`
			PanelID       string `json:"panel_id"`
			PanelVersion  int64  `json:"panel_version"`
			ActionID      string `json:"action_id"`
			Tainted       bool   `json:"tainted"`
		}
		if err := json.Unmarshal(ev.Payload, &cp); err != nil || cp.InteractionID == "" || cp.PanelID == "" || cp.ActionID == "" || cp.PanelVersion < 1 {
			return eventProjection{}, fault.New(turnstore.ErrorCodeReplayEventInvalid, fmt.Sprintf("event %s has invalid canvas.interaction.v1 payload", ev.ID))
		}
		return eventProjection{recognized: true, tainted: cp.Tainted}, nil

	case strings.HasPrefix(ev.Kind, "model."):
		if ev.Kind == "model.response" || ev.Kind == "model.completed" || ev.Kind == "model.turn" {
			return eventProjection{recognized: true, modelTurns: 1}, nil
		}
		return eventProjection{recognized: true}, nil

	case strings.HasPrefix(ev.Kind, "tool."):
		if ev.Kind == "tool.call" || ev.Kind == "tool.invoked" || ev.Kind == "tool.requested" {
			return eventProjection{recognized: true, toolCalls: 1}, nil
		}
		return eventProjection{recognized: true}, nil

	case ev.Kind == "approval.required" || strings.HasPrefix(ev.Kind, "approval."):
		outcome := "required"
		for _, field := range []string{"outcome", "decision", "status"} {
			if raw, ok := obj[field]; ok {
				var v string
				if json.Unmarshal(raw, &v) == nil && strings.TrimSpace(v) != "" {
					outcome = strings.TrimSpace(v)
					break
				}
			}
		}
		return eventProjection{recognized: true, approvalOutcome: outcome}, nil

	default:
		return eventProjection{recognized: true}, nil
	}
}

func projectMessagePayload(obj map[string]json.RawMessage) (modelTurns, toolCalls int, err error) {
	rawContent, ok := obj["content"]
	if !ok || len(rawContent) == 0 || string(rawContent) == "null" {
		return 0, 0, nil
	}
	var content struct {
		Role  string            `json:"role"`
		Parts []json.RawMessage `json:"parts"`
	}
	if err := json.Unmarshal(rawContent, &content); err != nil {
		return 0, 0, fmt.Errorf("invalid content: %w", err)
	}
	if content.Role == "model" || content.Role == "assistant" {
		modelTurns = 1
	}
	for _, rawPart := range content.Parts {
		var part map[string]json.RawMessage
		if err := json.Unmarshal(rawPart, &part); err != nil {
			return 0, 0, fmt.Errorf("invalid content part: %w", err)
		}
		if fc, hasFC := part["functionCall"]; hasFC && len(fc) > 0 && string(fc) != "null" {
			toolCalls++
		}
	}
	return modelTurns, toolCalls, nil
}
