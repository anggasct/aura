package schedule

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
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
	PriorityUrgent  = "urgent"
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
	Access           string
	Tell             string
	MaxCostMicros    int64
	NextFireUTC      time.Time
	DryRun           bool
	SavedViewID      string
}

type TurnResult struct {
	TurnID                 string
	Text                   string
	Succeeded              bool
	SafeErrorCode          string
	Tainted                bool
	CostMicros             int64
	DurationMS             int64
	ToolErrorCount         int
	ToolTimeoutCount       int
	ToolRefusalCount       int
	Truncated              bool
	AutomationResultCalled bool
	AutomationResultTell   bool
	AutomationResultText   string
	AutomationResultReason string
	BudgetExhausted        bool
	CostLimitReached       bool
	WouldAsk               []string
}

type TurnRunner interface {
	RunTurn(ctx context.Context, req *TurnRequest) (TurnResult, error)
}

type NotifyRequest struct {
	Producer         string
	Key              string
	Priority         string
	DestinationAlias string
	Title            string
	Text             string
	Tainted          bool
	Private          bool
	SessionID        string
	RefID            string
	UpdateKind       string
	BypassQuietHours bool
}

type Notifier interface {
	Notify(ctx context.Context, req *NotifyRequest) error
}

type QuietHoursPolicy interface {
	InQuietHours(now time.Time) (quiet bool, resumeAt time.Time)
}

type ReminderRingEvent struct {
	Job         Job
	Occurrence  Occurrence
	Text        string
	RangAt      time.Time
	LateMinutes int
	SnoozeCount int
	MaxSnoozes  int
	CanSnooze   bool
}

type ReminderAnswerEvent struct {
	JobID        string
	OccurrenceID string
	Answer       string
	AnsweredAt   time.Time
	SnoozeUntil  time.Time
}

type ReminderDeliverer interface {
	DeliverReminder(ctx context.Context, evt *ReminderRingEvent) error
	DeliverMissedReminder(ctx context.Context, job *Job, occ *Occurrence, text string, at time.Time) error
	BroadcastReminderAnswered(ctx context.Context, evt *ReminderAnswerEvent) error
	ClearReminderDeliveries(ctx context.Context, deliveries []ReminderDelivery, outcomeLine string) error
}

type AutomationsChangeNotifier interface {
	NotifyAutomationsChanged(ctx context.Context, page, id string)
}

type RunStore interface {
	JobStore
	ActiveOccurrence(ctx context.Context, jobID string) (Occurrence, bool, error)
	RecordScheduledFire(ctx context.Context, req *ScheduledFireRequest) (ScheduledFireResult, error)
	AttachTurn(ctx context.Context, id, turnID string, now time.Time) error
	SettleOccurrence(ctx context.Context, id, state, turnID, resultEventID, safeErrorCode string, now time.Time) error
	PruneOccurrences(ctx context.Context, jobID string, before time.Time, limit int) (int, error)
}

type fullSettlementStore interface {
	SettleOccurrenceFull(ctx context.Context, id string, settle *OccurrenceSettlement, now time.Time) error
}

type streakStore interface {
	RecentFailureStreak(ctx context.Context, jobID, excludeOccurrenceID string) (int, error)
	HasLimitAlertToday(ctx context.Context, dayStartUTC time.Time) (bool, error)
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

type SavedViewRenewalRunner interface {
	RunScheduledViewRenewal(ctx context.Context, savedViewID, occurrenceID string) (costMicros int64, safeErrCode string, err error)
}

type RunnerDeps struct {
	Jobs                RunStore
	Turns               TurnRunner
	Notify              Notifier
	Starter             Starter
	Logger              *slog.Logger
	Retention           time.Duration
	Observer            Observer
	Trigger             trigger.Evaluator
	LeaderGate          durable.LeaderGate
	HaltGate            HaltGate
	QuietHours          QuietHoursPolicy
	Reminders           ReminderDeliverer
	Changes             AutomationsChangeNotifier
	SavedViewRenewal    SavedViewRenewalRunner
	Timezone            TimezoneResolver
	DefaultTimezone     string
	MaxCostPerRunMicros int64
	Now                 func() time.Time
}

type Runner struct {
	mu                  sync.RWMutex
	jobs                RunStore
	turns               TurnRunner
	notify              Notifier
	starter             Starter
	overlap             time.Duration
	retention           time.Duration
	logger              *slog.Logger
	principal           string
	now                 func() time.Time
	observer            Observer
	trigger             trigger.Evaluator
	leaderGate          durable.LeaderGate
	haltGate            HaltGate
	quietHours          QuietHoursPolicy
	reminders           ReminderDeliverer
	changes             AutomationsChangeNotifier
	savedViewRenewal    SavedViewRenewalRunner
	tzResolver          TimezoneResolver
	defaultTimezone     string
	maxCostPerRunMicros int64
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
	maxCost := deps.MaxCostPerRunMicros
	if maxCost <= 0 {
		maxCost = DefaultMaxCostPerRunMicros
	}
	return &Runner{
		jobs: deps.Jobs, turns: deps.Turns, notify: deps.Notify, starter: deps.Starter,
		overlap: overlapPollInterval, retention: retention, logger: logger,
		principal: principal.OwnerID, observer: deps.Observer, trigger: deps.Trigger,
		leaderGate:          deps.LeaderGate,
		haltGate:            deps.HaltGate,
		quietHours:          deps.QuietHours,
		reminders:           deps.Reminders,
		changes:             deps.Changes,
		savedViewRenewal:    deps.SavedViewRenewal,
		tzResolver:          deps.Timezone,
		defaultTimezone:     deps.DefaultTimezone,
		maxCostPerRunMicros: maxCost,
		now: func() time.Time {
			if deps.Now != nil {
				return deps.Now()
			}
			return time.Now().UTC()
		},
	}, nil
}

type step int

const (
	stepEnd step = iota
	stepNext
	stepNextFastForward
	stepDrive
)

func (r *Runner) ownerTimezone() string {
	if r.tzResolver != nil {
		return strings.TrimSpace(r.tzResolver.OwnerTimezone())
	}
	return ""
}

func (r *Runner) currentDefaults() (defaultTZ string, maxCostMicros int64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defaultTimezone, r.maxCostPerRunMicros
}

func (r *Runner) UpdateDefaults(defaultTZ string, maxCostMicros int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.defaultTimezone = defaultTZ
	if maxCostMicros > 0 {
		r.maxCostPerRunMicros = maxCostMicros
	}
}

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
	if fire.Chain {
		scheduled, fErr := r.firesAt(&job, fire)
		if fErr != nil {
			return fErr
		}
		if !scheduled {
			return r.startSuccessor(ctx, inv, fire, true)
		}
	}
	if _, _, recErr := r.record(ctx, &recording{
		job:           &job,
		instant:       fire.Instant,
		state:         OccurrenceMissed,
		safeErrorCode: "stopped",
		summary:       FormatFailureReason("stopped"),
	}); recErr != nil {
		return recErr
	}
	if job.IsOnce() {
		_ = r.jobs.SetJobState(ctx, job.ID, JobDone, r.now())
	}
	r.notifyChanged(ctx, job.ID)
	if fire.Chain {
		return r.startSuccessor(ctx, inv, fire, true)
	}
	return nil
}

func (r *Runner) notifyChanged(ctx context.Context, id string) {
	if r.changes != nil {
		r.changes.NotifyAutomationsChanged(ctx, "automations", id)
	}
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
	if err := inv.Sleep(max(fire.Instant.Sub(r.now()), 0)); err != nil {
		return err
	}
	jobSnapshot, jobFound, err := r.jobs.Job(ctx, fire.JobID)
	if err != nil {
		return err
	}
	isRemind := jobFound && jobSnapshot.IsRemind()
	if !isRemind {
		if halted, hErr := r.isHalted(ctx); hErr != nil {
			return Errorf(ErrorCodeUnavailable, "scheduled execution blocked: Aura is stopped")
		} else if halted {
			return r.settleStoppedFire(ctx, inv, &fire)
		}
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
			if err := r.startSuccessor(ctx, inv, &fire, false); err != nil {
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
	return r.startSuccessor(ctx, inv, &fire, next == stepNextFastForward)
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
	scheduled, err := r.firesAt(&job, fire)
	if err != nil || !scheduled {
		return stepNext, Occurrence{}, err
	}
	r.observeFired(ctx, fire.Instant)
	if job.IsRemind() {
		if !job.IsOnce() && r.now().Sub(fire.Instant) > ReminderRecoveryWindow {
			_, occ, recErr := r.record(ctx, &recording{
				job:           &job,
				instant:       fire.Instant,
				state:         OccurrenceMissed,
				safeErrorCode: "missed",
				summary:       job.Prompt,
			})
			if recErr != nil {
				return stepEnd, Occurrence{}, recErr
			}
			if r.reminders != nil {
				if dErr := r.reminders.DeliverMissedReminder(ctx, &job, &occ, job.Prompt, r.now()); dErr != nil {
					r.logger.WarnContext(ctx, "missed reminder delivery failed", "component", "schedule", "job_id", job.ID, "error", dErr)
				}
			}
			r.notifyChanged(ctx, job.ID)
			return stepNextFastForward, occ, nil
		}
		return r.admitScheduledFire(ctx, inv, &fireAdmission{job: &job, instant: fire.Instant})
	}
	if r.now().Sub(fire.Instant) > graceOf(&job) {
		_, occ, recErr := r.record(ctx, &recording{
			job:     &job,
			instant: fire.Instant,
			state:   OccurrenceMissed,
			summary: "Missed while the server was off",
		})
		if recErr != nil {
			return stepEnd, Occurrence{}, recErr
		}
		if job.IsOnce() {
			_ = r.jobs.SetJobState(ctx, job.ID, JobDone, r.now())
		}
		r.notifyChanged(ctx, job.ID)
		return stepNextFastForward, occ, nil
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
	return job, job.State == JobActive, nil
}

func (r *Runner) firesAt(job *Job, fire *firePayload) (bool, error) {
	if fire.JobVersion > 0 && job.Version != fire.JobVersion {
		return false, nil
	}
	if fire.WhenDigest != "" && WhenDigest(job.WhenJSON) != fire.WhenDigest {
		return false, nil
	}
	defaultTZ, _ := r.currentDefaults()
	next, _, err := NextFireForJob(job, r.ownerTimezone(), defaultTZ, fire.Instant.Add(-time.Nanosecond))
	if isNoNextFire(err) {
		return false, nil
	}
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
			ScheduledForUTC: req.instant.UTC(), Told: true, CreatedAt: now, UpdatedAt: now,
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
			if !job.IsRemind() {
				if halted, hErr := r.isHalted(ctx); hErr != nil {
					return stepEnd, Occurrence{}, Errorf(ErrorCodeUnavailable, "scheduled execution blocked: halt check failed: %v", hErr)
				} else if halted {
					return r.record(ctx, &recording{
						job:           &job,
						instant:       req.instant,
						state:         OccurrenceMissed,
						safeErrorCode: "stopped",
						summary:       FormatFailureReason("stopped"),
					})
				}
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
	summary       string
}

func (r *Runner) record(ctx context.Context, rec *recording) (step, Occurrence, error) {
	now := r.now()
	occurrence := Occurrence{
		ID: occurrenceID(rec.job.ID, rec.instant), JobID: rec.job.ID, JobVersion: rec.job.Version,
		ScheduledForUTC: rec.instant.UTC(), State: rec.state, SafeErrorCode: rec.safeErrorCode,
		Told: true, Summary: rec.summary, Tainted: rec.job.Tainted, CreatedAt: now, UpdatedAt: now,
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

func (r *Runner) driveReminder(ctx context.Context, inv durable.Invocation, job *Job, occurrence *Occurrence) error {
	if job.State == JobNeedsCheck || job.Tainted {
		return r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceCancelled,
			safeErrorCode: string(ErrorCodeAutomationNeedsCheck),
			told:          false,
		})
	}
	effectiveDue := occurrence.ScheduledForUTC
	if !job.Ring && occurrence.SnoozeCount == 0 && r.quietHours != nil {
		for {
			now := r.now()
			quiet, resumeAt := r.quietHours.InQuietHours(now)
			if !quiet {
				break
			}
			wait := resumeAt.Sub(now)
			if wait <= 0 {
				wait = time.Minute
			}
			if err := inv.Sleep(wait); err != nil {
				return err
			}
		}
		if wasQuiet, resumeAt := r.quietHours.InQuietHours(occurrence.ScheduledForUTC); wasQuiet && !resumeAt.IsZero() && resumeAt.After(effectiveDue) {
			effectiveDue = resumeAt
		}
	}

	now := r.now()
	late := max(now.Sub(effectiveDue), 0)
	if late > ReminderRecoveryWindow {
		if err := r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceMissed,
			safeErrorCode: "missed",
			told:          true,
			summary:       job.Prompt,
			tainted:       job.Tainted,
		}); err != nil {
			return err
		}
		if job.IsOnce() {
			_ = r.jobs.SetJobState(ctx, job.ID, JobDone, now)
		}
		_, err := inv.RunAction(ctx, actionNotify, func(actionCtx context.Context) ([]byte, error) {
			if r.reminders != nil {
				if dErr := r.reminders.DeliverMissedReminder(actionCtx, job, occurrence, job.Prompt, now); dErr != nil {
					r.logger.WarnContext(actionCtx, "missed reminder delivery failed", "component", "schedule", "job_id", job.ID, "error", dErr)
				}
			} else {
				_ = r.notify.Notify(actionCtx, &NotifyRequest{
					Producer:         "reminder",
					Key:              "reminder-missed:" + occurrence.ID,
					Priority:         PriorityInfo,
					DestinationAlias: job.OriginDestination,
					Title:            "You missed this",
					Text:             job.Prompt,
					Private:          job.Private,
					RefID:            job.ID + ":" + occurrence.ID,
					UpdateKind:       "reminder_missed",
				})
			}
			return []byte(notifySent), nil
		})
		r.notifyChanged(ctx, job.ID)
		return err
	}

	lateMinutes := int(late / time.Minute)
	if err := r.settle(ctx, occurrence, &settlement{
		state:   OccurrenceReminded,
		told:    true,
		summary: job.Prompt,
		tainted: job.Tainted,
	}); err != nil {
		return err
	}
	if job.IsOnce() {
		_ = r.jobs.SetJobState(ctx, job.ID, JobDone, now)
	}
	settledOcc := *occurrence
	settledOcc.State = OccurrenceReminded
	settledOcc.UpdatedAt = now

	_, err := inv.RunAction(ctx, actionNotify, func(actionCtx context.Context) ([]byte, error) {
		ringEvt := &ReminderRingEvent{
			Job:         *job,
			Occurrence:  settledOcc,
			Text:        job.Prompt,
			RangAt:      now,
			LateMinutes: lateMinutes,
			SnoozeCount: settledOcc.SnoozeCount,
			MaxSnoozes:  MaxReminderSnoozes,
			CanSnooze:   settledOcc.SnoozeCount < MaxReminderSnoozes,
		}
		if r.reminders != nil {
			if dErr := r.reminders.DeliverReminder(actionCtx, ringEvt); dErr != nil {
				r.logger.WarnContext(actionCtx, "reminder delivery failed", "component", "schedule", "job_id", job.ID, "occurrence_id", settledOcc.ID, "error", dErr)
			}
			return []byte(notifySent), nil
		}
		priority := PriorityInfo
		if job.Ring {
			priority = PriorityUrgent
		}
		text := job.Prompt
		if lateMinutes > 0 {
			text = fmt.Sprintf("%s (%d minutes late)", text, lateMinutes)
		}
		places := job.EffectivePlaces()
		for _, place := range places {
			_ = r.notify.Notify(actionCtx, &NotifyRequest{
				Producer:         "reminder",
				Key:              "reminder:" + settledOcc.ID + ":" + place,
				Priority:         priority,
				DestinationAlias: place,
				Title:            "Reminder",
				Text:             text,
				Private:          job.Private,
				RefID:            job.ID + ":" + settledOcc.ID,
				UpdateKind:       "reminder",
				BypassQuietHours: job.Ring,
			})
		}
		return []byte(notifySent), nil
	})
	r.notifyChanged(ctx, job.ID)
	return err
}

func (r *Runner) drive(ctx context.Context, inv durable.Invocation, occurrence *Occurrence) error {
	job, found, err := r.jobs.Job(ctx, occurrence.JobID)
	if err != nil {
		return err
	}
	if !found || job.State == JobDeleted {
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceCancelled})
	}
	if job.IsRemind() {
		return r.driveReminder(ctx, inv, &job, occurrence)
	}
	if job.SavedViewID != "" && r.savedViewRenewal != nil {
		return r.driveSavedView(ctx, inv, &job, occurrence)
	}
	if job.State == JobNeedsCheck || job.Tainted {
		return r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceCancelled,
			safeErrorCode: string(ErrorCodeAutomationNeedsCheck),
			told:          false,
		})
	}
	if halted, hErr := r.isHalted(ctx); hErr != nil {
		return Errorf(ErrorCodeUnavailable, "scheduled execution blocked: halt check failed: %v", hErr)
	} else if halted {
		return r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceMissed,
			safeErrorCode: "stopped",
			summary:       FormatFailureReason("stopped"),
			told:          false,
		})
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
				told:          false,
				summary:       "Nothing to report",
				triggerResult: trigger.StatusNoop,
			})
		case trigger.StatusTriggered:
			triggerResult = trigger.StatusTriggered
			if job.TriggerMode == trigger.ModeDirectBroadcast {
				text := trigger.FormatBroadcastText(&trigOut)
				notifyErrCode, err := r.notifyPlaces(ctx, inv, &job, occurrence, PriorityInfo, text, true, "")
				if err != nil {
					return err
				}
				if notifyErrCode != "" {
					return r.settle(ctx, occurrence, &settlement{
						state:         OccurrenceFailed,
						safeErrorCode: notifyErrCode,
						told:          true,
						summary:       text,
						tainted:       true,
						notifyFailed:  true,
						triggerResult: trigger.StatusTriggered,
					})
				}
				return r.settle(ctx, occurrence, &settlement{
					state:         OccurrenceCompleted,
					told:          true,
					summary:       text,
					tainted:       true,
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
				notifyErrCode, err := r.notifyPlaces(ctx, inv, &job, occurrence, PriorityWarning,
					fmt.Sprintf("Automation %q pre-check failed (%s).", job.Name, errCode), true, "failed_work")
				if err != nil {
					return err
				}
				notifyFailed = notifyErrCode != ""
			}
			return r.settle(ctx, occurrence, &settlement{
				state:         OccurrenceScriptFailed,
				safeErrorCode: errCode,
				told:          job.TriggerAlertOnFailure,
				summary:       FormatFailureReason(errCode),
				tainted:       true,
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
			return r.conclude(ctx, inv, &turnEnd{job: &job, occurrence: occurrence, outcome: &outcome, triggerResult: triggerResult})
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
	defaultTZ, defaultMaxCost := r.currentDefaults()
	resolvedTZ, _, tzErr := ResolveJobLocation(&job, r.ownerTimezone(), defaultTZ)
	if tzErr != nil {
		resolvedTZ = cmp.Or(job.Timezone, "UTC")
	}
	maxCost := job.MaxCostMicros
	if maxCost <= 0 {
		maxCost = defaultMaxCost
	}
	var nextFire time.Time
	if nf, _, nfErr := NextFireForJob(&job, r.ownerTimezone(), defaultTZ, sub.occurrence.ScheduledForUTC); nfErr == nil {
		nextFire = nf
	}
	started := r.now()
	result, err := r.turns.RunTurn(ctx, &TurnRequest{
		SessionID:        sessionKey(job.ID, sub.occurrence.ScheduledForUTC),
		JobID:            job.ID,
		PrincipalID:      r.principal,
		Origin:           string(turn.OriginSchedule),
		Prompt:           prompt,
		Context:          job.Context,
		Timezone:         resolvedTZ,
		TaintSource:      job.TaintSource,
		InputTainted:     sub.inputTainted,
		InputTaintSource: sub.inputTaintSource,
		IdempotencyKey:   turnKey(job.ID, sub.occurrence.ScheduledForUTC),
		WorkflowID:       job.WorkflowID,
		WorkflowInput:    job.WorkflowInput,
		Access:           job.EffectiveAccess(),
		Tell:             job.EffectiveTell(),
		MaxCostMicros:    maxCost,
		NextFireUTC:      nextFire,
		SavedViewID:      job.SavedViewID,
	})
	if durable.Preempted(ctx) {
		return nil, context.Cause(ctx)
	}
	if err != nil {
		if fault.HasCode(err, ErrorCodeRuntimeOverloaded) {
			return json.Marshal(turnOutcome{Kind: outcomeOverloaded, First: window.first, Deadline: window.deadline})
		}
		if isBudgetExhaustedError(err) {
			return json.Marshal(budgetExhaustedOutcome(&job))
		}
		if code, ok := fault.CodeString(err); ok && code == "skipped_overlap" {
			return json.Marshal(turnOutcome{Kind: outcomeSkippedOverlap})
		}
		if code, permanent := permanentTurnErrorCode(err); permanent {
			return json.Marshal(permanentFailureOutcome(&job, code))
		}
		return nil, err
	}
	if result.DurationMS == 0 {
		if elapsed := r.now().Sub(started).Milliseconds(); elapsed > 0 {
			result.DurationMS = elapsed
		}
	}
	return json.Marshal(resultOutcome(&result, job.OriginDestination))
}

type turnEnd struct {
	job           *Job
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

func (r *Runner) shouldSuppressSuccess(job *Job, outcome *turnOutcome) bool {
	if job == nil || outcome == nil {
		return false
	}
	if job.EffectiveTell() != TellMatters {
		return false
	}
	if !outcome.Succeeded {
		return false
	}
	if outcome.ToolErrorCount > 0 || outcome.ToolTimeoutCount > 0 || outcome.ToolRefusalCount > 0 || outcome.Truncated {
		return false
	}
	return outcome.AutomationResultCalled && !outcome.AutomationResultTell
}

func (r *Runner) conclude(ctx context.Context, inv durable.Invocation, end *turnEnd) error {
	job, occurrence, outcome := end.job, end.occurrence, end.outcome
	if job == nil {
		if loaded, found, err := r.jobs.Job(ctx, occurrence.JobID); err == nil && found {
			job = &loaded
		}
	}
	switch outcome.Kind {
	case outcomeExpired:
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceExpired, triggerResult: end.triggerResult})
	case outcomeCancelled:
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceCancelled, triggerResult: end.triggerResult})
	case outcomeSkippedOverlap:
		return r.settle(ctx, occurrence, &settlement{state: OccurrenceSkippedOverlap, triggerResult: end.triggerResult})
	}
	if outcome.TurnID != "" {
		if err := r.jobs.AttachTurn(ctx, occurrence.ID, outcome.TurnID, r.now()); err != nil {
			return settledElsewhere(err)
		}
	}

	if outcome.BudgetExhausted {
		told := true
		if st, ok := r.jobs.(streakStore); ok {
			nowUTC := r.now().UTC()
			dayStart := time.Date(nowUTC.Year(), nowUTC.Month(), nowUTC.Day(), 0, 0, 0, 0, time.UTC)
			if already, err := st.HasLimitAlertToday(ctx, dayStart); err == nil && already {
				told = false
			}
		}
		if told {
			_, _ = r.notifyPlaces(ctx, inv, job, occurrence, PriorityWarning, "Daily spending limit used up.", outcome.Tainted, "notice")
		}
		if job != nil && job.IsOnce() {
			_ = r.jobs.SetJobState(ctx, job.ID, JobDone, r.now())
		}
		err := r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceSkippedLimit,
			turnID:        outcome.TurnID,
			safeErrorCode: cmp.Or(outcome.SafeErrorCode, "budget_exhausted"),
			told:          told,
			summary:       FormatFailureReason("budget_exhausted"),
			tainted:       outcome.Tainted,
			costMicros:    outcome.CostMicros,
			durationMS:    outcome.DurationMS,
			triggerResult: end.triggerResult,
		})
		if job != nil {
			r.notifyChanged(ctx, job.ID)
		}
		return err
	}

	priorStreak := 0
	hasStreakStore := false
	if st, ok := r.jobs.(streakStore); ok && job != nil {
		if s, err := st.RecentFailureStreak(ctx, job.ID, occurrence.ID); err == nil {
			priorStreak = s
			hasStreakStore = true
		}
	}
	alertThreshold := 3
	if job != nil {
		when := job.ParsedWhen()
		if IsLongInterval(&when, job.CronExpression) {
			alertThreshold = 1
		}
	}

	if !outcome.Succeeded {
		shouldNotify := true
		if hasStreakStore {
			newStreak := priorStreak + 1
			shouldNotify = newStreak == alertThreshold
		}
		var notifyErrCode string
		if shouldNotify {
			text := cmp.Or(strings.TrimSpace(outcome.Text), FormatFailureReason(outcome.SafeErrorCode))
			var err error
			notifyErrCode, err = r.notifyPlaces(ctx, inv, job, occurrence, PriorityWarning, text, outcome.Tainted, "failed_work")
			if err != nil {
				return err
			}
		}
		if job != nil && job.IsOnce() {
			_ = r.jobs.SetJobState(ctx, job.ID, JobDone, r.now())
		}
		err := r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceFailed,
			turnID:        outcome.TurnID,
			safeErrorCode: cmp.Or(outcome.SafeErrorCode, notifyErrCode),
			told:          shouldNotify,
			summary:       cmp.Or(FormatFailureReason(outcome.SafeErrorCode), strings.TrimSpace(outcome.Text)),
			tainted:       outcome.Tainted,
			costMicros:    outcome.CostMicros,
			durationMS:    outcome.DurationMS,
			notifyFailed:  notifyErrCode != "",
			triggerResult: end.triggerResult,
		})
		if job != nil {
			r.notifyChanged(ctx, job.ID)
		}
		return err
	}

	recovered := hasStreakStore && priorStreak >= alertThreshold
	suppressed := r.shouldSuppressSuccess(job, outcome) && !recovered
	if suppressed {
		summary := cmp.Or(strings.TrimSpace(outcome.AutomationResultReason), "Nothing to report")
		if job != nil && job.IsOnce() {
			_ = r.jobs.SetJobState(ctx, job.ID, JobDone, r.now())
		}
		err := r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceCompleted,
			turnID:        outcome.TurnID,
			told:          false,
			summary:       summary,
			tainted:       outcome.Tainted,
			costMicros:    outcome.CostMicros,
			durationMS:    outcome.DurationMS,
			triggerResult: end.triggerResult,
		})
		if job != nil {
			r.notifyChanged(ctx, job.ID)
		}
		return err
	}

	deliveryText := strings.TrimSpace(outcome.Text)
	if recovered {
		if deliveryText == "" || r.shouldSuppressSuccess(job, outcome) {
			deliveryText = "Works again"
		} else {
			deliveryText = "Works again — " + deliveryText
		}
	}
	notifyErrCode, err := r.notifyPlaces(ctx, inv, job, occurrence, PriorityInfo, deliveryText, outcome.Tainted, "notice")
	if err != nil {
		return err
	}
	if job != nil && job.IsOnce() {
		_ = r.jobs.SetJobState(ctx, job.ID, JobDone, r.now())
	}
	if notifyErrCode != "" {
		err = r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceFailed,
			turnID:        outcome.TurnID,
			safeErrorCode: notifyErrCode,
			told:          true,
			summary:       deliveryText,
			tainted:       outcome.Tainted,
			costMicros:    outcome.CostMicros,
			durationMS:    outcome.DurationMS,
			notifyFailed:  true,
			triggerResult: end.triggerResult,
		})
		if job != nil {
			r.notifyChanged(ctx, job.ID)
		}
		return err
	}
	err = r.settle(ctx, occurrence, &settlement{
		state:         OccurrenceCompleted,
		turnID:        outcome.TurnID,
		told:          true,
		summary:       deliveryText,
		tainted:       outcome.Tainted,
		costMicros:    outcome.CostMicros,
		durationMS:    outcome.DurationMS,
		triggerResult: end.triggerResult,
	})
	if job != nil {
		r.notifyChanged(ctx, job.ID)
	}
	return err
}

func (r *Runner) notifyPlaces(ctx context.Context, inv durable.Invocation, job *Job, occ *Occurrence, priority, text string, tainted bool, updateKind string) (string, error) {
	places := []string{}
	title := ""
	private := false
	if job != nil {
		places = job.EffectivePlaces()
		title = job.Name
		private = job.Private
	}
	if len(places) == 0 {
		places = []string{PlaceApp}
	}
	sessionID := sessionKey(occ.JobID, occ.ScheduledForUTC)
	raw, err := inv.RunAction(ctx, actionNotify, func(actionCtx context.Context) ([]byte, error) {
		var firstErrCode string
		succeeded := 0
		for _, place := range places {
			key := "cron:" + occ.ID
			if len(places) > 1 {
				key = key + ":" + place
			}
			req := &NotifyRequest{
				Producer:         "cron",
				Key:              key,
				Priority:         priority,
				DestinationAlias: place,
				Title:            title,
				Text:             text,
				Tainted:          tainted,
				Private:          private,
				SessionID:        sessionID,
				RefID:            occ.JobID + ":" + occ.ID,
				UpdateKind:       updateKind,
			}
			nErr := r.notify.Notify(actionCtx, req)
			if durable.Preempted(actionCtx) {
				return nil, context.Cause(actionCtx)
			}
			if nErr != nil {
				safeCode := sanitizeNotifyErrorCode(nErr)
				if firstErrCode == "" {
					firstErrCode = safeCode
				}
				r.logger.WarnContext(
					actionCtx,
					"schedule notification failed",
					"component", "schedule",
					"job_id", occ.JobID,
					"occurrence_id", occ.ID,
					"destination", place,
					"error_code", safeCode,
					"error", nErr,
				)
				continue
			}
			succeeded++
		}
		if succeeded == 0 && firstErrCode != "" {
			return []byte(firstErrCode), nil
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
	told          bool
	summary       string
	tainted       bool
	costMicros    int64
	durationMS    int64
	notifyFailed  bool
	triggerResult string
}

func (r *Runner) settle(ctx context.Context, occurrence *Occurrence, terminal *settlement) error {
	now := r.now()
	var err error
	if full, ok := r.jobs.(fullSettlementStore); ok {
		err = full.SettleOccurrenceFull(ctx, occurrence.ID, &OccurrenceSettlement{
			State:         terminal.state,
			TurnID:        terminal.turnID,
			SafeErrorCode: terminal.safeErrorCode,
			Told:          terminal.told,
			Summary:       terminal.summary,
			Tainted:       terminal.tainted,
			CostMicros:    terminal.costMicros,
			DurationMS:    terminal.durationMS,
		}, now)
	} else {
		err = r.jobs.SettleOccurrence(ctx, occurrence.ID, terminal.state, terminal.turnID, "", terminal.safeErrorCode, now)
	}
	if err != nil {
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

func (r *Runner) startSuccessor(ctx context.Context, inv durable.Invocation, fire *firePayload, fastForward bool) error {
	_, err := inv.RunAction(ctx, actionNext, func(actionCtx context.Context) ([]byte, error) {
		return r.successor(actionCtx, fire, fastForward)
	})
	return err
}

func (r *Runner) successor(ctx context.Context, fire *firePayload, fastForward bool) ([]byte, error) {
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
	if fastForward {
		after = r.now()
	} else if !fire.Chain {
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
	defaultTZ, _ := r.currentDefaults()
	err = StartNext(ctx, &NextRequest{
		Starter:         r.starter,
		Job:             &job,
		After:           after,
		OwnerTimezone:   r.ownerTimezone(),
		DefaultTimezone: defaultTZ,
	})
	if isNoNextFire(err) {
		return []byte(nextNone), nil
	}
	if err != nil {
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
