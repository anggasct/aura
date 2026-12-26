package schedule

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
)

const HandlerName = "schedule"

const sessionFireLayout = "20060102T150405.000000000"

const overlapPollInterval = 30 * time.Second

const (
	PriorityInfo    = "info"
	PriorityWarning = "warning"
)

type TurnRequest struct {
	SessionID        string
	JobID            string
	PrincipalID      string
	Origin           string
	Prompt           string
	Context          string
	Timezone         string
	TaintSource      string
	InputTainted     bool
	InputTaintSource string
	IdempotencyKey   string
	WorkflowID       string
	WorkflowInput    string
}

type TurnResult struct {
	TurnID        string
	Text          string
	Succeeded     bool
	SafeErrorCode string
	Tainted       bool
}

type TurnRunner interface {
	RunTurn(ctx context.Context, req *TurnRequest) (TurnResult, error)
}

type NotifyRequest struct {
	Producer         string
	Key              string
	Priority         string
	DestinationAlias string
	Text             string
	Tainted          bool
}

type Notifier interface {
	Notify(ctx context.Context, req *NotifyRequest) error
}

type RunStore interface {
	JobStore
	ActiveOccurrence(ctx context.Context, jobID string) (Occurrence, bool, error)
	RecordScheduledFire(ctx context.Context, req *ScheduledFireRequest) (ScheduledFireResult, error)
	AttachTurn(ctx context.Context, id, turnID string, now time.Time) error
	SettleOccurrence(ctx context.Context, id, state, turnID, resultEventID, safeErrorCode string, now time.Time) error
	PruneOccurrences(ctx context.Context, jobID string, before time.Time, limit int) (int, error)
}

const defaultRetention = 720 * time.Hour

const pruneBatchLimit = 100

const (
	actionNext    = "next"
	actionNotify  = "notify"
	actionTrigger = "trigger"
	actionTurn    = "turn/"
)

const (
	notifySent   = "sent"
	notifyFailed = "failed"
	nextNone     = "none"
	nextStarted  = "started"
)

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type RunnerDeps struct {
	Jobs       RunStore
	Turns      TurnRunner
	Notify     Notifier
	Starter    Starter
	Logger     *slog.Logger
	Retention  time.Duration
	Observer   Observer
	Trigger    trigger.Evaluator
	LeaderGate durable.LeaderGate
	HaltGate   HaltGate
}

type Runner struct {
	jobs       RunStore
	turns      TurnRunner
	notify     Notifier
	starter    Starter
	overlap    time.Duration
	retention  time.Duration
	logger     *slog.Logger
	principal  string
	now        func() time.Time
	observer   Observer
	trigger    trigger.Evaluator
	leaderGate durable.LeaderGate
	haltGate   HaltGate
}

func NewRunner(deps *RunnerDeps) (*Runner, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "runner dependencies must not be nil")
	}
	if deps.Jobs == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "run store must not be nil")
	}
	if deps.Turns == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "turn runner must not be nil")
	}
	if deps.Notify == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "notifier must not be nil")
	}
	if deps.Starter == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "run starter must not be nil")
	}
	retention := deps.Retention
	if retention <= 0 {
		retention = defaultRetention
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Runner{
		jobs: deps.Jobs, turns: deps.Turns, notify: deps.Notify, starter: deps.Starter,
		overlap: overlapPollInterval, retention: retention, logger: logger,
		principal: principal.OwnerID, observer: deps.Observer, trigger: deps.Trigger,
		leaderGate: deps.LeaderGate,
		haltGate:   deps.HaltGate,
		now:        func() time.Time { return time.Now().UTC() },
	}, nil
}

type step int

const (
	stepEnd step = iota
	stepNext
	stepDrive
)

func (r *Runner) isHalted(ctx context.Context) (bool, error) {
	if r.haltGate == nil {
		return false, nil
	}
	return r.haltGate.IsHalted(ctx, r.principal)
}

func (r *Runner) checkHaltGate(ctx context.Context) error {
	halted, err := r.isHalted(ctx)
	if err != nil || halted {
		return Errorf(ErrorCodeUnavailable, "scheduled execution blocked: Aura is stopped")
	}
	return nil
}

func (r *Runner) settleStoppedFire(ctx context.Context, inv durable.Invocation, fire *firePayload) error {
	job, live, err := r.liveJob(ctx, fire.JobID)
	if err != nil {
		return err
	}
	if !live {
		return nil
	}
	if _, _, recErr := r.record(ctx, &recording{
		job:           &job,
		instant:       fire.Instant,
		state:         OccurrenceExpired,
		safeErrorCode: "stopped",
	}); recErr != nil {
		return recErr
	}
	if fire.Chain {
		return r.startSuccessor(ctx, inv, fire)
	}
	return nil
}

func (r *Runner) Handle(ctx context.Context, inv durable.Invocation) error {
	if ctx == nil {
		return Errorf(ErrorCodeInvalidArgument, "context must not be nil")
	}
	if inv == nil {
		return Errorf(ErrorCodeInvalidArgument, "invocation must not be nil")
	}
	fire, err := decodeFire(inv.Payload())
	if err != nil {
		return err
	}
	if halted, hErr := r.isHalted(ctx); hErr == nil && halted && !r.now().Before(fire.Instant) {
		return r.settleStoppedFire(ctx, inv, &fire)
	}
	if err := inv.Sleep(max(fire.Instant.Sub(r.now()), 0)); err != nil {
		return err
	}
	if halted, hErr := r.isHalted(ctx); hErr != nil {
		return Errorf(ErrorCodeUnavailable, "scheduled execution blocked: Aura is stopped")
	} else if halted {
		return r.settleStoppedFire(ctx, inv, &fire)
	}
	if r.leaderGate != nil {
		epoch, active, err := r.leaderGate.LeaderFencingEpoch(ctx)
		if err != nil {
			return Errorf(ErrorCodeUnavailable, "schedule runner leader lease check failed: %v", err)
		}
		if !active || epoch < 1 {
			return Errorf(ErrorCodeUnavailable, "schedule runner refused: node is not active mesh leader")
		}
	}
	next, occurrence, err := r.locate(ctx, inv, &fire)
	if err != nil || next == stepEnd {
		return err
	}
	if next == stepDrive {
		if fire.Chain {
			if err := r.startSuccessor(ctx, inv, &fire); err != nil {
				return err
			}
			if durable.Preempted(ctx) {
				return context.Cause(ctx)
			}
		}
		if err := r.drive(ctx, inv, &occurrence); err != nil {
			return err
		}
		if fire.Chain {
			return nil
		}
	}
	return r.startSuccessor(ctx, inv, &fire)
}

func (r *Runner) locate(ctx context.Context, inv durable.Invocation, fire *firePayload) (step, Occurrence, error) {
	occurrence, found, err := r.jobs.OccurrenceByFire(ctx, fire.JobID, fire.Instant)
	switch {
	case err != nil:
		return stepEnd, Occurrence{}, err
	case found && occurrence.State != OccurrenceFired:
		return stepNext, occurrence, nil
	case found:
		r.observeFired(ctx, fire.Instant)
		return stepDrive, occurrence, nil
	case !fire.Chain:
		return stepEnd, Occurrence{}, nil
	}
	return r.gate(ctx, inv, fire)
}

func (r *Runner) gate(ctx context.Context, inv durable.Invocation, fire *firePayload) (step, Occurrence, error) {
	job, live, err := r.liveJob(ctx, fire.JobID)
	if err != nil || !live {
		return stepEnd, Occurrence{}, err
	}
	scheduled, err := firesAt(&job, fire)
	if err != nil || !scheduled {
		return stepNext, Occurrence{}, err
	}
	r.observeFired(ctx, fire.Instant)
	if r.now().Sub(fire.Instant) > graceOf(&job) {
		return r.record(ctx, &recording{job: &job, instant: fire.Instant, state: OccurrenceExpired})
	}
	return r.admitScheduledFire(ctx, inv, &fireAdmission{job: &job, instant: fire.Instant})
}

func (r *Runner) liveJob(ctx context.Context, jobID string) (Job, bool, error) {
	job, found, err := r.jobs.Job(ctx, jobID)
	if err != nil {
		return Job{}, false, err
	}
	if !found {
		r.logger.WarnContext(ctx, "schedule job missing", "component", "schedule")
		return Job{}, false, nil
	}
	return job, job.State != JobDeleted && job.State != JobPaused, nil
}

func firesAt(job *Job, fire *firePayload) (bool, error) {
	if job.CronExpression == fire.Expression && job.Timezone == fire.Timezone {
		return true, nil
	}
	next, err := nextFireOf(job, fire.Instant.Add(-time.Nanosecond))
	if err != nil {
		return false, err
	}
	return next.Equal(fire.Instant), nil
}

func graceOf(job *Job) time.Duration {
	return time.Duration(job.CatchUpGraceSeconds) * time.Second
}

type fireAdmission struct {
	job     *Job
	instant time.Time
}

func (r *Runner) admitScheduledFire(ctx context.Context, inv durable.Invocation, req *fireAdmission) (step, Occurrence, error) {
	if req == nil || req.job == nil {
		return stepEnd, Occurrence{}, Errorf(ErrorCodeInvalidArgument, "fire admission requires a job")
	}
	job := *req.job
	for {
		now := r.now()
		occurrence := Occurrence{
			ID: occurrenceID(job.ID, req.instant), JobID: job.ID, JobVersion: job.Version,
			ScheduledForUTC: req.instant.UTC(), CreatedAt: now, UpdatedAt: now,
		}
		res, err := r.jobs.RecordScheduledFire(ctx, &ScheduledFireRequest{
			Occurrence:    occurrence,
			OverlapPolicy: job.OverlapPolicy,
		})
		if err != nil {
			return stepEnd, Occurrence{}, err
		}
		switch res.Outcome {
		case ScheduledFireRecorded:
			return stepDrive, res.Occurrence, nil
		case ScheduledFireSkippedOverlap:
			r.logger.InfoContext(
				ctx,
				"schedule fire skipped due to overlap",
				"component", "schedule",
				"job_id", job.ID,
				"occurrence_id", res.Occurrence.ID,
				"active_occurrence_id", res.ActiveOccurrenceID,
				"scheduled_for", req.instant.UTC().Format(time.RFC3339Nano),
			)
			r.settled(ctx, &res.Occurrence, now)
			return stepNext, res.Occurrence, nil
		case ScheduledFireExisting:
			if res.Occurrence.State == OccurrenceFired {
				return stepDrive, res.Occurrence, nil
			}
			return stepNext, res.Occurrence, nil
		case ScheduledFireBusy:
			if err := inv.Sleep(r.overlap); err != nil {
				return stepEnd, Occurrence{}, err
			}
			if err := ctx.Err(); err != nil {
				return stepEnd, Occurrence{}, err
			}
			if halted, hErr := r.isHalted(ctx); hErr != nil {
				return stepEnd, Occurrence{}, Errorf(ErrorCodeUnavailable, "scheduled execution blocked: halt check failed: %v", hErr)
			} else if halted {
				return r.record(ctx, &recording{job: &job, instant: req.instant, state: OccurrenceExpired, safeErrorCode: "stopped"})
			}
			refreshed, live, err := r.liveJob(ctx, job.ID)
			if err != nil || !live {
				return stepEnd, Occurrence{}, err
			}
			job = refreshed
		default:
			return stepEnd, Occurrence{}, Errorf(ErrorCodeUnavailable, "unexpected scheduled fire outcome")
		}
	}
}

type recording struct {
	job           *Job
	instant       time.Time
	state         string
	safeErrorCode string
}

func (r *Runner) record(ctx context.Context, rec *recording) (step, Occurrence, error) {
	now := r.now()
	occurrence := Occurrence{
		ID: occurrenceID(rec.job.ID, rec.instant), JobID: rec.job.ID, JobVersion: rec.job.Version,
		ScheduledForUTC: rec.instant.UTC(), State: rec.state, SafeErrorCode: rec.safeErrorCode, CreatedAt: now, UpdatedAt: now,
	}
	if err := r.jobs.RecordFire(ctx, &occurrence); err != nil {
		return r.recordedElsewhere(ctx, &occurrence, err)
	}
	r.settled(ctx, &occurrence, now)
	return stepNext, occurrence, nil
}

func (r *Runner) recordedElsewhere(ctx context.Context, occurrence *Occurrence, recordErr error) (step, Occurrence, error) {
	if !fault.HasCode(recordErr, ErrorCodeOccurrenceConflict) {
		return stepEnd, Occurrence{}, recordErr
	}
	existing, found, err := r.jobs.OccurrenceByFire(ctx, occurrence.JobID, occurrence.ScheduledForUTC)
	switch {
	case err != nil:
		return stepEnd, Occurrence{}, err
	case !found:
		return stepEnd, Occurrence{}, recordErr
	case existing.State == OccurrenceFired:
		return stepDrive, existing, nil
	}
	return stepNext, existing, nil
}

const triggerErrorPrefix = "trigger_failed:"

func sanitizeTriggerErrorCode(code string) string {
	if isValidSafeErrorCode(code) {
		return code
	}
	return "unknown"
}

type triggerActionResult struct {
	Expired bool            `json:"expired,omitempty"`
	Outcome trigger.Outcome `json:"outcome"`
}

func (r *Runner) evaluateTrigger(ctx context.Context, inv durable.Invocation, job *Job, occurrence *Occurrence) (triggerActionResult, error) {
	raw, err := inv.RunAction(ctx, actionTrigger, func(actionCtx context.Context) ([]byte, error) {
		if admissionOf(job, &submission{occurrence: occurrence, attempt: 1}, r.now()).expired {
			return json.Marshal(triggerActionResult{Expired: true})
		}
		if r.trigger == nil {
			return json.Marshal(triggerActionResult{
				Outcome: trigger.Outcome{Status: trigger.StatusScriptFailed, ErrorCode: "trigger_unconfigured"},
			})
		}
		out := r.trigger.Evaluate(actionCtx, job.TriggerSpec(), &trigger.Input{
			Source:    "cron",
			ID:        occurrence.ID,
			JobID:     job.ID,
			JobName:   job.Name,
			Timestamp: occurrence.ScheduledForUTC.UTC(),
		})
		if durable.Preempted(actionCtx) {
			return nil, context.Cause(actionCtx)
		}
		return json.Marshal(triggerActionResult{Outcome: out})
	})
	if err != nil {
		return triggerActionResult{}, err
	}
	var res triggerActionResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return triggerActionResult{}, Errorf(ErrorCodeInvalidArgument, "journaled trigger outcome is not valid")
	}
	return res, nil
}

func (r *Runner) drive(ctx context.Context, inv durable.Invocation, occurrence *Occurrence) error {
	if halted, hErr := r.isHalted(ctx); hErr != nil {
		return Errorf(ErrorCodeUnavailable, "scheduled execution blocked: halt check failed: %v", hErr)
	} else if halted {
		return r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceExpired,
			safeErrorCode: "stopped",
		})
	}
	job, found, err := r.jobs.Job(ctx, occurrence.JobID)
	if err != nil {
		return err
	}
	if !found || job.State == JobDeleted {
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceCancelled})
	}

	var triggerBlock string
	var inputTainted bool
	var inputTaintSource string
	var triggerResult string

	if job.HasTrigger() {
		trigRes, err := r.evaluateTrigger(ctx, inv, &job, occurrence)
		if err != nil {
			return err
		}
		if trigRes.Expired {
			return r.settle(ctx, occurrence, &settlement{state: OccurrenceExpired})
		}
		trigOut := trigRes.Outcome
		switch trigOut.Status {
		case trigger.StatusNoop:
			return r.settle(ctx, occurrence, &settlement{
				state:         OccurrenceNoop,
				triggerResult: trigger.StatusNoop,
			})
		case trigger.StatusTriggered:
			triggerResult = trigger.StatusTriggered
			if job.TriggerMode == trigger.ModeDirectBroadcast {
				notifyErrCode, err := r.notifyOutcome(ctx, inv, &turnEnd{
					occurrence: occurrence,
					outcome: &turnOutcome{
						Succeeded:   true,
						Destination: job.OriginDestination,
						Text:        trigger.FormatBroadcastText(&trigOut),
						Tainted:     true,
					},
				})
				if err != nil {
					return err
				}
				if notifyErrCode != "" {
					return r.settle(ctx, occurrence, &settlement{
						state:         OccurrenceFailed,
						safeErrorCode: notifyErrCode,
						notifyFailed:  true,
						triggerResult: trigger.StatusTriggered,
					})
				}
				return r.settle(ctx, occurrence, &settlement{
					state:         OccurrenceCompleted,
					triggerResult: trigger.StatusTriggered,
				})
			}
			triggerBlock = trigger.FormatPromptBlock("cron:"+job.ID, &trigOut)
			inputTainted = true
			inputTaintSource = string(turn.TaintSourceTriggerPayload)
		default:
			errCode := triggerErrorPrefix + sanitizeTriggerErrorCode(trigOut.ErrorCode)
			notifyFailed := false
			if job.TriggerAlertOnFailure {
				notifyErrCode, err := r.notifyOutcome(ctx, inv, &turnEnd{
					occurrence: occurrence,
					outcome: &turnOutcome{
						Succeeded:   false,
						Destination: job.OriginDestination,
						Text:        fmt.Sprintf("Scheduled job %q trigger script failed (%s).", job.Name, errCode),
						Tainted:     true,
					},
				})
				if err != nil {
					return err
				}
				notifyFailed = notifyErrCode != ""
			}
			return r.settle(ctx, occurrence, &settlement{
				state:         OccurrenceScriptFailed,
				safeErrorCode: errCode,
				notifyFailed:  notifyFailed,
				triggerResult: trigger.StatusScriptFailed,
			})
		}
	}

	outcome := turnOutcome{}
	for attempt := 1; ; attempt++ {
		var err error
		outcome, err = r.submitTurn(ctx, inv, &submission{
			occurrence:       occurrence,
			attempt:          attempt,
			first:            outcome.First,
			triggerBlock:     triggerBlock,
			inputTainted:     inputTainted,
			inputTaintSource: inputTaintSource,
		})
		if err != nil {
			return err
		}
		if outcome.Kind != outcomeOverloaded {
			return r.conclude(ctx, inv, &turnEnd{occurrence: occurrence, outcome: &outcome, triggerResult: triggerResult})
		}
		r.observe(ctx, &Observation{State: OccurrenceFired, Result: ResultRetried})
		if err := inv.Sleep(r.pause(&outcome)); err != nil {
			return err
		}
	}
}

func (r *Runner) pause(outcome *turnOutcome) time.Duration {
	return min(r.overlap, max(outcome.Deadline.Sub(r.now()), 0))
}

func (r *Runner) submitTurn(ctx context.Context, inv durable.Invocation, sub *submission) (turnOutcome, error) {
	raw, err := inv.RunAction(ctx, actionTurn+strconv.Itoa(sub.attempt), func(actionCtx context.Context) ([]byte, error) {
		return r.decideTurn(actionCtx, sub)
	})
	if err != nil {
		return turnOutcome{}, err
	}
	var outcome turnOutcome
	if err := json.Unmarshal(raw, &outcome); err != nil {
		return turnOutcome{}, Errorf(ErrorCodeInvalidArgument, "journaled turn outcome is not valid")
	}
	return outcome, nil
}

func (r *Runner) decideTurn(ctx context.Context, sub *submission) ([]byte, error) {
	if err := r.checkHaltGate(ctx); err != nil {
		return nil, err
	}
	job, found, err := r.jobs.Job(ctx, sub.occurrence.JobID)
	if err != nil {
		return nil, err
	}
	if !found || job.State == JobDeleted {
		return json.Marshal(turnOutcome{Kind: outcomeCancelled})
	}
	window := admissionOf(&job, sub, r.now())
	if window.expired {
		return json.Marshal(turnOutcome{Kind: outcomeExpired})
	}
	prompt := job.Prompt
	if sub.triggerBlock != "" {
		if prompt != "" {
			prompt = prompt + "\n\n" + sub.triggerBlock
		} else {
			prompt = sub.triggerBlock
		}
	}
	result, err := r.turns.RunTurn(ctx, &TurnRequest{
		SessionID: sessionKey(job.ID, sub.occurrence.ScheduledForUTC), JobID: job.ID, PrincipalID: r.principal,
		Origin: string(turn.OriginSchedule), Prompt: prompt, Context: job.Context, Timezone: job.Timezone, TaintSource: job.TaintSource,
		InputTainted: sub.inputTainted, InputTaintSource: sub.inputTaintSource,
		IdempotencyKey: turnKey(job.ID, sub.occurrence.ScheduledForUTC),
		WorkflowID:     job.WorkflowID, WorkflowInput: job.WorkflowInput,
	})
	if durable.Preempted(ctx) {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		if fault.HasCode(err, ErrorCodeRuntimeOverloaded) {
			return json.Marshal(turnOutcome{Kind: outcomeOverloaded, First: window.first, Deadline: window.deadline})
		}
		if code, permanent := permanentTurnErrorCode(err); permanent {
			return json.Marshal(permanentFailureOutcome(&job, code))
		}
		return nil, err
	}
	return json.Marshal(resultOutcome(&result, job.OriginDestination))
}

type turnEnd struct {
	occurrence    *Occurrence
	outcome       *turnOutcome
	triggerResult string
}

const notifyErrorPrefix = "notify_failed:"

func isValidSafeErrorCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	first := code[0]
	if (first < 'a' || first > 'z') && (first < '0' || first > '9') {
		return false
	}
	for i := 1; i < len(code); i++ {
		c := code[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func sanitizeNotifyErrorCode(err error) string {
	code, ok := fault.CodeString(err)
	if !ok || !isValidSafeErrorCode(code) {
		return notifyErrorPrefix + "unknown"
	}
	return notifyErrorPrefix + code
}

func decodeNotifyJournal(raw []byte) string {
	text := string(raw)
	switch {
	case text == "", text == notifySent:
		return ""
	case text == notifyFailed:
		return notifyErrorPrefix + "unknown"
	case strings.HasPrefix(text, notifyErrorPrefix):
		return text
	default:
		return notifyErrorPrefix + "unknown"
	}
}

func (r *Runner) conclude(ctx context.Context, inv durable.Invocation, end *turnEnd) error {
	occurrence, outcome := end.occurrence, end.outcome
	switch outcome.Kind {
	case outcomeExpired:
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceExpired, triggerResult: end.triggerResult})
	case outcomeCancelled:
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceCancelled, triggerResult: end.triggerResult})
	}
	if outcome.TurnID != "" {
		if err := r.jobs.AttachTurn(ctx, occurrence.ID, outcome.TurnID, r.now()); err != nil {
			return settledElsewhere(err)
		}
	}
	notifyErrCode, err := r.notifyOutcome(ctx, inv, end)
	if err != nil {
		return err
	}
	var terminal settlement
	switch {
	case !outcome.Succeeded:
		terminal = settlement{
			state:         OccurrenceFailed,
			turnID:        outcome.TurnID,
			safeErrorCode: cmp.Or(outcome.SafeErrorCode, notifyErrCode),
			notifyFailed:  notifyErrCode != "",
			triggerResult: end.triggerResult,
		}
	case notifyErrCode != "":
		terminal = settlement{
			state:         OccurrenceFailed,
			turnID:        outcome.TurnID,
			safeErrorCode: notifyErrCode,
			notifyFailed:  true,
			triggerResult: end.triggerResult,
		}
	default:
		terminal = settlement{state: OccurrenceCompleted, turnID: outcome.TurnID, triggerResult: end.triggerResult}
	}
	return r.settle(ctx, occurrence, &terminal)
}

func (r *Runner) notifyOutcome(ctx context.Context, inv durable.Invocation, n *turnEnd) (string, error) {
	priority := PriorityInfo
	if !n.outcome.Succeeded {
		priority = PriorityWarning
	}
	req := &NotifyRequest{
		Producer: "cron", Key: "cron:" + n.occurrence.ID, Priority: priority,
		DestinationAlias: n.outcome.Destination, Text: n.outcome.Text, Tainted: n.outcome.Tainted,
	}
	raw, err := inv.RunAction(ctx, actionNotify, func(actionCtx context.Context) ([]byte, error) {
		err := r.notify.Notify(actionCtx, req)
		if durable.Preempted(actionCtx) {
			return nil, context.Cause(actionCtx)
		}
		if err != nil {
			safeCode := sanitizeNotifyErrorCode(err)
			r.logger.WarnContext(
				actionCtx,
				"schedule notification failed",
				"component", "schedule",
				"job_id", n.occurrence.JobID,
				"occurrence_id", n.occurrence.ID,
				"destination", n.outcome.Destination,
				"error_code", safeCode,
				"error", err,
			)
			return []byte(safeCode), nil
		}
		return []byte(notifySent), nil
	})
	if err != nil {
		return "", err
	}
	return decodeNotifyJournal(raw), nil
}

type settlement struct {
	state         string
	turnID        string
	safeErrorCode string
	notifyFailed  bool
	triggerResult string
}

func (r *Runner) settle(ctx context.Context, occurrence *Occurrence, terminal *settlement) error {
	now := r.now()
	if err := r.jobs.SettleOccurrence(ctx, occurrence.ID, terminal.state, terminal.turnID, "", terminal.safeErrorCode, now); err != nil {
		return settledElsewhere(err)
	}
	if terminal.triggerResult != "" {
		r.observe(ctx, &Observation{State: terminal.triggerResult, Result: ResultTrigger})
	}
	if terminal.notifyFailed || strings.HasPrefix(terminal.safeErrorCode, notifyErrorPrefix) {
		r.observe(ctx, &Observation{State: terminal.state, Result: ResultNotifyFailed})
	}
	settled := *occurrence
	settled.State = terminal.state
	r.settled(ctx, &settled, now)
	return nil
}

func settledElsewhere(err error) error {
	if fault.HasCode(err, ErrorCodeOccurrenceConflict) {
		return nil
	}
	return err
}

func (r *Runner) settled(ctx context.Context, occurrence *Occurrence, now time.Time) {
	r.observe(ctx, &Observation{State: occurrence.State, Result: ResultSettled, Age: max(now.Sub(occurrence.CreatedAt), 0)})
	if err := r.pruneHistory(ctx, occurrence.JobID, now); err != nil {
		r.logger.WarnContext(ctx, "occurrence prune failed", "component", "schedule")
	}
}

func (r *Runner) pruneHistory(ctx context.Context, jobID string, now time.Time) error {
	cutoff := now.Add(-r.retention)
	_, err := r.jobs.PruneOccurrences(ctx, jobID, cutoff, pruneBatchLimit)
	return err
}

func (r *Runner) startSuccessor(ctx context.Context, inv durable.Invocation, fire *firePayload) error {
	_, err := inv.RunAction(ctx, actionNext, func(actionCtx context.Context) ([]byte, error) {
		return r.successor(actionCtx, fire)
	})
	return err
}

func (r *Runner) successor(ctx context.Context, fire *firePayload) ([]byte, error) {
	job, live, err := r.liveJob(ctx, fire.JobID)
	if durable.Preempted(ctx) {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		return nil, err
	}
	if !live {
		return []byte(nextNone), nil
	}
	after := fire.Instant
	if !fire.Chain {
		_, active, err := r.jobs.ActiveOccurrence(ctx, job.ID)
		if durable.Preempted(ctx) {
			return nil, context.Cause(ctx)
		}
		if err != nil {
			return nil, err
		}
		if active {
			return []byte(nextNone), nil
		}
		after = r.now()
	}
	if err := StartNext(ctx, &NextRequest{Starter: r.starter, Job: &job, After: after}); err != nil {
		if durable.Preempted(ctx) {
			return nil, context.Cause(ctx)
		}
		return nil, err
	}
	if durable.Preempted(ctx) {
		return nil, context.Cause(ctx)
	}
	return []byte(nextStarted), nil
}

func (r *Runner) observeFired(ctx context.Context, instant time.Time) {
	r.observe(ctx, &Observation{State: OccurrenceFired, Result: ResultFired, Lag: max(r.now().Sub(instant), 0)})
}

func turnKey(jobID string, fire time.Time) string {
	layout := "20060102T150405"
	if isManual(fire) {
		layout = sessionFireLayout
	}
	return "cron:" + jobID + ":" + fire.UTC().Format(layout)
}

func SessionKey(jobID string, fire time.Time) string {
	return "cron:" + jobID + ":" + fire.UTC().Format(sessionFireLayout)
}

func sessionKey(jobID string, fire time.Time) string {
	return SessionKey(jobID, fire)
}

func isManual(instant time.Time) bool {
	return instant.Nanosecond() != 0
}
