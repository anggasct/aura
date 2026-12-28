package schedule

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/trigger"
)

const (
	maxTestsPerOwnerPerHour = 10
	AutomationTestRunning   = "running"
	AutomationTestCompleted = "completed"
	AutomationTestFailed    = "failed"
	AutomationTestCancelled = "cancelled"
)

type SQLiteStore struct {
	db *sql.DB
}

func NewSQLiteStore(db *sql.DB) (*SQLiteStore, error) {
	if db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "database must not be nil")
	}
	return &SQLiteStore{db: db}, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func isConstraintUnique(classified error) bool {
	return fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) ||
		fault.HasCode(classified, sqlite.ErrorCodeConstraintPrimaryKey)
}

func validJobState(state string) bool {
	switch state {
	case JobActive, JobPaused, JobDeleted, JobNeedsCheck, JobDone:
		return true
	default:
		return false
	}
}

const jobColumns = `id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
		overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
		COALESCE(workflow_id, ''), COALESCE(workflow_input_json, ''),
		context, tainted, COALESCE(taint_source, ''),
		trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
		trigger_timeout_seconds, trigger_alert_on_failure,
		when_json, access, tell, places_json, COALESCE(max_cost_micros, 0),
		mode, ring, private, COALESCE(saved_view_id, '')`

const occColumns = `id, job_id, job_version, scheduled_for_utc, state, turn_id,
		result_event_id, safe_error_code, told, summary, tainted,
		cost_micros, duration_ms, snooze_count, snooze_until, answer, answered_at,
		created_at, updated_at`

func validOverlapPolicy(policy string) bool {
	return policy == OverlapSkip || policy == OverlapQueueOne
}

func validOccurrenceState(state string) bool {
	switch state {
	case OccurrenceFired, OccurrenceCompleted, OccurrenceFailed,
		OccurrenceExpired, OccurrenceSkippedOverlap, OccurrenceCancelled,
		OccurrenceNoop, OccurrenceScriptFailed,
		OccurrenceMissed, OccurrenceSkippedLimit, OccurrenceReminded:
		return true
	default:
		return false
	}
}

func isTerminalOccurrenceState(state string) bool {
	return validOccurrenceState(state) && state != OccurrenceFired
}

func prepareStoredJobDefaults(job *Job) {
	if job == nil {
		return
	}
	if job.Mode == "" {
		job.Mode = JobModeRun
	}
	if strings.TrimSpace(job.WhenJSON) == "" && job.CronExpression != "" {
		w := WhenFromCron(job.CronExpression)
		if encoded, err := EncodeWhenJSON(&w); err == nil {
			job.WhenJSON = encoded
		}
	}
	if job.Access == "" {
		if job.Mode == JobModeRemind || job.SavedViewID != "" {
			job.Access = AccessLook
		} else {
			job.Access = AccessAsk
		}
	}
	if job.Tell == "" {
		switch {
		case job.Mode == JobModeRemind:
			job.Tell = TellAlways
		case job.Access == AccessLook:
			job.Tell = TellMatters
		default:
			job.Tell = TellAlways
		}
	}
	if len(job.Places) == 0 {
		job.Places = decodePlacesJSON("", job.OriginChannel, job.OriginDestination)
	}
}

func validateStoredJob(job *Job) error {
	if job == nil {
		return fault.New(ErrorCodeInvalidArgument, "job must not be nil")
	}
	prepareStoredJobDefaults(job)
	if job.ID == "" || job.Name == "" || job.CronExpression == "" {
		return fault.New(ErrorCodeInvalidArgument, "schedule job identity, name, and expression must not be empty")
	}
	if job.Timezone != "" {
		if _, err := time.LoadLocation(job.Timezone); err != nil {
			return fault.New(ErrorCodeTimezoneInvalid, "timezone is not a valid IANA name")
		}
	}
	if job.OriginChannel == "" || job.OriginDestination == "" {
		return fault.New(ErrorCodeInvalidArgument, "schedule needs an origin channel and destination")
	}
	if !validMode(job.Mode) {
		return fault.New(ErrorCodeInvalidArgument, "schedule job mode is not valid")
	}
	if !validAccess(job.Access) {
		return fault.New(ErrorCodeInvalidArgument, "schedule job access is not valid")
	}
	if strings.TrimSpace(job.SavedViewID) != "" && job.Access != AccessLook {
		return fault.New(ErrorCodeViewScheduleAccessLocked, "saved view schedules are locked to look access")
	}
	if !validTell(job.Tell) {
		return fault.New(ErrorCodeInvalidArgument, "schedule job tell policy is not valid")
	}
	if job.MaxCostMicros < 0 {
		return fault.New(ErrorCodeInvalidArgument, "schedule job max cost must not be negative")
	}
	parsedWhen, err := ParseWhenJSON(job.WhenJSON)
	if err != nil {
		return err
	}
	if err := ValidateStoredWhen(&parsedWhen); err != nil {
		return err
	}
	hasTrigger := job.TriggerSkillID != "" || job.TriggerScript != "" || job.TriggerScriptSHA256 != "" || job.TriggerMode != ""
	if job.Mode == JobModeRemind {
		if job.WorkflowID != "" || hasTrigger {
			return fault.New(ErrorCodeInvalidArgument, "reminder job must not set workflow or trigger")
		}
		if strings.TrimSpace(job.Prompt) == "" || len([]rune(job.Prompt)) > MaxReminderPromptRunes {
			return fault.New(ErrorCodeInvalidArgument, "reminder prompt must be between 1 and 300 characters")
		}
	} else {
		if hasTrigger {
			if job.TriggerSkillID == "" || trigger.ValidateScriptPath(job.TriggerScript) != nil || !trigger.ValidSHA256(job.TriggerScriptSHA256) || !trigger.ValidMode(job.TriggerMode) {
				return fault.New(ErrorCodeInvalidArgument, "schedule job trigger fields are not valid")
			}
			if job.TriggerTimeoutSeconds < 0 || job.TriggerTimeoutSeconds > int(trigger.MaxTimeout.Seconds()) {
				return fault.New(ErrorCodeInvalidArgument, "schedule job trigger timeout is out of range")
			}
			if job.WorkflowID != "" {
				return fault.New(ErrorCodeInvalidArgument, "trigger is not supported with workflow jobs")
			}
		}
		if job.TriggerMode == trigger.ModeDirectBroadcast {
			if job.Prompt != "" || job.WorkflowID != "" {
				return fault.New(ErrorCodeInvalidArgument, "direct_broadcast trigger job must not set prompt or workflow")
			}
		} else if (job.Prompt == "") == (job.WorkflowID == "") {
			return fault.New(ErrorCodeInvalidArgument, "schedule needs exactly one of a prompt or a workflow, and an origin")
		}
	}
	if !validOverlapPolicy(job.OverlapPolicy) {
		return fault.New(ErrorCodeInvalidArgument, "schedule overlap policy is not valid")
	}
	if job.CatchUpGraceSeconds < 0 {
		return fault.New(ErrorCodeInvalidArgument, "schedule catch-up grace must not be negative")
	}
	if !validJobState(job.State) {
		return fault.New(ErrorCodeInvalidArgument, "schedule job state is not valid")
	}
	if job.Version <= 0 {
		return fault.New(ErrorCodeInvalidArgument, "schedule job version must be positive")
	}
	if !validContext(job.Context) || (job.Context == ContextWebOnly && (job.WorkflowID != "" || job.TriggerMode == trigger.ModeDirectBroadcast)) {
		return fault.New(ErrorCodeInvalidArgument, "schedule job context is not valid")
	}
	if job.Tainted != (job.TaintSource != "") || len(job.TaintSource) > maxTaintSourceSize {
		return fault.New(ErrorCodeInvalidArgument, "schedule job taint and its source must agree")
	}
	return nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nullablePositiveInt64(v int64) any {
	if v <= 0 {
		return nil
	}
	return v
}

func (s *SQLiteStore) checkCapacity(ctx context.Context, mode, state string) error {
	conn := sqlite.Conn(ctx, s.db)
	if mode == JobModeRemind {
		if state != JobActive && state != JobNeedsCheck && state != JobPaused {
			return nil
		}
		var count int
		if err := conn.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM scheduled_job WHERE mode = 'remind' AND state IN ('active', 'paused', 'needs_check')`,
		).Scan(&count); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "count open reminders", sqlite.Classify(err))
		}
		if count >= MaxOpenReminders {
			return fault.New(ErrorCodeLimitReached, fmt.Sprintf("at most %d open reminders are allowed", MaxOpenReminders))
		}
		return nil
	}
	if state != JobActive && state != JobNeedsCheck {
		return nil
	}
	var count int
	if err := conn.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM scheduled_job WHERE mode = 'run' AND state IN ('active', 'needs_check')`,
	).Scan(&count); err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "count active schedules", sqlite.Classify(err))
	}
	if count >= MaxActiveSchedules {
		return fault.New(ErrorCodeLimitReached, fmt.Sprintf("at most %d active schedules are allowed", MaxActiveSchedules))
	}
	return nil
}

func (s *SQLiteStore) InsertJob(ctx context.Context, job *Job) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if err := validateStoredJob(job); err != nil {
		return err
	}
	if err := s.checkCapacity(ctx, job.Mode, job.State); err != nil {
		return err
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO scheduled_job (
			id, name, cron_expression, timezone, prompt, origin_channel, origin_destination,
			overlap_policy, catch_up_grace_seconds, state, version, created_at, updated_at,
			workflow_id, workflow_input_json, context, tainted, taint_source,
			trigger_skill_id, trigger_script, trigger_script_sha256, trigger_mode,
			trigger_timeout_seconds, trigger_alert_on_failure,
			when_json, access, tell, places_json, max_cost_micros, mode, ring, private, saved_view_id
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, job.Name, job.CronExpression, job.Timezone, job.Prompt,
		job.OriginChannel, job.OriginDestination, job.OverlapPolicy, job.CatchUpGraceSeconds,
		job.State, job.Version, sqlite.FormatTime(job.CreatedAt.UTC()), sqlite.FormatTime(job.UpdatedAt.UTC()),
		nullableText(job.WorkflowID), nullableText(job.WorkflowInput),
		job.Context, boolInt(job.Tainted), nullableText(job.TaintSource),
		job.TriggerSkillID, job.TriggerScript, job.TriggerScriptSHA256, job.TriggerMode,
		job.TriggerTimeoutSeconds, boolInt(job.TriggerAlertOnFailure),
		job.WhenJSON, job.Access, job.Tell, encodePlacesJSON(job.Places),
		nullablePositiveInt64(job.MaxCostMicros), job.Mode, boolInt(job.Ring), boolInt(job.Private),
		nullableText(job.SavedViewID),
	)
	if err != nil {
		classified := sqlite.Classify(err)
		if isConstraintUnique(classified) {
			return fault.New(ErrorCodeOccurrenceConflict, fmt.Sprintf("schedule job %q already exists", job.ID))
		}
		return fault.Wrap(ErrorCodeUnavailable, "insert schedule job", classified)
	}
	return nil
}

func (s *SQLiteStore) Job(ctx context.Context, id string) (Job, bool, error) {
	if s == nil || s.db == nil {
		return Job{}, false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	return scanOneScheduledJob(sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+jobColumns+`
		FROM scheduled_job WHERE id = ?`, id))
}

func (s *SQLiteStore) EditJob(ctx context.Context, id string, edit *JobEdit, expectedVersion int64, now time.Time) (Job, error) {
	if s == nil || s.db == nil {
		return Job{}, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if edit == nil {
		return Job{}, fault.New(ErrorCodeInvalidArgument, "edit must not be nil")
	}
	current, found, err := s.Job(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if !found {
		return Job{}, fault.New(ErrorCodeJobNotFound, "schedule job not found")
	}
	whenVal := current.ParsedWhen()
	if edit.CronExpression != current.CronExpression {
		whenVal = WhenFromCron(edit.CronExpression)
	}
	whenJSON, err := EncodeWhenJSON(&whenVal)
	if err != nil {
		return Job{}, err
	}
	places := current.EffectivePlaces()
	if edit.OriginChannel != current.OriginChannel || edit.OriginDestination != current.OriginDestination {
		places = decodePlacesJSON("", edit.OriginChannel, edit.OriginDestination)
	}
	candidate := &Job{
		ID: id, Name: edit.Name, CronExpression: edit.CronExpression, Timezone: edit.Timezone,
		Prompt: edit.Prompt, OriginChannel: edit.OriginChannel, OriginDestination: edit.OriginDestination,
		OverlapPolicy: edit.OverlapPolicy, CatchUpGraceSeconds: edit.CatchUpGraceSeconds,
		State: current.State, Version: expectedVersion + 1, WorkflowID: current.WorkflowID,
		Context: current.Context, Tainted: current.Tainted, TaintSource: current.TaintSource,
		TriggerSkillID: current.TriggerSkillID, TriggerScript: current.TriggerScript,
		TriggerScriptSHA256: current.TriggerScriptSHA256, TriggerMode: current.TriggerMode,
		TriggerTimeoutSeconds: current.TriggerTimeoutSeconds, TriggerAlertOnFailure: current.TriggerAlertOnFailure,
		WhenJSON: whenJSON, Access: current.Access, Tell: current.Tell, Places: places,
		MaxCostMicros: current.MaxCostMicros, Mode: current.Mode, Ring: current.Ring, Private: current.Private,
	}
	if err := validateStoredJob(candidate); err != nil {
		return Job{}, err
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE scheduled_job SET name = ?, cron_expression = ?, timezone = ?, prompt = ?,
		origin_channel = ?, origin_destination = ?, overlap_policy = ?, catch_up_grace_seconds = ?,
		when_json = ?, places_json = ?, version = ?, updated_at = ?
		WHERE id = ? AND version = ? AND state != ?`,
		edit.Name, edit.CronExpression, edit.Timezone, edit.Prompt,
		edit.OriginChannel, edit.OriginDestination, edit.OverlapPolicy, edit.CatchUpGraceSeconds,
		whenJSON, encodePlacesJSON(places), expectedVersion+1, sqlite.FormatTime(now.UTC()), id, expectedVersion, JobDeleted)
	if err != nil {
		return Job{}, fault.Wrap(ErrorCodeUnavailable, "edit schedule job", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Job{}, fault.Wrap(ErrorCodeUnavailable, "edit schedule job", sqlite.Classify(err))
	}
	if affected == 0 {
		_, stillFound, findErr := s.Job(ctx, id)
		if findErr != nil {
			return Job{}, findErr
		}
		if !stillFound {
			return Job{}, fault.New(ErrorCodeJobNotFound, "schedule job not found")
		}
		return Job{}, fault.New(ErrorCodeOccurrenceConflict, "schedule job changed underneath the edit")
	}
	updated, updatedFound, err := s.Job(ctx, id)
	if err != nil {
		return Job{}, err
	}
	if !updatedFound {
		return Job{}, fault.New(ErrorCodeJobNotFound, "schedule job not found")
	}
	return updated, nil
}

func (s *SQLiteStore) UpdateJob(ctx context.Context, id string, upd *JobUpdate, expectedVersion int64, callerTainted bool, callerTaintSource string, now time.Time) (Job, error) {
	if s == nil || s.db == nil {
		return Job{}, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if upd == nil || expectedVersion <= 0 {
		return Job{}, fault.New(ErrorCodeInvalidArgument, "update requires a payload and positive expected version")
	}
	var out Job
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		current, found, err := s.Job(txCtx, id)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeJobNotFound, "schedule job not found")
		}
		if current.State == JobDeleted {
			return fault.New(ErrorCodeJobStateInvalid, "deleted jobs cannot be updated")
		}
		if current.SavedViewID != "" && !upd.FromSavedView {
			return fault.New(ErrorCodeViewScheduleAccessLocked, "change how often a saved view renews on the view itself")
		}
		if upd.Mode != "" && upd.Mode != current.EffectiveMode() {
			return fault.New(ErrorCodeInvalidArgument, "cannot change automation mode between remind and run")
		}
		if current.Version != expectedVersion {
			out = current
			return fault.New(ErrorCodeScheduleChanged, "automation changed since it was loaded")
		}

		next := current
		next.Version = expectedVersion + 1
		next.UpdatedAt = now.UTC()

		if upd.Name != nil {
			next.Name = strings.TrimSpace(*upd.Name)
		}
		if upd.Prompt != nil {
			next.Prompt = *upd.Prompt
		}
		if upd.Timezone != nil {
			next.Timezone = strings.TrimSpace(*upd.Timezone)
		}
		if upd.When != nil {
			if err := ValidateStoredWhen(upd.When); err != nil {
				return err
			}
			encoded, err := EncodeWhenJSON(upd.When)
			if err != nil {
				return err
			}
			next.WhenJSON = encoded
			next.CronExpression = DeriveCronExpression(upd.When)
		} else if upd.CronExpression != nil {
			expr := strings.TrimSpace(*upd.CronExpression)
			w := WhenFromCron(expr)
			encoded, err := EncodeWhenJSON(&w)
			if err != nil {
				return err
			}
			next.WhenJSON = encoded
			next.CronExpression = expr
		}
		if upd.Access != nil {
			if current.SavedViewID != "" && *upd.Access != AccessLook {
				return fault.New(ErrorCodeViewScheduleAccessLocked, "saved view schedules are locked to look access")
			}
			if current.IsRemind() && *upd.Access != AccessLook {
				return fault.New(ErrorCodeInvalidArgument, "reminders always use look access")
			}
			next.Access = *upd.Access
		}
		if upd.Tell != nil {
			next.Tell = *upd.Tell
		}
		if upd.PlacesSet {
			places, err := normalizePlaces(upd.Places, next.OriginChannel, next.OriginDestination)
			if err != nil {
				return err
			}
			next.Places = places
			if places[0] == PlaceApp {
				next.OriginChannel = PlaceApp
				next.OriginDestination = "owner"
			} else {
				next.OriginDestination = places[0]
			}
		}
		if upd.ClearMaxCost {
			next.MaxCostMicros = 0
		} else if upd.MaxCostMicros != nil {
			next.MaxCostMicros = *upd.MaxCostMicros
		}
		if upd.Ring != nil {
			next.Ring = *upd.Ring
		}
		if upd.OverlapPolicy != nil {
			next.OverlapPolicy = *upd.OverlapPolicy
		}
		if upd.CatchUpGraceSeconds != nil {
			next.CatchUpGraceSeconds = *upd.CatchUpGraceSeconds
		}
		if callerTainted {
			next.Tainted = true
			next.TaintSource = cmp.Or(strings.TrimSpace(callerTaintSource), current.TaintSource, unknownTaintLabel)
			next.State = JobNeedsCheck
		}
		if current.State == JobDone && upd.When != nil {
			if !next.Tainted {
				next.State = JobActive
			} else {
				next.State = JobNeedsCheck
			}
		}
		reactivating := current.State == JobDone && (next.State == JobActive || next.State == JobNeedsCheck)
		if reactivating {
			if err := s.checkCapacity(txCtx, next.Mode, next.State); err != nil {
				return err
			}
		}

		if err := validateStoredJob(&next); err != nil {
			return err
		}
		result, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx,
			`UPDATE scheduled_job
			SET name = ?, cron_expression = ?, timezone = ?, prompt = ?,
			    origin_channel = ?, origin_destination = ?, overlap_policy = ?, catch_up_grace_seconds = ?,
			    state = ?, tainted = ?, taint_source = ?,
			    when_json = ?, access = ?, tell = ?, places_json = ?, max_cost_micros = ?, ring = ?,
			    version = ?, updated_at = ?
			WHERE id = ? AND version = ? AND state != ?`,
			next.Name, next.CronExpression, next.Timezone, next.Prompt,
			next.OriginChannel, next.OriginDestination, next.OverlapPolicy, next.CatchUpGraceSeconds,
			next.State, boolInt(next.Tainted), nullableText(next.TaintSource),
			next.WhenJSON, next.Access, next.Tell, encodePlacesJSON(next.Places),
			nullablePositiveInt64(next.MaxCostMicros), boolInt(next.Ring),
			next.Version, sqlite.FormatTime(next.UpdatedAt),
			id, expectedVersion, JobDeleted,
		)
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "update schedule job", sqlite.Classify(err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "update schedule job", sqlite.Classify(err))
		}
		if affected == 0 {
			latest, stillFound, findErr := s.Job(txCtx, id)
			if findErr != nil {
				return findErr
			}
			if !stillFound {
				return fault.New(ErrorCodeJobNotFound, "schedule job not found")
			}
			out = latest
			return fault.New(ErrorCodeScheduleChanged, "automation changed since it was loaded")
		}
		updated, updatedFound, err := s.Job(txCtx, id)
		if err != nil {
			return err
		}
		if !updatedFound {
			return fault.New(ErrorCodeJobNotFound, "schedule job not found")
		}
		out = updated
		return nil
	})
	return out, err
}

func (s *SQLiteStore) ConfirmJob(ctx context.Context, req *JobConfirmRequest) (Job, error) {
	if s == nil || s.db == nil {
		return Job{}, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if req == nil || req.ExpectedVersion <= 0 {
		return Job{}, fault.New(ErrorCodeInvalidArgument, "job confirmation needs the version it was previewed at")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE scheduled_job
		SET tainted = 0,
		    taint_source = NULL,
		    state = CASE WHEN state = 'needs_check' THEN 'active' ELSE state END,
		    context = COALESCE(NULLIF(?, ''), context),
		    version = version + 1,
		    updated_at = ?
		WHERE id = ? AND version = ? AND state != ? AND (? = '' OR state = ?)`,
		req.Context, sqlite.FormatTime(req.At.UTC()), req.ID, req.ExpectedVersion, JobDeleted, req.ExpectedState, req.ExpectedState)
	if err != nil {
		return Job{}, fault.Wrap(ErrorCodeUnavailable, "confirm schedule job", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return Job{}, fault.Wrap(ErrorCodeUnavailable, "confirm schedule job", sqlite.Classify(err))
	}
	if affected == 0 {
		return Job{}, s.confirmRefusal(ctx, req.ID)
	}
	confirmed, found, err := s.Job(ctx, req.ID)
	if err != nil {
		return Job{}, err
	}
	if !found {
		return Job{}, fault.New(ErrorCodeJobNotFound, "schedule job not found")
	}
	return confirmed, nil
}

func (s *SQLiteStore) confirmRefusal(ctx context.Context, id string) error {
	current, found, err := s.Job(ctx, id)
	switch {
	case err != nil:
		return err
	case !found:
		return fault.New(ErrorCodeJobNotFound, "schedule job not found")
	case current.State == JobDeleted:
		return fault.New(ErrorCodeJobStateInvalid, "deleted jobs are not confirmed")
	}
	return fault.New(ErrorCodeOccurrenceConflict, "schedule job changed after the preview")
}

func (s *SQLiteStore) SetJobState(ctx context.Context, id, state string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if !validJobState(state) {
		return fault.New(ErrorCodeInvalidArgument, "schedule job state is not valid")
	}
	current, found, err := s.Job(ctx, id)
	if err != nil {
		return err
	}
	if !found {
		return fault.New(ErrorCodeJobNotFound, "schedule job not found")
	}
	if current.State == JobDeleted {
		return fault.New(ErrorCodeOccurrenceConflict, "schedule job state transition is not allowed")
	}
	if state == JobActive && (current.State == JobNeedsCheck || current.Tainted) {
		return fault.New(ErrorCodeAutomationNeedsCheck, "automation must be confirmed by the owner before activating")
	}
	if state == JobActive && current.State != JobActive && current.SavedViewID != "" && IsSubdailyJob(&current) {
		if err := s.EnsureSubdailySavedViewRoom(ctx, current.SavedViewID); err != nil {
			return err
		}
	}
	if state == JobActive && current.State != JobActive {
		if err := s.checkCapacity(ctx, current.EffectiveMode(), JobActive); err != nil {
			return err
		}
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE scheduled_job SET state = ?, updated_at = ? WHERE id = ? AND state != ?`,
		state, sqlite.FormatTime(now.UTC()), id, JobDeleted)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "set schedule job state", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "set schedule job state", sqlite.Classify(err))
	}
	if affected == 0 {
		return fault.New(ErrorCodeOccurrenceConflict, "schedule job state transition is not allowed")
	}
	return nil
}

func (s *SQLiteStore) RecordFire(ctx context.Context, occurrence *Occurrence) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if occurrence == nil {
		return fault.New(ErrorCodeInvalidArgument, "occurrence must not be nil")
	}
	if occurrence.ID == "" || occurrence.JobID == "" {
		return fault.New(ErrorCodeInvalidArgument, "occurrence identity must not be empty")
	}
	if !validOccurrenceState(occurrence.State) {
		return fault.New(ErrorCodeInvalidArgument, "occurrence state is not valid")
	}
	snoozeUntil := ""
	if !occurrence.SnoozeUntil.IsZero() {
		snoozeUntil = sqlite.FormatTime(occurrence.SnoozeUntil.UTC())
	}
	answeredAt := ""
	if !occurrence.AnsweredAt.IsZero() {
		answeredAt = sqlite.FormatTime(occurrence.AnsweredAt.UTC())
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO scheduled_occurrence (
			id, job_id, job_version, scheduled_for_utc, state, turn_id,
			result_event_id, safe_error_code, told, summary, tainted,
			cost_micros, duration_ms, snooze_count, snooze_until, answer, answered_at,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		occurrence.ID, occurrence.JobID, occurrence.JobVersion,
		sqlite.FormatTime(occurrence.ScheduledForUTC.UTC()), occurrence.State,
		nullableText(occurrence.TurnID), nullableText(occurrence.ResultEventID), nullableText(occurrence.SafeErrorCode),
		boolInt(occurrence.Told), occurrence.Summary, boolInt(occurrence.Tainted),
		max(occurrence.CostMicros, 0), max(occurrence.DurationMS, 0),
		occurrence.SnoozeCount, snoozeUntil, occurrence.Answer, answeredAt,
		sqlite.FormatTime(occurrence.CreatedAt.UTC()), sqlite.FormatTime(occurrence.UpdatedAt.UTC()),
	)
	if err != nil {
		classified := sqlite.Classify(err)
		if isConstraintUnique(classified) {
			return fault.New(ErrorCodeOccurrenceConflict, "occurrence already recorded for this fire")
		}
		if fault.HasCode(classified, sqlite.ErrorCodeConstraintForeignKey) {
			return fault.New(ErrorCodeJobNotFound, fmt.Sprintf("schedule job %q does not exist", occurrence.JobID))
		}
		return fault.Wrap(ErrorCodeUnavailable, "record occurrence fire", classified)
	}
	return nil
}

func (s *SQLiteStore) RecordScheduledFire(ctx context.Context, req *ScheduledFireRequest) (ScheduledFireResult, error) {
	if s == nil || s.db == nil {
		return ScheduledFireResult{}, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if req == nil {
		return ScheduledFireResult{}, fault.New(ErrorCodeInvalidArgument, "scheduled fire request must not be nil")
	}
	if req.Occurrence.ID == "" || req.Occurrence.JobID == "" {
		return ScheduledFireResult{}, fault.New(ErrorCodeInvalidArgument, "occurrence identity must not be empty")
	}
	if req.Occurrence.ScheduledForUTC.IsZero() {
		return ScheduledFireResult{}, fault.New(ErrorCodeInvalidArgument, "occurrence fire time must not be zero")
	}
	if !validOverlapPolicy(req.OverlapPolicy) {
		return ScheduledFireResult{}, fault.New(ErrorCodeInvalidArgument, "schedule overlap policy is not valid")
	}
	var result ScheduledFireResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		existing, found, err := s.OccurrenceByFire(txCtx, req.Occurrence.JobID, req.Occurrence.ScheduledForUTC)
		if err != nil {
			return err
		}
		if found {
			result = ScheduledFireResult{Occurrence: existing, Outcome: ScheduledFireExisting}
			return nil
		}
		active, busy, err := s.ActiveOccurrence(txCtx, req.Occurrence.JobID)
		if err != nil {
			return err
		}
		if busy {
			if req.OverlapPolicy == OverlapQueueOne {
				result = ScheduledFireResult{Outcome: ScheduledFireBusy, ActiveOccurrenceID: active.ID}
				return nil
			}
			skipped := req.Occurrence
			skipped.ScheduledForUTC = req.Occurrence.ScheduledForUTC.UTC()
			skipped.State = OccurrenceSkippedOverlap
			if err := s.RecordFire(txCtx, &skipped); err != nil {
				return err
			}
			result = ScheduledFireResult{
				Occurrence:         skipped,
				Outcome:            ScheduledFireSkippedOverlap,
				ActiveOccurrenceID: active.ID,
			}
			return nil
		}
		fired := req.Occurrence
		fired.ScheduledForUTC = req.Occurrence.ScheduledForUTC.UTC()
		fired.State = OccurrenceFired
		fired.Told = true
		if err := s.RecordFire(txCtx, &fired); err != nil {
			return err
		}
		result = ScheduledFireResult{Occurrence: fired, Outcome: ScheduledFireRecorded}
		return nil
	})
	if err != nil {
		if _, ok := fault.CodeOf[ErrorCode](err); ok {
			return ScheduledFireResult{}, err
		}
		return ScheduledFireResult{}, fault.Wrap(ErrorCodeUnavailable, "record scheduled fire", err)
	}
	return result, nil
}

func (s *SQLiteStore) SettleOccurrence(ctx context.Context, id, state, turnID, resultEventID, safeErrorCode string, now time.Time) error {
	return s.SettleOccurrenceFull(ctx, id, &OccurrenceSettlement{
		State:         state,
		TurnID:        turnID,
		ResultEventID: resultEventID,
		SafeErrorCode: safeErrorCode,
		Told:          true,
	}, now)
}

func (s *SQLiteStore) SettleOccurrenceFull(ctx context.Context, id string, settle *OccurrenceSettlement, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if id == "" || settle == nil {
		return fault.New(ErrorCodeInvalidArgument, "occurrence id and settlement must not be empty")
	}
	if !isTerminalOccurrenceState(settle.State) {
		return fault.New(ErrorCodeInvalidArgument, "settle state is not terminal")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE scheduled_occurrence
		SET state = ?,
		    turn_id = COALESCE(NULLIF(turn_id, ''), ?),
		    result_event_id = ?,
		    safe_error_code = ?,
		    told = ?,
		    summary = ?,
		    tainted = ?,
		    cost_micros = ?,
		    duration_ms = ?,
		    updated_at = ?
		WHERE id = ? AND state = ?`,
		settle.State,
		nullableText(settle.TurnID),
		nullableText(settle.ResultEventID),
		nullableText(settle.SafeErrorCode),
		boolInt(settle.Told),
		settle.Summary,
		boolInt(settle.Tainted),
		max(settle.CostMicros, 0),
		max(settle.DurationMS, 0),
		sqlite.FormatTime(now.UTC()),
		id,
		OccurrenceFired,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "settle occurrence", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "settle occurrence", sqlite.Classify(err))
	}
	if affected == 0 {
		if err := s.requireOccurrence(ctx, id); err != nil {
			return err
		}
		return fault.New(ErrorCodeOccurrenceConflict, "occurrence is already terminal")
	}
	return nil
}

func (s *SQLiteStore) AnswerReminderOccurrence(ctx context.Context, jobID, occurrenceID, answer string, now time.Time) (ReminderAnswerResult, error) {
	if s == nil || s.db == nil {
		return ReminderAnswerResult{}, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	jobID = strings.TrimSpace(jobID)
	occurrenceID = strings.TrimSpace(occurrenceID)
	answer = strings.ToLower(strings.TrimSpace(answer))
	if jobID == "" || occurrenceID == "" {
		return ReminderAnswerResult{}, fault.New(ErrorCodeInvalidArgument, "job_id and occurrence_id are required")
	}
	if answer != AnswerDone && answer != AnswerLater {
		return ReminderAnswerResult{}, fault.New(ErrorCodeInvalidArgument, "answer must be done or later")
	}
	nowUTC := now.UTC()
	nowStr := sqlite.FormatTime(nowUTC)

	var out ReminderAnswerResult
	err := sqlite.RunInTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		job, found, err := s.Job(txCtx, jobID)
		if err != nil {
			return err
		}
		if !found {
			return fault.New(ErrorCodeJobNotFound, "reminder not found")
		}
		if !job.IsRemind() {
			return fault.New(ErrorCodeInvalidArgument, "only reminders can be answered")
		}
		occ, occFound, err := s.OccurrenceByID(txCtx, jobID, occurrenceID)
		if err != nil {
			return err
		}
		if !occFound {
			return fault.New(ErrorCodeJobNotFound, "reminder occurrence not found")
		}
		if occ.Answer != "" {
			return fault.New(ErrorCodeReminderAnswered, "reminder has already been answered")
		}
		if occ.State != OccurrenceReminded {
			return fault.New(ErrorCodeReminderExpired, "reminder is no longer awaiting an answer")
		}
		if nowUTC.Sub(occ.UpdatedAt) > ReminderAnswerWindow {
			return fault.New(ErrorCodeReminderExpired, "reminder answer window has expired")
		}

		if answer == AnswerLater {
			if occ.SnoozeCount >= MaxReminderSnoozes {
				return fault.New(ErrorCodeSnoozeLimitReached, "reminder reached the maximum number of snoozes")
			}
			snoozeAt := nowUTC.Truncate(time.Second).Add(SnoozeDuration)
			for range 10 {
				var exists bool
				if qErr := conn.QueryRowContext(txCtx,
					`SELECT EXISTS(SELECT 1 FROM scheduled_occurrence WHERE job_id = ? AND scheduled_for_utc = ?)`,
					jobID, sqlite.FormatTime(snoozeAt),
				).Scan(&exists); qErr != nil {
					return fault.Wrap(ErrorCodeUnavailable, "check snooze timestamp", sqlite.Classify(qErr))
				}
				if !exists {
					break
				}
				snoozeAt = snoozeAt.Add(time.Second)
			}
			snoozeStr := sqlite.FormatTime(snoozeAt)
			res, execErr := conn.ExecContext(txCtx,
				`UPDATE scheduled_occurrence
				SET answer = ?, answered_at = ?, snooze_until = ?, updated_at = ?
				WHERE id = ? AND job_id = ? AND state = ? AND answer = ''`,
				AnswerLater, nowStr, snoozeStr, nowStr, occurrenceID, jobID, OccurrenceReminded,
			)
			if execErr != nil {
				return fault.Wrap(ErrorCodeUnavailable, "answer reminder occurrence", sqlite.Classify(execErr))
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				return fault.New(ErrorCodeReminderAnswered, "reminder has already been answered")
			}
			if job.IsOnce() && job.State == JobDone {
				if _, execErr := conn.ExecContext(txCtx,
					`UPDATE scheduled_job SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
					JobActive, nowStr, jobID, JobDone,
				); execErr != nil {
					return fault.Wrap(ErrorCodeUnavailable, "reactivate snoozed reminder", sqlite.Classify(execErr))
				}
				job.State = JobActive
				job.UpdatedAt = nowUTC
			}
			snoozeID, idErr := newRandomID("snooze_")
			if idErr != nil {
				return fault.Wrap(ErrorCodeUnavailable, "generate snooze occurrence id", idErr)
			}
			snoozeOcc := Occurrence{
				ID:              snoozeID,
				JobID:           jobID,
				JobVersion:      job.Version,
				ScheduledForUTC: snoozeAt,
				State:           OccurrenceFired,
				Told:            true,
				SnoozeCount:     occ.SnoozeCount + 1,
				CreatedAt:       nowUTC,
				UpdatedAt:       nowUTC,
			}
			if err := s.RecordFire(txCtx, &snoozeOcc); err != nil {
				return err
			}
			occ.Answer = AnswerLater
			occ.AnsweredAt = nowUTC
			occ.SnoozeUntil = snoozeAt
			occ.UpdatedAt = nowUTC
			out = ReminderAnswerResult{
				Job:              job,
				Occurrence:       occ,
				SnoozeOccurrence: &snoozeOcc,
				SnoozeUntil:      snoozeAt,
			}
			return nil
		}

		res, execErr := conn.ExecContext(txCtx,
			`UPDATE scheduled_occurrence
			SET answer = ?, answered_at = ?, updated_at = ?
			WHERE id = ? AND job_id = ? AND state = ? AND answer = ''`,
			AnswerDone, nowStr, nowStr, occurrenceID, jobID, OccurrenceReminded,
		)
		if execErr != nil {
			return fault.Wrap(ErrorCodeUnavailable, "answer reminder occurrence", sqlite.Classify(execErr))
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return fault.New(ErrorCodeReminderAnswered, "reminder has already been answered")
		}
		occ.Answer = AnswerDone
		occ.AnsweredAt = nowUTC
		occ.UpdatedAt = nowUTC
		out = ReminderAnswerResult{
			Job:        job,
			Occurrence: occ,
		}
		return nil
	})
	if err != nil {
		return ReminderAnswerResult{}, err
	}
	return out, nil
}

func (s *SQLiteStore) InsertReminderDelivery(ctx context.Context, d *ReminderDelivery) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if d == nil || strings.TrimSpace(d.OccurrenceID) == "" || strings.TrimSpace(d.Channel) == "" || strings.TrimSpace(d.Destination) == "" || strings.TrimSpace(d.MessageRef) == "" {
		return fault.New(ErrorCodeInvalidArgument, "reminder delivery requires occurrence_id, channel, destination, and message_ref")
	}
	id := strings.TrimSpace(d.ID)
	if id == "" {
		var err error
		id, err = newRandomID("rmd_")
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "generate reminder delivery id", err)
		}
	}
	created := d.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`INSERT INTO scheduled_reminder_delivery (
			id, occurrence_id, channel, account, destination, message_ref, cleared_at, created_at
		) VALUES (?, ?, ?, ?, ?, ?, '', ?)`,
		id, d.OccurrenceID, d.Channel, d.Account, d.Destination, d.MessageRef, sqlite.FormatTime(created.UTC()),
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "insert reminder delivery", sqlite.Classify(err))
	}
	d.ID = id
	d.CreatedAt = created.UTC()
	return nil
}

func (s *SQLiteStore) ListUnclearedReminderDeliveries(ctx context.Context, occurrenceID string) ([]ReminderDelivery, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT id, occurrence_id, channel, account, destination, message_ref, cleared_at, created_at
		FROM scheduled_reminder_delivery
		WHERE occurrence_id = ? AND cleared_at = ''
		ORDER BY created_at ASC, id ASC`,
		occurrenceID,
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list reminder deliveries", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []ReminderDelivery
	for rows.Next() {
		var item ReminderDelivery
		var clearedRaw, createdRaw string
		if err := rows.Scan(&item.ID, &item.OccurrenceID, &item.Channel, &item.Account, &item.Destination, &item.MessageRef, &clearedRaw, &createdRaw); err != nil {
			return nil, fault.Wrap(ErrorCodeUnavailable, "scan reminder delivery", sqlite.Classify(err))
		}
		if createdAt, err := sqlite.ParseTime(createdRaw); err == nil {
			item.CreatedAt = createdAt
		}
		if clearedRaw != "" {
			if clearedAt, err := sqlite.ParseTime(clearedRaw); err == nil {
				item.ClearedAt = clearedAt
			}
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "iterate reminder deliveries", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) MarkReminderDeliveryCleared(ctx context.Context, id string, clearedAt time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE scheduled_reminder_delivery SET cleared_at = ? WHERE id = ? AND cleared_at = ''`,
		sqlite.FormatTime(clearedAt.UTC()), id,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "mark reminder delivery cleared", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) CreateAutomationTest(ctx context.Context, ownerID, specJSON string, now time.Time) (AutomationTest, error) {
	if s == nil || s.db == nil {
		return AutomationTest{}, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return AutomationTest{}, fault.New(ErrorCodeInvalidArgument, "owner_id is required")
	}
	nowUTC := now.UTC()
	nowStr := sqlite.FormatTime(nowUTC)
	hourAgoStr := sqlite.FormatTime(nowUTC.Add(-time.Hour))
	var created AutomationTest
	err := sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		conn := sqlite.Conn(txCtx, s.db)
		var runningCount int
		if err := conn.QueryRowContext(txCtx,
			`SELECT COUNT(*) FROM automation_test WHERE owner_id = ? AND state = 'running'`,
			ownerID,
		).Scan(&runningCount); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "check running automation tests", sqlite.Classify(err))
		}
		if runningCount > 0 {
			return fault.New(ErrorCodeAutomationTestRunning, "another automation test is already running")
		}
		var recentCount int
		if err := conn.QueryRowContext(txCtx,
			`SELECT COUNT(*) FROM automation_test WHERE owner_id = ? AND created_at >= ?`,
			ownerID, hourAgoStr,
		).Scan(&recentCount); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "count recent automation tests", sqlite.Classify(err))
		}
		if recentCount >= maxTestsPerOwnerPerHour {
			return fault.New(ErrorCodeRateLimited, "automation test rate limit reached; try again later")
		}
		id, err := newRandomID("test_")
		if err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "generate automation test id", err)
		}
		if _, err := conn.ExecContext(txCtx,
			`INSERT INTO automation_test (id, owner_id, spec_json, state, result_json, created_at, updated_at)
			VALUES (?, ?, ?, 'running', '{}', ?, ?)`,
			id, ownerID, specJSON, nowStr, nowStr,
		); err != nil {
			classified := sqlite.Classify(err)
			if fault.HasCode(classified, sqlite.ErrorCodeConstraintUnique) {
				return fault.New(ErrorCodeAutomationTestRunning, "another automation test is already running")
			}
			return fault.Wrap(ErrorCodeUnavailable, "insert automation test", classified)
		}
		created = AutomationTest{
			ID:         id,
			OwnerID:    ownerID,
			SpecJSON:   specJSON,
			State:      AutomationTestRunning,
			ResultJSON: "{}",
			CreatedAt:  nowUTC,
			UpdatedAt:  nowUTC,
		}
		return nil
	})
	if err != nil {
		return AutomationTest{}, err
	}
	return created, nil
}

func (s *SQLiteStore) FinishAutomationTest(ctx context.Context, id, state, resultJSON string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if resultJSON == "" {
		resultJSON = "{}"
	}
	_, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE automation_test SET state = ?, result_json = ?, updated_at = ? WHERE id = ?`,
		state, resultJSON, sqlite.FormatTime(now.UTC()), id,
	)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "finish automation test", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) CancelAllRunningAutomationTests(ctx context.Context, now time.Time) (int, error) {
	return s.CancelRunningAutomationTests(ctx, "", now)
}

func (s *SQLiteStore) CancelRunningAutomationTests(ctx context.Context, ownerID string, now time.Time) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	var res sql.Result
	var err error
	nowStr := sqlite.FormatTime(now.UTC())
	if strings.TrimSpace(ownerID) == "" {
		res, err = sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE automation_test SET state = 'cancelled', updated_at = ? WHERE state = 'running'`, nowStr)
	} else {
		res, err = sqlite.Conn(ctx, s.db).ExecContext(ctx,
			`UPDATE automation_test SET state = 'cancelled', updated_at = ? WHERE owner_id = ? AND state = 'running'`, nowStr, ownerID)
	}
	if err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "cancel running automation tests", sqlite.Classify(err))
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *SQLiteStore) GetAutomationTest(ctx context.Context, id string) (AutomationTest, bool, error) {
	if s == nil || s.db == nil {
		return AutomationTest{}, false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	var item AutomationTest
	var createdRaw, updatedRaw string
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT id, owner_id, spec_json, state, result_json, created_at, updated_at FROM automation_test WHERE id = ?`,
		id,
	).Scan(&item.ID, &item.OwnerID, &item.SpecJSON, &item.State, &item.ResultJSON, &createdRaw, &updatedRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return AutomationTest{}, false, nil
	}
	if err != nil {
		return AutomationTest{}, false, fault.Wrap(ErrorCodeUnavailable, "get automation test", sqlite.Classify(err))
	}
	if t, err := sqlite.ParseTime(createdRaw); err == nil {
		item.CreatedAt = t
	}
	if t, err := sqlite.ParseTime(updatedRaw); err == nil {
		item.UpdatedAt = t
	}
	return item, true, nil
}

func (s *SQLiteStore) PruneAutomationTests(ctx context.Context, before time.Time, limit int) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if limit <= 0 {
		limit = 200
	}
	res, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM automation_test WHERE id IN (
			SELECT id FROM automation_test WHERE state <> 'running' AND updated_at < ? ORDER BY updated_at ASC, id ASC LIMIT ?
		)`,
		sqlite.FormatTime(before.UTC()), limit,
	)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "prune automation tests", sqlite.Classify(err))
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *SQLiteStore) OccurrenceByID(ctx context.Context, jobID, occID string) (Occurrence, bool, error) {
	if s == nil || s.db == nil {
		return Occurrence{}, false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(jobID) == "" {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+occColumns+` FROM scheduled_occurrence WHERE id = ?`,
			occID,
		)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+occColumns+` FROM scheduled_occurrence WHERE job_id = ? AND id = ?`,
			jobID, occID,
		)
	}
	if err != nil {
		return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load occurrence by id", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return Occurrence{}, false, rows.Err()
	}
	item, err := scanScheduledOccurrence(rows)
	if err != nil {
		return Occurrence{}, false, err
	}
	return item, true, rows.Err()
}

func (s *SQLiteStore) Occurrences(ctx context.Context, jobID string, limit int) ([]Occurrence, error) {
	return s.OccurrencesPage(ctx, jobID, "", "", limit)
}

func (s *SQLiteStore) OccurrencesPage(ctx context.Context, jobID, afterScheduledFor, afterID string, limit int) ([]Occurrence, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if jobID == "" {
		return nil, fault.New(ErrorCodeInvalidArgument, "job id must not be empty")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if afterScheduledFor == "" {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+occColumns+`
			FROM scheduled_occurrence WHERE job_id = ? ORDER BY scheduled_for_utc DESC, id DESC LIMIT ?`,
			jobID, limit)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+occColumns+`
			FROM scheduled_occurrence
			WHERE job_id = ? AND (scheduled_for_utc < ? OR (scheduled_for_utc = ? AND id < ?))
			ORDER BY scheduled_for_utc DESC, id DESC LIMIT ?`,
			jobID, afterScheduledFor, afterScheduledFor, afterID, limit)
	}
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list occurrences", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	items := []Occurrence{}
	for rows.Next() {
		item, err := scanScheduledOccurrence(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list occurrences", sqlite.Classify(err))
	}
	return items, nil
}

func scanOneScheduledJob(row rowScanner) (Job, bool, error) {
	var job Job
	var createdAtRaw, updatedAtRaw, placesRaw string
	var alertOnFailure, tainted, ring, private int
	err := row.Scan(
		&job.ID, &job.Name, &job.CronExpression, &job.Timezone, &job.Prompt,
		&job.OriginChannel, &job.OriginDestination, &job.OverlapPolicy, &job.CatchUpGraceSeconds,
		&job.State, &job.Version, &createdAtRaw, &updatedAtRaw, &job.WorkflowID, &job.WorkflowInput,
		&job.Context, &tainted, &job.TaintSource,
		&job.TriggerSkillID, &job.TriggerScript, &job.TriggerScriptSHA256, &job.TriggerMode,
		&job.TriggerTimeoutSeconds, &alertOnFailure,
		&job.WhenJSON, &job.Access, &job.Tell, &placesRaw, &job.MaxCostMicros,
		&job.Mode, &ring, &private, &job.SavedViewID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, fault.Wrap(ErrorCodeUnavailable, "load schedule job", sqlite.Classify(err))
	}
	job.Tainted = tainted != 0
	job.TriggerAlertOnFailure = alertOnFailure != 0
	job.Ring = ring != 0
	job.Private = private != 0
	job.Places = decodePlacesJSON(placesRaw, job.OriginChannel, job.OriginDestination)
	createdAt, err := sqlite.ParseTime(createdAtRaw)
	if err != nil {
		return Job{}, false, fault.New(ErrorCodeUnavailable, "job created_at is not a valid timestamp")
	}
	updatedAt, err := sqlite.ParseTime(updatedAtRaw)
	if err != nil {
		return Job{}, false, fault.New(ErrorCodeUnavailable, "job updated_at is not a valid timestamp")
	}
	if !validOverlapPolicy(job.OverlapPolicy) || !validJobState(job.State) || !validContext(job.Context) || job.Tainted != (job.TaintSource != "") {
		return Job{}, false, fault.New(ErrorCodeUnavailable, "job row carries invalid policy, state, context or taint")
	}
	job.CreatedAt = createdAt
	job.UpdatedAt = updatedAt
	return job, true, nil
}

func (s *SQLiteStore) requireOccurrence(ctx context.Context, id string) error {
	var present int
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx, `SELECT 1 FROM scheduled_occurrence WHERE id = ?`, id).Scan(&present)
	if errors.Is(err, sql.ErrNoRows) {
		return fault.New(ErrorCodeJobNotFound, "occurrence not found")
	}
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "load occurrence", sqlite.Classify(err))
	}
	return nil
}

func scanScheduledOccurrence(rows *sql.Rows) (Occurrence, error) {
	var item Occurrence
	var scheduledForRaw, createdAtRaw, updatedAtRaw, snoozeUntilRaw, answeredAtRaw string
	var turnID, resultEventID, safeErrorCode sql.NullString
	var told, tainted int
	if err := rows.Scan(
		&item.ID, &item.JobID, &item.JobVersion, &scheduledForRaw, &item.State,
		&turnID, &resultEventID, &safeErrorCode, &told, &item.Summary, &tainted,
		&item.CostMicros, &item.DurationMS, &item.SnoozeCount, &snoozeUntilRaw, &item.Answer, &answeredAtRaw,
		&createdAtRaw, &updatedAtRaw,
	); err != nil {
		return Occurrence{}, fault.Wrap(ErrorCodeUnavailable, "scan occurrence", sqlite.Classify(err))
	}
	if !validOccurrenceState(item.State) {
		return Occurrence{}, fault.New(ErrorCodeUnavailable, "occurrence row carries invalid state")
	}
	scheduledFor, err := sqlite.ParseTime(scheduledForRaw)
	if err != nil {
		return Occurrence{}, fault.New(ErrorCodeUnavailable, "occurrence fire time is not valid")
	}
	createdAt, err := sqlite.ParseTime(createdAtRaw)
	if err != nil {
		return Occurrence{}, fault.New(ErrorCodeUnavailable, "occurrence created_at is not valid")
	}
	updatedAt, err := sqlite.ParseTime(updatedAtRaw)
	if err != nil {
		return Occurrence{}, fault.New(ErrorCodeUnavailable, "occurrence updated_at is not valid")
	}
	item.ScheduledForUTC = scheduledFor
	item.CreatedAt = createdAt
	item.UpdatedAt = updatedAt
	item.TurnID = turnID.String
	item.ResultEventID = resultEventID.String
	item.SafeErrorCode = safeErrorCode.String
	item.Told = told != 0
	item.Tainted = tainted != 0
	if snoozeUntilRaw != "" {
		if t, parseErr := sqlite.ParseTime(snoozeUntilRaw); parseErr == nil {
			item.SnoozeUntil = t
		}
	}
	if answeredAtRaw != "" {
		if t, parseErr := sqlite.ParseTime(answeredAtRaw); parseErr == nil {
			item.AnsweredAt = t
		}
	}
	return item, nil
}

func (s *SQLiteStore) ActiveOccurrence(ctx context.Context, jobID string) (Occurrence, bool, error) {
	if s == nil || s.db == nil {
		return Occurrence{}, false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if jobID == "" {
		return Occurrence{}, false, fault.New(ErrorCodeInvalidArgument, "job id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+occColumns+`
		FROM scheduled_occurrence WHERE job_id = ? AND state = ? ORDER BY scheduled_for_utc DESC, id DESC LIMIT 1`,
		jobID, OccurrenceFired)
	if err != nil {
		return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load active occurrence", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load active occurrence", sqlite.Classify(err))
		}
		return Occurrence{}, false, nil
	}
	item, err := scanScheduledOccurrence(rows)
	if err != nil {
		return Occurrence{}, false, err
	}
	if err := rows.Err(); err != nil {
		return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load active occurrence", sqlite.Classify(err))
	}
	return item, true, nil
}

func (s *SQLiteStore) AttachTurn(ctx context.Context, id, turnID string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if id == "" || turnID == "" {
		return fault.New(ErrorCodeInvalidArgument, "occurrence and turn ids must not be empty")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`UPDATE scheduled_occurrence SET turn_id = ?, updated_at = ? WHERE id = ? AND state = ?`,
		turnID, sqlite.FormatTime(now.UTC()), id, OccurrenceFired)
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "attach turn", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "attach turn", sqlite.Classify(err))
	}
	if affected == 0 {
		if err := s.requireOccurrence(ctx, id); err != nil {
			return err
		}
		return fault.New(ErrorCodeOccurrenceConflict, "occurrence is no longer fired")
	}
	return nil
}

func (s *SQLiteStore) OccurrenceByFire(ctx context.Context, jobID string, scheduledFor time.Time) (Occurrence, bool, error) {
	if s == nil || s.db == nil {
		return Occurrence{}, false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if jobID == "" {
		return Occurrence{}, false, fault.New(ErrorCodeInvalidArgument, "job id must not be empty")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+occColumns+`
		FROM scheduled_occurrence WHERE job_id = ? AND scheduled_for_utc = ?`,
		jobID, sqlite.FormatTime(scheduledFor.UTC()))
	if err != nil {
		return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load occurrence by fire", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load occurrence by fire", sqlite.Classify(err))
		}
		return Occurrence{}, false, nil
	}
	item, err := scanScheduledOccurrence(rows)
	if err != nil {
		return Occurrence{}, false, err
	}
	if err := rows.Err(); err != nil {
		return Occurrence{}, false, fault.Wrap(ErrorCodeUnavailable, "load occurrence by fire", sqlite.Classify(err))
	}
	return item, true, nil
}

func (s *SQLiteStore) ActiveJobs(ctx context.Context, limit int) ([]Job, error) {
	return s.ActiveJobsAfter(ctx, "", limit)
}

func (s *SQLiteStore) ActiveJobsAfter(ctx context.Context, afterID string, limit int) ([]Job, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+jobColumns+`
		FROM scheduled_job WHERE state = ? AND id > ? ORDER BY id ASC LIMIT ?`,
		JobActive, afterID, limit)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list active jobs", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	jobs := []Job{}
	for rows.Next() {
		job, found, err := scanOneScheduledJob(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !found {
			break
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list active jobs", sqlite.Classify(err))
	}
	return jobs, nil
}

func (s *SQLiteStore) ListInheritedTimezoneActiveJobs(ctx context.Context) ([]Job, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+jobColumns+`
		FROM scheduled_job WHERE state = ? AND timezone = '' ORDER BY id ASC`,
		JobActive)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list inherited timezone jobs", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	jobs := []Job{}
	for rows.Next() {
		job, found, err := scanOneScheduledJob(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !found {
			break
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list inherited timezone jobs", sqlite.Classify(err))
	}
	return jobs, nil
}

func (s *SQLiteStore) FiredOccurrences(ctx context.Context, limit int) ([]Occurrence, error) {
	return s.FiredOccurrencesAfter(ctx, time.Time{}, "", limit)
}

func (s *SQLiteStore) FiredOccurrencesAfter(ctx context.Context, afterFire time.Time, afterID string, limit int) ([]Occurrence, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if afterFire.IsZero() && afterID == "" {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+occColumns+`
			FROM scheduled_occurrence WHERE state = ? ORDER BY scheduled_for_utc ASC, id ASC LIMIT ?`,
			OccurrenceFired, limit)
	} else {
		afterStr := sqlite.FormatTime(afterFire.UTC())
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+occColumns+`
			FROM scheduled_occurrence
			WHERE state = ? AND (scheduled_for_utc > ? OR (scheduled_for_utc = ? AND id > ?))
			ORDER BY scheduled_for_utc ASC, id ASC LIMIT ?`,
			OccurrenceFired, afterStr, afterStr, afterID, limit)
	}
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list fired occurrences", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	items := []Occurrence{}
	for rows.Next() {
		item, err := scanScheduledOccurrence(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list fired occurrences", sqlite.Classify(err))
	}
	return items, nil
}

func (s *SQLiteStore) PruneOccurrences(ctx context.Context, jobID string, before time.Time, limit int) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if jobID == "" {
		return 0, fault.New(ErrorCodeInvalidArgument, "job id must not be empty")
	}
	if limit <= 0 {
		return 0, fault.New(ErrorCodeInvalidArgument, "prune limit must be positive")
	}
	result, err := sqlite.Conn(ctx, s.db).ExecContext(ctx,
		`DELETE FROM scheduled_occurrence WHERE id IN (
			SELECT id FROM scheduled_occurrence
			WHERE job_id = ?
			  AND state IN ('completed','failed','expired','skipped_overlap','cancelled','noop','script_failed','missed','skipped_limit','reminded')
			  AND updated_at < ?
			ORDER BY updated_at, id LIMIT ?
		)`,
		jobID, sqlite.FormatTime(before.UTC()), limit)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "prune occurrences", sqlite.Classify(err))
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "prune occurrences", sqlite.Classify(err))
	}
	return int(affected), nil
}

func (s *SQLiteStore) ListJobs(ctx context.Context, limit int) ([]Job, error) {
	return s.ListJobsAfter(ctx, "", "", limit)
}

func (s *SQLiteStore) ListJobsAfter(ctx context.Context, afterCreatedAt, afterID string, limit int) ([]Job, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if limit <= 0 {
		return nil, fault.New(ErrorCodeInvalidArgument, "list limit must be positive")
	}
	var (
		rows *sql.Rows
		err  error
	)
	if afterCreatedAt == "" {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+jobColumns+`
			FROM scheduled_job ORDER BY created_at DESC, id DESC LIMIT ?`,
			limit)
	} else {
		rows, err = sqlite.Conn(ctx, s.db).QueryContext(ctx,
			`SELECT `+jobColumns+`
			FROM scheduled_job
			WHERE created_at < ? OR (created_at = ? AND id < ?)
			ORDER BY created_at DESC, id DESC LIMIT ?`,
			afterCreatedAt, afterCreatedAt, afterID, limit)
	}
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list jobs", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	jobs := []Job{}
	for rows.Next() {
		job, found, err := scanOneScheduledJob(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		if !found {
			break
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list jobs", sqlite.Classify(err))
	}
	return jobs, nil
}

func (s *SQLiteStore) ListAllJobs(ctx context.Context) ([]Job, error) {
	var all []Job
	afterAt, afterID := "", ""
	for {
		page, err := s.ListJobsAfter(ctx, afterAt, afterID, 250)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 250 {
			return all, nil
		}
		last := page[len(page)-1]
		afterAt = sqlite.FormatTime(last.CreatedAt.UTC())
		afterID = last.ID
	}
}

type FailingJob struct {
	Job                 Job
	LastFailureAt       time.Time
	LastErrorCode       string
	ConsecutiveFailures int
}

func (s *SQLiteStore) ListFailingActiveJobs(ctx context.Context) ([]FailingJob, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		WITH ranked AS (
			SELECT
				o.job_id,
				o.state,
				COALESCE(o.safe_error_code, '') AS safe_error_code,
				o.updated_at,
				ROW_NUMBER() OVER (PARTITION BY o.job_id ORDER BY o.scheduled_for_utc DESC, o.id DESC) AS rn
			FROM scheduled_occurrence o
			WHERE o.state IN ('completed', 'noop', 'failed', 'script_failed', 'expired')
		),
		failing AS (
			SELECT
				job_id,
				MAX(CASE WHEN rn = 1 THEN CASE WHEN state IN ('failed', 'script_failed') THEN 1 ELSE 0 END ELSE 0 END) AS fail1,
				MAX(CASE WHEN rn = 2 THEN CASE WHEN state IN ('failed', 'script_failed') THEN 1 ELSE 0 END ELSE 0 END) AS fail2,
				MAX(CASE WHEN rn = 3 THEN CASE WHEN state IN ('failed', 'script_failed') THEN 1 ELSE 0 END ELSE 0 END) AS fail3,
				MAX(CASE WHEN rn = 1 THEN updated_at ELSE '' END) AS latest_updated_at,
				MAX(CASE WHEN rn = 1 THEN safe_error_code ELSE '' END) AS latest_error_code
			FROM ranked
			WHERE rn <= 3
			GROUP BY job_id
			HAVING fail1 = 1
		)
		SELECT `+jobColumns+`, f.fail1, f.fail2, f.fail3, f.latest_updated_at, f.latest_error_code
		FROM scheduled_job j
		JOIN failing f ON f.job_id = j.id
		WHERE j.state = 'active' AND j.mode = 'run'
		ORDER BY f.latest_updated_at ASC, j.id ASC`,
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list failing active jobs", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var out []FailingJob
	for rows.Next() {
		var job Job
		var createdAtRaw, updatedAtRaw, placesRaw, latestAtRaw, latestErr string
		var alertOnFailure, tainted, ring, private, fail1, fail2, fail3 int
		if err := rows.Scan(
			&job.ID, &job.Name, &job.CronExpression, &job.Timezone, &job.Prompt,
			&job.OriginChannel, &job.OriginDestination, &job.OverlapPolicy, &job.CatchUpGraceSeconds,
			&job.State, &job.Version, &createdAtRaw, &updatedAtRaw, &job.WorkflowID, &job.WorkflowInput,
			&job.Context, &tainted, &job.TaintSource,
			&job.TriggerSkillID, &job.TriggerScript, &job.TriggerScriptSHA256, &job.TriggerMode,
			&job.TriggerTimeoutSeconds, &alertOnFailure,
			&job.WhenJSON, &job.Access, &job.Tell, &placesRaw, &job.MaxCostMicros,
			&job.Mode, &ring, &private, &job.SavedViewID,
			&fail1, &fail2, &fail3, &latestAtRaw, &latestErr,
		); err != nil {
			return nil, fault.Wrap(ErrorCodeUnavailable, "scan failing active job", sqlite.Classify(err))
		}
		job.Tainted = tainted != 0
		job.TriggerAlertOnFailure = alertOnFailure != 0
		job.Ring = ring != 0
		job.Private = private != 0
		job.Places = decodePlacesJSON(placesRaw, job.OriginChannel, job.OriginDestination)
		var pErr error
		if job.CreatedAt, pErr = sqlite.ParseTime(createdAtRaw); pErr != nil {
			return nil, fault.New(ErrorCodeUnavailable, "job created_at is not a valid timestamp")
		}
		if job.UpdatedAt, pErr = sqlite.ParseTime(updatedAtRaw); pErr != nil {
			return nil, fault.New(ErrorCodeUnavailable, "job updated_at is not a valid timestamp")
		}
		latestAt, pErr := sqlite.ParseTime(latestAtRaw)
		if pErr != nil {
			latestAt = job.UpdatedAt
		}
		consecutive := 0
		if fail1 == 1 {
			consecutive = 1
			if fail2 == 1 {
				consecutive = 2
				if fail3 == 1 {
					consecutive = 3
				}
			}
		}
		when := job.ParsedWhen()
		longInterval := IsLongInterval(&when, job.CronExpression)
		if consecutive >= 3 || (longInterval && consecutive >= 1) {
			out = append(out, FailingJob{
				Job:                 job,
				LastFailureAt:       latestAt.UTC(),
				LastErrorCode:       latestErr,
				ConsecutiveFailures: consecutive,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "iterate failing active jobs", sqlite.Classify(err))
	}
	return out, nil
}

func (s *SQLiteStore) RecentFailureStreak(ctx context.Context, jobID, excludeOccurrenceID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT state
		FROM scheduled_occurrence
		WHERE job_id = ? AND id <> ?
		  AND state IN ('completed', 'noop', 'failed', 'script_failed')
		ORDER BY scheduled_for_utc DESC, id DESC
		LIMIT 32`,
		jobID, excludeOccurrenceID,
	)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "query recent failure streak", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	streak := 0
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return 0, fault.Wrap(ErrorCodeUnavailable, "scan recent failure streak", sqlite.Classify(err))
		}
		if st == OccurrenceFailed || st == OccurrenceScriptFailed {
			streak++
			continue
		}
		break
	}
	return streak, rows.Err()
}

func (s *SQLiteStore) HasLimitAlertToday(ctx context.Context, dayStartUTC time.Time) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	var exists bool
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM scheduled_occurrence
			WHERE state = 'skipped_limit' AND told = 1 AND updated_at >= ?
		)`,
		sqlite.FormatTime(dayStartUTC.UTC()),
	).Scan(&exists)
	if err != nil {
		return false, fault.Wrap(ErrorCodeUnavailable, "check daily limit alert", sqlite.Classify(err))
	}
	return exists, nil
}

func (s *SQLiteStore) TodayRunStats(ctx context.Context, dayStartUTC time.Time) (runs int, costMicros int64, err error) {
	if s == nil || s.db == nil {
		return 0, 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	err = sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(o.cost_micros), 0)
		FROM scheduled_occurrence o
		JOIN scheduled_job j ON j.id = o.job_id
		WHERE j.mode = 'run' AND o.created_at >= ?
		  AND o.state IN ('fired', 'completed', 'failed', 'noop', 'script_failed')`,
		sqlite.FormatTime(dayStartUTC.UTC()),
	).Scan(&runs, &costMicros)
	if err != nil {
		return 0, 0, fault.Wrap(ErrorCodeUnavailable, "query today run stats", sqlite.Classify(err))
	}
	return runs, costMicros, nil
}

func (s *SQLiteStore) HasRemindedOccurrence(ctx context.Context, jobID string) (bool, error) {
	if s == nil || s.db == nil {
		return false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	var exists bool
	err := sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM scheduled_occurrence
			WHERE job_id = ? AND state = 'reminded'
		)`,
		jobID,
	).Scan(&exists)
	if err != nil {
		return false, fault.Wrap(ErrorCodeUnavailable, "check reminded occurrence", sqlite.Classify(err))
	}
	return exists, nil
}

func (s *SQLiteStore) ListJobsByWorkflowID(ctx context.Context, workflowID string) ([]Job, error) {
	if s == nil || s.db == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	if strings.TrimSpace(workflowID) == "" {
		return nil, nil
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx,
		`SELECT `+jobColumns+` FROM scheduled_job WHERE workflow_id = ? AND state <> ? ORDER BY created_at ASC, id ASC`,
		strings.TrimSpace(workflowID), JobDeleted,
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "list jobs by workflow id", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()
	var jobs []Job
	for rows.Next() {
		job, found, err := scanOneScheduledJob(rows)
		if err != nil {
			return nil, err
		}
		if !found {
			break
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fault.Wrap(ErrorCodeUnavailable, "iterate workflow jobs", sqlite.Classify(err))
	}
	return jobs, nil
}

func nullableText(value string) any {
	if value == "" {
		return nil
	}
	return value
}
