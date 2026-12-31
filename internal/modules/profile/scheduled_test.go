package profile_test

import (
	"context"
	"database/sql"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/secret"
)

type planRig struct {
	t     *testing.T
	svc   *profile.Service
	store *profile.SQLiteStore
	now   time.Time
	start time.Time
	db    *sql.DB
}

// newPlanRig holds "Bandung" today and "Surabaya" planned from a month ahead.
func newPlanRig(t *testing.T) (plan *planRig, current, planned profile.Fact) {
	t.Helper()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	rig, store := newScopedOpsRig(t, nil, now)
	plan = &planRig{t: t, svc: rig.module.Service(), store: store, now: now, start: now.AddDate(0, 1, 0), db: rig.DB}
	current, err := plan.svc.SetFact(t.Context(), "owner", "identity", "city", "Bandung", nil, now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("set current: %v", err)
	}
	planned = plan.set("Surabaya", &plan.start, nil)
	return plan, current, planned
}

func (p *planRig) set(value string, from, until *time.Time) profile.Fact {
	p.t.Helper()
	fact, err := p.svc.SetTemporalFact(p.t.Context(), &profile.SetFactInput{
		OwnerID: "owner", Category: "identity", Key: "city", Value: value, ValidFrom: from, ValidUntil: until,
	}, p.now)
	if err != nil {
		p.t.Fatalf("set %s: %v", value, err)
	}
	return fact
}

// held is what Aura puts into its context at the given time.
func (p *planRig) held(at time.Time) []string {
	p.t.Helper()
	part, err := p.svc.Retrieve(p.t.Context(), &profile.RetrieveQuery{OwnerID: "owner", MaxFacts: 10, MaxTokens: 1000}, at)
	if err != nil {
		p.t.Fatalf("retrieve: %v", err)
	}
	values := []string{}
	for i := range part.Facts {
		values = append(values, part.Facts[i].Value)
	}
	slices.Sort(values)
	return values
}

func (p *planRig) wantHeld(at time.Time, want ...string) {
	p.t.Helper()
	if got := p.held(at); !slices.Equal(got, want) {
		p.t.Fatalf("held at %s = %v, want %v", at.Format(time.DateTime), got, want)
	}
}

func (p *planRig) fact(id string) profile.Fact {
	p.t.Helper()
	fact, found, err := p.store.GetFact(p.t.Context(), id)
	if err != nil || !found {
		p.t.Fatalf("get %s: %v %v", id, found, err)
	}
	return fact
}

func TestScheduledValueLeavesTheCurrentOneInForce(t *testing.T) {
	plan, current, planned := newPlanRig(t)
	day := 24 * time.Hour

	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(plan.start.Add(-time.Second), "Bandung")
	plan.wantHeld(plan.start, "Surabaya")

	// Nothing about the current value changes before the date.
	if got := plan.fact(current.ID); got.Status != profile.StatusActive || got.ValidUntil != nil || got.SupersededByID != "" {
		t.Fatalf("current before the date = %+v", got)
	}

	part, err := plan.svc.Retrieve(t.Context(), &profile.RetrieveQuery{OwnerID: "owner", MaxFacts: 10, MaxTokens: 1000}, plan.start.Add(day))
	if err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	if len(part.Facts) != 1 || part.Facts[0].RecentChange != "(changed from Bandung on 2026-08-01)" {
		t.Fatalf("after the date = %+v", part.Facts)
	}

	if _, err := plan.svc.ExpireScopedFacts(t.Context(), "owner", []string{profile.DefaultAgentID}, plan.start.Add(day)); err != nil {
		t.Fatalf("expire: %v", err)
	}
	got := plan.fact(current.ID)
	if got.Status != profile.StatusSuperseded || got.ValidUntil == nil || !got.ValidUntil.Equal(plan.start) || got.SupersededByID != planned.ID {
		t.Fatalf("current after the sweep = %+v", got)
	}
	plan.wantHeld(plan.start.Add(2*day), "Surabaya")
}

func TestScheduledValueCanMove(t *testing.T) {
	plan, current, planned := newPlanRig(t)

	later := plan.start.AddDate(0, 1, 0)
	plan.set("Surabaya", &later, nil)
	plan.wantHeld(plan.start, "Bandung")
	plan.wantHeld(later, "Surabaya")

	earlier := plan.now.AddDate(0, 0, 7)
	if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: planned.ID, ValidFrom: &earlier}, plan.now); err != nil {
		t.Fatalf("date: %v", err)
	}
	plan.wantHeld(earlier.Add(-time.Second), "Bandung")
	plan.wantHeld(earlier, "Surabaya")

	plan.set("Surabaya", nil, nil)
	plan.wantHeld(plan.now, "Surabaya")
	if got := plan.fact(current.ID); got.Status != profile.StatusSuperseded {
		t.Fatalf("replaced value status = %s", got.Status)
	}
}

func TestDroppingThePlanKeepsTheCurrentValue(t *testing.T) {
	after := func(p *planRig) time.Time { return p.start.AddDate(0, 0, 1) }

	t.Run("forgotten then restored", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if err := plan.svc.DeleteFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
			t.Fatalf("delete: %v", err)
		}
		plan.wantHeld(after(plan), "Bandung")
		if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", planned.ID, plan.now.Add(time.Second)); err != nil {
			t.Fatalf("restore: %v", err)
		}
		plan.wantHeld(plan.now.Add(time.Minute), "Bandung")
		plan.wantHeld(after(plan), "Surabaya")
	})

	t.Run("rejected", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if err := plan.svc.RejectFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
			t.Fatalf("reject: %v", err)
		}
		plan.wantHeld(after(plan), "Bandung")
	})

	t.Run("current value stated again", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		plan.set("Bandung", nil, nil)
		plan.wantHeld(after(plan), "Bandung")
		if got := plan.fact(planned.ID); got.Status != profile.StatusSuperseded {
			t.Fatalf("dropped plan status = %s", got.Status)
		}
	})

	t.Run("middle of two plans", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		last := plan.start.AddDate(0, 1, 0)
		plan.set("Jakarta", &last, nil)
		plan.wantHeld(plan.now, "Bandung")
		plan.wantHeld(after(plan), "Surabaya")
		plan.wantHeld(last, "Jakarta")
		if err := plan.svc.DeleteFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
			t.Fatalf("delete: %v", err)
		}
		plan.wantHeld(after(plan), "Bandung")
		plan.wantHeld(last, "Jakarta")
	})
}

func TestRewordingKeepsThePlan(t *testing.T) {
	t.Run("current value", func(t *testing.T) {
		plan, current, planned := newPlanRig(t)
		if _, err := plan.svc.ChangeFactBySentence(t.Context(), "owner", current.ID, "I live in Bandung", plan.now); err != nil {
			t.Fatalf("change: %v", err)
		}
		plan.wantHeld(plan.now, "I live in Bandung")
		plan.wantHeld(plan.start, "Surabaya")
		if err := plan.svc.DeleteFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
			t.Fatalf("delete: %v", err)
		}
		plan.wantHeld(plan.start, "I live in Bandung")
	})

	t.Run("planned value", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if _, err := plan.svc.ChangeFactBySentence(t.Context(), "owner", planned.ID, "I move to Surabaya", plan.now); err != nil {
			t.Fatalf("change: %v", err)
		}
		plan.wantHeld(plan.now, "Bandung")
		plan.wantHeld(plan.start, "I move to Surabaya")
	})
}

func TestShortStayBeforeThePlanKeepsIt(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	back := plan.now.AddDate(0, 0, 7)
	plan.set("Jakarta", nil, &back)
	plan.wantHeld(plan.now, "Jakarta")
	plan.wantHeld(plan.start, "Surabaya")
}

func TestAcceptedPlanFromAChatWaitsForItsDate(t *testing.T) {
	plan, _, planned := newPlanRig(t)
	if err := plan.svc.RejectFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
		t.Fatalf("reject: %v", err)
	}
	seedEventForTemporal(t, plan.db, "main/app/move", "ev-move", plan.now)
	learned, err := plan.svc.ProposeTemporalFact(t.Context(), &profile.TemporalProposal{
		OwnerID: "owner", Category: "identity", Key: "city", Value: "Jakarta", ValidFrom: &plan.start,
		Evidence: &profile.Evidence{
			SourceEventID: "ev-move", SourceDigest: profile.ValueDigest("Jakarta"),
			Provider: "test", Model: "m1", PromptVersion: profile.CurrentPromptVersion,
			PromptDigest: profile.ValueDigest("p"), ObservedAt: plan.now,
		},
	}, plan.now)
	if err != nil {
		t.Fatalf("propose: %v", err)
	}
	if _, err := plan.svc.AcceptFactWithOptions(t.Context(), "owner", nil, learned.ID, true, plan.now); err != nil {
		t.Fatalf("accept: %v", err)
	}
	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(plan.start, "Jakarta")
}

func TestGoingBackOnADate(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	back := plan.start.AddDate(0, 2, 0)
	plan.set("Bandung", &back, nil)
	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(plan.start, "Surabaya")
	plan.wantHeld(back, "Bandung")
}

func TestPlannedStayReturnsToTheCurrentValue(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	from, until := plan.now.AddDate(0, 0, 7), plan.now.AddDate(0, 0, 14)
	trip := plan.set("Jakarta", &from, &until)
	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(from, "Jakarta")
	plan.wantHeld(until.Add(time.Hour), "Bandung")
	plan.wantHeld(plan.start, "Surabaya")
	if err := plan.svc.DeleteFact(t.Context(), "owner", trip.ID, plan.now); err != nil {
		t.Fatalf("delete: %v", err)
	}
	plan.wantHeld(from, "Bandung")
	plan.wantHeld(plan.start, "Surabaya")
}

func TestForgettingAndRestoringNeverLeavesTwoValues(t *testing.T) {
	afterStart := func(p *planRig) time.Time { return p.start.AddDate(0, 0, 2) }
	remove := func(t *testing.T, p *planRig, id string, at time.Time) {
		t.Helper()
		if err := p.svc.DeleteFact(t.Context(), "owner", id, at); err != nil {
			t.Fatalf("delete: %v", err)
		}
	}
	restore := func(t *testing.T, p *planRig, id string, at time.Time) {
		t.Helper()
		if _, err := p.store.RestoreDeletedFact(t.Context(), "owner", id, at); err != nil {
			t.Fatalf("restore: %v", err)
		}
	}

	t.Run("new value forgotten after it started", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		remove(t, plan, planned.ID, afterStart(plan))
		plan.wantHeld(afterStart(plan))
		restore(t, plan, planned.ID, afterStart(plan).Add(time.Hour))
		plan.wantHeld(afterStart(plan).Add(time.Hour), "Surabaya")
	})

	t.Run("both forgotten and restored", func(t *testing.T) {
		plan, current, planned := newPlanRig(t)
		remove(t, plan, current.ID, plan.now)
		remove(t, plan, planned.ID, plan.now)
		restore(t, plan, planned.ID, plan.now.Add(time.Second))
		restore(t, plan, current.ID, plan.now.Add(2*time.Second))
		plan.wantHeld(plan.now.Add(time.Minute), "Bandung")
		plan.wantHeld(afterStart(plan), "Surabaya")
	})
}

func TestEndDateTheOwnerSetSurvivesThePlan(t *testing.T) {
	plan, current, planned := newPlanRig(t)
	end := plan.start.AddDate(0, 3, 0)
	if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: current.ID, ValidUntil: &end}, plan.now); err != nil {
		t.Fatalf("date: %v", err)
	}
	plan.wantHeld(plan.start, "Surabaya")
	plan.wantHeld(end.Add(time.Hour), "Surabaya")
	if err := plan.svc.DeleteFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
		t.Fatalf("delete: %v", err)
	}
	plan.wantHeld(end.Add(-time.Hour), "Bandung")
	plan.wantHeld(end.Add(time.Hour))
}

func TestLaterChangeKeepsTheEarlierHistory(t *testing.T) {
	plan, current, _ := newPlanRig(t)
	plan.now = plan.start.AddDate(0, 0, 10)
	plan.set("Medan", nil, nil)
	if got := plan.fact(current.ID); got.ValidUntil == nil || !got.ValidUntil.Equal(plan.start) {
		t.Fatalf("first value ended at %v, want %v", got.ValidUntil, plan.start)
	}
}

func TestAcceptingWhatHoldsNowKeepsThePlan(t *testing.T) {
	plan, current, _ := newPlanRig(t)
	if _, err := plan.svc.AcceptFactWithOptions(t.Context(), "owner", nil, current.ID, true, plan.now); err != nil {
		t.Fatalf("accept: %v", err)
	}
	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(plan.start, "Surabaya")
}

func TestTidyingUpKeepsAGuessedPlanBesideWhatHoldsNow(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	rig, store := newScopedOpsRig(t, nil, now)
	svc := rig.module.Service()
	start := now.AddDate(0, 1, 0)
	guess := func(value string, from *time.Time, seen time.Time) profile.Fact {
		t.Helper()
		var fact profile.Fact
		for i := range 3 {
			event := value + strconv.Itoa(i)
			seedEventForTemporal(t, rig.DB, "main/app/"+event, event, seen)
			var err error
			fact, err = svc.ProposeTemporalFact(t.Context(), &profile.TemporalProposal{
				OwnerID: "owner", AgentID: "main", Category: "identity", Key: "city", Value: value, ValidFrom: from,
				Evidence: &profile.Evidence{SourceEventID: event, SourceDigest: event, Provider: "p", Model: "m", ObservedAt: seen},
			}, seen)
			if err != nil {
				t.Fatalf("propose %s: %v", value, err)
			}
		}
		return fact
	}
	current := guess("Bandung", nil, now.Add(-3*time.Hour))
	planned := guess("Surabaya", &start, now.Add(-time.Hour))
	if current.Status != profile.StatusActive || planned.Status != profile.StatusCandidate {
		t.Fatalf("setup: current %s, planned %s", current.Status, planned.Status)
	}

	caller := &stubConsolidationCaller{classifyFn: func(_ context.Context, pairs []profile.ContradictionPair) ([]profile.ContradictionDecision, error) {
		var out []profile.ContradictionDecision
		for i := range pairs {
			out = append(out, profile.ContradictionDecision{PairIndex: i, Relation: profile.RelationSupersedes})
		}
		return out, nil
	}}
	cfg := profile.Default()
	cfg.ConsolidationEnabled = true
	cons, err := profile.NewConsolidator(&profile.ConsolidatorDeps{
		Config: cfg, Store: store, Service: svc, Episodes: &stubEpisodeReader{scopes: []string{"main"}},
		Caller: caller, Scanner: secret.New(), Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewConsolidator: %v", err)
	}
	for range 2 {
		if _, err := cons.RunOnce(t.Context(), profile.ConsolidateOptions{OwnerID: "owner", ForceLLM: true}, now); err != nil {
			t.Fatalf("RunOnce: %v", err)
		}
	}

	plan := &planRig{t: t, svc: svc, store: store, now: now, start: start, db: rig.DB}
	plan.wantHeld(now, "Bandung")
	plan.wantHeld(start, "Surabaya")
}
