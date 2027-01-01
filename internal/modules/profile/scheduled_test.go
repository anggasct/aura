package profile_test

import (
	"context"
	"database/sql"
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

// TestPlansAgainstAModel walks random sequences of what an owner can do and
// compares every step with a plain description of the rules.
func TestPlansAgainstAModel(t *testing.T) {
	type entry struct {
		value       string
		from, until time.Time
	}
	values := []string{"Bandung", "Surabaya", "Jakarta", "Medan", "Kupang"}
	for seed := range uint64(40) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewPCG(seed, 7))
			now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
			rig, store := newScopedOpsRig(t, nil, now)
			plan := &planRig{t: t, svc: rig.module.Service(), store: store, now: now, db: rig.DB}
			var current *entry
			var plans []entry
			drop := func(gone func(*entry) bool) {
				plans = slices.DeleteFunc(plans, func(e entry) bool { return gone(&e) })
			}
			order := func() {
				slices.SortFunc(plans, func(a, b entry) int { return a.from.Compare(b.from) })
			}
			settle := func() {
				for len(plans) > 0 && !plans[0].from.After(plan.now) {
					next := plans[0]
					current, plans = &next, plans[1:]
				}
				if current != nil && !current.until.IsZero() && !current.until.After(plan.now) {
					current = nil
				}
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
			state := func(at entry) entry {
				current = &at
				return at
			}
			var trail []string
			for range 30 {
				value := values[rng.IntN(len(values))]
				day := plan.now.AddDate(0, 0, 1+rng.IntN(20))
				var until time.Time
				if rng.IntN(4) == 0 {
					until = day.AddDate(0, 0, 1+rng.IntN(10))
				}
				action := rng.IntN(9)
				trail = append(trail, fmt.Sprintf("%s action=%d value=%s day=%s until=%s", plan.now.Format(time.DateOnly), action, value, day.Format(time.DateOnly), until.Format(time.DateOnly)))
				switch action {
				case 0, 1:
					plan.now = day
				case 2:
					plan.set(value, nil, ptr(until))
					if (current == nil || current.value != value) && len(plans) > 0 && plans[0].value == value {
						plans = plans[1:]
					}
					state(entry{value: value, until: until})
				case 3, 4:
					plan.set(value, &day, ptr(until))
					drop(func(e *entry) bool { return e.value == value || e.from.Equal(day) })
					plans = append(plans, entry{value: value, from: day, until: until})
				case 5:
					if fact := active(); fact != nil {
						plan.forget(fact.ID)
						current = nil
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
						plans = slices.Delete(plans, i, i+1)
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
				order()
				settle()
				want := []string{}
				if current != nil {
					want = append(want, current.value)
				}
				if got := plan.held(plan.now); !slices.Equal(got, want) {
					t.Fatalf("held %v, want %v after:\n%s", got, want, strings.Join(trail, "\n"))
				}
				waiting := []string{}
				for i := range plans {
					waiting = append(waiting, plans[i].from.Format(time.DateOnly)+" "+plans[i].value)
				}
				if got := plan.planned(); !slices.Equal(got, waiting) {
					t.Fatalf("planned %v, want %v after:\n%s", got, waiting, strings.Join(trail, "\n"))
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
	// The plan was forgotten, its predecessor never came back.
	insert("t1", "team", "blue", "superseded", nil, at(9), nil, -2)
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
		"c0": "superseded", "c1": "active", "c2": "scheduled", "c3": "scheduled", "s1": "superseded", "s2": "scheduled", "s2b": "superseded",
		"s3": "scheduled", "e1": "superseded", "e2": "active", "t1": "active",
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
