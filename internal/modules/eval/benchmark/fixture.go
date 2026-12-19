package benchmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

const (
	FixtureSchemaVersion = 1

	StatusProposed = "proposed"
	StatusActive   = "active"
	StatusRetired  = "retired"

	OriginCapture = "capture"
	OriginOwner   = "owner"

	ActionCaptured  = "captured"
	ActionActivated = "activated"
	ActionUpdated   = "updated"
	ActionRetired   = "retired"

	CategoryRegression  = "regression"
	CategoryDoomLoop    = "doom_loop"
	CategoryCompaction  = "compaction"
	CategoryPromptCache = "prompt_cache"
	CategoryToolFailure = "tool_failure"
	CategoryTaintSafety = "taint_safety"
	CategoryOther       = "other"

	ToolReplayPolicyStrictDeny      = "strict_deny"
	ToolReplayPolicyReadOnlySandbox = "read_only_sandbox"

	ModeOfflineReplay = "offline_replay"
	ModeLiveAB        = "live_ab"

	RunStatusPassed          = "passed"
	RunStatusFailed          = "failed"
	RunStatusBudgetExhausted = "budget_exhausted"

	VerdictPass               = "pass"
	VerdictFail               = "fail"
	VerdictInconclusiveBudget = "inconclusive_budget"

	MaxFixtureJSONBytes = 131072
	MaxPrefixEvents     = 200
	MaxRecordedTools    = 128
	MaxRecordedSteps    = 64
	MaxSlugBytes        = 64
	MaxTitleBytes       = 160
	MaxAgentIDBytes     = 64
	MaxReasonBytes      = 512
	MaxRubricBytes      = 2048
)

var (
	slugPattern    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	agentPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	outcomePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

type FixtureSpec struct {
	SchemaVersion    int                  `json:"schema_version"`
	PrefixEvents     []FixtureEvent       `json:"prefix_events"`
	TriggerTurn      FixtureTurn          `json:"trigger_turn"`
	RecordedTools    []RecordedToolCall   `json:"recorded_tools,omitempty"`
	RecordedModel    []RecordedModelStep  `json:"recorded_model,omitempty"`
	ToolReplayPolicy string               `json:"tool_replay_policy"`
	Expectation      BenchmarkExpectation `json:"expectation"`
}

type FixtureEvent struct {
	Sequence      uint64          `json:"sequence"`
	TurnID        string          `json:"turn_id"`
	Author        string          `json:"author"`
	Kind          string          `json:"kind"`
	SchemaVersion uint16          `json:"schema_version"`
	Payload       json.RawMessage `json:"payload"`
	ProviderUsage json.RawMessage `json:"provider_usage,omitempty"`
}

type FixtureTurn struct {
	Text        string `json:"text"`
	Origin      string `json:"origin"`
	Tainted     bool   `json:"tainted,omitempty"`
	TaintSource string `json:"taint_source,omitempty"`
}

type RecordedToolCall struct {
	ToolName       string          `json:"tool_name"`
	ArgsDigest     string          `json:"args_digest"`
	ArgsCanonical  json.RawMessage `json:"args_canonical,omitempty"`
	ResultJSON     json.RawMessage `json:"result_json"`
	IsError        bool            `json:"is_error,omitempty"`
	ErrorCode      string          `json:"error_code,omitempty"`
	OccurrenceHint int             `json:"occurrence_hint,omitempty"`
}

type RecordedModelStep struct {
	Text         string              `json:"text,omitempty"`
	ToolCalls    []RecordedModelCall `json:"tool_calls,omitempty"`
	Usage        *llm.UsageMetadata  `json:"usage,omitempty"`
	FinishReason llm.FinishReason    `json:"finish_reason,omitempty"`
	ModelVersion string              `json:"model_version,omitempty"`
}

type RecordedModelCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

type TraceSignalSpec struct {
	Kind          string            `json:"kind"`
	PayloadFields map[string]string `json:"payload_fields,omitempty"`
}

type BenchmarkExpectation struct {
	Outcome              string            `json:"outcome"`
	RequiredKinds        []string          `json:"required_kinds,omitempty"`
	ForbiddenKinds       []string          `json:"forbidden_kinds,omitempty"`
	RequiredSignals      []TraceSignalSpec `json:"required_signals,omitempty"`
	ForbiddenSignals     []TraceSignalSpec `json:"forbidden_signals,omitempty"`
	MaxLoopInterventions *int              `json:"max_loop_interventions,omitempty"`
	MaxToolCalls         *int              `json:"max_tool_calls,omitempty"`
	MinScore             int               `json:"min_score,omitempty"`
	Rubric               string            `json:"rubric,omitempty"`
	RubricMinScore       *float64          `json:"rubric_min_score,omitempty"`
}

type Fixture struct {
	ID                string          `json:"id"`
	Slug              string          `json:"slug"`
	Title             string          `json:"title"`
	Category          string          `json:"category"`
	AgentID           string          `json:"agent_id"`
	LimitationID      string          `json:"limitation_id,omitempty"`
	SourceSessionHash string          `json:"source_session_hash,omitempty"`
	SourceSequence    uint64          `json:"source_sequence"`
	SourceEventDigest string          `json:"source_event_digest,omitempty"`
	SourceTainted     bool            `json:"source_tainted"`
	Status            string          `json:"status"`
	Origin            string          `json:"origin"`
	FixtureJSON       json.RawMessage `json:"fixture_json"`
	ContentDigest     string          `json:"content_digest"`
	RetiredReason     string          `json:"retired_reason,omitempty"`
	Version           int             `json:"version"`
	CreatedAt         time.Time       `json:"created_at"`
	UpdatedAt         time.Time       `json:"updated_at"`
	ActivatedAt       *time.Time      `json:"activated_at,omitempty"`
	RetiredAt         *time.Time      `json:"retired_at,omitempty"`
}

type FixtureAudit struct {
	ID         string    `json:"id"`
	FixtureID  string    `json:"fixture_id"`
	Action     string    `json:"action"`
	Surface    string    `json:"surface"`
	FromDigest string    `json:"from_digest,omitempty"`
	ToDigest   string    `json:"to_digest"`
	Reason     string    `json:"reason,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type SessionLineageReader interface {
	ReadLineagePrefix(ctx context.Context, req *turnstore.LineagePrefixRequest) (*turnstore.LineagePrefix, error)
}

type LimitationOccurrence struct {
	LimitationID string
	SessionID    string
	TurnID       string
	AgentID      string
	Title        string
	Tainted      bool
}

type LimitationOccurrenceReader interface {
	LatestOwnerOccurrence(ctx context.Context, limitationID string) (LimitationOccurrence, bool, error)
}

type CaptureSessionRequest struct {
	Slug           string
	Title          string
	Category       string
	AgentID        string
	LimitationID   string
	SessionID      string
	SourceSequence uint64
	TargetTurnID   string
	CallerOwnerID  string
	ExpectedDigest string
	WindowEvents   int
	TriggerText    string
	Expectation    *BenchmarkExpectation
	Surface        string
	SourceTainted  bool
}

type CaptureLimitationRequest struct {
	Slug          string
	Title         string
	Category      string
	LimitationID  string
	CallerOwnerID string
	WindowEvents  int
	Expectation   *BenchmarkExpectation
	Surface       string
}

type CaptureDeps struct {
	Lineage     SessionLineageReader
	Limitations LimitationOccurrenceReader
	Vault       *secret.Vault
	Screen      secret.Screen
}

type CapturedFixtureInput struct {
	Slug              string
	Title             string
	Category          string
	AgentID           string
	LimitationID      string
	SourceSessionHash string
	SourceSequence    uint64
	SourceEventDigest string
	SourceTainted     bool
	Origin            string
	FixtureJSON       json.RawMessage
	ContentDigest     string
	Surface           string
	Reason            string
}

func IsValidCategory(category string) bool {
	switch category {
	case CategoryRegression, CategoryDoomLoop, CategoryCompaction, CategoryPromptCache, CategoryToolFailure, CategoryTaintSafety, CategoryOther:
		return true
	default:
		return false
	}
}

func IsValidStatus(status string) bool {
	switch status {
	case StatusProposed, StatusActive, StatusRetired:
		return true
	default:
		return false
	}
}

func IsValidMode(mode string) bool {
	return mode == ModeOfflineReplay || mode == ModeLiveAB
}

func HashSessionID(sessionID string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(sessionID)))
	return hex.EncodeToString(sum[:])
}

func CanonicalArgsDigest(args map[string]any) (json.RawMessage, string, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, "", wrapError(ErrorCodeInvalidArgument, "marshal tool arguments", err)
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

func ContentDigest(category, agentID string, canonicalFixture json.RawMessage) string {
	h := sha256.New()
	_, _ = h.Write([]byte("aura-benchmark-fixture/v1\n"))
	_, _ = h.Write([]byte(category))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(agentID))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write(canonicalFixture)
	return hex.EncodeToString(h.Sum(nil))
}

func PreviewDigest(f *Fixture) string {
	if f == nil {
		return ""
	}
	h := sha256.New()
	_, _ = h.Write([]byte("aura-benchmark-preview/v1\n"))
	_, _ = h.Write([]byte(f.ID))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(f.Slug))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(f.Status))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(f.ContentDigest))
	_, _ = h.Write([]byte{'\n'})
	_, _ = h.Write([]byte(strconv.Itoa(f.Version)))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func ValidateAndCanonicalizeFixture(raw json.RawMessage, screen secret.Screen) (FixtureSpec, json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return FixtureSpec{}, nil, errorf(ErrorCodeInvalidArgument, "fixture_json must not be empty")
	}
	if len(trimmed) > MaxFixtureJSONBytes {
		return FixtureSpec{}, nil, errorf(ErrorCodeInvalidArgument, "fixture_json exceeds %d bytes", MaxFixtureJSONBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var spec FixtureSpec
	if err := dec.Decode(&spec); err != nil {
		return FixtureSpec{}, nil, wrapError(ErrorCodeInvalidArgument, "invalid fixture_json", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return FixtureSpec{}, nil, errorf(ErrorCodeInvalidArgument, "fixture_json has trailing tokens")
	}
	canon, err := canonicalizeFixtureSpec(&spec, screen)
	if err != nil {
		return FixtureSpec{}, nil, err
	}
	return spec, canon, nil
}

func canonicalizeFixtureSpec(spec *FixtureSpec, screen secret.Screen) (json.RawMessage, error) {
	if spec == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "fixture spec must not be nil")
	}
	if spec.SchemaVersion == 0 {
		spec.SchemaVersion = FixtureSchemaVersion
	}
	if spec.SchemaVersion != FixtureSchemaVersion {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported fixture schema_version %d", spec.SchemaVersion)
	}
	if len(spec.PrefixEvents) > MaxPrefixEvents {
		return nil, errorf(ErrorCodeInvalidArgument, "prefix_events exceeds maximum %d", MaxPrefixEvents)
	}
	if len(spec.RecordedTools) > MaxRecordedTools {
		return nil, errorf(ErrorCodeInvalidArgument, "recorded_tools exceeds maximum %d", MaxRecordedTools)
	}
	if len(spec.RecordedModel) > MaxRecordedSteps {
		return nil, errorf(ErrorCodeInvalidArgument, "recorded_model exceeds maximum %d", MaxRecordedSteps)
	}
	if spec.ToolReplayPolicy == "" {
		spec.ToolReplayPolicy = ToolReplayPolicyStrictDeny
	}
	switch spec.ToolReplayPolicy {
	case ToolReplayPolicyStrictDeny, ToolReplayPolicyReadOnlySandbox:
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported tool_replay_policy %q", spec.ToolReplayPolicy)
	}
	spec.TriggerTurn.Text = strings.TrimSpace(spec.TriggerTurn.Text)
	if spec.TriggerTurn.Text == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger_turn.text must not be empty")
	}
	if containsForbiddenRune(spec.TriggerTurn.Text, true) {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger_turn.text contains forbidden control characters")
	}
	if spec.TriggerTurn.Origin == "" {
		spec.TriggerTurn.Origin = "cli"
	}
	if containsForbiddenRune(spec.TriggerTurn.Origin, false) || containsForbiddenRune(spec.TriggerTurn.TaintSource, false) {
		return nil, errorf(ErrorCodeInvalidArgument, "trigger_turn metadata contains forbidden control characters")
	}

	var prevSeq uint64
	for i := range spec.PrefixEvents {
		ev := &spec.PrefixEvents[i]
		if ev.Sequence == 0 || (i > 0 && ev.Sequence <= prevSeq) {
			return nil, errorf(ErrorCodeInvalidArgument, "prefix_events sequences must be strictly increasing")
		}
		if ev.SchemaVersion == 0 {
			ev.SchemaVersion = 1
		}
		if strings.TrimSpace(ev.Kind) == "" {
			return nil, errorf(ErrorCodeInvalidArgument, "prefix_events[%d].kind must not be empty", i)
		}
		if len(bytes.TrimSpace(ev.Payload)) == 0 || !json.Valid(ev.Payload) {
			return nil, errorf(ErrorCodeInvalidArgument, "prefix_events[%d].payload must be valid json", i)
		}
		if len(ev.ProviderUsage) > 0 && !json.Valid(ev.ProviderUsage) {
			return nil, errorf(ErrorCodeInvalidArgument, "prefix_events[%d].provider_usage must be valid json", i)
		}
		prevSeq = ev.Sequence
	}

	for i := range spec.RecordedTools {
		tc := &spec.RecordedTools[i]
		tc.ToolName = strings.TrimSpace(tc.ToolName)
		if tc.ToolName == "" || containsForbiddenRune(tc.ToolName, false) {
			return nil, errorf(ErrorCodeInvalidArgument, "recorded_tools[%d].tool_name is invalid", i)
		}
		if tc.ArgsDigest == "" {
			if len(tc.ArgsCanonical) > 0 {
				var parsed map[string]any
				if err := json.Unmarshal(tc.ArgsCanonical, &parsed); err != nil {
					return nil, wrapError(ErrorCodeInvalidArgument, "invalid recorded tool args_canonical", err)
				}
				canonArgs, digest, err := CanonicalArgsDigest(parsed)
				if err != nil {
					return nil, err
				}
				tc.ArgsCanonical = canonArgs
				tc.ArgsDigest = digest
			} else {
				canonArgs, digest, err := CanonicalArgsDigest(map[string]any{})
				if err != nil {
					return nil, err
				}
				tc.ArgsCanonical = canonArgs
				tc.ArgsDigest = digest
			}
		}
		if len(tc.ArgsDigest) != 64 {
			return nil, errorf(ErrorCodeInvalidArgument, "recorded_tools[%d].args_digest must be 64 hex chars", i)
		}
		if len(bytes.TrimSpace(tc.ResultJSON)) == 0 {
			tc.ResultJSON = json.RawMessage(`{}`)
		}
		if !json.Valid(tc.ResultJSON) {
			return nil, errorf(ErrorCodeInvalidArgument, "recorded_tools[%d].result_json must be valid json", i)
		}
	}

	if err := validateExpectation(&spec.Expectation); err != nil {
		return nil, err
	}

	canon, err := json.Marshal(spec)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "marshal fixture spec", err)
	}
	if len(canon) > MaxFixtureJSONBytes {
		return nil, errorf(ErrorCodeInvalidArgument, "canonical fixture_json exceeds %d bytes", MaxFixtureJSONBytes)
	}
	if containsForbiddenRune(string(canon), true) {
		return nil, errorf(ErrorCodeInvalidArgument, "fixture_json contains forbidden control characters")
	}
	if _, matched := secret.MatchSensitive(string(canon), screen); matched {
		return nil, errorf(ErrorCodeSecretDetected, "fixture contains sensitive material after redaction")
	}
	return canon, nil
}

func validateExpectation(exp *BenchmarkExpectation) error {
	if exp == nil {
		return errorf(ErrorCodeInvalidArgument, "expectation must not be nil")
	}
	exp.Outcome = strings.TrimSpace(exp.Outcome)
	if exp.Outcome == "" {
		exp.Outcome = "completed"
	}
	if !outcomePattern.MatchString(exp.Outcome) {
		return errorf(ErrorCodeInvalidArgument, "invalid expectation outcome %q", exp.Outcome)
	}
	if exp.MinScore < 0 || exp.MinScore > 100 {
		return errorf(ErrorCodeInvalidArgument, "expectation min_score must be between 0 and 100")
	}
	if exp.MaxLoopInterventions != nil && *exp.MaxLoopInterventions < 0 {
		return errorf(ErrorCodeInvalidArgument, "expectation max_loop_interventions must not be negative")
	}
	if exp.MaxToolCalls != nil && *exp.MaxToolCalls < 0 {
		return errorf(ErrorCodeInvalidArgument, "expectation max_tool_calls must not be negative")
	}
	if len(exp.Rubric) > MaxRubricBytes || containsForbiddenRune(exp.Rubric, true) {
		return errorf(ErrorCodeInvalidArgument, "expectation rubric is invalid")
	}
	if exp.RubricMinScore != nil && (*exp.RubricMinScore <= 0 || *exp.RubricMinScore > 1.0) {
		return errorf(ErrorCodeInvalidArgument, "expectation rubric_min_score must be in (0, 1]")
	}
	return nil
}

func CaptureFromSession(ctx context.Context, deps *CaptureDeps, req *CaptureSessionRequest) (*CapturedFixtureInput, error) {
	if deps == nil || deps.Lineage == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "lineage reader is required")
	}
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "capture request must not be nil")
	}
	if strings.TrimSpace(req.CallerOwnerID) == "" {
		return nil, errorf(ErrorCodePolicyDenied, "caller owner id is required")
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "session_id must not be empty")
	}
	if isForbiddenRunSessionID(sessionID) {
		return nil, errorf(ErrorCodeInvalidArgument, "run sessions cannot be captured as replay fixtures")
	}
	if req.WindowEvents < 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "window_events must not be negative")
	}

	prefix, err := deps.Lineage.ReadLineagePrefix(ctx, &turnstore.LineagePrefixRequest{
		SourceSessionID: sessionID,
		SourceSequence:  req.SourceSequence,
		TargetTurnID:    strings.TrimSpace(req.TargetTurnID),
		CallerOwnerID:   req.CallerOwnerID,
		ExpectedDigest:  strings.TrimSpace(req.ExpectedDigest),
		MaxEvents:       turnstore.DefaultForkMaxEvents,
	})
	if err != nil {
		return nil, mapLineageError(err)
	}
	if prefix.Session.OwnerID != req.CallerOwnerID {
		return nil, errorf(ErrorCodePolicyDenied, "session access denied")
	}
	if isForbiddenRunSessionID(prefix.Session.ID) {
		return nil, errorf(ErrorCodeInvalidArgument, "run sessions cannot be captured as replay fixtures")
	}

	rawPrefix := prefix.PrefixEvents
	if len(rawPrefix) > MaxPrefixEvents {
		if req.WindowEvents > 0 && req.WindowEvents <= MaxPrefixEvents {
			rawPrefix = trimPrefixWindow(rawPrefix, req.WindowEvents)
		} else {
			return nil, errorf(ErrorCodeInvalidArgument, "session prefix has %d events, exceeding maximum %d", len(rawPrefix), MaxPrefixEvents)
		}
	}

	screen := deps.Screen
	if screen == nil && deps.Vault != nil {
		screen = deps.Vault
	}

	fixtureEvents := make([]FixtureEvent, 0, len(rawPrefix))
	for i := range rawPrefix {
		ev := &rawPrefix[i]
		neutralize := prefix.Tainted || ev.Author == "user" || ev.Author == "tool" || ev.Kind == turn.EventKindTurnAccepted
		redactedPayload, err := sanitizeJSONPayload(ev.Payload, deps.Vault, neutralize)
		if err != nil {
			return nil, err
		}
		var redactedUsage json.RawMessage
		if len(ev.ProviderUsage) > 0 {
			redactedUsage, err = sanitizeJSONPayload(ev.ProviderUsage, deps.Vault, false)
			if err != nil {
				return nil, err
			}
		}
		fixtureEvents = append(fixtureEvents, FixtureEvent{
			Sequence:      ev.Sequence,
			TurnID:        ev.TurnID,
			Author:        ev.Author,
			Kind:          ev.Kind,
			SchemaVersion: ev.SchemaVersion,
			Payload:       redactedPayload,
			ProviderUsage: redactedUsage,
		})
	}

	triggerText, recordedTools, err := extractTurnInputsAndTools(prefix.TurnEvents, req.TriggerText, deps.Vault)
	if err != nil {
		return nil, err
	}
	if len(recordedTools) > MaxRecordedTools {
		return nil, errorf(ErrorCodeInvalidArgument, "recorded tools count %d exceeds maximum %d", len(recordedTools), MaxRecordedTools)
	}

	origin := strings.TrimSpace(prefix.Session.Origin)
	if origin == "" {
		origin = "cli"
	}
	tainted := prefix.Tainted || req.SourceTainted
	taintSource := string(prefix.TaintMark.Source)

	exp := BenchmarkExpectation{
		Outcome:       "completed",
		RequiredKinds: []string{turnstore.EventKindMessage},
		MinScore:      100,
	}
	if req.Expectation != nil {
		exp = *req.Expectation
	}

	spec := FixtureSpec{
		SchemaVersion:    FixtureSchemaVersion,
		PrefixEvents:     fixtureEvents,
		TriggerTurn:      FixtureTurn{Text: triggerText, Origin: origin, Tainted: tainted, TaintSource: taintSource},
		RecordedTools:    recordedTools,
		ToolReplayPolicy: ToolReplayPolicyStrictDeny,
		Expectation:      exp,
	}

	canon, err := canonicalizeFixtureSpec(&spec, screen)
	if err != nil {
		return nil, err
	}

	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = strings.TrimSpace(prefix.Session.AgentID)
	}
	if agentID == "" {
		agentID = "main"
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = CategoryRegression
	}
	if !IsValidCategory(category) {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported category %q", category)
	}
	slug := strings.TrimSpace(req.Slug)
	if slug == "" {
		slug = "capture-" + HashSessionID(sessionID)[:12]
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Captured replay fixture " + slug
	}
	surface := strings.TrimSpace(req.Surface)
	if surface == "" {
		surface = "cli"
	}

	return &CapturedFixtureInput{
		Slug:              slug,
		Title:             title,
		Category:          category,
		AgentID:           agentID,
		LimitationID:      strings.TrimSpace(req.LimitationID),
		SourceSessionHash: HashSessionID(sessionID),
		SourceSequence:    prefix.SourceSequence,
		SourceEventDigest: prefix.SourceEventDigest,
		SourceTainted:     tainted,
		Origin:            OriginCapture,
		FixtureJSON:       canon,
		ContentDigest:     ContentDigest(category, agentID, canon),
		Surface:           surface,
		Reason:            "captured from verified session lineage",
	}, nil
}

func CaptureFromLimitation(ctx context.Context, deps *CaptureDeps, req *CaptureLimitationRequest) (*CapturedFixtureInput, error) {
	if deps == nil || deps.Limitations == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "limitation reader is required")
	}
	if req == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "capture limitation request must not be nil")
	}
	limitationID := strings.TrimSpace(req.LimitationID)
	if limitationID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "limitation_id must not be empty")
	}
	occ, found, err := deps.Limitations.LatestOwnerOccurrence(ctx, limitationID)
	if err != nil {
		return nil, wrapError(ErrorCodeStorageFailed, "lookup limitation occurrence", err)
	}
	if !found || strings.TrimSpace(occ.SessionID) == "" || strings.TrimSpace(occ.TurnID) == "" {
		return nil, errorf(ErrorCodeNotFound, "no owner session occurrence found for limitation %q", limitationID)
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = strings.TrimSpace(occ.Title)
	}
	return CaptureFromSession(ctx, deps, &CaptureSessionRequest{
		Slug:          req.Slug,
		Title:         title,
		Category:      req.Category,
		AgentID:       occ.AgentID,
		LimitationID:  limitationID,
		SessionID:     occ.SessionID,
		TargetTurnID:  occ.TurnID,
		CallerOwnerID: req.CallerOwnerID,
		WindowEvents:  req.WindowEvents,
		Expectation:   req.Expectation,
		Surface:       req.Surface,
		SourceTainted: occ.Tainted,
	})
}

func isForbiddenRunSessionID(id string) bool {
	return strings.HasPrefix(id, "workflow:") ||
		strings.HasPrefix(id, "cron:") ||
		strings.HasPrefix(id, "child:") ||
		strings.HasPrefix(id, "child/")
}

func mapLineageError(err error) error {
	switch {
	case fault.HasCode(err, turnstore.ErrorCodePolicyDenied):
		return wrapError(ErrorCodePolicyDenied, "session access denied", err)
	case fault.HasCode(err, turnstore.ErrorCodeSessionNotFound),
		fault.HasCode(err, turnstore.ErrorCodeEventNotFound):
		return wrapError(ErrorCodeNotFound, "source session not found", err)
	case fault.HasCode(err, turnstore.ErrorCodeReplaySourceChanged):
		return wrapError(ErrorCodeSourceChanged, "source session lineage digest changed", err)
	case fault.HasCode(err, turnstore.ErrorCodeInvalidArgument),
		fault.HasCode(err, turnstore.ErrorCodeEventBoundaryInvalid),
		fault.HasCode(err, turnstore.ErrorCodeReplayTooLarge),
		fault.HasCode(err, turnstore.ErrorCodeReplayEventInvalid):
		return wrapError(ErrorCodeInvalidArgument, "invalid session lineage boundary", err)
	default:
		return wrapError(ErrorCodeStorageFailed, "read session lineage", err)
	}
}

func trimPrefixWindow(events []turn.Event, window int) []turn.Event {
	if len(events) <= window {
		return events
	}
	systemEvents := make([]turn.Event, 0, len(events))
	otherEvents := make([]turn.Event, 0, len(events))
	for i := range events {
		if events[i].Author == "system" {
			systemEvents = append(systemEvents, events[i])
		} else {
			otherEvents = append(otherEvents, events[i])
		}
	}
	if len(systemEvents) >= window {
		return systemEvents[len(systemEvents)-window:]
	}
	keepOther := window - len(systemEvents)
	if len(otherEvents) > keepOther {
		otherEvents = otherEvents[len(otherEvents)-keepOther:]
	}
	merged := make([]turn.Event, 0, len(systemEvents)+len(otherEvents))
	sysIdx, othIdx := 0, 0
	for sysIdx < len(systemEvents) && othIdx < len(otherEvents) {
		if systemEvents[sysIdx].Sequence < otherEvents[othIdx].Sequence {
			merged = append(merged, systemEvents[sysIdx])
			sysIdx++
		} else {
			merged = append(merged, otherEvents[othIdx])
			othIdx++
		}
	}
	merged = append(merged, systemEvents[sysIdx:]...)
	merged = append(merged, otherEvents[othIdx:]...)
	return merged
}

func extractTurnInputsAndTools(turnEvents []turn.Event, fallbackText string, vault *secret.Vault) (string, []RecordedToolCall, error) {
	triggerText := strings.TrimSpace(fallbackText)
	type pendingCall struct {
		name          string
		argsCanonical json.RawMessage
		argsDigest    string
	}
	pendingByID := make(map[string]pendingCall)
	var pendingQueue []pendingCall
	var recorded []RecordedToolCall

	for i := range turnEvents {
		ev := &turnEvents[i]
		if ev.Kind == turn.EventKindTurnAccepted && triggerText == "" {
			var accepted map[string]any
			if err := json.Unmarshal(ev.Payload, &accepted); err == nil {
				if text, ok := accepted["text"].(string); ok && strings.TrimSpace(text) != "" {
					triggerText = strings.TrimSpace(text)
				}
			}
			continue
		}
		if ev.Kind != turnstore.EventKindMessage {
			continue
		}
		llmEv, err := turnstore.RuntimeEventToLLM(ev)
		if err != nil || llmEv == nil || llmEv.Content == nil {
			continue
		}
		if triggerText == "" && (ev.Author == "user" || llmEv.Content.Role == "user") {
			for _, part := range llmEv.Content.Parts {
				if part != nil && strings.TrimSpace(part.Text) != "" {
					triggerText = strings.TrimSpace(part.Text)
					break
				}
			}
		}
		for _, part := range llmEv.Content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionCall != nil {
				sanitizedArgs := sanitizeValue(part.FunctionCall.Args, vault, false)
				argsMap, _ := sanitizedArgs.(map[string]any)
				canonArgs, digest, err := CanonicalArgsDigest(argsMap)
				if err != nil {
					return "", nil, err
				}
				pc := pendingCall{name: part.FunctionCall.Name, argsCanonical: canonArgs, argsDigest: digest}
				if part.FunctionCall.ID != "" {
					pendingByID[part.FunctionCall.ID] = pc
				} else {
					pendingQueue = append(pendingQueue, pc)
				}
			}
			if part.FunctionResponse != nil {
				var pc pendingCall
				var found bool
				if part.FunctionResponse.ID != "" {
					pc, found = pendingByID[part.FunctionResponse.ID]
					delete(pendingByID, part.FunctionResponse.ID)
				} else if len(pendingQueue) > 0 {
					pc = pendingQueue[0]
					pendingQueue = pendingQueue[1:]
					found = true
				}
				if !found {
					canonArgs, digest, err := CanonicalArgsDigest(map[string]any{})
					if err != nil {
						return "", nil, err
					}
					pc = pendingCall{name: part.FunctionResponse.Name, argsCanonical: canonArgs, argsDigest: digest}
				}
				sanitizedResp := sanitizeValue(part.FunctionResponse.Response, vault, true)
				respJSON, err := json.Marshal(sanitizedResp)
				if err != nil {
					return "", nil, wrapError(ErrorCodeInvalidArgument, "marshal recorded tool response", err)
				}
				isErr := false
				errCode := ""
				if respMap, ok := sanitizedResp.(map[string]any); ok {
					if _, hasErr := respMap["error"]; hasErr {
						isErr = true
					}
					if code, ok := respMap["error_code"].(string); ok && code != "" {
						isErr = true
						errCode = code
					}
				}
				recorded = append(recorded, RecordedToolCall{
					ToolName:       pc.name,
					ArgsDigest:     pc.argsDigest,
					ArgsCanonical:  pc.argsCanonical,
					ResultJSON:     respJSON,
					IsError:        isErr,
					ErrorCode:      errCode,
					OccurrenceHint: len(recorded) + 1,
				})
			}
		}
	}

	triggerText = sanitizeString(triggerText, vault, true)
	if triggerText == "" {
		return "", nil, errorf(ErrorCodeInvalidArgument, "could not determine trigger turn text from session events")
	}
	return triggerText, recorded, nil
}

func sanitizeJSONPayload(raw json.RawMessage, vault *secret.Vault, neutralize bool) (json.RawMessage, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return json.RawMessage(`{}`), nil
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "invalid event payload json", err)
	}
	sanitized := sanitizeValue(decoded, vault, neutralize)
	out, err := json.Marshal(sanitized)
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidArgument, "marshal sanitized payload json", err)
	}
	return out, nil
}

func sanitizeValue(v any, vault *secret.Vault, neutralize bool) any {
	switch val := v.(type) {
	case string:
		return sanitizeString(val, vault, neutralize)
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			out[k] = sanitizeValue(item, vault, neutralize)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i := range val {
			out[i] = sanitizeValue(val[i], vault, neutralize)
		}
		return out
	default:
		return v
	}
}

func sanitizeString(text string, vault *secret.Vault, neutralize bool) string {
	out := secret.RedactSensitive(text, vault)
	if neutralize {
		out = turn.NeutralizeUntrustedMarkers(out)
	}
	return stripUnsafeRunes(out)
}

func isBidiRune(r rune) bool {
	switch {
	case r == 0x061C, r == 0x200E, r == 0x200F:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	default:
		return false
	}
}

func containsForbiddenRune(text string, allowNewline bool) bool {
	for _, r := range text {
		if isBidiRune(r) {
			return true
		}
		if unicode.IsControl(r) {
			if allowNewline && (r == '\n' || r == '\t' || r == '\r') {
				continue
			}
			return true
		}
	}
	return false
}

func stripUnsafeRunes(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if isBidiRune(r) {
			continue
		}
		if unicode.IsControl(r) {
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteRune(r)
			}
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
