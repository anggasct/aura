package child

import (
	"bytes"
	stdcontext "context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

type StartPayload struct {
	ChildID    string `json:"child_id"`
	SessionID  string `json:"session_id"`
	DurableKey string `json:"durable_key"`
	Generation int    `json:"generation"`
	Task       string `json:"task"`
}

type RunRequest struct {
	ChildID    string
	SessionID  string
	Generation int
	Deadline   time.Time
	Task       string
}

type Executor interface {
	RunSession(ctx stdcontext.Context, req *RunRequest) (Result, error)
	CancelSession(ctx stdcontext.Context, sessionID string) error
}

type Result struct {
	Status        string    `json:"status"`
	Output        string    `json:"output"`
	Artifacts     []string  `json:"artifacts"`
	TokensUsed    int64     `json:"tokens_used"`
	CostMicros    int64     `json:"cost_micros"`
	CompletedAt   time.Time `json:"completed_at"`
	ChildID       string    `json:"child_id"`
	SessionID     string    `json:"session_id"`
	ContextDigest string    `json:"context_digest"`
	DurableKey    string    `json:"durable_key"`
	SourceRange   string    `json:"source_range"`
	Model         string    `json:"model"`
	PromptVersion string    `json:"prompt_version"`
	Trust         string    `json:"trust"`
	ErrorCode     string    `json:"error_code,omitempty"`
	ErrorMessage  string    `json:"error_message,omitempty"`
	FailedTool    string    `json:"failed_tool,omitempty"`
}

type Handler struct {
	runs          HandlerRuns
	exec          Executor
	signaler      Signaler
	launcher      Launcher
	taintReader   TaintReader
	vault         *secret.Vault
	logger        *slog.Logger
	onSettle      func(childID string, generation int, state string)
	onStateChange func(childID string, state string)
	onOutbox      func()
}

type Signaler interface {
	SignalChild(ctx stdcontext.Context, durableKey, signal string, payload []byte) error
}

type HandlerRuns interface {
	SetState(ctx stdcontext.Context, id, state string, now time.Time) error
	GetRun(ctx stdcontext.Context, id string) (HandlerRun, bool, error)
}

type HandlerGenerationState interface {
	SetStateForGeneration(ctx stdcontext.Context, id string, generation int, state string, now time.Time) error
}

type HandlerResultStore interface {
	SetResult(ctx stdcontext.Context, id string, result *Result, now time.Time) error
}

type HandlerSettler interface {
	Settle(ctx stdcontext.Context, id string, generation int, state string, result *Result, now time.Time) error
}

type HandlerOutcomeSettler interface {
	SettleWithOutcome(ctx stdcontext.Context, id string, generation int, state string, result *Result, tainted bool, now time.Time) (SettleOutcome, error)
}

type HandlerRun struct {
	ID                string
	SessionID         string
	State             string
	Deadline          time.Time
	GrantsJSON        string
	BudgetJSON        string
	TokensUsed        int64
	CostMicros        int64
	ContextDigest     string
	DurableKey        string
	ParentInvocation  string
	Generation        int
	Background        bool
	AgentID           string
	ParentSessionID   string
	ParentOrigin      string
	ParentReplyJSON   string
	ParentWakeupDepth int
	ParentTainted     bool
	ParentTaintSource string
}

type HandlerDeps struct {
	Runs          HandlerRuns
	Exec          Executor
	Signaler      Signaler
	Launcher      Launcher
	TaintReader   TaintReader
	Vault         *secret.Vault
	Logger        *slog.Logger
	OnSettle      func(childID string, generation int, state string)
	OnStateChange func(childID string, state string)
	OnOutbox      func()
}

func NewHandler(deps *HandlerDeps) (*Handler, error) {
	if deps == nil {
		return nil, errNilArgument("deps")
	}
	if deps.Runs == nil {
		return nil, errNilArgument("runs")
	}
	if deps.Exec == nil {
		return nil, errNilArgument("executor")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Handler{
		runs:          deps.Runs,
		exec:          deps.Exec,
		signaler:      deps.Signaler,
		launcher:      deps.Launcher,
		taintReader:   deps.TaintReader,
		vault:         deps.Vault,
		logger:        logger,
		onSettle:      deps.OnSettle,
		onStateChange: deps.OnStateChange,
		onOutbox:      deps.OnOutbox,
	}, nil
}

var (
	ErrNonResumable         = errors.New("child: non-resumable attempt")
	errGenerationSuperseded = errors.New("child: generation superseded")
)

func parseStartPayload(raw []byte) (StartPayload, error) {
	var payload StartPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return StartPayload{}, fmt.Errorf("child: decode start payload: %w", err)
	}
	if strings.TrimSpace(payload.ChildID) == "" || strings.TrimSpace(payload.SessionID) == "" {
		return StartPayload{}, Errorf(ErrorCodeChildInvalid, "child start payload is incomplete")
	}
	if payload.Generation < 0 {
		return StartPayload{}, Errorf(ErrorCodeChildInvalid, "child generation must not be negative")
	}
	if payload.Generation == 0 {
		payload.Generation = 1
	}
	if utf8.RuneCountInString(payload.Task) > maxTaskChars {
		return StartPayload{}, Errorf(ErrorCodeChildInvalid, "child task length is out of range")
	}
	return payload, nil
}

func terminalFor(result *Result, err error) string {
	if err != nil {
		if errors.Is(err, stdcontext.DeadlineExceeded) {
			return StatusDeadline
		}
		if errors.Is(err, stdcontext.Canceled) {
			return StatusCancelled
		}
		if errors.Is(err, ErrNonResumable) {
			return StatusInterrupted
		}
		return StatusFailed
	}
	switch result.Status {
	case "completed":
		return StatusSucceeded
	case "cancelled":
		return StatusCancelled
	case "deadline":
		return StatusDeadline
	case "interrupted":
		return StatusInterrupted
	default:
		return StatusFailed
	}
}

func isTerminalState(state string) bool {
	switch state {
	case StatusSucceeded, StatusFailed, StatusCancelled, StatusDeadline, StatusInterrupted:
		return true
	default:
		return false
	}
}

func checkResult(result *Result) error {
	if result.TokensUsed < 0 || result.CostMicros < 0 {
		return Errorf(ErrorCodeChildInvalid, "child result usage must not be negative")
	}
	if len(result.Output) > 8192 {
		return Errorf(ErrorCodeChildInvalid, "child result output exceeds the bound")
	}
	if len(result.Artifacts) > 32 {
		return Errorf(ErrorCodeChildInvalid, "child result artifacts exceed the bound")
	}
	if strings.TrimSpace(result.ChildID) == "" || strings.TrimSpace(result.SessionID) == "" {
		return Errorf(ErrorCodeChildInvalid, "child result identity must not be empty")
	}
	if strings.TrimSpace(result.ContextDigest) == "" || strings.TrimSpace(result.DurableKey) == "" {
		return Errorf(ErrorCodeChildInvalid, "child result provenance must not be empty")
	}
	if strings.TrimSpace(result.Model) == "" || strings.TrimSpace(result.PromptVersion) == "" {
		return Errorf(ErrorCodeChildInvalid, "child result model identity must not be empty")
	}
	switch result.Trust {
	case "derived_untrusted", "untrusted_external":
	default:
		return Errorf(ErrorCodeChildInvalid, "child result trust must be untrusted")
	}
	return nil
}

func enrichResult(result *Result, childID string, generation int, run *HandlerRun) {
	if strings.TrimSpace(result.ChildID) == "" {
		result.ChildID = childID
	}
	if strings.TrimSpace(result.SessionID) == "" {
		result.SessionID = run.SessionID
	}
	if strings.TrimSpace(result.ContextDigest) == "" {
		result.ContextDigest = run.ContextDigest
	}
	if strings.TrimSpace(result.ContextDigest) == "" {
		result.ContextDigest = "digest-" + childID
	}
	if strings.TrimSpace(result.DurableKey) == "" {
		result.DurableKey = run.DurableKey
	}
	if strings.TrimSpace(result.DurableKey) == "" {
		result.DurableKey = DurableChildGenKey(childID, generation)
	}
	if strings.TrimSpace(result.SourceRange) == "" {
		result.SourceRange = run.ParentInvocation
	}
	if strings.TrimSpace(result.Model) == "" {
		result.Model = "child-default"
	}
	if strings.TrimSpace(result.PromptVersion) == "" {
		result.PromptVersion = "v1"
	}
	if strings.TrimSpace(result.Trust) == "" {
		result.Trust = "derived_untrusted"
	}
}

func (h *Handler) HandleInvocation(ctx stdcontext.Context, payload []byte, now func() time.Time) error {
	return h.handle(ctx, nil, payload, now)
}

func (h *Handler) HandleDurable(ctx stdcontext.Context, inv durable.Invocation, now func() time.Time) error {
	if inv == nil {
		return Errorf(ErrorCodeInvalidArgument, "invocation must not be nil")
	}
	return h.handle(ctx, inv, inv.Payload(), now)
}

func (h *Handler) setState(ctx stdcontext.Context, id string, generation int, state string, now time.Time) error {
	if genRuns, ok := h.runs.(HandlerGenerationState); ok {
		return genRuns.SetStateForGeneration(ctx, id, generation, state, now)
	}
	return h.runs.SetState(ctx, id, state, now)
}

func (h *Handler) handle(ctx stdcontext.Context, inv durable.Invocation, payload []byte, now func() time.Time) error {
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if now == nil {
		return Errorf(ErrorCodeInvalidArgument, "clock must not be nil")
	}
	start, err := parseStartPayload(payload)
	if err != nil {
		return err
	}
	run, found, err := h.runs.GetRun(ctx, start.ChildID)
	if err != nil {
		return err
	}
	if !found {
		return Errorf(ErrorCodeChildNotFound, "child is not found")
	}
	runGen := run.Generation
	if runGen == 0 {
		runGen = 1
	}
	if runGen != start.Generation {
		return nil
	}
	if isTerminalState(run.State) {
		return nil
	}
	current := now().UTC()
	if !run.Deadline.IsZero() && !current.Before(run.Deadline.UTC()) {
		deadlineRes := &Result{
			ErrorCode:    FailureCodeDeadlineExceeded,
			ErrorMessage: SanitizeErrorMessage("child deadline has passed", h.vault),
		}
		outcome, setErr := h.settleRun(ctx, &run, start.Generation, StatusDeadline, deadlineRes, current)
		if setErr != nil {
			return setErr
		}
		h.afterSettle(ctx, &run, start.Generation, StatusDeadline, outcome)
		return Errorf(ErrorCodeChildInvalid, "child deadline has passed")
	}
	if err := h.setState(ctx, start.ChildID, start.Generation, StatusRunning, current); err != nil {
		return err
	}
	h.notifyStateChange(start.ChildID, StatusRunning)
	result, execErr := h.runJournaled(ctx, inv, &run, start.Generation, start.Task)
	if durable.Preempted(ctx) {
		return ctx.Err()
	}
	if errors.Is(execErr, errGenerationSuperseded) {
		return nil
	}
	settleCtx := ctx
	if settleCtx.Err() != nil {
		settleCtx = stdcontext.WithoutCancel(ctx)
	}
	if execErr == nil {
		enrichResult(&result, start.ChildID, start.Generation, &run)
		if checkErr := checkResult(&result); checkErr != nil {
			execErr = checkErr
		}
	}
	state := terminalFor(&result, execErr)
	if execErr == nil && !run.Deadline.IsZero() && !now().UTC().Before(run.Deadline.UTC()) && state == StatusSucceeded {
		state = StatusDeadline
	}
	settled := now().UTC()
	if result.CompletedAt.IsZero() {
		result.CompletedAt = settled
	}
	var res *Result
	if execErr == nil && state == StatusSucceeded {
		res = &result
	} else {
		errCode, errMsg, failedTool := ClassifyFailure(state, &result, execErr, h.vault)
		var partialOut string
		if isLimitFailure(state, errCode) {
			partialOut = truncateUTF8Bytes(strings.TrimSpace(result.Output), 8192)
		}
		res = &Result{
			Output:       partialOut,
			TokensUsed:   max(result.TokensUsed, 0),
			CostMicros:   max(result.CostMicros, 0),
			ErrorCode:    errCode,
			ErrorMessage: errMsg,
			FailedTool:   failedTool,
		}
	}
	outcome, setErr := h.settleRun(settleCtx, &run, start.Generation, state, res, settled)
	if setErr != nil {
		if fault.HasCode(setErr, ErrorCodeBudgetExceeded) {
			execErr = setErr
			state = StatusFailed
		} else {
			if execErr == nil {
				if stateErr := h.setState(settleCtx, start.ChildID, start.Generation, StatusFailed, settled); stateErr != nil {
					return stateErr
				}
			}
			return setErr
		}
	}
	h.afterSettle(settleCtx, &run, start.Generation, state, outcome)
	return execErr
}

func (h *Handler) settleRun(ctx stdcontext.Context, run *HandlerRun, generation int, state string, res *Result, now time.Time) (SettleOutcome, error) {
	tainted := run.ParentTainted || h.sessionTainted(ctx, run.SessionID)
	if settler, ok := h.runs.(HandlerOutcomeSettler); ok {
		return settler.SettleWithOutcome(ctx, run.ID, generation, state, res, tainted, now)
	}
	if settler, ok := h.runs.(HandlerSettler); ok {
		return SettleOutcome{}, settler.Settle(ctx, run.ID, generation, state, res, now)
	}
	if res != nil && state == StatusSucceeded {
		if _, _, budgetErr := checkRunBudget(run.BudgetJSON, run.TokensUsed, run.CostMicros, res.TokensUsed, res.CostMicros); budgetErr != nil {
			if setErr := h.setState(ctx, run.ID, generation, StatusFailed, now); setErr != nil {
				return SettleOutcome{}, setErr
			}
			return SettleOutcome{}, budgetErr
		}
		if store, ok := h.runs.(HandlerResultStore); ok {
			if setErr := store.SetResult(ctx, run.ID, res, now); setErr != nil {
				return SettleOutcome{}, setErr
			}
		}
	}
	return SettleOutcome{}, h.setState(ctx, run.ID, generation, state, now)
}

func (h *Handler) afterSettle(ctx stdcontext.Context, run *HandlerRun, generation int, state string, outcome SettleOutcome) {
	if outcome.NextStart != nil && h.launcher != nil {
		launchCtx, cancel := stdcontext.WithTimeout(stdcontext.WithoutCancel(ctx), 10*time.Second)
		payload, err := json.Marshal(outcome.NextStart)
		if err != nil {
			h.logger.WarnContext(launchCtx, "encode follow-up child generation payload", "component", "child", "child_id", outcome.NextStart.ChildID, "generation", outcome.NextStart.Generation, "error", err)
		} else if _, err := h.launcher.Start(launchCtx, StartRequest{
			Handler:    HandlerName,
			DurableKey: DurableChildGenKey(outcome.NextStart.ChildID, outcome.NextStart.Generation),
			Payload:    payload,
		}); err != nil {
			h.logger.WarnContext(launchCtx, "start follow-up child generation", "component", "child", "child_id", outcome.NextStart.ChildID, "generation", outcome.NextStart.Generation, "error", err)
		}
		cancel()
	}
	if outcome.OutboxEnqueued && h.onOutbox != nil {
		h.onOutbox()
	}
	h.signalSettlement(ctx, run.DurableKey, state)
	h.notifySettled(run.ID, generation, state)
}

func (h *Handler) sessionTainted(ctx stdcontext.Context, sessionID string) bool {
	if h == nil || h.taintReader == nil || strings.TrimSpace(sessionID) == "" {
		return false
	}
	_, tainted, err := h.taintReader.SessionTaint(ctx, sessionID, "", "")
	if err != nil {
		return true
	}
	return tainted
}

func (h *Handler) notifySettled(childID string, generation int, state string) {
	if h == nil {
		return
	}
	h.notifyStateChange(childID, state)
	if h.onSettle != nil {
		h.onSettle(childID, generation, state)
	}
}

func (h *Handler) notifyStateChange(childID, state string) {
	if h == nil || h.onStateChange == nil {
		return
	}
	h.onStateChange(childID, state)
}

func (h *Handler) signalSettlement(ctx stdcontext.Context, durableKey, state string) {
	if h == nil || h.signaler == nil || strings.TrimSpace(durableKey) == "" {
		return
	}
	_ = h.signaler.SignalChild(ctx, strings.TrimSpace(durableKey), "child-settle/"+strings.TrimSpace(durableKey), []byte(state))
}

func cancelSignalName(run *HandlerRun) string {
	if run != nil && strings.TrimSpace(run.DurableKey) != "" {
		return "child-cancel/" + strings.TrimSpace(run.DurableKey)
	}
	if run != nil {
		return "child-cancel/" + strings.TrimSpace(run.SessionID)
	}
	return "child-cancel/"
}

type childClockRecord struct {
	Now     time.Time `json:"now"`
	Journal int       `json:"journal"`
}

const childJournalVersion = 7

func decodeChildClock(raw []byte) (childClockRecord, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var record childClockRecord
	if err := decoder.Decode(&record); err != nil {
		return childClockRecord{}, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return childClockRecord{}, false
	}
	if record.Journal != childJournalVersion || record.Now.IsZero() {
		return childClockRecord{}, false
	}
	return record, true
}

type childExecRecord struct {
	Result      Result `json:"result"`
	ErrorKind   string `json:"error_kind,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
	FailureCode string `json:"failure_code,omitempty"`
	ErrorText   string `json:"error_text,omitempty"`
}

func encodeChildExecRecord(res *Result, runErr error, vault *secret.Vault) childExecRecord {
	rec := childExecRecord{}
	if res != nil {
		rec.Result = *res
	}
	if runErr == nil {
		return rec
	}
	rec.FailureCode = classifyErrorCode(StatusFailed, runErr)
	switch {
	case errors.Is(runErr, errGenerationSuperseded):
		rec.ErrorKind = "superseded"
		rec.FailureCode = ""
	case errors.Is(runErr, stdcontext.DeadlineExceeded):
		rec.ErrorKind = "deadline"
	case errors.Is(runErr, stdcontext.Canceled):
		rec.ErrorKind = "canceled"
	case errors.Is(runErr, ErrNonResumable):
		rec.ErrorKind = "non_resumable"
	default:
		var coded *fault.Error[ErrorCode]
		if errors.As(runErr, &coded) {
			rec.ErrorKind = "coded"
			rec.ErrorCode = string(coded.Code)
			text := coded.Detail
			if text == "" {
				text = runErr.Error()
			}
			rec.ErrorText = SanitizeErrorMessage(text, vault)
			return rec
		}
		rec.ErrorKind = "error"
		rec.ErrorText = SanitizeErrorMessage(runErr.Error(), vault)
	}
	return rec
}

func decodeChildExecError(rec *childExecRecord) error {
	if rec == nil || rec.ErrorKind == "" {
		return nil
	}
	if rec.FailureCode != "" && strings.TrimSpace(rec.Result.ErrorCode) == "" {
		rec.Result.ErrorCode = rec.FailureCode
	}
	switch rec.ErrorKind {
	case "superseded":
		return errGenerationSuperseded
	case "deadline":
		return stdcontext.DeadlineExceeded
	case "canceled":
		return stdcontext.Canceled
	case "non_resumable":
		return ErrNonResumable
	case "coded":
		return fault.New(ErrorCode(rec.ErrorCode), rec.ErrorText)
	default:
		return errors.New(rec.ErrorText)
	}
}

func (h *Handler) runJournaled(ctx stdcontext.Context, inv durable.Invocation, run *HandlerRun, generation int, task string) (Result, error) {
	if run == nil {
		return Result{}, Errorf(ErrorCodeInvalidArgument, "child run must not be nil")
	}
	sessionID := strings.TrimSpace(run.SessionID)
	deadline := run.Deadline
	cancelSignal := cancelSignalName(run)
	req := &RunRequest{
		ChildID:    strings.TrimSpace(run.ID),
		SessionID:  sessionID,
		Generation: generation,
		Deadline:   deadline,
		Task:       task,
	}
	if inv == nil {
		return h.exec.RunSession(ctx, req)
	}
	deadlineValue := ""
	if !deadline.IsZero() {
		deadlineValue = deadline.UTC().Format(time.RFC3339Nano)
	}
	if _, err := inv.RunAction(ctx, "child-deadline/"+sessionID, func(stdcontext.Context) ([]byte, error) {
		return []byte(deadlineValue), nil
	}); err != nil {
		return Result{}, err
	}
	clockRaw, err := inv.RunAction(ctx, "child-clock/"+sessionID, func(stdcontext.Context) ([]byte, error) {
		return json.Marshal(childClockRecord{Now: time.Now().UTC(), Journal: childJournalVersion})
	})
	if err != nil {
		return Result{}, err
	}
	clock, ok := decodeChildClock(clockRaw)
	if !ok {
		return Result{}, Errorf(ErrorCodeChildUnavailable, "child journal was written by another build")
	}
	journaledNow := clock.Now
	var remaining time.Duration
	if !deadline.IsZero() {
		remaining = deadline.UTC().Sub(journaledNow.UTC())
		if remaining <= 0 {
			return Result{Status: "deadline", CompletedAt: journaledNow.UTC()}, nil
		}
	}
	if scope := durable.NewTurnScope(inv); scope != nil {
		ctx = durable.WithTurnScope(ctx, scope)
	}
	execCtx := ctx
	var cancel stdcontext.CancelFunc
	if !deadline.IsZero() {
		execCtx, cancel = stdcontext.WithDeadline(ctx, deadline.UTC())
		defer cancel()
	}
	if payload, timedOut, ok := inv.Wait(ctx, cancelSignal, 0); ok && !timedOut && len(payload) > 0 {
		return Result{}, stdcontext.Canceled
	} else if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	key := "child-exec/" + sessionID
	raw, err := inv.RunAction(execCtx, key, func(actionCtx stdcontext.Context) ([]byte, error) {
		res, runErr := h.exec.RunSession(actionCtx, req)
		if durable.Preempted(actionCtx) {
			if runErr != nil {
				return nil, runErr
			}
			if res.Status != "completed" {
				return nil, stdcontext.Cause(actionCtx)
			}
		}
		encoded, encErr := json.Marshal(encodeChildExecRecord(&res, runErr, h.vault))
		if encErr != nil {
			return nil, encErr
		}
		return encoded, nil
	})
	if err != nil {
		return Result{}, err
	}
	var rec childExecRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return Result{}, err
	}
	if recErr := decodeChildExecError(&rec); recErr != nil {
		return rec.Result, recErr
	}
	result := rec.Result
	if payload, timedOut, ok := inv.Wait(ctx, cancelSignal, 0); ok && !timedOut && len(payload) > 0 {
		return Result{TokensUsed: result.TokensUsed, CostMicros: result.CostMicros}, stdcontext.Canceled
	}
	if _, err := inv.RunAction(ctx, "child-settle/"+sessionID, func(stdcontext.Context) ([]byte, error) {
		return []byte(result.Status), nil
	}); err != nil {
		return Result{TokensUsed: result.TokensUsed, CostMicros: result.CostMicros}, err
	}
	return result, nil
}
