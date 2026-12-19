package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/tools"
)

const (
	outcomeResultKey  = "result"
	outcomeFailureKey = "failure"
)

type recordedFailure struct {
	Class          ResultClass `json:"class"`
	Detail         string      `json:"detail"`
	ErrorCode      string      `json:"error_code,omitempty"`
	RetryAttempts  int         `json:"retry_attempts,omitempty"`
	RetryExhausted bool        `json:"retry_exhausted,omitempty"`
}

var resultClassSkip = []string{
	string(ResultOK),
	string(ResultInvalidArgument),
	string(ResultPolicyDenied),
	string(ResultApprovalRequired),
	string(ResultCapabilityUnavailable),
	string(ResultDeadlineExceeded),
	string(ResultExecutionFailed),
	string(ResultToolTierDenied),
	string(ResultApprovalDisplayTooLarge),
	string(ResultUntrustedInputNoApprover),
	string(ResultUntrustedInputTrustGrant),
	string(ResultOwnerTurnRequired),
	string(ResultFreshApprovalRequired),
}

const (
	maxDiagnosticBytes = 256
	maxErrorCodeBytes  = 64
)

func trimUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		if maxBytes <= 0 {
			return ""
		}
		return s
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end]
}

func sanitizeErrorCode(code string) string {
	return trimUTF8Bytes(strings.TrimSpace(code), maxErrorCodeBytes)
}

func sanitizeDiagnostic(raw string, secrets []string) string {
	if raw == "" {
		return ""
	}
	redacted := string(redact([]byte(raw), secrets))
	single := strings.Join(strings.Fields(redacted), " ")
	return trimUTF8Bytes(single, maxDiagnosticBytes)
}

func extractObservedDiagnostic(err error, secrets []string) string {
	if err == nil {
		return ""
	}
	var fe *fault.Error[ResultClass]
	if errors.As(err, &fe) && fe != nil && fe.Detail != "" {
		return sanitizeDiagnostic(fe.Detail, secrets)
	}
	return sanitizeDiagnostic(err.Error(), secrets)
}

func extractObservedErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var np *NotPerformedError
	if errors.As(err, &np) && np != nil && np.Code != "" {
		return np.Code
	}
	if code, ok := fault.InnerCodeString(err, resultClassSkip...); ok {
		return code
	}
	return ""
}

func boundedTaintSource(request *ToolRequest) string {
	source := request.TaintSource
	if source == "" {
		source = request.TaintMark.Label()
	}
	if len(source) > 120 {
		source = source[:120]
	}
	return source
}

type redactedError struct {
	text  string
	cause error
}

func (e *redactedError) Error() string {
	return e.text
}

func (e *redactedError) Unwrap() error {
	return e.cause
}

func encodeOutcomeResult(result json.RawMessage) ([]byte, error) {
	return json.Marshal(map[string]json.RawMessage{outcomeResultKey: result})
}

func encodeOutcomeFailure(class ResultClass, detail string) ([]byte, error) {
	return encodeOutcomeFailureWithCode(class, detail, "")
}

func encodeOutcomeFailureWithCode(class ResultClass, detail, errorCode string) ([]byte, error) {
	return encodeOutcomeFailureWithMeta(class, detail, errorCode, 0, false)
}

func encodeOutcomeFailureWithMeta(class ResultClass, detail, errorCode string, retryAttempts int, retryExhausted bool) ([]byte, error) {
	return json.Marshal(map[string]recordedFailure{outcomeFailureKey: {
		Class:          class,
		Detail:         detail,
		ErrorCode:      errorCode,
		RetryAttempts:  retryAttempts,
		RetryExhausted: retryExhausted,
	}})
}

func unreadableOutcome() error {
	return errorf(ResultExecutionFailed, "recorded tool outcome is not readable")
}

func decodeOutcome(raw []byte) (json.RawMessage, error) {
	result, _, err := decodeOutcomeWithMeta(raw)
	return result, err
}

func decodeOutcomeWithCode(raw []byte) (json.RawMessage, string, error) {
	result, meta, err := decodeOutcomeWithMeta(raw)
	return result, meta.ErrorCode, err
}

func decodeOutcomeWithMeta(raw []byte) (json.RawMessage, recordedFailure, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 {
		return nil, recordedFailure{}, unreadableOutcome()
	}
	if result, ok := fields[outcomeResultKey]; ok {
		return result, recordedFailure{}, nil
	}
	encoded, ok := fields[outcomeFailureKey]
	if !ok {
		return nil, recordedFailure{}, unreadableOutcome()
	}
	var failure recordedFailure
	if err := json.Unmarshal(encoded, &failure); err != nil || !failure.Class.stable() || failure.Class == ResultOK {
		return nil, recordedFailure{}, unreadableOutcome()
	}
	return nil, failure, fault.New(failure.Class, failure.Detail)
}

func (b *Broker) readOutcome(raw []byte) (json.RawMessage, error) {
	result, _, err := b.readOutcomeWithMeta(raw)
	return result, err
}

func (b *Broker) readOutcomeWithMeta(raw []byte) (json.RawMessage, recordedFailure, error) {
	result, failureMeta, err := decodeOutcomeWithMeta(raw)
	if err == nil {
		return result, recordedFailure{}, nil
	}
	var failure *fault.Error[ResultClass]
	if !errors.As(err, &failure) {
		return nil, failureMeta, err
	}
	return nil, failureMeta, fault.New(failure.Code, string(redact([]byte(failure.Detail), b.secretValues())))
}

func (b *Broker) recordApproval(action func(ctx context.Context) ([]byte, error)) func(ctx context.Context) ([]byte, error) {
	return func(ctx context.Context) ([]byte, error) {
		result, err := action(ctx)
		if err == nil {
			return encodeOutcomeResult(result)
		}
		if ctx.Err() != nil {
			return nil, err
		}
		errorCode := extractObservedErrorCode(err)
		var coded *fault.Error[ResultClass]
		if !errors.As(mapApprovalError(err), &coded) || !coded.Code.stable() {
			return nil, err
		}
		return encodeOutcomeFailureWithCode(coded.Code, string(redact([]byte(coded.Detail), b.secretValues())), errorCode)
	}
}

type journaledTool struct {
	canonical          *ToolRequest
	definition         *tools.Definition
	constraints        approval.Constraints
	adapter            Adapter
	effectful          bool
	externalDispatch   bool
	disableEffectRetry bool
	stateChanging      bool
	idempotentEffect   bool
	allowReadCache     bool
	provider           string
	recovery           Recovery
	reviewerDecisionID string
	reviewerRuleID     string

	liveExecuted   bool
	retryAttempts  int
	retryExhausted bool
	retryReason    string
	retryOutcome   string
	circuitState   string
	dependencyID   string
}

func (b *Broker) runJournaledTool(ctx context.Context, call *journaledTool) (encoded []byte, cacheHit bool, err error) {
	call.liveExecuted = true
	if err := b.contextError(ctx, call.canonical.Deadline); err != nil {
		if ctx.Err() != nil {
			return nil, false, b.interruption(toolKey(call.canonical), ResultDeadlineExceeded, err)
		}
		errorCode := extractObservedErrorCode(err)
		classified := b.classifyExecutionError(ctx, call.canonical, err)
		encoded, encErr := encodeOutcomeFailureWithMeta(classified.Code, classified.Detail, errorCode, call.retryAttempts, call.retryExhausted)
		return encoded, false, encErr
	}
	callCtx, cancel := b.withCallDeadline(ctx, call.canonical.Deadline)
	defer cancel()
	var result ToolResult
	if call.effectful || call.externalDispatch {
		result, err = b.executeEffect(callCtx, call)
	} else {
		result, cacheHit, err = b.executeDirectWithCache(callCtx, call)
	}
	if ctx.Err() != nil && (err != nil || (result.Class != "" && result.Class != ResultOK)) {
		return nil, false, b.interruption(toolKey(call.canonical), result.Class, err)
	}
	if err != nil {
		errorCode := extractObservedErrorCode(err)
		classified := b.classifyExecutionError(ctx, call.canonical, err)
		encoded, encErr := encodeOutcomeFailureWithMeta(classified.Code, classified.Detail, errorCode, call.retryAttempts, call.retryExhausted)
		return encoded, false, encErr
	}
	validatedRefs, refErr := validateResultImageRefs(result.ImageRefs)
	if refErr != nil {
		classified := b.classifyExecutionError(ctx, call.canonical, refErr)
		failure, encErr := encodeOutcomeFailure(classified.Code, classified.Detail)
		return failure, false, encErr
	}
	result.ImageRefs = validatedRefs
	secrets := b.secretValues()
	result.Output = redactOutput(result.Output, secrets)
	result.ErrorCode = sanitizeErrorCode(result.ErrorCode)
	result.Diagnostic = sanitizeDiagnostic(result.Diagnostic, secrets)
	rawResult, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		failure, encErr := encodeOutcomeFailure(ResultExecutionFailed, fmt.Sprintf("tool %q returned output that is not valid JSON", toolKey(call.canonical)))
		return failure, false, encErr
	}
	out, encErr := encodeOutcomeResult(rawResult)
	return out, cacheHit, encErr
}

func (b *Broker) interruption(key string, class ResultClass, err error) error {
	cause := err
	if cause == nil {
		cause = fmt.Errorf("tool %q was interrupted before it finished: its result class is %s", key, class)
	}
	return &redactedError{text: string(redact([]byte(cause.Error()), b.secretValues())), cause: cause}
}
