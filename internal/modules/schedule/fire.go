package schedule

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
)

const fireKeyLayout = "20060102T150405.000000000Z"

type Starter interface {
	Start(ctx context.Context, req durable.StartRequest) (durable.RunRef, error)
}

type firePayload struct {
	JobID        string    `json:"job_id"`
	Instant      time.Time `json:"instant"`
	Chain        bool      `json:"chain"`
	Expression   string    `json:"expression"`
	Timezone     string    `json:"timezone"`
	JobVersion   int64     `json:"job_version,omitempty"`
	WhenDigest   string    `json:"when_digest,omitempty"`
	OccurrenceID string    `json:"occurrence_id,omitempty"`
	SnoozeCount  int       `json:"snooze_count,omitempty"`
}

func fireKey(jobID string, instant time.Time) string {
	return HandlerName + "/" + jobID + "/" + instant.UTC().Format(fireKeyLayout)
}

func (f *firePayload) validate() error {
	if strings.TrimSpace(f.JobID) == "" || f.Instant.IsZero() {
		return Errorf(ErrorCodeInvalidArgument, "schedule run needs a job and an instant")
	}
	if f.Chain && f.Expression == "" && f.WhenDigest == "" {
		return Errorf(ErrorCodeInvalidArgument, "scheduled run needs its expression or schedule digest")
	}
	return nil
}

func decodeFire(raw []byte) (firePayload, error) {
	var fire firePayload
	if err := json.Unmarshal(raw, &fire); err != nil {
		return firePayload{}, Errorf(ErrorCodeInvalidArgument, "schedule run payload is not valid")
	}
	if err := fire.validate(); err != nil {
		return firePayload{}, err
	}
	fire.Instant = fire.Instant.UTC()
	return fire, nil
}

type FireRequest struct {
	Starter      Starter
	JobID        string
	Instant      time.Time
	Chain        bool
	Expression   string
	Timezone     string
	JobVersion   int64
	WhenDigest   string
	OccurrenceID string
	SnoozeCount  int
	Reuse        durable.ReusePolicy
}

func StartFire(ctx context.Context, req *FireRequest) error {
	if req == nil || req.Starter == nil {
		return Errorf(ErrorCodeInvalidArgument, "fire start needs a starter")
	}
	fire := firePayload{
		JobID:        req.JobID,
		Instant:      req.Instant.UTC(),
		Chain:        req.Chain,
		Expression:   req.Expression,
		Timezone:     req.Timezone,
		JobVersion:   req.JobVersion,
		WhenDigest:   req.WhenDigest,
		OccurrenceID: req.OccurrenceID,
		SnoozeCount:  req.SnoozeCount,
	}
	if err := fire.validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(fire)
	if err != nil {
		return err
	}
	_, err = req.Starter.Start(ctx, durable.StartRequest{
		Handler: HandlerName,
		Key:     fireKey(fire.JobID, fire.Instant),
		Payload: payload,
		Reuse:   req.Reuse,
	})
	return err
}

type NextRequest struct {
	Starter         Starter
	Job             *Job
	After           time.Time
	OwnerTimezone   string
	DefaultTimezone string
	Reuse           durable.ReusePolicy
}

func StartNext(ctx context.Context, req *NextRequest) error {
	if req == nil || req.Job == nil {
		return Errorf(ErrorCodeInvalidArgument, "next fire start needs a job")
	}
	fire, resolvedTZ, err := NextFireForJob(req.Job, req.OwnerTimezone, req.DefaultTimezone, req.After)
	if err != nil {
		return err
	}
	return StartFire(ctx, &FireRequest{
		Starter:    req.Starter,
		JobID:      req.Job.ID,
		Instant:    fire,
		Chain:      true,
		Expression: req.Job.CronExpression,
		Timezone:   resolvedTZ,
		JobVersion: req.Job.Version,
		WhenDigest: WhenDigest(req.Job.WhenJSON),
		Reuse:      req.Reuse,
	})
}

func ResolveJobLocation(job *Job, ownerTZ, defaultTZ string) (string, *time.Location, error) {
	tz := ""
	if job != nil {
		tz = strings.TrimSpace(job.Timezone)
	}
	tz = cmp.Or(tz, strings.TrimSpace(ownerTZ), strings.TrimSpace(defaultTZ), "UTC")
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return "", nil, Errorf(ErrorCodeTimezoneInvalid, "timezone is not a valid IANA name")
	}
	return tz, loc, nil
}

func NextFireForJob(job *Job, ownerTZ, defaultTZ string, after time.Time) (time.Time, string, error) {
	if job == nil {
		return time.Time{}, "", Errorf(ErrorCodeInvalidArgument, "job must not be nil")
	}
	resolvedTZ, loc, err := ResolveJobLocation(job, ownerTZ, defaultTZ)
	if err != nil {
		return time.Time{}, "", err
	}
	when := job.ParsedWhen()
	if when.Kind == "" {
		when = WhenFromCron(job.CronExpression)
	}
	next, err := NextFireWhen(&when, loc, after)
	if err != nil {
		return time.Time{}, resolvedTZ, err
	}
	return next, resolvedTZ, nil
}

func nextFireOf(job *Job, after time.Time) (time.Time, error) {
	next, _, err := NextFireForJob(job, "", "", after)
	return next, err
}

func isNoNextFire(err error) bool {
	return errors.Is(err, ErrNoNextFire)
}
