package capability

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	KindDeterministic = "deterministic"
	KindRubric        = "rubric"

	StatusProposed = "proposed"
	StatusActive   = "active"
	StatusRetired  = "retired"

	OriginOwner = "owner"
	OriginAgent = "agent"

	ActionProposed  = "proposed"
	ActionActivated = "activated"
	ActionUpdated   = "updated"
	ActionRetired   = "retired"

	CheckOperationAvailable = "operation_available"
	CheckToolOffered        = "tool_offered"
	CheckTraceGrade         = "trace_grade"

	MaxSpecBytes                = 16384
	MaxSlugBytes                = 64
	MaxTitleBytes               = 160
	MaxGroupBytes               = 64
	MaxAgentIDBytes             = 64
	MaxReasonBytes              = 512
	MaxTaintBytes               = 120
	MaxTurnBytes                = 1024
	MaxRubricBytes              = 2048
	MaxRubricTurns              = 8
	MaxTraceTurns               = 4
	MaxExpectationKinds         = 32
	MaxExpectationSignals       = 32
	MaxExpectationPayloadFields = 32
	MaxExpectationFieldBytes    = 256

	DefaultAgentProposalsPerHour        = 10
	DefaultAgentProposalsPerSessionHour = 3
)

var (
	slugPattern    = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	groupPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	agentPattern   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	outcomePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

type SignalExpectationSpec struct {
	Kind          string            `json:"kind"`
	PayloadFields map[string]string `json:"payload_fields,omitempty"`
}

type TraceExpectationSpec struct {
	Outcome         string                  `json:"outcome,omitempty"`
	RequiredKinds   []string                `json:"required_kinds,omitempty"`
	ForbiddenKinds  []string                `json:"forbidden_kinds,omitempty"`
	RequiredSignals []SignalExpectationSpec `json:"required_signals,omitempty"`
	MinScore        int                     `json:"min_score,omitempty"`
}

type DeterministicSpec struct {
	Check          string                `json:"check"`
	OperationID    string                `json:"operation_id,omitempty"`
	ToolName       string                `json:"tool_name,omitempty"`
	PrincipalClass string                `json:"principal_class,omitempty"`
	ScriptedTurns  []string              `json:"scripted_turns,omitempty"`
	Expectation    *TraceExpectationSpec `json:"expectation,omitempty"`
}

type RubricSpec struct {
	Turns    []string `json:"turns"`
	Rubric   string   `json:"rubric"`
	MinScore *float64 `json:"min_score,omitempty"`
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
			if allowNewline && (r == '\n' || r == '\t') {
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
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

func truncateUTF8(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}

func sanitizeMetaString(text string, maxBytes int) string {
	cleaned := stripUnsafeRunes(text)
	return truncateUTF8(turn.NeutralizeUntrustedMarkers(cleaned), maxBytes)
}

func ValidateExplicitText(field, text string, maxBytes int, required, allowNewline bool, vault *secret.Vault) (string, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		if required {
			return "", errorf(ErrorCodeInvalidArgument, "%s is required", field)
		}
		return "", nil
	}
	if !utf8.ValidString(trimmed) || containsForbiddenRune(trimmed, allowNewline) {
		return "", errorf(ErrorCodeInvalidArgument, "%s contains invalid control or bidirectional characters", field)
	}
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(trimmed, screen); matched {
		return "", errorf(ErrorCodeSecretDetected, "%s contains sensitive credential material", field)
	}
	neutralized := turn.NeutralizeUntrustedMarkers(trimmed)
	if len(neutralized) > maxBytes {
		return "", errorf(ErrorCodeInvalidArgument, "%s exceeds %d bytes", field, maxBytes)
	}
	return neutralized, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errorf(ErrorCodeInvalidArgument, "invalid spec json: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return errorf(ErrorCodeInvalidArgument, "spec json must contain a single JSON object")
	}
	return nil
}

func ValidateAndCanonicalizeSpec(kind string, raw json.RawMessage, vault *secret.Vault) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", errorf(ErrorCodeInvalidArgument, "spec is required")
	}
	if len(trimmed) > MaxSpecBytes {
		return "", errorf(ErrorCodeInvalidArgument, "spec exceeds %d bytes", MaxSpecBytes)
	}
	rawText := string(trimmed)
	if !utf8.ValidString(rawText) || containsForbiddenRune(rawText, true) {
		return "", errorf(ErrorCodeInvalidArgument, "spec contains invalid control or bidirectional characters")
	}
	var screen secret.Screen
	if vault != nil {
		screen = vault
	}
	if _, matched := secret.MatchSensitive(rawText, screen); matched {
		return "", errorf(ErrorCodeSecretDetected, "spec contains sensitive credential material")
	}

	var encoded []byte
	var err error
	switch kind {
	case KindDeterministic:
		var spec DeterministicSpec
		if err := decodeStrictJSON(trimmed, &spec); err != nil {
			return "", err
		}
		if err := validateDeterministicSpec(&spec, vault); err != nil {
			return "", err
		}
		encoded, err = json.Marshal(spec)
	case KindRubric:
		var spec RubricSpec
		if err := decodeStrictJSON(trimmed, &spec); err != nil {
			return "", err
		}
		if err := validateRubricSpec(&spec, vault); err != nil {
			return "", err
		}
		encoded, err = json.Marshal(spec)
	default:
		return "", errorf(ErrorCodeInvalidArgument, "unsupported eval kind %q", kind)
	}
	if err != nil {
		return "", errorf(ErrorCodeInvalidArgument, "failed to encode canonical spec")
	}
	if len(encoded) > MaxSpecBytes {
		return "", errorf(ErrorCodeInvalidArgument, "canonical spec exceeds %d bytes", MaxSpecBytes)
	}
	canonicalText := string(encoded)
	if !utf8.ValidString(canonicalText) || containsForbiddenRune(canonicalText, true) {
		return "", errorf(ErrorCodeInvalidArgument, "spec contains invalid control or bidirectional characters")
	}
	if _, matched := secret.MatchSensitive(canonicalText, screen); matched {
		return "", errorf(ErrorCodeSecretDetected, "spec contains sensitive credential material")
	}
	return canonicalText, nil
}

func validateDeterministicSpec(spec *DeterministicSpec, vault *secret.Vault) error {
	switch spec.Check {
	case CheckOperationAvailable:
		if spec.ToolName != "" || spec.PrincipalClass != "" || len(spec.ScriptedTurns) > 0 || spec.Expectation != nil {
			return errorf(ErrorCodeInvalidArgument, "deterministic operation_available spec only allows check and operation_id")
		}
		if strings.TrimSpace(spec.OperationID) == "" {
			return errorf(ErrorCodeInvalidArgument, "deterministic operation_available spec requires operation_id")
		}
		opID, err := ValidateExplicitText("spec.operation_id", spec.OperationID, 128, true, false, vault)
		if err != nil {
			return err
		}
		spec.OperationID = opID
	case CheckToolOffered:
		if spec.OperationID != "" || len(spec.ScriptedTurns) > 0 || spec.Expectation != nil {
			return errorf(ErrorCodeInvalidArgument, "deterministic tool_offered spec only allows check, tool_name, and principal_class")
		}
		if strings.TrimSpace(spec.ToolName) == "" {
			return errorf(ErrorCodeInvalidArgument, "deterministic tool_offered spec requires tool_name")
		}
		toolName, err := ValidateExplicitText("spec.tool_name", spec.ToolName, 128, true, false, vault)
		if err != nil {
			return err
		}
		spec.ToolName = toolName
		if spec.PrincipalClass != "" {
			switch spec.PrincipalClass {
			case "owner", "trusted", "public":
			default:
				return errorf(ErrorCodeInvalidArgument, "spec.principal_class must be owner, trusted, or public")
			}
		}
	case CheckTraceGrade:
		if spec.OperationID != "" || spec.ToolName != "" || spec.PrincipalClass != "" {
			return errorf(ErrorCodeInvalidArgument, "deterministic trace_grade spec only allows check, scripted_turns, and expectation")
		}
		if len(spec.ScriptedTurns) < 1 || len(spec.ScriptedTurns) > MaxTraceTurns {
			return errorf(ErrorCodeInvalidArgument, "deterministic trace_grade spec requires 1..%d scripted_turns", MaxTraceTurns)
		}
		for i, t := range spec.ScriptedTurns {
			cleaned, err := ValidateExplicitText("spec.scripted_turns", t, MaxTurnBytes, true, true, vault)
			if err != nil {
				return err
			}
			spec.ScriptedTurns[i] = cleaned
		}
		if spec.Expectation == nil {
			return errorf(ErrorCodeInvalidArgument, "deterministic trace_grade spec requires expectation")
		}
		if err := validateTraceExpectationSpec(spec.Expectation, vault); err != nil {
			return err
		}
	default:
		return errorf(ErrorCodeInvalidArgument, "deterministic spec check must be operation_available, tool_offered, or trace_grade")
	}
	return nil
}

func validateTraceExpectationSpec(exp *TraceExpectationSpec, vault *secret.Vault) error {
	outcome, err := ValidateExplicitText("spec.expectation.outcome", exp.Outcome, 64, true, false, vault)
	if err != nil {
		return err
	}
	if !outcomePattern.MatchString(outcome) {
		return errorf(ErrorCodeInvalidArgument, "spec.expectation.outcome must match ^[a-z][a-z0-9_.-]{0,63}$")
	}
	exp.Outcome = outcome

	if exp.MinScore < 0 || exp.MinScore > 100 {
		return errorf(ErrorCodeInvalidArgument, "spec.expectation.min_score must be in [0, 100]")
	}
	if len(exp.RequiredKinds) > MaxExpectationKinds {
		return errorf(ErrorCodeInvalidArgument, "spec.expectation.required_kinds exceeds %d items", MaxExpectationKinds)
	}
	for i, kind := range exp.RequiredKinds {
		cleaned, err := ValidateExplicitText("spec.expectation.required_kinds", kind, MaxExpectationFieldBytes, true, false, vault)
		if err != nil {
			return err
		}
		exp.RequiredKinds[i] = cleaned
	}
	if len(exp.ForbiddenKinds) > MaxExpectationKinds {
		return errorf(ErrorCodeInvalidArgument, "spec.expectation.forbidden_kinds exceeds %d items", MaxExpectationKinds)
	}
	for i, kind := range exp.ForbiddenKinds {
		cleaned, err := ValidateExplicitText("spec.expectation.forbidden_kinds", kind, MaxExpectationFieldBytes, true, false, vault)
		if err != nil {
			return err
		}
		exp.ForbiddenKinds[i] = cleaned
	}
	if len(exp.RequiredSignals) > MaxExpectationSignals {
		return errorf(ErrorCodeInvalidArgument, "spec.expectation.required_signals exceeds %d items", MaxExpectationSignals)
	}
	for i, sig := range exp.RequiredSignals {
		cleanedKind, err := ValidateExplicitText("spec.expectation.required_signals.kind", sig.Kind, MaxExpectationFieldBytes, true, false, vault)
		if err != nil {
			return err
		}
		exp.RequiredSignals[i].Kind = cleanedKind
		if len(sig.PayloadFields) > MaxExpectationPayloadFields {
			return errorf(ErrorCodeInvalidArgument, "spec.expectation.required_signals.payload_fields exceeds %d entries", MaxExpectationPayloadFields)
		}
		if len(sig.PayloadFields) > 0 {
			cleanedFields := make(map[string]string, len(sig.PayloadFields))
			for k, v := range sig.PayloadFields {
				ck, err := ValidateExplicitText("spec.expectation.required_signals.payload_fields.key", k, MaxExpectationFieldBytes, true, false, vault)
				if err != nil {
					return err
				}
				cv, err := ValidateExplicitText("spec.expectation.required_signals.payload_fields.value", v, MaxExpectationFieldBytes, false, false, vault)
				if err != nil {
					return err
				}
				cleanedFields[ck] = cv
			}
			exp.RequiredSignals[i].PayloadFields = cleanedFields
		}
	}
	return nil
}

func validateRubricSpec(spec *RubricSpec, vault *secret.Vault) error {
	if len(spec.Turns) < 1 || len(spec.Turns) > MaxRubricTurns {
		return errorf(ErrorCodeInvalidArgument, "rubric spec requires 1..%d turns", MaxRubricTurns)
	}
	for i, t := range spec.Turns {
		cleaned, err := ValidateExplicitText("spec.turns", t, MaxTurnBytes, true, true, vault)
		if err != nil {
			return err
		}
		spec.Turns[i] = cleaned
	}
	rubric, err := ValidateExplicitText("spec.rubric", spec.Rubric, MaxRubricBytes, true, true, vault)
	if err != nil {
		return err
	}
	spec.Rubric = rubric
	if spec.MinScore != nil && (*spec.MinScore <= 0 || *spec.MinScore > 1) {
		return errorf(ErrorCodeInvalidArgument, "spec.min_score must be in (0, 1]")
	}
	return nil
}

func ContentDigest(kind, agentID, capabilityGroup, canonicalSpecJSON string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(kind))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(agentID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(capabilityGroup))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(canonicalSpecJSON))
	return hex.EncodeToString(h.Sum(nil))
}

func PreviewDigest(id, status string, version int, contentDigest, requestedSpecDigest, title, reason string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(id))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(status))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strconv.Itoa(version)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(contentDigest))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(requestedSpecDigest))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(title))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(reason))
	return hex.EncodeToString(h.Sum(nil))
}
