package schedule

import (
	"context"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestLeaderGateRefusesStandbyScheduleRuns(t *testing.T) {
	standbyGate := durable.LeaderGateFunc(func(context.Context) (int64, bool, error) {
		return 0, false, nil
	})
	started, err := StartRuns(t.Context(), &RunsRequest{
		Starter:    &standbyTestStarter{},
		Store:      &standbyTestPassStore{},
		Now:        time.Now().UTC(),
		LeaderGate: standbyGate,
	})
	if !fault.HasCode(err, ErrorCodeUnavailable) || started != 0 {
		t.Fatalf("expected StartRuns to refuse on standby, got started=%d err=%v", started, err)
	}
}

type standbyTestStarter struct{}

func (s *standbyTestStarter) Start(context.Context, durable.StartRequest) (durable.RunRef, error) {
	return durable.RunRef{}, nil
}

type standbyTestPassStore struct{}

func (e *standbyTestPassStore) ActiveJobs(context.Context, int) ([]Job, error) { return nil, nil }
func (e *standbyTestPassStore) FiredOccurrences(context.Context, int) ([]Occurrence, error) {
	return nil, nil
}
func (e *standbyTestPassStore) ActiveOccurrence(context.Context, string) (Occurrence, bool, error) {
	return Occurrence{}, false, nil
}
