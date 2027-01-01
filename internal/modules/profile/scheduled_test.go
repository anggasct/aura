package profile_test

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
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

// planned lists what waits for its start, by date.
func (p *planRig) planned() []string {
	p.t.Helper()
	plans, err := p.svc.Plans(p.t.Context(), "owner", "main", "identity", "city")
	if err != nil {
		p.t.Fatalf("plans: %v", err)
	}
	out := []string{}
	for i := range plans {
		out = append(out, plans[i].ValidFrom.Format(time.DateOnly)+" "+plans[i].Value)
	}
	return out
}

func (p *planRig) wantPlanned(want ...string) {
	p.t.Helper()
	if got := p.planned(); !slices.Equal(got, want) {
		p.t.Fatalf("planned = %v, want %v", got, want)
	}
}

func (p *planRig) forget(id string) {
	p.t.Helper()
	if err := p.svc.DeleteFact(p.t.Context(), "owner", id, p.now); err != nil {
		p.t.Fatalf("forget: %v", err)
	}
}

func TestPlannedValueTakesOverOnItsDate(t *testing.T) {
	plan, current, planned := newPlanRig(t)
	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(plan.start.Add(-time.Second), "Bandung")
	if got := plan.fact(current.ID); got.Status != profile.StatusActive || got.ValidUntil != nil || got.SupersededByID != "" {
		t.Fatalf("the plan changed the current value: %+v", got)
	}
	if got := plan.fact(planned.ID); got.Status != profile.StatusScheduled {
		t.Fatalf("plan status = %s", got.Status)
	}

	// Nothing ran in between: the first read after the date sees the change.
	part, err := plan.svc.Retrieve(t.Context(), &profile.RetrieveQuery{OwnerID: "owner", MaxFacts: 10, MaxTokens: 1000}, plan.start.AddDate(0, 0, 5))
	if err != nil {
		t.Fatalf("retrieve: %v", err)
	}
	if len(part.Facts) != 1 || part.Facts[0].Value != "Surabaya" || part.Facts[0].RecentChange != "(changed from Bandung on 2026-08-01)" {
		t.Fatalf("after the date = %+v", part.Facts)
	}
	got := plan.fact(current.ID)
	if got.Status != profile.StatusSuperseded || !got.ValidUntil.Equal(plan.start) || got.SupersededByID != planned.ID {
		t.Fatalf("history of the earlier value = %+v", got)
	}
}

func TestPlansForDifferentDatesStandOnTheirOwn(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	october, mid := plan.start.AddDate(0, 2, 0), plan.now.AddDate(0, 0, 14)
	plan.set("Bandung", &october, nil)
	plan.set("Jakarta", &mid, nil)
	plan.wantPlanned("2026-07-15 Jakarta", "2026-08-01 Surabaya", "2026-10-01 Bandung")

	// The same date or the same value again replaces that plan only.
	plan.set("Medan", &mid, nil)
	later := plan.start.AddDate(0, 1, 0)
	plan.set("Surabaya", &later, nil)
	plan.wantPlanned("2026-07-15 Medan", "2026-09-01 Surabaya", "2026-10-01 Bandung")

	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(mid, "Medan")
	plan.wantHeld(later, "Surabaya")
	plan.wantHeld(october, "Bandung")
}

func TestStatingAValueForNowKeepsLaterPlans(t *testing.T) {
	plan, current, _ := newPlanRig(t)
	plan.set("Medan", nil, nil)
	plan.wantPlanned("2026-08-01 Surabaya")
	plan.set("Medan", nil, nil)
	plan.wantPlanned("2026-08-01 Surabaya")
	if got := plan.fact(current.ID); got.Status != profile.StatusSuperseded {
		t.Fatalf("replaced value = %s", got.Status)
	}
	plan.wantHeld(plan.start, "Surabaya")

	t.Run("moved early", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if got := plan.set("Surabaya", nil, nil); got.ID != planned.ID {
			t.Fatalf("the plan was not started: %+v", got)
		}
		plan.wantPlanned()
		plan.wantHeld(plan.now, "Surabaya")
	})
}

func TestForgettingAPlanAndUndo(t *testing.T) {
	restore := func(p *planRig, id string) error {
		_, err := p.store.RestoreDeletedFact(p.t.Context(), "owner", id, p.now)
		return err
	}
	t.Run("before the date", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		plan.forget(planned.ID)
		plan.wantPlanned()
		if err := restore(plan, planned.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Bandung")
		plan.wantHeld(plan.start, "Surabaya")
	})
	t.Run("undone after the date", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		plan.now = plan.start.Add(-24 * time.Hour)
		plan.forget(planned.ID)
		plan.now = plan.start.Add(24 * time.Hour)
		plan.wantHeld(plan.now, "Bandung")
		if err := restore(plan, planned.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Surabaya")
	})
	t.Run("undone after something newer", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		plan.now = plan.start.Add(-24 * time.Hour)
		plan.forget(planned.ID)
		plan.now = plan.start.Add(24 * time.Hour)
		plan.set("Medan", nil, nil)
		if err := restore(plan, planned.ID); err == nil {
			t.Fatal("an outdated plan replaced a newer value")
		}
		plan.wantHeld(plan.now, "Medan")
		if got := plan.fact(planned.ID); got.Status != profile.StatusDeleted {
			t.Fatalf("refused undo left %s", got.Status)
		}
	})
	t.Run("the new value, once it holds", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		plan.now = plan.start.Add(time.Hour)
		plan.forget(planned.ID)
		plan.wantHeld(plan.now)
		if err := restore(plan, planned.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Surabaya")
	})
	t.Run("a plan that was replaced before", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		plan.set("Medan", &plan.start, nil)
		plan.forget(planned.ID)
		if err := restore(plan, planned.ID); err != nil {
			t.Fatal(err)
		}
		if got := plan.fact(planned.ID); got.Status != profile.StatusSuperseded {
			t.Fatalf("replaced plan came back as %s", got.Status)
		}
		plan.wantPlanned("2026-08-01 Medan")
		plan.wantHeld(plan.start, "Medan")
	})
	t.Run("both, in any order", func(t *testing.T) {
		plan, current, planned := newPlanRig(t)
		plan.forget(current.ID)
		plan.forget(planned.ID)
		for _, id := range []string{planned.ID, current.ID} {
			if err := restore(plan, id); err != nil {
				t.Fatal(err)
			}
		}
		plan.wantHeld(plan.now, "Bandung")
		plan.wantHeld(plan.start, "Surabaya")
	})
	t.Run("rejected", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if err := plan.svc.RejectFact(t.Context(), "owner", planned.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.start, "Bandung")
	})
}

func TestDatingAPlan(t *testing.T) {
	date := func(p *planRig, input *profile.DateFactInput) {
		p.t.Helper()
		input.OwnerID = "owner"
		if _, err := p.svc.DateFact(p.t.Context(), input, p.now); err != nil {
			p.t.Fatalf("date: %v", err)
		}
	}
	plan, _, planned := newPlanRig(t)
	earlier := plan.now.AddDate(0, 0, 7)
	date(plan, &profile.DateFactInput{FactID: planned.ID, ValidFrom: &earlier})
	plan.wantHeld(plan.now, "Bandung")
	plan.wantHeld(earlier, "Surabaya")

	t.Run("to now", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		date(plan, &profile.DateFactInput{FactID: planned.ID, ClearValidFrom: true})
		plan.wantHeld(plan.now, "Surabaya")
	})
	t.Run("the current value keeps its own end", func(t *testing.T) {
		plan, current, planned := newPlanRig(t)
		end := plan.start.AddDate(0, 3, 0)
		date(plan, &profile.DateFactInput{FactID: current.ID, ValidUntil: &end})
		plan.forget(planned.ID)
		plan.wantHeld(end.Add(-time.Hour), "Bandung")
		plan.wantHeld(end)
	})
}

func TestRewordingKeepsTheDates(t *testing.T) {
	plan, current, planned := newPlanRig(t)
	october := plan.start.AddDate(0, 2, 0)
	plan.set("Medan", &october, nil)
	if _, err := plan.svc.ChangeFactBySentence(t.Context(), "owner", current.ID, "I live in Bandung", plan.now); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.svc.ChangeFactBySentence(t.Context(), "owner", planned.ID, "I move to Surabaya", plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantPlanned("2026-08-01 I move to Surabaya", "2026-10-01 Medan")
	plan.wantHeld(plan.now, "I live in Bandung")
	plan.wantHeld(plan.start, "I move to Surabaya")
	plan.wantHeld(october, "Medan")
}

func (p *planRig) propose(value, event string, from *time.Time) profile.Fact {
	p.t.Helper()
	seedEventForTemporal(p.t, p.db, "main/app/"+event, event, p.now)
	fact, err := p.svc.ProposeTemporalFact(p.t.Context(), &profile.TemporalProposal{
		OwnerID: "owner", AgentID: "main", Category: "identity", Key: "city", Value: value, ValidFrom: from,
		Evidence: &profile.Evidence{SourceEventID: event, SourceDigest: event, Provider: "p", Model: "m", ObservedAt: p.now},
	}, p.now)
	if err != nil {
		p.t.Fatalf("propose %s: %v", value, err)
	}
	return fact
}

func TestPlansLearnedFromChats(t *testing.T) {
	t.Run("kept", func(t *testing.T) {
		plan, current, _ := newPlanRig(t)
		october := plan.start.AddDate(0, 2, 0)
		learned := plan.propose("Jakarta", "ev1", &october)
		if learned.Status != profile.StatusCandidate {
			t.Fatalf("a guess was not asked about: %s", learned.Status)
		}
		if _, err := plan.svc.AcceptFact(t.Context(), "owner", learned.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		if _, err := plan.svc.AcceptFactWithOptions(t.Context(), "owner", nil, current.ID, true, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantPlanned("2026-08-01 Surabaya", "2026-10-01 Jakarta")
		plan.wantHeld(plan.now, "Bandung")
	})
	t.Run("mentioned again", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if got := plan.propose("Surabaya", "ev2", &plan.start); got.ID != planned.ID || got.Status != profile.StatusScheduled {
			t.Fatalf("a known plan was proposed anew: %+v", got)
		}
	})
	t.Run("a guess asks before it replaces a confirmed value", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		if _, err := plan.db.ExecContext(t.Context(), `UPDATE profile_fact SET owner_verified = 0, confidence = 0.9 WHERE id = ?`, planned.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.start, "Bandung")
		if got := plan.fact(planned.ID); got.Status != profile.StatusCandidate || got.ConflictsWithID == "" {
			t.Fatalf("guessed plan = %+v", got)
		}
	})
	t.Run("the same value learned as true already", func(t *testing.T) {
		// Left alone, the guess does not stand in the way of the plan.
		plan, _, planned := newPlanRig(t)
		guess := plan.propose("Surabaya", "ev3", nil)
		if guess.Status != profile.StatusCandidate || guess.ID == planned.ID {
			t.Fatalf("guess = %+v", guess)
		}
		plan.wantHeld(plan.start, "Surabaya")
		if got := plan.fact(guess.ID); got.Status != profile.StatusRejected {
			t.Fatalf("leftover guess = %s", got.Status)
		}

		// Kept, it makes the plan pointless.
		plan, _, _ = newPlanRig(t)
		guess = plan.propose("Surabaya", "ev4", nil)
		if _, err := plan.svc.AcceptFactWithOptions(t.Context(), "owner", nil, guess.ID, true, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantPlanned()
		plan.wantHeld(plan.now, "Surabaya")
	})
	t.Run("sure enough without asking", func(t *testing.T) {
		now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		rig, store := newScopedOpsRig(t, nil, now)
		plan := &planRig{t: t, svc: rig.module.Service(), store: store, now: now, start: now.AddDate(0, 1, 0), db: rig.DB}
		var learned profile.Fact
		for i := range 3 {
			learned = plan.propose("Jakarta", "sure"+strconv.Itoa(i), &plan.start)
		}
		if learned.Status != profile.StatusScheduled {
			t.Fatalf("a repeated plan = %s, want scheduled", learned.Status)
		}
		direct := learned
		direct.ID, direct.Key, direct.Status, direct.Confidence = "direct", "office", profile.StatusCandidate, 0.9
		stored, err := store.InsertCandidate(t.Context(), &direct, nil, 0.5)
		if err != nil || stored.Status != profile.StatusScheduled {
			t.Fatalf("direct = %+v (%v)", stored, err)
		}
		plan.wantHeld(now)
		if _, err := rig.DB.ExecContext(t.Context(), `UPDATE profile_fact SET owner_id = ? WHERE id = ?`, principal.OwnerID, learned.ID); err != nil {
			t.Fatal(err)
		}
		out, err := rig.invoke(t, operation.SurfaceCLI, "profile.review", `{}`)
		if err != nil || !strings.Contains(string(out.Data), learned.ID) {
			t.Fatalf("the owner is not asked to review a guessed plan: %s (%v)", out.Data, err)
		}
		plan.wantHeld(plan.start, "Jakarta")
	})
	t.Run("the same value for another date", func(t *testing.T) {
		plan, _, _ := newPlanRig(t)
		october := plan.start.AddDate(0, 2, 0)
		seedEventForTemporal(t, plan.db, "main/app/ev5", "ev5", plan.now)
		learned, err := plan.svc.ProposeTemporalFact(t.Context(), &profile.TemporalProposal{
			OwnerID: "owner", AgentID: "main", Category: "identity", Key: "City", Value: "Surabaya", ValidFrom: &october,
			Evidence: &profile.Evidence{SourceEventID: "ev5", SourceDigest: "ev5", Provider: "p", Model: "m", ObservedAt: plan.now},
		}, plan.now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := plan.svc.AcceptFact(t.Context(), "owner", learned.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantPlanned("2026-10-01 Surabaya")
	})
}

func TestAValueThatEndedBeforeThePlanKeepsItsEnd(t *testing.T) {
	plan, current, _ := newPlanRig(t)
	end := plan.now.AddDate(0, 0, 10)
	plan.set("Bandung", nil, &end)
	plan.wantHeld(end)
	plan.wantHeld(plan.start, "Surabaya")
	if got := plan.fact(current.ID); got.ValidUntil == nil || !got.ValidUntil.Equal(end) {
		t.Fatalf("history moved the end to %v, want %v", got.ValidUntil, end)
	}
}

func TestQueriesAheadSeeThePlan(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	october := plan.start.AddDate(0, 2, 0)
	plan.set("Medan", &october, nil)
	for at, want := range map[time.Time]string{plan.start.Add(-time.Hour): "Bandung", plan.start: "Surabaya", october.AddDate(1, 0, 0): "Medan"} {
		facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &at, Limit: 10}, plan.now)
		if err != nil || len(facts) != 1 || facts[0].Value != want {
			t.Fatalf("as of %s = %+v (%v), want %s", at, facts, err, want)
		}
	}
}

func TestStartupCleanupLeavesPlansAlone(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	if _, err := plan.svc.DeduplicateActiveFacts(t.Context(), "owner", plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantPlanned("2026-08-01 Surabaya")
	plan.wantHeld(plan.now, "Bandung")
	plan.now = plan.start.Add(time.Hour)
	plan.wantHeld(plan.now, "Surabaya")
	if _, err := plan.svc.DeduplicateActiveFacts(t.Context(), "owner", plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantHeld(plan.now, "Surabaya")
}

func TestSetSaysWhatStaysPlanned(t *testing.T) {
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	rig, _ := newScopedOpsRig(t, nil, now)
	set := func(body string) string {
		t.Helper()
		out, err := rig.invoke(t, operation.SurfaceCLI, "profile.set", body)
		if err != nil {
			t.Fatalf("set: %v", err)
		}
		return string(out.Data)
	}
	set(`{"category":"identity","key":"city","value":"Bandung"}`)
	if got := set(`{"category":"identity","key":"city","value":"Surabaya","valid_from":"2026-08-01T00:00:00Z"}`); !strings.Contains(got, "takes effect on 2026-08-01") {
		t.Fatalf("plan result = %s", got)
	}
	if got := set(`{"category":"identity","key":"city","value":"Medan"}`); !strings.Contains(got, "still planned from 2026-08-01") || !strings.Contains(got, "Surabaya") {
		t.Fatalf("result hides the plan: %s", got)
	}
}

func TestApprovalCoversThePlansItWasShown(t *testing.T) {
	t.Parallel()
	start := time.Now().UTC().AddDate(1, 0, 0).Truncate(time.Second)
	var rig *opsRig
	plan := func(ctx context.Context, value string) error {
		_, err := rig.module.Service().SetTemporalFact(ctx, &profile.SetFactInput{
			OwnerID: principal.OwnerID, Category: "identity", Key: "city", Value: value, ValidFrom: &start,
		}, time.Now().UTC())
		return err
	}
	var card string
	rig = newOpsRigAnswering(t, func(ctx context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
		card = fmt.Sprintf("%+v", *prompt)
		return true, plan(ctx, "Jakarta")
	})
	if err := plan(t.Context(), "Surabaya"); err != nil {
		t.Fatal(err)
	}
	outcome := rig.tool("profile.set", `{"category":"identity","key":"city","value":"Medan","valid_from":"`+start.Format(time.RFC3339)+`"}`)
	if !strings.Contains(card, "Replaces the change planned for") || !strings.Contains(card, "Surabaya") {
		t.Fatalf("card = %s", card)
	}
	if outcome.Err == nil || !strings.Contains(outcome.Err.Error(), string(operation.ErrorCodePreviewStale)) {
		t.Fatalf("the approval replaced a plan the card never showed: %+v", outcome)
	}
}

// TestPlansAgainstAModel walks random sequences of what an owner can do and
// compares every step with a plain description of the rules: what holds is the
// value stated last for that day, and a value with an end only covers the ones
// before it until then.
func TestPlansAgainstAModel(t *testing.T) {
	type entry struct {
		value       string
		from, until time.Time
	}
	over := func(e *entry, at time.Time) bool { return !e.until.IsZero() && !e.until.After(at) }
	values := []string{"Bandung", "Surabaya", "Jakarta", "Medan", "Kupang"}
	for seed := range uint64(40) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 7))
			now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
			rig, store := newScopedOpsRig(t, nil, now)
			plan := &planRig{t: t, svc: rig.module.Service(), store: store, now: now, db: rig.DB}
			// covers is a pile: the last entry holds, the ones below wait.
			var covers, plans []entry
			cover := func(pile []entry, e entry) []entry {
				if e.until.IsZero() {
					return []entry{e}
				}
				// What does not outlast the new value is replaced by it.
				for len(pile) > 0 && over(&pile[len(pile)-1], e.until) {
					pile = pile[:len(pile)-1]
				}
				return append(slices.Clone(pile), e)
			}
			trim := func(pile []entry, at time.Time) []entry {
				for len(pile) > 0 && over(&pile[len(pile)-1], at) {
					pile = pile[:len(pile)-1]
				}
				return pile
			}
			drop := func(gone func(*entry) bool) {
				plans = slices.DeleteFunc(plans, func(e entry) bool { return gone(&e) })
			}
			at := func(when time.Time) ([]entry, []entry) {
				pile, rest := covers, plans
				for len(rest) > 0 && !rest[0].from.After(when) {
					pile = cover(trim(pile, rest[0].from), rest[0])
					rest = rest[1:]
				}
				return trim(pile, when), rest
			}
			top := func(pile []entry) []string {
				if len(pile) == 0 {
					return []string{}
				}
				return []string{pile[len(pile)-1].value}
			}
			ptr := func(at time.Time) *time.Time {
				if at.IsZero() {
					return nil
				}
				return &at
			}
			active := func() *profile.Fact {
				facts, err := store.ListActive(t.Context(), "owner", "identity", "city")
				if err != nil {
					t.Fatal(err)
				}
				for i := range facts {
					if facts[i].ValidAt(plan.now) {
						return &facts[i]
					}
				}
				return nil
			}
			var trail []string
			for range 30 {
				// Two things never happen in the same instant.
				plan.now = plan.now.Add(time.Second)
				covers, plans = at(plan.now)
				value := values[rng.IntN(len(values))]
				day := plan.now.AddDate(0, 0, 1+rng.IntN(20))
				var until time.Time
				if rng.IntN(2) == 0 {
					until = day.AddDate(0, 0, 1+rng.IntN(15))
				}
				action := rng.IntN(17)
				trail = append(trail, fmt.Sprintf("%s action=%d value=%s day=%s until=%s", plan.now.Format(time.DateOnly), action, value, day.Format(time.DateOnly), until.Format(time.DateOnly)))
				switch action {
				case 0, 1:
					plan.now = day
				case 2, 9:
					plan.set(value, nil, ptr(until))
					holds := top(covers)
					if (len(holds) == 0 || holds[0] != value) && len(plans) > 0 && plans[0].value == value {
						plans = plans[1:]
					}
					stated := entry{value: value, until: until}
					switch {
					case len(holds) == 0 || holds[0] != value:
						covers = cover(covers, stated)
					case until.IsZero():
						covers = []entry{stated}
					default:
						// Another end for the same value is a correction.
						covers = append(slices.Clone(covers[:len(covers)-1]), stated)
					}
				case 3, 4:
					plan.set(value, &day, ptr(until))
					drop(func(e *entry) bool { return e.value == value || e.from.Equal(day) })
					plans = append(plans, entry{value: value, from: day, until: until})
				case 5:
					if fact := active(); fact != nil {
						plan.forget(fact.ID)
						covers = covers[:len(covers)-1]
					}
				case 10:
					if fact := active(); fact != nil {
						if err := plan.svc.RejectFact(t.Context(), "owner", fact.ID, plan.now); err != nil {
							t.Fatal(err)
						}
						covers = covers[:len(covers)-1]
					}
				case 13:
					// So does forgetting everything and undoing it row by row.
					result, err := plan.svc.Forget(t.Context(), &profile.ForgetRequest{OwnerID: "owner", Category: "identity", Key: "city"}, plan.now)
					if err != nil {
						t.Fatal(err)
					}
					ids := slices.Clone(result.FactIDs)
					rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
					for _, id := range ids {
						plan.now = plan.now.Add(time.Second)
						if plan.fact(id).Status != profile.StatusDeleted {
							continue // Came back together with another row.
						}
						if _, err := store.RestoreDeletedFact(t.Context(), "owner", id, plan.now); err != nil {
							t.Fatalf("undo: %v after:\n%s", err, strings.Join(trail, "\n"))
						}
					}
				case 15, 16:
					// Forgetting a value that waits leaves the others in place.
					if len(covers) < 2 {
						break
					}
					i := rng.IntN(len(covers) - 1)
					waiting := covers[i].value
					if slices.ContainsFunc(append(slices.Clone(covers[:i]), covers[i+1:]...), func(e entry) bool { return e.value == waiting }) {
						break
					}
					var id string
					if err := plan.db.QueryRowContext(t.Context(), `SELECT id FROM profile_fact WHERE status = 'superseded' AND fact_value = ?
						AND (valid_from IS NULL OR valid_from <> valid_until) ORDER BY updated_at DESC LIMIT 1`, waiting).Scan(&id); err != nil {
						t.Fatal(err)
					}
					plan.forget(id)
					covers = slices.Delete(slices.Clone(covers), i, i+1)
				case 14:
					// And forgetting one value after another.
					var ids []string
					for range 1 + rng.IntN(3) {
						if fact := active(); fact != nil {
							plan.now = plan.now.Add(time.Second)
							plan.forget(fact.ID)
							ids = append(ids, fact.ID)
						}
					}
					rng.Shuffle(len(ids), func(i, j int) { ids[i], ids[j] = ids[j], ids[i] })
					for _, id := range ids {
						plan.now = plan.now.Add(time.Second)
						if _, err := store.RestoreDeletedFact(t.Context(), "owner", id, plan.now); err != nil {
							t.Fatalf("undo: %v after:\n%s", err, strings.Join(trail, "\n"))
						}
					}
				case 11, 12:
					// Forgetting something and undoing it changes nothing.
					var ids []string
					if fact := active(); fact != nil {
						ids = append(ids, fact.ID)
					}
					waiting, err := plan.svc.Plans(t.Context(), "owner", "main", "identity", "city")
					if err != nil {
						t.Fatal(err)
					}
					for i := range waiting {
						ids = append(ids, waiting[i].ID)
					}
					if len(ids) == 0 {
						break
					}
					id := ids[rng.IntN(len(ids))]
					plan.forget(id)
					plan.now = plan.now.Add(time.Second)
					if _, err := store.RestoreDeletedFact(t.Context(), "owner", id, plan.now); err != nil {
						t.Fatalf("undo: %v after:\n%s", err, strings.Join(trail, "\n"))
					}
				case 6, 7, 8:
					waiting, err := plan.svc.Plans(t.Context(), "owner", "main", "identity", "city")
					if err != nil {
						t.Fatal(err)
					}
					if len(waiting) == 0 {
						break
					}
					i := rng.IntN(len(waiting))
					chosen := plans[i]
					switch action {
					case 6:
						plan.forget(waiting[i].ID)
						plans = slices.Delete(slices.Clone(plans), i, i+1)
					case 7:
						if !chosen.until.IsZero() && !day.Before(chosen.until) {
							break
						}
						if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: waiting[i].ID, ValidFrom: &day}, plan.now); err != nil {
							t.Fatal(err)
						}
						drop(func(e *entry) bool { return e.value == chosen.value || e.from.Equal(day) })
						plans = append(plans, entry{value: chosen.value, from: day, until: chosen.until})
					case 8:
						if _, err := plan.svc.DeduplicateActiveFacts(t.Context(), "owner", plan.now); err != nil {
							t.Fatal(err)
						}
						if _, err := plan.svc.ExpireScopedFacts(t.Context(), "owner", []string{"main"}, plan.now); err != nil {
							t.Fatal(err)
						}
					}
				}
				slices.SortFunc(plans, func(a, b entry) int { return a.from.Compare(b.from) })
				covers, plans = at(plan.now)
				if got, want := plan.held(plan.now), top(covers); !slices.Equal(got, want) {
					t.Fatalf("held %v, want %v after:\n%s", got, want, strings.Join(trail, "\n"))
				}
				waiting := []string{}
				for i := range plans {
					waiting = append(waiting, plans[i].from.Format(time.DateOnly)+" "+plans[i].value)
				}
				if got := plan.planned(); !slices.Equal(got, waiting) {
					t.Fatalf("planned %v, want %v after:\n%s", got, waiting, strings.Join(trail, "\n"))
				}
				// Asking ahead gives what will hold by then.
				ahead := plan.now.AddDate(0, 0, 1+rng.IntN(40)).Add(time.Minute)
				later, _ := at(ahead)
				facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &ahead, Limit: 10}, plan.now)
				if err != nil {
					t.Fatal(err)
				}
				got := []string{}
				for i := range facts {
					got = append(got, facts[i].Value)
				}
				if !slices.Equal(got, top(later)) {
					t.Fatalf("as of %s got %v, want %v after:\n%s", ahead.Format(time.DateOnly), got, top(later), strings.Join(trail, "\n"))
				}
			}
		})
	}
}

func TestMigrationGivesPlansTheirOwnStatusAndCurrentValuesBack(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	steps, err := sqlite.History(turnstore.Schema(), profile.Schema())
	if err != nil {
		t.Fatal(err)
	}
	before := slices.DeleteFunc(slices.Clone(steps), func(m sqlite.Migration) bool { return m.Version >= 193 })
	db, err := sqlite.Open(ctx, t.TempDir()+"/upgrade.db", sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, before); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	at := func(days int) string { return sqlite.FormatTime(now.AddDate(0, 0, days)) }
	insert := func(id, key, value, status string, from, until, next any, updated int) {
		t.Helper()
		if _, err := db.ExecContext(ctx, `INSERT INTO profile_fact (id, owner_id, category, fact_key, fact_value, value_digest, status, origin, owner_verified, confidence,
			confidence_policy_version, valid_from, valid_until, superseded_by_id, created_at, updated_at, sentence)
			VALUES (?, 'owner', 'identity', ?, ?, ?, ?, 'owner', 1, 1, 'conf-v1', ?, ?, ?, ?, ?, 'kept sentence')`,
			id, key, value, profile.ValueDigest(value), status, from, until, next, at(-100), at(updated)); err != nil {
			t.Fatalf("insert %s: %v", id, err)
		}
	}
	// Bandung now, Surabaya from day 10, Jakarta from day 20.
	insert("c3", "city", "Jakarta", "active", at(20), nil, nil, -1)
	insert("c2", "city", "Surabaya", "superseded", at(10), at(20), "c3", -1)
	insert("c1", "city", "Bandung", "superseded", nil, at(10), "c2", -2)
	insert("c0", "city", "Medan", "superseded", nil, at(-50), "c1", -50)
	// A plan that was replaced before it started stays closed, and two of the
	// same value must not collide.
	insert("s1", "shell", "fish", "superseded", at(5), at(5), nil, -3)
	insert("s3", "shell", "zsh", "active", at(30), nil, nil, -1)
	insert("s2", "shell", "bash", "superseded", at(6), at(30), "s3", -2)
	insert("s2b", "shell", "bash", "superseded", at(7), at(30), "s3", -3)
	// Something newer already holds.
	insert("e2", "editor", "helix", "active", nil, nil, nil, -1)
	insert("e1", "editor", "vim", "superseded", nil, at(9), "e2", -2)
	// The plan is gone, so nobody knows whether the earlier value still holds.
	insert("t1", "team", "blue", "superseded", nil, at(9), nil, -2)
	// A value for now dropped the plan and has ended since.
	insert("o3", "office", "hub", "expired", nil, at(-1), nil, -1)
	insert("o2", "office", "tower", "superseded", at(9), at(9), "o3", -2)
	insert("o1", "office", "home", "superseded", nil, at(9), "o2", -3)
	// A plan corrected to the same date: the value before it waits for the new one.
	insert("v3", "phone", "green", "active", at(10), nil, nil, -1)
	insert("v2", "phone", "blue", "superseded", at(10), at(10), "v3", -1)
	insert("v1", "phone", "red", "superseded", nil, at(10), "v2", -2)
	// The same value twice, each closed for a different plan.
	insert("w3", "lamp", "cold", "active", at(50), nil, nil, -1)
	insert("w4", "lamp", "warm", "superseded", at(40), at(50), "w3", -1)
	insert("w2", "lamp", "dim", "superseded", nil, at(50), "w3", -1)
	insert("w1", "lamp", "dim", "superseded", nil, at(40), "w4", -2)
	// Replaced by a value for now, under another spelling, that got a plan later.
	insert("h4", "home.city", "Ambon", "active", at(30), nil, nil, -1)
	insert("h3", "home.city", "Medan", "superseded", nil, at(30), "h4", -1)
	insert("h2", "home_city", "Jakarta", "superseded", at(20), at(20), "h3", -2)
	insert("h1", "home_city", "Bandung", "superseded", nil, at(20), "h2", -3)
	// A replaced plan that an undo had made active again.
	insert("u1", "mug", "tin", "active", at(10), at(10), nil, -1)
	// Forgotten by the owner, with the plan still standing.
	insert("x2", "pet", "cat", "active", at(9), nil, nil, -1)
	insert("x1", "pet", "dog", "deleted", nil, at(9), "x2", -1)
	// The same value twice on the way to another one.
	insert("d3", "desk", "left", "active", at(30), nil, nil, -1)
	insert("d2", "desk", "right", "superseded", at(20), at(30), "d3", -1)
	insert("d1", "desk", "left", "superseded", at(10), at(20), "d2", -2)
	insert("d0", "desk", "middle", "superseded", nil, at(10), "d1", -3)
	if _, err := db.ExecContext(ctx, `INSERT INTO profile_embedding (fact_id, fingerprint, content_sha256, vector, created_at) VALUES ('e2', 'fp', 'sha', X'01', ?)`, at(0)); err != nil {
		t.Fatal(err)
	}

	if err := sqlite.Migrate(ctx, db, steps); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{
		"c0": "superseded", "c1": "active", "c2": "scheduled", "c3": "scheduled", "s1": "superseded", "s2": "superseded", "s2b": "scheduled",
		"s3": "scheduled", "e1": "superseded", "e2": "active", "t1": "superseded",
		"v1": "active", "v2": "superseded", "v3": "scheduled", "w1": "superseded", "w2": "active", "w3": "scheduled", "w4": "scheduled", "u1": "superseded",
		"h1": "superseded", "h2": "superseded", "h3": "active", "h4": "scheduled",
		"x1": "deleted", "x2": "scheduled", "o1": "superseded", "o2": "superseded", "o3": "expired", "d0": "active", "d1": "superseded", "d2": "scheduled", "d3": "scheduled",
	} {
		fact, found, err := store.GetFact(ctx, id)
		if err != nil || !found || fact.Status != want || fact.Sentence != "kept sentence" {
			t.Errorf("%s = %+v (%v), want %s", id, fact, err, want)
		}
		if (want == "active" || want == "scheduled") && (fact.ValidUntil != nil || fact.SupersededByID != "") {
			t.Errorf("%s still carries the end of a plan: %+v", id, fact)
		}
	}
	found, err := store.SearchFacts(ctx, "owner", "", "Bandung", false, 5, now)
	if err != nil || len(found) != 1 || found[0].ID != "c1" {
		t.Fatalf("search after the migration = %+v (%v)", found, err)
	}
	var embeddings int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_embedding WHERE fact_id = 'e2'`).Scan(&embeddings); err != nil || embeddings != 1 {
		t.Fatalf("embeddings = %d (%v)", embeddings, err)
	}
	found, err = store.SearchFacts(ctx, "owner", "", "", false, 10, now.AddDate(0, 0, 21))
	if err != nil {
		t.Fatal(err)
	}
	var city []string
	for i := range found {
		if found[i].Key == "city" {
			city = append(city, found[i].Value)
		}
	}
	if !slices.Equal(city, []string{"Jakarta"}) {
		t.Fatalf("city on day 21 = %v", city)
	}
}

// TestMigrationAcceptsAnyHistory fills a database of the version before with
// rows in any combination the old tables allow. Whatever they hold, Aura must
// start, keep every row and end up with one current value per key.
func TestMigrationAcceptsAnyHistory(t *testing.T) {
	t.Parallel()
	steps, err := sqlite.History(turnstore.Schema(), profile.Schema())
	if err != nil {
		t.Fatal(err)
	}
	before := slices.DeleteFunc(slices.Clone(steps), func(m sqlite.Migration) bool { return m.Version >= 193 })
	now := time.Now().UTC()
	statuses := []string{"candidate", "active", "superseded", "superseded", "superseded", "superseded", "rejected", "expired", "deleted"}
	for seed := range uint64(12) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			rng := rand.New(rand.NewPCG(seed, 13))
			db, err := sqlite.Open(ctx, t.TempDir()+"/any.db", sqlite.Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if err := sqlite.Migrate(ctx, db, before); err != nil {
				t.Fatal(err)
			}
			day := func() any {
				if rng.IntN(3) == 0 {
					return nil
				}
				return sqlite.FormatTime(now.AddDate(0, 0, rng.IntN(24)-8))
			}
			var ids []string
			for i := range 400 {
				id := fmt.Sprintf("f%d", i)
				var next any
				if len(ids) > 0 && rng.IntN(5) > 0 {
					next = ids[max(0, len(ids)-1-rng.IntN(30))]
				}
				value := strconv.Itoa(rng.IntN(3))
				res, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO profile_fact (id, owner_id, category, fact_key, fact_value, value_digest, status, origin,
					owner_verified, confidence, confidence_policy_version, valid_from, valid_until, superseded_by_id, created_at, updated_at)
					VALUES (?, 'owner', 'identity', ?, ?, ?, ?, 'owner', 1, 1, 'conf-v1', ?, ?, ?, ?, ?)`,
					id, "key"+strconv.Itoa(rng.IntN(12)), value, value, statuses[rng.IntN(len(statuses))], day(), day(), next,
					sqlite.FormatTime(now), sqlite.FormatTime(now.Add(time.Duration(rng.IntN(5))*time.Minute)))
				if err != nil {
					t.Fatal(err)
				}
				if n, _ := res.RowsAffected(); n > 0 {
					ids = append(ids, id)
				}
			}
			holding := func() map[string]int {
				t.Helper()
				rows, err := db.QueryContext(ctx, `SELECT fact_key, COUNT(*) FROM profile_fact WHERE status = 'active'
					AND (valid_from IS NULL OR valid_from <= ?) GROUP BY fact_key`, sqlite.FormatTime(now.Add(time.Hour)))
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = rows.Close() }()
				out := map[string]int{}
				for rows.Next() {
					var key string
					var n int
					if err := rows.Scan(&key, &n); err != nil {
						t.Fatal(err)
					}
					out[key] = n
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				return out
			}
			had := holding()
			if err := sqlite.Migrate(ctx, db, steps); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			var rows int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact`).Scan(&rows); err != nil || rows != len(ids) {
				t.Fatalf("rows = %d (%v), want %d", rows, err, len(ids))
			}
			var stuck int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM profile_fact WHERE status = 'scheduled' AND valid_until <= valid_from`).Scan(&stuck); err != nil || stuck != 0 {
				t.Fatalf("%d plans can never start (%v)", stuck, err)
			}
			// The fixture may hold several active values of a key, which stay.
			// A key that has one gets none back, and no key gets two.
			for key, n := range holding() {
				if n > max(1, had[key]) {
					t.Errorf("%s holds %d values, had %d", key, n, had[key])
				}
			}
		})
	}
}

func TestPlansSurviveAnOwnerMoveAndAnArchive(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	if _, err := plan.svc.SetTemporalFact(t.Context(), &profile.SetFactInput{
		OwnerID: "other", Category: "identity", Key: "city", Value: "Surabaya", ValidFrom: &plan.start,
	}, plan.now); err != nil {
		t.Fatal(err)
	}
	// A guess of the same value at the destination must not hold a plan back.
	if _, err := plan.svc.SetTemporalFact(t.Context(), &profile.SetFactInput{
		OwnerID: "other", Category: "workflow", Key: "editor", Value: "zed", ValidFrom: &plan.start,
	}, plan.now); err != nil {
		t.Fatal(err)
	}
	if _, err := plan.svc.ProposeAgentFact(t.Context(), &profile.AgentProposal{OwnerID: "owner", Category: "workflow", Key: "editor", Value: "zed"}, plan.now); err != nil {
		t.Fatal(err)
	}
	rekeyer, err := profile.NewRekeyer(plan.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := rekeyer.RekeyOwner(t.Context(), &principal.RekeyState{}, principal.OwnerMove{From: "other", To: "owner"}); err != nil {
		t.Fatalf("rekey: %v", err)
	}
	plan.wantPlanned("2026-08-01 Surabaya")
	if moved, err := plan.svc.Plans(t.Context(), "owner", "main", "workflow", "editor"); err != nil || len(moved) != 1 {
		t.Fatalf("moved plan = %+v (%v)", moved, err)
	}

	// An archive from before plans had their own status.
	ahead := sqlite.FormatTime(time.Now().AddDate(1, 0, 0))
	if _, err := plan.store.ImportArchiveFact(t.Context(), &profile.ArchiveFact{
		ID: "old-plan", OwnerID: "owner", AgentID: "main", Category: "workflow", FactKey: "editor", FactValue: "helix", ValueDigest: "d",
		Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1, ConfidencePolicyVersion: "conf-v1",
		ValidFrom: &ahead, CreatedAt: ahead, UpdatedAt: ahead,
	}); err != nil {
		t.Fatal(err)
	}
	if got := plan.fact("old-plan"); got.Status != profile.StatusScheduled {
		t.Fatalf("imported plan = %s", got.Status)
	}
}

// guess stores a plan Aura is sure enough of to keep without asking.
func (p *planRig) guess(value string, from time.Time) profile.Fact {
	p.t.Helper()
	var fact profile.Fact
	for i := range 3 {
		fact = p.propose(value, value+"-guess"+strconv.Itoa(i), &from)
	}
	if fact.Status != profile.StatusScheduled || fact.OwnerVerified {
		p.t.Fatalf("guessed plan = %+v", fact)
	}
	return fact
}

func emptyPlanRig(t *testing.T) *planRig {
	t.Helper()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	rig, store := newScopedOpsRig(t, nil, now)
	return &planRig{t: t, svc: rig.module.Service(), store: store, now: now, start: now.AddDate(0, 1, 0), db: rig.DB}
}

func TestAGuessTakesOverFromAConfirmedValueThatHasEnded(t *testing.T) {
	plan := emptyPlanRig(t)
	october, end := plan.start.AddDate(0, 2, 0), plan.now.AddDate(0, 0, 14)
	plan.guess("Surabaya", october)
	plan.set("Jakarta", nil, &end)
	plan.wantHeld(october, "Surabaya")
}

func TestUndoIsNotBlockedByAGuess(t *testing.T) {
	plan := emptyPlanRig(t)
	current := plan.set("Bandung", nil, nil)
	plan.forget(current.ID)
	var guess profile.Fact
	for i := range 3 {
		guess = plan.propose("Medan", "ev-medan"+strconv.Itoa(i), nil)
	}
	if guess.Status != profile.StatusActive {
		t.Fatalf("guess = %+v", guess)
	}
	if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", current.ID, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantHeld(plan.now, "Bandung")
}

func TestAPlanThatCannotStartHoldsNothingUp(t *testing.T) {
	t.Run("its value holds already", func(t *testing.T) {
		plan := emptyPlanRig(t)
		october := plan.start.AddDate(0, 2, 0)
		guess := plan.guess("Bandung", october)
		august := plan.set("Surabaya", &plan.start, nil)
		plan.set("Bandung", nil, nil)
		plan.forget(august.ID)
		plan.now = october.Add(time.Hour)
		plan.wantHeld(plan.now, "Bandung")
		if got := plan.fact(guess.ID); got.Status != profile.StatusSuperseded {
			t.Fatalf("guess = %s", got.Status)
		}
		plan.set("Medan", nil, nil)
		plan.wantHeld(plan.now, "Medan")
	})
	t.Run("a broken row", func(t *testing.T) {
		plan, _, planned := newPlanRig(t)
		// No path writes this; it stands in for whatever a row may hold one day.
		if _, err := plan.db.ExecContext(t.Context(), `UPDATE profile_fact SET category = 'unknown' WHERE id = ?`, planned.ID); err != nil {
			t.Fatal(err)
		}
		later := plan.start.Add(time.Hour)
		plan.set("Medan", &later, nil)
		plan.now = later
		plan.wantHeld(plan.now, "Medan")
		plan.forget(planned.ID)
	})
}

func TestAGuessedPlanIsNotShownAsSettled(t *testing.T) {
	plan := emptyPlanRig(t)
	far := plan.now.AddDate(0, 4, 0)
	guess := plan.guess("Surabaya", far)
	current := plan.set("Bandung", nil, nil)
	if _, found, err := plan.store.NextPlan(t.Context(), &current); err != nil || found {
		t.Fatalf("a guess is announced as the end of a confirmed value (%v)", err)
	}
	after := far.AddDate(0, 0, 1)
	facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &after, Limit: 10}, plan.now)
	if err != nil || len(facts) != 1 || facts[0].Value != "Bandung" {
		t.Fatalf("as of %s = %+v (%v)", after, facts, err)
	}

	// On its date it becomes a question, and there is time to answer it.
	plan.now = after
	plan.wantHeld(plan.now, "Bandung")
	asked := func(at time.Time) bool {
		t.Helper()
		facts, err := plan.store.ListActiveCandidates(t.Context(), "owner", 10, at)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(facts, func(f profile.Fact) bool { return f.ID == guess.ID && f.ConflictsWithID == current.ID })
	}
	if !asked(plan.now.AddDate(0, 0, 50)) {
		t.Fatal("the question expired before the owner could see it")
	}
	if asked(plan.now.AddDate(0, 0, 70)) {
		t.Fatal("an unanswered question stays forever")
	}
}

func TestKeepingAPlanFromOutsideClearsItsMark(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	learned := plan.propose("Jakarta", "mail", &plan.start)
	if _, err := plan.db.ExecContext(t.Context(), `UPDATE profile_fact SET taint_source = 'email' WHERE id = ?`, learned.ID); err != nil {
		t.Fatal(err)
	}
	kept, err := plan.svc.AcceptFact(t.Context(), "owner", learned.ID, plan.now)
	if err != nil || kept.Status != profile.StatusScheduled || kept.TaintSource != "" {
		t.Fatalf("kept = %+v (%v)", kept, err)
	}
}

func TestUndoNeverPutsTwoValuesInForce(t *testing.T) {
	plan, current, _ := newPlanRig(t)
	plan.forget(current.ID)
	plan.set("Medan", nil, nil)
	if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", current.ID, plan.now); err == nil {
		t.Fatal("undo brought a second value into force")
	}
	plan.wantHeld(plan.now, "Medan")
}

func TestForgettingTheCurrentValueKeepsWhatAPlanRefersTo(t *testing.T) {
	plan, _, _ := newPlanRig(t)
	input := &profile.SetFactInput{
		OwnerID: "owner", Category: "project", Key: "lead", Value: "Aura phase one",
		Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindProject, Name: "Aura", Role: profile.EntityRoleSubject}},
	}
	first, err := plan.svc.SetTemporalFact(t.Context(), input, plan.now)
	if err != nil {
		t.Fatal(err)
	}
	input.Value, input.ValidFrom = "Aura phase two", &plan.start
	if _, err := plan.svc.SetTemporalFact(t.Context(), input, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.forget(first.ID)
	orphans, err := plan.store.ListOrphanedEntityIDs(t.Context(), "owner", []string{first.Entities[0].EntityID})
	if err != nil || len(orphans) != 0 {
		t.Fatalf("orphans = %v (%v)", orphans, err)
	}
}

func TestOldArchivesGetTheirCurrentValueBack(t *testing.T) {
	plan := emptyPlanRig(t)
	now := time.Now().UTC()
	at := func(days int) *string { v := sqlite.FormatTime(now.AddDate(0, 0, days)); return &v }
	link := func(id string) *string { return &id }
	// Bandung now, Surabaya from day 10, Jakarta from day 20, as main wrote it.
	rows := []profile.ArchiveFact{
		{ID: "a", FactValue: "Bandung", Status: "superseded", ValidUntil: at(10), SupersededByID: link("b")},
		{ID: "b", FactValue: "Surabaya", Status: "superseded", ValidFrom: at(10), ValidUntil: at(20), SupersededByID: link("c")},
		{ID: "c", FactValue: "Jakarta", Status: "active", ValidFrom: at(20)},
		{ID: "q", FactKey: "phone", FactValue: "blue", Status: "superseded", ValidFrom: at(10), ValidUntil: at(10), SupersededByID: link("r")},
		{ID: "p", FactKey: "phone", FactValue: "red", Status: "superseded", ValidUntil: at(10), SupersededByID: link("q")},
		{ID: "r", FactKey: "phone", FactValue: "green", Status: "active", ValidFrom: at(50)},
		{ID: "x", FactKey: "office", FactValue: "Ambon", Status: "active", ValidFrom: at(40)},
		{ID: "y", FactKey: "office", FactValue: "Kupang", Status: "superseded", ValidUntil: at(-4), SupersededByID: link("x")},
		{ID: "z", FactValue: "Medan", Status: "superseded", ValidUntil: at(-5), SupersededByID: link("a")},
	}
	for i := range rows {
		r := &rows[i]
		r.OwnerID, r.AgentID, r.Category, r.FactKey, r.ValueDigest = "owner", "main", "identity", cmp.Or(r.FactKey, "city"), profile.ValueDigest(r.FactValue)
		r.Origin, r.OwnerVerified, r.Confidence, r.ConfidencePolicyVersion = "owner", true, 1, "conf-v1"
		r.CreatedAt, r.UpdatedAt = *at(-30), *at(-1)
		if _, err := plan.store.ImportArchiveFact(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	for i := range rows {
		if rows[i].SupersededByID != nil {
			if err := plan.store.UpdateArchiveFactLinks(t.Context(), "owner", rows[i].ID, nil, rows[i].SupersededByID, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	plan.wantHeld(now, "Bandung", "red")
	plan.wantHeld(now.AddDate(0, 0, 11), "Surabaya", "red")
	plan.wantHeld(now.AddDate(0, 0, 21), "Jakarta", "red")
	for _, id := range []string{"y", "z"} {
		if got := plan.fact(id); got.Status != profile.StatusSuperseded {
			t.Fatalf("old history %s came back: %s", id, got.Status)
		}
	}
}

// wantOnlyItsOwnUndo undoes a forget. However late it comes, it brings back the
// value it names or nothing, never another one.
func (p *planRig) wantOnlyItsOwnUndo(id string) {
	p.t.Helper()
	value, before := p.fact(id).Value, p.held(p.now)
	_, err := p.store.RestoreDeletedFact(p.t.Context(), "owner", id, p.now)
	after := p.held(p.now)
	came := slices.DeleteFunc(slices.Clone(after), func(v string) bool { return v == value || slices.Contains(before, v) })
	if len(came) > 0 || (err != nil && !slices.Equal(before, after)) || len(after) < len(before) {
		p.t.Fatalf("undoing %s (%v) turned %v into %v", value, err, before, after)
	}
}

// TestALateUndoMovesNothingElse walks one subject through short stays, plans
// and lasting changes, and undoes what was forgotten long before.
func TestALateUndoMovesNothingElse(t *testing.T) {
	values := []string{"Bandung", "Jakarta", "Medan", "Surabaya"}
	for seed := range uint64(40) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 17))
			plan := emptyPlanRig(t)
			var forgotten []string
			for range 40 {
				plan.now = plan.now.Add(time.Second)
				value := values[rng.IntN(len(values))]
				switch rng.IntN(8) {
				case 0:
					plan.now = plan.days(1 + rng.IntN(4))
				case 1:
					plan.set(value, nil, nil)
				case 2, 3:
					end := plan.days(1 + rng.IntN(5))
					plan.set(value, nil, &end)
				case 4:
					from := plan.days(3 + rng.IntN(10))
					plan.set(value, &from, nil)
				case 5, 6:
					facts, err := plan.svc.ListFacts(t.Context(), "owner", []string{profile.StatusActive, profile.StatusScheduled}[rng.IntN(2)], "", 10)
					if err != nil {
						t.Fatal(err)
					}
					if len(facts) > 0 {
						id := facts[rng.IntN(len(facts))].ID
						plan.forget(id)
						forgotten = append(forgotten, id)
					}
				case 7:
					if len(forgotten) > 0 {
						i := rng.IntN(len(forgotten))
						plan.wantOnlyItsOwnUndo(forgotten[i])
						forgotten = slices.Delete(forgotten, i, i+1)
					}
				}
				if got := plan.held(plan.now); len(got) > 1 {
					t.Fatalf("held %v", got)
				}
			}
		})
	}
}

// TestNoSequenceLeavesTwoValuesOrAnOverduePlan mixes what the owner does with
// what Aura learns by itself. It checks what must always hold, not the values.
func TestNoSequenceLeavesTwoValuesOrAnOverduePlan(t *testing.T) {
	values := []string{"Bandung", "Surabaya", "Jakarta", "Medan"}
	keys := []string{"city", "City", "home_city", "home city"}
	for seed := range uint64(40) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 11))
			plan := emptyPlanRig(t)
			ctx := t.Context()
			pick := func(where string) string {
				var id string
				err := plan.db.QueryRowContext(ctx, `SELECT id FROM profile_fact WHERE `+where+` ORDER BY substr(id, ?) LIMIT 1`, 3+rng.IntN(8)).Scan(&id)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					t.Fatal(err)
				}
				return id
			}
			for step := range 40 {
				key, value := keys[rng.IntN(len(keys))], values[rng.IntN(len(values))]
				var from *time.Time
				if rng.IntN(2) == 0 {
					at := plan.now.AddDate(0, 0, 1+rng.IntN(15))
					from = &at
				}
				var until *time.Time
				if rng.IntN(2) == 0 {
					at := plan.now.AddDate(0, 0, 16+rng.IntN(15))
					until = &at
				}
				plan.now = plan.now.Add(time.Second)
				action := rng.IntN(12)
				var err error
				switch action {
				case 0:
					plan.now = plan.now.AddDate(0, 0, 1+rng.IntN(12))
				case 1, 2:
					_, err = plan.svc.SetTemporalFact(ctx, &profile.SetFactInput{OwnerID: "owner", Category: "identity", Key: key, Value: value, ValidFrom: from, ValidUntil: until}, plan.now)
				case 3, 4:
					event := fmt.Sprintf("e%d", step)
					seedEventForTemporal(t, plan.db, "main/app/"+event, event, plan.now)
					for i := range 3 {
						digest := event + strconv.Itoa(i)
						// A forgotten value may not be learned again.
						_, _ = plan.svc.ProposeTemporalFact(ctx, &profile.TemporalProposal{
							OwnerID: "owner", AgentID: "main", Category: "identity", Key: key, Value: value, ValidFrom: from, ValidUntil: until,
							Evidence: &profile.Evidence{SourceEventID: event, SourceDigest: digest, Provider: "p", Model: "m", ObservedAt: plan.now},
						}, plan.now)
					}
				case 5:
					if id := pick(`status = 'candidate'`); id != "" {
						_, err = plan.svc.AcceptFactWithOptions(ctx, "owner", nil, id, true, plan.now)
					}
				case 6:
					if id := pick(`status IN ('active', 'scheduled')`); id != "" {
						err = plan.svc.DeleteFact(ctx, "owner", id, plan.now)
					}
				case 7:
					if id := pick(`status = 'deleted'`); id != "" {
						plan.wantOnlyItsOwnUndo(id)
					}
				case 8:
					if id := pick(`status IN ('active', 'scheduled', 'expired', 'superseded')`); id != "" {
						_, err = plan.svc.DateFact(ctx, &profile.DateFactInput{
							OwnerID: "owner", FactID: id, ValidFrom: from, ClearValidFrom: from == nil, ValidUntil: until, ClearValidUntil: until == nil, Supersede: true,
						}, plan.now)
					}
				case 9:
					_, err = plan.svc.DeduplicateActiveFacts(ctx, "owner", plan.now)
				case 10:
					if id := pick(`status IN ('active', 'scheduled', 'superseded')`); id != "" {
						err = plan.svc.RejectFact(ctx, "owner", id, plan.now)
					}
				case 11:
					_, err = plan.svc.ExpireFacts(ctx, plan.now)
				}
				if err != nil {
					t.Fatalf("step %d action %d: %v", step, action, err)
				}
				if err := plan.store.ActivateDue(ctx, plan.now); err != nil {
					t.Fatal(err)
				}
				active, err := plan.svc.ListFacts(ctx, "owner", profile.StatusActive, "", 100)
				if err != nil {
					t.Fatal(err)
				}
				// The same value under two spellings of a key is the
				// business of the startup cleanup.
				seen := map[string]string{}
				for i := range active {
					if !active[i].ValidAt(plan.now) && active[i].ValidUntil != nil && !active[i].ValidUntil.After(plan.now) {
						continue // Over, and waiting for the sweep.
					}
					slot, digest := profile.NormalizeKey(active[i].Key), active[i].ValueDigest
					if other, taken := seen[slot]; (taken && other != digest) || (active[i].ValidFrom != nil && active[i].ValidFrom.After(plan.now)) {
						t.Fatalf("step %d action %d: %+v", step, action, active)
					}
					seen[slot] = digest
				}
				waiting, err := plan.svc.ListFacts(ctx, "owner", profile.StatusScheduled, "", 100)
				if err != nil {
					t.Fatal(err)
				}
				for i := range waiting {
					if !waiting[i].ValidFrom.After(plan.now) {
						t.Fatalf("step %d action %d: overdue plan %+v", step, action, waiting[i])
					}
				}
			}
		})
	}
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
