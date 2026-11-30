package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	outcomeResultKey  = "result"
	outcomeFailureKey = "failure"
)

type recordedFailure struct {
	Class     ResultClass `json:"class"`
	Detail    string      `json:"detail"`
	ErrorCode string      `json:"error_code,omitempty"`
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
	return json.Marshal(map[string]recordedFailure{outcomeFailureKey: {Class: class, Detail: detail, ErrorCode: errorCode}})
}

func unreadableOutcome() error {
	return errorf(ResultExecutionFailed, "recorded tool outcome is not readable")
}

func decodeOutcome(raw []byte) (json.RawMessage, error) {
	result, _, err := decodeOutcomeWithCode(raw)
	return result, err
}

func decodeOutcomeWithCode(raw []byte) (json.RawMessage, string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != 1 {
		return nil, "", unreadableOutcome()
	}
	if result, ok := fields[outcomeResultKey]; ok {
		return result, "", nil
	}
	encoded, ok := fields[outcomeFailureKey]
	if !ok {
		return nil, "", unreadableOutcome()
	}
	var failure recordedFailure
	if err := json.Unmarshal(encoded, &failure); err != nil || !failure.Class.stable() || failure.Class == ResultOK {
		return nil, "", unreadableOutcome()
	}
	return nil, failure.ErrorCode, fault.New(failure.Class, failure.Detail)
}

func (b *Broker) readOutcome(raw []byte) (json.RawMessage, error) {
	result, _, err := b.readOutcomeWithCode(raw)
	return result, err
}

func (b *Broker) readOutcomeWithCode(raw []byte) (json.RawMessage, string, error) {
	result, errorCode, err := decodeOutcomeWithCode(raw)
	if err == nil {
		return result, "", nil
	}
	var failure *fault.Error[ResultClass]
	if !errors.As(err, &failure) {
		return nil, errorCode, err
	}
	return nil, errorCode, fault.New(failure.Code, string(redact([]byte(failure.Detail), b.secretValues())))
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
	canonical   *ToolRequest
	constraints approval.Constraints
	adapter     Adapter
	effectful   bool
	provider    string
	recovery    Recovery
}

func (b *Broker) runJournaledTool(ctx context.Context, call *journaledTool) ([]byte, error) {
	if err := contextError(ctx, call.canonical.Deadline); err != nil {
		if ctx.Err() != nil {
			return nil, b.interruption(toolKey(call.canonical), ResultDeadlineExceeded, err)
		}
		errorCode := extractObservedErrorCode(err)
		classified := b.classifyExecutionError(ctx, call.canonical, err)
		return encodeOutcomeFailureWithCode(classified.Code, classified.Detail, errorCode)
	}
	callCtx, cancel := withCallDeadline(ctx, call.canonical.Deadline)
	defer cancel()
	var result ToolResult
	var err error
	if call.effectful {
		result, err = b.executeEffect(callCtx, call)
	} else {
		result, err = call.adapter(callCtx, call.canonical, call.constraints)
	}
	if ctx.Err() != nil && (err != nil || (result.Class != "" && result.Class != ResultOK)) {
		return nil, b.interruption(toolKey(call.canonical), result.Class, err)
	}
	if err != nil {
		errorCode := extractObservedErrorCode(err)
		classified := b.classifyExecutionError(ctx, call.canonical, err)
		return encodeOutcomeFailureWithCode(classified.Code, classified.Detail, errorCode)
	}
	result.Output = redactOutput(result.Output, b.secretValues())
	encoded, err := json.Marshal(result)
	if err != nil {
		return encodeOutcomeFailure(ResultExecutionFailed, fmt.Sprintf("tool %q returned output that is not valid JSON", toolKey(call.canonical)))
	}
	return encodeOutcomeResult(encoded)
}

func (b *Broker) interruption(key string, class ResultClass, err error) error {
	cause := err
	if cause == nil {
		cause = fmt.Errorf("tool %q was interrupted before it finished: its result class is %s", key, class)
	}
	return &redactedError{text: string(redact([]byte(cause.Error()), b.secretValues())), cause: cause}
}
