package schedule

import (
	"context"
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
)

const passLimit = 512

type PassStore interface {
	ActiveJobs(ctx context.Context, limit int) ([]Job, error)
	FiredOccurrences(ctx context.Context, limit int) ([]Occurrence, error)
	ActiveOccurrence(ctx context.Context, jobID string) (Occurrence, bool, error)
}

type PaginatedPassStore interface {
	PassStore
	ActiveJobsAfter(ctx context.Context, afterID string, limit int) ([]Job, error)
	FiredOccurrencesAfter(ctx context.Context, afterFire time.Time, afterID string, limit int) ([]Occurrence, error)
	OccurrenceByFire(ctx context.Context, jobID string, scheduledFor time.Time) (Occurrence, bool, error)
}

type RunsRequest struct {
	Starter         Starter
	Store           PassStore
	Now             time.Time
	Reuse           durable.ReusePolicy
	LeaderGate      durable.LeaderGate
	OwnerTimezone   string
	DefaultTimezone string
}

type passTally struct {
	started  int
	problems []error
}

func (p *passTally) add(err error) {
	if err != nil {
		p.problems = append(p.problems, err)
		return
	}
	p.started++
}

func StartRuns(ctx context.Context, req *RunsRequest) (int, error) {
	if req == nil || req.Starter == nil || req.Store == nil {
		return 0, Errorf(ErrorCodeInvalidArgument, "schedule pass needs a starter and a store")
	}
	if req.LeaderGate != nil {
		epoch, active, err := req.LeaderGate.LeaderFencingEpoch(ctx)
		if err != nil {
			return 0, Errorf(ErrorCodeUnavailable, "schedule pass leader lease check failed: %v", err)
		}
		if !active || epoch < 1 {
			return 0, Errorf(ErrorCodeUnavailable, "schedule pass refused: node is not active mesh leader")
		}
	}

	tally := &passTally{}
	paginated, hasPagination := req.Store.(PaginatedPassStore)

	if hasPagination {
		var afterFire time.Time
		var afterID string
		for {
			page, err := paginated.FiredOccurrencesAfter(ctx, afterFire, afterID, passLimit)
			if err != nil {
				return tally.started, errors.Join(append(tally.problems, err)...)
			}
			for i := range page {
				occ := page[i]
				tally.add(StartFire(ctx, &FireRequest{
					Starter:      req.Starter,
					JobID:        occ.JobID,
					Instant:      occ.ScheduledForUTC,
					OccurrenceID: occ.ID,
					SnoozeCount:  occ.SnoozeCount,
					Reuse:        req.Reuse,
				}))
			}
			if len(page) < passLimit {
				break
			}
			last := page[len(page)-1]
			afterFire, afterID = last.ScheduledForUTC, last.ID
		}
	} else {
		fired, err := req.Store.FiredOccurrences(ctx, passLimit)
		if err != nil {
			return 0, err
		}
		for i := range fired {
			tally.add(StartFire(ctx, &FireRequest{
				Starter:      req.Starter,
				JobID:        fired[i].JobID,
				Instant:      fired[i].ScheduledForUTC,
				OccurrenceID: fired[i].ID,
				SnoozeCount:  fired[i].SnoozeCount,
				Reuse:        req.Reuse,
			}))
		}
	}

	scheduleJob := func(job *Job) {
		_, busy, err := req.Store.ActiveOccurrence(ctx, job.ID)
		if err != nil {
			tally.add(err)
			return
		}
		if busy {
			return
		}
		after := req.Now
		if job.IsOnce() {
			_, loc, locErr := ResolveJobLocation(job, req.OwnerTimezone, req.DefaultTimezone)
			if locErr == nil {
				when := job.ParsedWhen()
				if inst, instErr := OnceInstant(&when, loc); instErr == nil && !inst.After(req.Now) {
					alreadyRecorded := false
					if hasPagination {
						if _, found, fErr := paginated.OccurrenceByFire(ctx, job.ID, inst); fErr == nil && found {
							alreadyRecorded = true
						}
					}
					if !alreadyRecorded {
						after = inst.Add(-time.Second)
					}
				}
			}
		}
		err = StartNext(ctx, &NextRequest{
			Starter:         req.Starter,
			Job:             job,
			After:           after,
			OwnerTimezone:   req.OwnerTimezone,
			DefaultTimezone: req.DefaultTimezone,
		})
		if isNoNextFire(err) {
			return
		}
		tally.add(err)
	}

	if hasPagination {
		afterID := ""
		for {
			page, err := paginated.ActiveJobsAfter(ctx, afterID, passLimit)
			if err != nil {
				return tally.started, errors.Join(append(tally.problems, err)...)
			}
			for i := range page {
				scheduleJob(&page[i])
			}
			if len(page) < passLimit {
				break
			}
			afterID = page[len(page)-1].ID
		}
	} else {
		jobs, err := req.Store.ActiveJobs(ctx, passLimit)
		if err != nil {
			return tally.started, errors.Join(append(tally.problems, err)...)
		}
		for i := range jobs {
			scheduleJob(&jobs[i])
		}
	}

	return tally.started, errors.Join(tally.problems...)
}
