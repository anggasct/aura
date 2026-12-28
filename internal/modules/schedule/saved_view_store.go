package schedule

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func (s *SQLiteStore) JobBySavedViewID(ctx context.Context, savedViewID string) (Job, bool, error) {
	if s == nil || s.db == nil {
		return Job{}, false, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	trimmed := strings.TrimSpace(savedViewID)
	if trimmed == "" {
		return Job{}, false, nil
	}
	return scanOneScheduledJob(sqlite.Conn(ctx, s.db).QueryRowContext(ctx,
		`SELECT `+jobColumns+`
		FROM scheduled_job
		WHERE saved_view_id = ? AND state <> 'deleted'
		LIMIT 1`, trimmed))
}

func (s *SQLiteStore) DeleteJobBySavedViewIDTx(ctx context.Context, savedViewID string) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	trimmed := strings.TrimSpace(savedViewID)
	if trimmed == "" {
		return nil
	}
	if _, err := sqlite.Conn(ctx, s.db).ExecContext(ctx, `DELETE FROM scheduled_job WHERE saved_view_id = ?`, trimmed); err != nil {
		return fault.Wrap(ErrorCodeUnavailable, "delete saved view schedule job", sqlite.Classify(err))
	}
	return nil
}

func (s *SQLiteStore) CountActiveSubdailySavedViewJobs(ctx context.Context, excludeSavedViewID string) (int, error) {
	if s == nil || s.db == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	rows, err := sqlite.Conn(ctx, s.db).QueryContext(ctx, `
		SELECT `+jobColumns+`
		FROM scheduled_job
		WHERE saved_view_id IS NOT NULL
		  AND saved_view_id <> ?
		  AND state = 'active'`,
		strings.TrimSpace(excludeSavedViewID),
	)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "count subdaily saved view schedules", sqlite.Classify(err))
	}
	defer func() { _ = rows.Close() }()

	count := 0
	for rows.Next() {
		job, found, scanErr := scanOneScheduledJob(rows)
		if scanErr != nil {
			return 0, scanErr
		}
		if !found {
			continue
		}
		if IsSubdailyJob(&job) {
			count++
		}
	}
	if err := rows.Err(); err != nil {
		return 0, fault.Wrap(ErrorCodeUnavailable, "iterate subdaily saved view schedules", sqlite.Classify(err))
	}
	return count, nil
}

func IsSubdailyJob(job *Job) bool {
	if job == nil {
		return false
	}
	return EstimatedJobInterval(job) < 24*time.Hour
}

func EstimatedJobInterval(job *Job) time.Duration {
	if job == nil {
		return 24 * time.Hour
	}
	w, err := ParseWhenJSON(job.WhenJSON)
	if err != nil {
		return 24 * time.Hour
	}
	return EstimatedWhenInterval(&w)
}

func EstimatedWhenInterval(w *When) time.Duration {
	if w == nil {
		return 24 * time.Hour
	}
	switch w.Kind {
	case WhenInterval:
		if w.EveryMinutes > 0 {
			return time.Duration(w.EveryMinutes) * time.Minute
		}
		return time.Hour
	case WhenDaily:
		if len(w.Times) > 1 {
			return 24 * time.Hour / time.Duration(len(w.Times))
		}
		return 24 * time.Hour
	case WhenWeekly:
		if len(w.Days) > 0 && len(w.Times) > 0 {
			runsPerWeek := len(w.Days) * len(w.Times)
			return (7 * 24 * time.Hour) / time.Duration(runsPerWeek)
		}
		return 7 * 24 * time.Hour
	case WhenMonthly:
		return 30 * 24 * time.Hour
	case WhenOnce:
		return 365 * 24 * time.Hour
	case WhenCron:
		if spec, err := ParseExpression(w.Expr); err == nil {
			base := time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC)
			if t1, err1 := NextFire(&spec, time.UTC, base); err1 == nil {
				if t2, err2 := NextFire(&spec, time.UTC, t1); err2 == nil {
					return t2.Sub(t1)
				}
			}
		}
		return 24 * time.Hour
	default:
		return 24 * time.Hour
	}
}

// MaxSubdailySavedViewJobs bounds how many saved views of the owner may renew more often than daily.
const MaxSubdailySavedViewJobs = 5

func (s *SQLiteStore) EnsureSubdailySavedViewRoom(ctx context.Context, savedViewID string) error {
	count, err := s.CountActiveSubdailySavedViewJobs(ctx, savedViewID)
	if err != nil {
		return err
	}
	if count >= MaxSubdailySavedViewJobs {
		return fault.New(ErrorCodeJobStateInvalid, "too many saved views renew more often than daily")
	}
	return nil
}

// ConfirmSavedViewJob lifts the confirmation gate after the owner confirmed the view itself.
func (s *SQLiteStore) ConfirmSavedViewJob(ctx context.Context, savedViewID string, now time.Time) error {
	if s == nil || s.db == nil {
		return fault.New(ErrorCodeInvalidArgument, "schedule store must not be nil")
	}
	return sqlite.RunInImmediateTx(ctx, s.db, func(txCtx context.Context) error {
		job, found, err := s.JobBySavedViewID(txCtx, savedViewID)
		if err != nil || !found || job.State != JobNeedsCheck {
			return err
		}
		// A schedule that would break the sub-daily limit comes back switched off.
		state := JobActive
		if IsSubdailyJob(&job) {
			count, cErr := s.CountActiveSubdailySavedViewJobs(txCtx, savedViewID)
			if cErr != nil {
				return cErr
			}
			if count >= MaxSubdailySavedViewJobs {
				state = JobPaused
			}
		}
		if _, err := sqlite.Conn(txCtx, s.db).ExecContext(txCtx, `
			UPDATE scheduled_job
			SET state = ?, tainted = 0, taint_source = NULL, version = version + 1, updated_at = ?
			WHERE id = ? AND state = ?`,
			state, sqlite.FormatTime(now.UTC()), job.ID, JobNeedsCheck,
		); err != nil {
			return fault.Wrap(ErrorCodeUnavailable, "confirm saved view schedule", sqlite.Classify(err))
		}
		return nil
	})
}

type savedViewRenewalOutcome struct {
	CostMicros  int64  `json:"cost_micros"`
	SafeErrCode string `json:"safe_err_code,omitempty"`
	Skipped     bool   `json:"skipped,omitempty"`
}

func (r *Runner) driveSavedView(ctx context.Context, inv durable.Invocation, job *Job, occurrence *Occurrence) error {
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
	raw, err := inv.RunAction(ctx, "view_renew", func(actionCtx context.Context) ([]byte, error) {
		costMicros, safeErr, runErr := r.savedViewRenewal.RunScheduledViewRenewal(actionCtx, job.SavedViewID, occurrence.ID)
		if durable.Preempted(actionCtx) {
			return nil, context.Cause(actionCtx)
		}
		out := savedViewRenewalOutcome{
			CostMicros:  costMicros,
			SafeErrCode: safeErr,
		}
		if runErr != nil && out.SafeErrCode == "" {
			out.SafeErrCode = "renewal_failed"
		}
		if out.SafeErrCode == "view_updating" {
			out.Skipped = true
		}
		return json.Marshal(out)
	})
	if err != nil {
		return err
	}
	var out savedViewRenewalOutcome
	if err := json.Unmarshal(raw, &out); err != nil {
		return Errorf(ErrorCodeInvalidArgument, "journaled saved view renewal outcome is not valid")
	}
	if out.Skipped {
		return r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceSkippedOverlap,
			safeErrorCode: "view_updating",
			told:          false,
		})
	}
	if out.SafeErrCode != "" {
		return r.settle(ctx, occurrence, &settlement{
			state:         OccurrenceFailed,
			safeErrorCode: out.SafeErrCode,
			costMicros:    out.CostMicros,
			told:          false,
		})
	}
	return r.settle(ctx, occurrence, &settlement{
		state:      OccurrenceCompleted,
		costMicros: out.CostMicros,
		told:       false,
	})
}
