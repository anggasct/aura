package profile_test

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func (p *planRig) days(n int) time.Time { return p.now.AddDate(0, 0, n) }

func (p *planRig) stay(value string, until time.Time) profile.Fact {
	p.t.Helper()
	p.now = p.now.Add(time.Second)
	return p.set(value, nil, &until)
}

func (p *planRig) history() []string {
	p.t.Helper()
	facts, err := p.svc.Timeline(p.t.Context(), &profile.TimelineQuery{OwnerID: "owner", Category: "identity", Key: "city", Limit: 50})
	if err != nil {
		p.t.Fatal(err)
	}
	out := []string{}
	for i := range facts {
		line := facts[i].Value + " " + facts[i].Status
		if facts[i].ValidFrom != nil {
			line += " from " + facts[i].ValidFrom.Format(time.DateOnly)
		}
		if facts[i].ValidUntil != nil {
			line += " until " + facts[i].ValidUntil.Format(time.DateOnly)
		}
		out = append(out, line)
	}
	return out
}

func TestTheEarlierValueHoldsAgainAfterATemporaryOne(t *testing.T) {
	plan := emptyPlanRig(t)
	home := plan.set("Bandung", nil, nil)
	end := plan.days(7)
	trip := plan.stay("Jakarta", end)
	plan.wantHeld(plan.now, "Jakarta")
	plan.wantHeld(end.Add(-time.Second), "Jakarta")
	plan.wantHeld(end, "Bandung")
	plan.wantHeld(end.AddDate(1, 0, 0), "Bandung")

	// The first stretch stays as it was, and the second one is its own.
	if got := plan.fact(home.ID); got.Status != profile.StatusSuperseded || got.SupersededByID != trip.ID {
		t.Fatalf("history changed: %+v", got)
	}
	want := []string{"Bandung superseded until 2026-07-01", "Jakarta expired until 2026-07-08", "Bandung active from 2026-07-08"}
	if got := plan.history(); !slices.Equal(got, want) {
		t.Fatalf("history = %q, want %q", got, want)
	}
	for at, value := range map[time.Time]string{plan.days(3): "Jakarta", plan.days(9): "Bandung"} {
		facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &at, Limit: 5}, plan.days(20))
		if err != nil || len(facts) != 1 || facts[0].Value != value {
			t.Fatalf("as of %s = %+v (%v), want %s", at, facts, err, value)
		}
	}
}

func TestAPlannedStayReturnsToTheEarlierValue(t *testing.T) {
	plan := emptyPlanRig(t)
	plan.set("Bandung", nil, nil)
	from, until := plan.days(10), plan.days(20)
	plan.set("Jakarta", &from, &until)
	plan.wantHeld(plan.days(9), "Bandung")
	plan.wantHeld(from, "Jakarta")
	plan.wantHeld(until, "Bandung")

	t.Run("also when nobody looked in between", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		plan.set("Jakarta", &from, &until)
		later := plan.days(30)
		plan.set("Surabaya", &later, nil)
		plan.wantHeld(plan.days(25), "Bandung")
		plan.wantHeld(later, "Surabaya")
		want := []string{
			"Bandung superseded until 2026-07-11", "Jakarta expired from 2026-07-11 until 2026-07-21",
			"Bandung superseded from 2026-07-21 until 2026-07-31", "Surabaya active from 2026-07-31",
		}
		if got := plan.history(); !slices.Equal(got, want) {
			t.Fatalf("history = %q, want %q", got, want)
		}
	})
}

func TestWhatTheOwnerChangedDuringAStayWins(t *testing.T) {
	rig := func(t *testing.T) (*planRig, profile.Fact, profile.Fact, time.Time) {
		t.Helper()
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		end := plan.days(10)
		trip := plan.stay("Jakarta", end)
		return plan, home, trip, end
	}
	t.Run("a plan that starts during it", func(t *testing.T) {
		plan, _, _, end := rig(t)
		start := plan.days(5)
		plan.set("Surabaya", &start, nil)
		plan.wantHeld(end.AddDate(0, 0, 1), "Surabaya")
	})
	t.Run("a plan that starts as it ends", func(t *testing.T) {
		plan, _, _, end := rig(t)
		plan.set("Surabaya", &end, nil)
		plan.wantHeld(end, "Surabaya")
		if got := plan.history(); len(got) != 3 {
			t.Fatalf("history = %q", got)
		}
	})
	t.Run("but not a guess that starts as it ends", func(t *testing.T) {
		plan := emptyPlanRig(t)
		end := plan.days(10)
		guess := plan.guess("Surabaya", end)
		plan.set("Bandung", nil, nil)
		plan.stay("Jakarta", end)
		plan.wantHeld(end, "Bandung")
		if got := plan.fact(guess.ID); got.Status != profile.StatusCandidate {
			t.Fatalf("guess = %s", got.Status)
		}
	})
	t.Run("another value for good", func(t *testing.T) {
		plan, _, _, end := rig(t)
		plan.now = plan.now.Add(time.Second)
		plan.set("Medan", nil, nil)
		plan.wantHeld(end.AddDate(0, 0, 1), "Medan")
	})
	t.Run("staying for good", func(t *testing.T) {
		plan, _, _, end := rig(t)
		plan.set("Jakarta", nil, nil)
		plan.wantHeld(end.AddDate(0, 0, 1), "Jakarta")
		// It has replaced the earlier value by now, whatever end it gets.
		plan.set("Jakarta", nil, &end)
		plan.wantHeld(end.AddDate(0, 0, 1))
	})
	t.Run("longer", func(t *testing.T) {
		plan, _, _, end := rig(t)
		longer := end.AddDate(0, 0, 5)
		plan.set("Jakarta", nil, &longer)
		plan.wantHeld(end, "Jakarta")
		plan.wantHeld(longer, "Bandung")
	})
	t.Run("longer, said too late", func(t *testing.T) {
		plan, _, _, end := rig(t)
		plan.wantHeld(end, "Bandung")
		plan.now = end.AddDate(0, 0, 1)
		longer := end.AddDate(0, 0, 5)
		plan.set("Jakarta", nil, &longer)
		plan.wantHeld(plan.now, "Jakarta")
		plan.wantHeld(longer, "Bandung")
	})
	t.Run("the earlier value forgotten", func(t *testing.T) {
		plan, home, _, end := rig(t)
		plan.now = plan.now.Add(time.Second)
		plan.forget(home.ID)
		if facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &end, Limit: 5}, plan.now); err != nil || len(facts) != 0 {
			t.Fatalf("as of the end = %+v (%v)", facts, err)
		}
		plan.wantHeld(end)
	})
	t.Run("the earlier value rejected", func(t *testing.T) {
		plan, home, _, end := rig(t)
		if err := plan.svc.RejectFact(t.Context(), "owner", home.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(end)
	})
	t.Run("a value replaced for good given an end", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		plan.now = plan.now.Add(time.Hour)
		plan.set("Medan", nil, nil)
		until, at := plan.days(30), plan.days(20)
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: home.ID, ValidUntil: &until}, plan.now); err != nil {
			t.Fatal(err)
		}
		facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &at, Limit: 5}, plan.now)
		if err != nil || len(facts) != 1 || facts[0].Value != "Medan" {
			t.Fatalf("as of %s = %+v (%v)", at, facts, err)
		}
	})
	t.Run("the earlier value given an end", func(t *testing.T) {
		plan, home, _, end := rig(t)
		until := end.AddDate(0, 0, 5)
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: home.ID, ValidUntil: &until}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(end, "Bandung")
		plan.wantHeld(until)
	})
	t.Run("reworded", func(t *testing.T) {
		plan, _, trip, end := rig(t)
		if _, err := plan.svc.ChangeFactBySentence(t.Context(), "owner", trip.ID, "I am in Jakarta", plan.now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(end, "Bandung")
	})
}

func TestStaysInsideStays(t *testing.T) {
	t.Run("a shorter one returns to the longer one", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		plan.stay("Jakarta", plan.days(20))
		plan.stay("Bali", plan.days(5))
		plan.wantHeld(plan.days(5), "Jakarta")
		plan.wantHeld(plan.days(19), "Jakarta")
		plan.wantHeld(plan.days(20), "Bandung")
	})
	t.Run("a longer one does not bring back what is over", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		plan.stay("Jakarta", plan.days(5))
		plan.stay("Bali", plan.days(20))
		plan.wantHeld(plan.days(10), "Bali")
		plan.wantHeld(plan.days(21), "Bandung")
		if got := plan.history(); len(got) != 4 {
			t.Fatalf("a stretch that never was: %q", got)
		}
	})
	t.Run("the one in the middle rejected", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		middle := plan.stay("Jakarta", plan.days(20))
		plan.stay("Medan", plan.days(5))
		if err := plan.svc.RejectFact(t.Context(), "owner", middle.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		at := plan.days(6)
		if facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &at, Limit: 5}, plan.now); err != nil || len(facts) != 1 || facts[0].Value != "Bandung" {
			t.Fatalf("as of %s = %+v (%v)", at, facts, err)
		}
		plan.wantHeld(plan.days(5), "Bandung")
	})
	t.Run("the one in the middle given another end", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		middle := plan.stay("Jakarta", plan.days(20))
		plan.stay("Medan", plan.days(5))
		later := plan.days(25)
		dated, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: middle.ID, ValidUntil: &later}, plan.now)
		if err != nil || dated.ValidUntil == nil || !dated.ValidUntil.Equal(later) {
			t.Fatalf("dated = %+v (%v)", dated, err)
		}
		for day, want := range map[int]string{3: "Medan", 24: "Jakarta", 26: "Bandung"} {
			at := plan.days(day)
			facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &at, Limit: 5}, plan.now)
			if err != nil || len(facts) != 1 || facts[0].Value != want {
				t.Fatalf("day %d = %+v (%v), want %s", day, facts, err, want)
			}
		}
		plan.wantHeld(plan.days(24), "Jakarta")
		plan.wantHeld(plan.days(26), "Bandung")
		at := plan.days(3)
		if facts, err := plan.svc.QueryFacts(t.Context(), &profile.TemporalQuery{OwnerID: "owner", AsOf: &at, Limit: 5}, plan.days(30)); err != nil || len(facts) != 1 || facts[0].Value != "Medan" {
			t.Fatalf("looking back at %s = %+v (%v)", at, facts, err)
		}
	})
	t.Run("an earlier value that had an end itself", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.stay("Jakarta", plan.days(5))
		plan.stay("Bali", plan.days(10))
		plan.wantHeld(plan.days(11))
	})
}

func TestAStayThatIsCalledOff(t *testing.T) {
	undo := func(p *planRig, id string) error {
		_, err := p.store.RestoreDeletedFact(p.t.Context(), "owner", id, p.now)
		return err
	}
	rig := func(t *testing.T) (*planRig, profile.Fact, time.Time) {
		t.Helper()
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		end := plan.days(10)
		trip := plan.stay("Jakarta", end)
		plan.now = plan.days(2)
		return plan, trip, end
	}
	t.Run("forgotten, undone", func(t *testing.T) {
		plan, trip, end := rig(t)
		plan.forget(trip.ID)
		plan.wantHeld(plan.now, "Bandung")
		plan.now = plan.days(1)
		if err := undo(plan, trip.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Jakarta")
		plan.wantHeld(end, "Bandung")
	})
	t.Run("undone after something newer", func(t *testing.T) {
		plan, trip, _ := rig(t)
		plan.forget(trip.ID)
		plan.now = plan.days(1)
		plan.set("Medan", nil, nil)
		if err := undo(plan, trip.ID); err == nil {
			t.Fatal("undo replaced a newer value")
		}
		plan.wantHeld(plan.now, "Medan")
	})
	t.Run("the returned value rejected, then undone", func(t *testing.T) {
		plan, trip, end := rig(t)
		plan.forget(trip.ID)
		facts, err := plan.store.ListActive(t.Context(), "owner", "identity", "city")
		if err != nil || len(facts) != 1 {
			t.Fatalf("active = %+v (%v)", facts, err)
		}
		if err := plan.svc.RejectFact(t.Context(), "owner", facts[0].ID, plan.now); err != nil {
			t.Fatal(err)
		}
		if err := undo(plan, trip.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(end)
	})
	t.Run("undone once the earlier value was replaced for good", func(t *testing.T) {
		plan, trip, end := rig(t)
		plan.forget(trip.ID)
		plan.now = plan.now.Add(time.Hour)
		moved := plan.set("Medan", nil, nil)
		plan.now = plan.now.Add(time.Hour)
		plan.forget(moved.ID)
		if err := undo(plan, trip.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Jakarta")
		plan.wantHeld(end)
	})
	t.Run("undone after its end", func(t *testing.T) {
		plan, trip, end := rig(t)
		plan.forget(trip.ID)
		plan.now = end.AddDate(0, 0, 1)
		if err := undo(plan, trip.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Bandung")
	})
	t.Run("rejected", func(t *testing.T) {
		plan, trip, _ := rig(t)
		if err := plan.svc.RejectFact(t.Context(), "owner", trip.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Bandung")
	})
	t.Run("ended early", func(t *testing.T) {
		plan, trip, _ := rig(t)
		yesterday := plan.now.AddDate(0, 0, -1)
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: trip.ID, ValidUntil: &yesterday}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Bandung")
		if got := plan.history(); got[2] != "Bandung active from 2026-07-02" {
			t.Fatalf("history = %q", got)
		}
	})
	t.Run("moved to later", func(t *testing.T) {
		plan, trip, _ := rig(t)
		from, until := plan.days(20), plan.days(30)
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: trip.ID, ValidFrom: &from, ValidUntil: &until}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Bandung")
		plan.wantHeld(from, "Jakarta")
		plan.wantHeld(until, "Bandung")
	})
	t.Run("forgotten after an edit", func(t *testing.T) {
		for name, drop := range map[string]func(*planRig, string){
			"forget": func(p *planRig, id string) { p.forget(id) },
			"reject": func(p *planRig, id string) {
				if err := p.svc.RejectFact(t.Context(), "owner", id, p.now); err != nil {
					t.Fatal(err)
				}
			},
		} {
			plan, trip, _ := rig(t)
			edited, err := plan.svc.ChangeFactBySentence(t.Context(), "owner", trip.ID, "I am in Jakarta for work", plan.now)
			if err != nil {
				t.Fatal(err)
			}
			plan.now = plan.now.Add(time.Hour)
			drop(plan, edited.ID)
			if got := plan.held(plan.now); !slices.Equal(got, []string{"Bandung"}) {
				t.Fatalf("%s: held %v, want the value before the stay", name, got)
			}
		}
	})
	t.Run("forgotten after a correction", func(t *testing.T) {
		plan, _, end := rig(t)
		other := plan.stay("Surabaya", end)
		plan.now = plan.now.Add(time.Hour)
		plan.forget(other.ID)
		plan.wantHeld(plan.now, "Bandung")
	})
	t.Run("undone once the earlier value got an end", func(t *testing.T) {
		plan, trip, end := rig(t)
		plan.forget(trip.ID)
		plan.now = plan.now.Add(time.Hour)
		facts, err := plan.store.ListActive(t.Context(), "owner", "identity", "city")
		if err != nil || len(facts) != 1 {
			t.Fatalf("active = %+v (%v)", facts, err)
		}
		until := end.AddDate(0, 0, 3)
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: facts[0].ID, ValidUntil: &until}, plan.now); err != nil {
			t.Fatal(err)
		}
		if err := undo(plan, trip.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(end, "Bandung")
		plan.wantHeld(until)
	})
	t.Run("undone after another stay has come and gone", func(t *testing.T) {
		plan, trip, end := rig(t)
		plan.forget(trip.ID)
		plan.now = plan.now.Add(time.Hour)
		plan.stay("Medan", plan.days(2))
		plan.now = plan.days(3)
		if err := undo(plan, trip.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Jakarta")
		plan.wantHeld(end, "Bandung")
	})
	t.Run("everything forgotten and undone, in any order", func(t *testing.T) {
		for _, homeFirst := range []bool{true, false} {
			plan := emptyPlanRig(t)
			home := plan.set("Bandung", nil, nil)
			end := plan.days(10)
			trip := plan.stay("Jakarta", end)
			plan.now = plan.days(2)
			if _, err := plan.svc.Forget(t.Context(), &profile.ForgetRequest{OwnerID: "owner", Category: "identity", Key: "city"}, plan.now); err != nil {
				t.Fatal(err)
			}
			order := []string{trip.ID, home.ID}
			if homeFirst {
				slices.Reverse(order)
			}
			for i, id := range order {
				plan.now = plan.now.Add(time.Minute)
				if err := undo(plan, id); err != nil {
					t.Fatalf("home first %v: %v", homeFirst, err)
				}
				if want := map[bool]string{true: "Bandung", false: "Jakarta"}[homeFirst && i == 0]; !slices.Equal(plan.held(plan.now), []string{want}) {
					t.Fatalf("home first %v, step %d: held %v, want %s", homeFirst, i, plan.held(plan.now), want)
				}
			}
			plan.wantHeld(end, "Bandung")
		}
	})
	forgetAll := func(t *testing.T, plan *planRig) {
		t.Helper()
		plan.now = plan.now.Add(time.Minute)
		if _, err := plan.svc.Forget(t.Context(), &profile.ForgetRequest{OwnerID: "owner", Category: "identity", Key: "city"}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.now = plan.now.Add(time.Minute)
	}
	t.Run("everything forgotten, and the replaced value undone first", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		plan.stay("Jakarta", plan.days(10))
		plan.now = plan.now.Add(time.Minute)
		moved := plan.set("Medan", nil, nil)
		forgetAll(t, plan)
		if err := undo(plan, home.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
		if err := undo(plan, moved.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Medan")
	})
	t.Run("an old row undone against a newer value", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		end := plan.days(3)
		plan.stay("Jakarta", end)
		plan.now = end.Add(time.Hour)
		plan.set("Bandung", nil, nil)
		forgetAll(t, plan)
		plan.set("Medan", nil, nil)
		if err := undo(plan, home.ID); err == nil {
			t.Fatal("undo brought a second value into force")
		}
		plan.wantHeld(plan.now, "Medan")
	})
	t.Run("everything forgotten after a stay was", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		trip := plan.stay("Jakarta", plan.days(10))
		plan.now = plan.now.Add(time.Minute)
		plan.forget(trip.ID)
		plan.now = plan.now.Add(time.Minute)
		facts, err := plan.store.ListActive(t.Context(), "owner", "identity", "city")
		if err != nil || len(facts) != 1 {
			t.Fatalf("active = %+v (%v)", facts, err)
		}
		over := plan.now
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: facts[0].ID, ValidUntil: &over, ClearValidFrom: true}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
		forgetAll(t, plan)
		if err := undo(plan, home.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
	})
	t.Run("everything forgotten, with the same value stated twice", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		plan.stay("Jakarta", plan.days(20))
		again := plan.stay("Bandung", plan.days(5))
		forgetAll(t, plan)
		for _, id := range []string{home.ID, again.ID} {
			plan.now = plan.now.Add(time.Minute)
			if err := undo(plan, id); err != nil {
				t.Fatal(err)
			}
			plan.wantHeld(plan.now, "Bandung")
		}
		if got := plan.fact(again.ID); got.Status != profile.StatusActive {
			t.Fatalf("the later statement came back as %s", got.Status)
		}
	})
	t.Run("a rejected value stays rejected", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		if err := plan.svc.RejectFact(t.Context(), "owner", home.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		forgetAll(t, plan)
		if err := undo(plan, home.ID); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
		if got := plan.fact(home.ID); got.Status != profile.StatusRejected {
			t.Fatalf("status = %s", got.Status)
		}
	})
	t.Run("the earlier value undone after the stay has ended", func(t *testing.T) {
		for _, replaced := range []bool{false, true} {
			plan := emptyPlanRig(t)
			home := plan.set("Bandung", nil, nil)
			end := plan.days(3)
			plan.stay("Jakarta", end)
			plan.now = plan.now.Add(time.Minute)
			plan.forget(home.ID)
			plan.now = end.Add(time.Hour)
			plan.wantHeld(plan.now)
			if replaced {
				moved := plan.set("Medan", nil, nil)
				plan.now = plan.now.Add(time.Minute)
				plan.set("Kupang", nil, nil)
				plan.forget(moved.ID)
			}
			plan.now = plan.now.AddDate(0, 0, 2)
			if err := undo(plan, home.ID); err != nil {
				t.Fatal(err)
			}
			if replaced {
				plan.wantHeld(plan.now, "Kupang")
				continue
			}
			plan.wantHeld(plan.now, "Bandung")
			if got := plan.history(); got[len(got)-1] != "Bandung active from 2026-07-04" {
				t.Fatalf("history = %q", got)
			}
		}
	})
	t.Run("everything about it forgotten", func(t *testing.T) {
		plan, _, end := rig(t)
		if _, err := plan.svc.Forget(t.Context(), &profile.ForgetRequest{OwnerID: "owner", Category: "identity", Key: "city"}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
		plan.wantHeld(end)
	})
	t.Run("everything forgotten once it is over", func(t *testing.T) {
		plan, _, end := rig(t)
		plan.now = end.AddDate(0, 0, 1)
		if _, err := plan.svc.Forget(t.Context(), &profile.ForgetRequest{OwnerID: "owner", Category: "identity", Key: "city"}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
	})
}

func TestForgettingAValueThatHasComeBackForgetsAllOfIt(t *testing.T) {
	rig := func(t *testing.T) (*planRig, profile.Fact, profile.Fact) {
		t.Helper()
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		end := plan.days(3)
		plan.stay("Jakarta", end)
		plan.now = end.Add(time.Hour)
		plan.wantHeld(plan.now, "Bandung")
		facts, err := plan.store.ListActive(t.Context(), "owner", "identity", "city")
		if err != nil || len(facts) != 1 || facts[0].ID == home.ID {
			t.Fatalf("active = %+v (%v)", facts, err)
		}
		return plan, home, facts[0]
	}
	for _, old := range []bool{true, false} {
		plan, home, again := rig(t)
		id := again.ID
		if old {
			id = home.ID // An old page still offers the first row.
		}
		plan.forget(id)
		plan.wantHeld(plan.now)
		if got := plan.history(); slices.ContainsFunc(got, func(line string) bool { return strings.HasPrefix(line, "Bandung") }) {
			t.Fatalf("history after forgetting = %q", got)
		}

		plan.now = plan.now.Add(time.Hour)
		if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", id, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Bandung")
		want := []string{"Bandung superseded until 2026-07-01", "Jakarta expired until 2026-07-04", "Bandung active from 2026-07-04"}
		if got := plan.history(); !slices.Equal(got, want) {
			t.Fatalf("history after the undo = %q, want %q", got, want)
		}

		plan.forget(id)
		if _, err := plan.store.SweepExpiredDeletedFacts(t.Context(), plan.now.Add(profile.ForgetUndoWindow+time.Hour)); err != nil {
			t.Fatal(err)
		}
		var left int
		if err := plan.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM profile_fact WHERE fact_value = 'Bandung'`).Scan(&left); err != nil || left != 0 {
			t.Fatalf("%d rows still hold the forgotten value (%v)", left, err)
		}
	}
	t.Run("rejecting the first row", func(t *testing.T) {
		plan, home, _ := rig(t)
		if err := plan.svc.RejectFact(t.Context(), "owner", home.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now)
	})
}

func TestUndoOfAnEarlierPlanKeepsALaterOne(t *testing.T) {
	plan := emptyPlanRig(t)
	plan.set("Bandung", nil, nil)
	august, september := plan.days(31), plan.days(62)
	early := plan.set("Surabaya", &august, nil)
	plan.set("Medan", &september, nil)
	plan.now = plan.days(20)
	plan.forget(early.ID)
	plan.now = september.Add(time.Hour)
	plan.wantHeld(plan.now, "Medan")
	if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", early.ID, plan.now); err == nil {
		t.Fatal("an earlier plan took over from a later one")
	}
	plan.wantHeld(plan.now, "Medan")
}

func TestUndoOfAPlanWinsOverAValueThatOnlyCameBack(t *testing.T) {
	plan := emptyPlanRig(t)
	plan.set("Bandung", nil, nil)
	start := plan.days(5)
	moved := plan.set("Surabaya", &start, nil)
	plan.stay("Jakarta", plan.days(8))
	plan.now = plan.days(4)
	plan.forget(moved.ID)
	plan.now = plan.days(5)
	plan.wantHeld(plan.now, "Bandung")
	if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", moved.ID, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantHeld(plan.now, "Surabaya")
}

func TestACleanupRemovesOnlyWhatItPicked(t *testing.T) {
	plan := emptyPlanRig(t)
	home := plan.set("Bandung", nil, nil)
	end := plan.days(3)
	plan.stay("Jakarta", end)
	plan.now = end.Add(time.Hour)
	plan.wantHeld(plan.now, "Bandung")
	if _, err := plan.store.SoftDeleteFacts(t.Context(), []string{home.ID}, nil, nil, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantHeld(plan.now, "Bandung")
}

func TestTheSameValueBelowIsAStatementOfItsOwn(t *testing.T) {
	for name, drop := range map[string]func(*planRig, string) error{
		"forgotten": func(p *planRig, id string) error { return p.svc.DeleteFact(p.t.Context(), "owner", id, p.now) },
		"rejected":  func(p *planRig, id string) error { return p.svc.RejectFact(p.t.Context(), "owner", id, p.now) },
	} {
		t.Run(name, func(t *testing.T) {
			plan := emptyPlanRig(t)
			plan.set("Bandung", nil, nil)
			end := plan.days(20)
			plan.stay("Jakarta", end)
			visit := plan.stay("Bandung", plan.days(5))
			plan.now = plan.now.Add(time.Minute)
			if err := drop(plan, visit.ID); err != nil {
				t.Fatal(err)
			}
			plan.wantHeld(plan.now, "Jakarta")
			plan.wantHeld(end, "Bandung")
		})
	}
	t.Run("a plan called off", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		end := plan.days(5)
		plan.stay("Jakarta", end)
		back := plan.set("Bandung", &end, nil)
		plan.now = plan.now.Add(time.Minute)
		plan.forget(back.ID)
		plan.wantHeld(end, "Bandung")
	})
}

func TestExtendingAStayKeepsTheWayHomePastAForgottenOne(t *testing.T) {
	for _, forgotten := range []bool{true, false} {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		middle := plan.stay("Jakarta", plan.days(10))
		plan.stay("Medan", plan.days(3))
		plan.now = plan.now.Add(time.Minute)
		if forgotten {
			plan.forget(middle.ID)
		} else if err := plan.svc.RejectFact(t.Context(), "owner", middle.ID, plan.now); err != nil {
			t.Fatal(err)
		}
		longer := plan.days(5)
		plan.stay("Medan", longer)
		plan.wantHeld(longer.Add(-time.Hour), "Medan")
		plan.wantHeld(longer, "Bandung")
	}
}

func TestUndoPutsAValueBackBelowItsStay(t *testing.T) {
	undo := func(p *planRig, id string) {
		p.t.Helper()
		p.now = p.now.Add(time.Minute)
		if _, err := p.store.RestoreDeletedFact(p.t.Context(), "owner", id, p.now); err != nil {
			p.t.Fatal(err)
		}
	}
	forget := func(p *planRig, id string) {
		p.t.Helper()
		p.now = p.now.Add(time.Minute)
		p.forget(id)
	}
	t.Run("in the order of forgetting", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		end := plan.days(10)
		trip := plan.stay("Jakarta", end)
		forget(plan, trip.ID)
		forget(plan, home.ID)
		undo(plan, trip.ID)
		undo(plan, home.ID)
		plan.wantHeld(plan.now, "Jakarta")
		plan.wantHeld(end, "Bandung")
	})
	t.Run("once the stay on top of it is over", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		end := plan.days(10)
		trip := plan.stay("Jakarta", end)
		plan.stay("Bali", plan.days(3))
		forget(plan, trip.ID)
		plan.now = plan.days(5)
		plan.wantHeld(plan.now, "Bandung")
		undo(plan, trip.ID)
		plan.wantHeld(plan.now, "Jakarta")
		if got := plan.history(); !slices.Contains(got, "Jakarta active from 2026-07-06 until 2026-07-11") {
			t.Fatalf("history = %q", got)
		}
		plan.wantHeld(end, "Bandung")
	})
	t.Run("but not for a stay that was over before", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		end := plan.days(3)
		trip := plan.stay("Jakarta", end)
		plan.now = end.Add(time.Hour)
		moved := plan.set("Medan", nil, nil)
		plan.now = plan.now.Add(time.Minute)
		if _, err := plan.svc.Forget(t.Context(), &profile.ForgetRequest{OwnerID: "owner", Category: "identity", Key: "city"}, plan.now); err != nil {
			t.Fatal(err)
		}
		undo(plan, trip.ID)
		undo(plan, home.ID)
		plan.wantHeld(plan.now)
		undo(plan, moved.ID)
		plan.wantHeld(plan.now, "Medan")
	})
	t.Run("but not with something else", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		end, later := plan.days(3), plan.days(20)
		plan.stay("Jakarta", end)
		planned := plan.set("Surabaya", &later, nil)
		forget(plan, planned.ID)
		plan.now = end.Add(time.Hour)
		moved := plan.set("Medan", nil, nil)
		forget(plan, moved.ID)
		undo(plan, planned.ID)
		plan.wantHeld(plan.now)
		plan.wantHeld(later, "Surabaya")
	})
	t.Run("but not against what was said since", func(t *testing.T) {
		for _, short := range []bool{false, true} {
			for _, interrupted := range []bool{false, true} {
				plan := emptyPlanRig(t)
				plan.set("Bandung", nil, nil)
				trip := plan.stay("Jakarta", plan.days(10))
				if interrupted {
					plan.stay("Bali", plan.days(3))
				}
				forget(plan, trip.ID)
				plan.now = plan.days(5)
				plan.wantHeld(plan.now, "Bandung")
				var until *time.Time
				if short {
					friday := plan.days(2)
					until = &friday
				}
				plan.set("Bandung", nil, until)
				plan.now = plan.now.Add(time.Minute)
				// Refused or not, it must not take over.
				_, _ = plan.store.RestoreDeletedFact(t.Context(), "owner", trip.ID, plan.now)
				plan.wantHeld(plan.now, "Bandung")
			}
		}
	})
	t.Run("but not a value the owner has ended", func(t *testing.T) {
		plan := emptyPlanRig(t)
		home := plan.set("Bandung", nil, nil)
		end := plan.days(10)
		trip := plan.stay("Jakarta", end)
		forget(plan, trip.ID)
		facts, err := plan.store.ListActive(t.Context(), "owner", "identity", "city")
		if err != nil || len(facts) != 1 || facts[0].ID == home.ID {
			t.Fatalf("active = %+v (%v)", facts, err)
		}
		plan.now = plan.now.Add(time.Hour)
		today := plan.now
		if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: facts[0].ID, ValidUntil: &today}, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.now = end.Add(time.Hour)
		undo(plan, trip.ID)
		plan.wantHeld(plan.now)
	})
	t.Run("but not once it is over itself", func(t *testing.T) {
		plan := emptyPlanRig(t)
		plan.set("Bandung", nil, nil)
		trip := plan.stay("Jakarta", plan.days(10))
		plan.stay("Bali", plan.days(3))
		forget(plan, trip.ID)
		plan.now = plan.days(12)
		undo(plan, trip.ID)
		plan.wantHeld(plan.now, "Bandung")
	})
}

func TestUndoOfWhatIsOverMovesNothing(t *testing.T) {
	plan := emptyPlanRig(t)
	past := plan.stay("Bandung", plan.days(3))
	plan.now = plan.now.Add(time.Minute)
	plan.forget(past.ID)
	var guess profile.Fact
	for i := range 3 {
		guess = plan.propose("Medan", "ev-over"+strconv.Itoa(i), nil)
	}
	plan.now = plan.days(5)
	if guess.Status != profile.StatusActive {
		t.Fatalf("guess = %+v", guess)
	}
	if _, err := plan.store.RestoreDeletedFact(t.Context(), "owner", past.ID, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantHeld(plan.now, "Medan")
	if got := plan.fact(past.ID); got.Status != profile.StatusExpired {
		t.Fatalf("status = %s", got.Status)
	}
}

func TestExtendingAStayLateReturnsToWhatHeldMeanwhile(t *testing.T) {
	plan := emptyPlanRig(t)
	plan.set("Bandung", nil, nil)
	end := plan.days(3)
	trip := plan.stay("Jakarta", end)
	plan.now = plan.days(5)
	plan.wantHeld(plan.now, "Bandung")
	plan.set("Medan", nil, nil)
	plan.now = plan.now.Add(time.Minute)
	longer := plan.days(5)
	if _, err := plan.svc.DateFact(t.Context(), &profile.DateFactInput{OwnerID: "owner", FactID: trip.ID, ValidUntil: &longer, Supersede: true}, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.wantHeld(plan.now, "Jakarta")
	plan.wantHeld(longer, "Medan")
}

func TestArchivesKeepWhatAForgottenValueWas(t *testing.T) {
	plan := emptyPlanRig(t)
	home := plan.set("Bandung", nil, nil)
	if err := plan.svc.RejectFact(t.Context(), "owner", home.ID, plan.now); err != nil {
		t.Fatal(err)
	}
	plan.now = plan.now.Add(time.Minute)
	plan.forget(home.ID)
	rows, err := plan.store.ListOwnerFactsForArchive(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}
	other := emptyPlanRig(t)
	for i := range rows {
		if _, err := other.store.ImportArchiveFact(t.Context(), &rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	other.now = plan.now.Add(time.Minute)
	if _, err := other.store.RestoreDeletedFact(t.Context(), "owner", home.ID, other.now); err != nil {
		t.Fatal(err)
	}
	if got := other.fact(home.ID); got.Status != profile.StatusRejected {
		t.Fatalf("status = %s", got.Status)
	}
}

func TestAnEndedValueDoesNotStandInForItsSuccessor(t *testing.T) {
	plan := emptyPlanRig(t)
	end, later := plan.days(3), plan.days(20)
	plan.set("Bandung", nil, &end)
	plan.set("Bandung", &later, nil)
	plan.now = plan.days(5)
	plan.wantHeld(plan.now)
	plan.set("Bandung", nil, nil)
	plan.wantPlanned()
	want := []string{"Bandung expired until 2026-07-04", "Bandung active"}
	got := slices.DeleteFunc(plan.history(), func(line string) bool { return strings.Contains(line, "superseded") })
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

func TestAPastStayOnlyCoversItsOwnDays(t *testing.T) {
	plan := emptyPlanRig(t)
	since := plan.days(-10)
	plan.set("Bandung", &since, nil)
	from, until := plan.days(-12), plan.days(-5)
	plan.now = plan.now.Add(time.Second)
	plan.set("Jakarta", &from, &until)
	plan.wantHeld(plan.now, "Bandung")
}

// learn stores a value Aura picked up from one chat, sure enough to hold.
func (p *planRig) learn(value, chat string, until *time.Time) profile.Fact {
	p.t.Helper()
	p.now = p.now.Add(time.Second)
	seedEventForTemporal(p.t, p.db, "main/app/"+chat, chat, p.now)
	var fact profile.Fact
	for i := range 3 {
		var err error
		fact, err = p.svc.ProposeTemporalFact(p.t.Context(), &profile.TemporalProposal{
			OwnerID: "owner", AgentID: "main", Category: "identity", Key: "city", Value: value, ValidUntil: until,
			Entities: []profile.EntityLinkInput{{Kind: profile.EntityKindPlace, Name: value, Role: profile.EntityRoleRelated}},
			Evidence: &profile.Evidence{SourceEventID: chat, SourceDigest: chat + string(rune('a'+i)), Provider: "p", Model: "m", ObservedAt: p.now},
		}, p.now)
		if err != nil {
			p.t.Fatal(err)
		}
	}
	return fact
}

func TestAContinuedValueKeepsWhereItCameFrom(t *testing.T) {
	plan := emptyPlanRig(t)
	home := plan.learn("Bandung", "home-chat", nil)
	if home.Status != profile.StatusActive {
		t.Fatalf("learned = %+v", home)
	}
	if _, err := plan.svc.AcceptFact(t.Context(), "owner", home.ID, plan.now); err != nil {
		t.Fatal(err)
	}
	if err := plan.store.SetFactSentence(t.Context(), home.ID, "You live in Bandung.", "en"); err != nil {
		t.Fatal(err)
	}
	home = plan.fact(home.ID)
	end := plan.days(7)
	trip := plan.stay("Jakarta", end)
	question := plan.learn("Surabaya", "other-chat", nil)
	if question.Status != profile.StatusCandidate || question.ConflictsWithID != trip.ID {
		t.Fatalf("question = %+v", question)
	}

	plan.wantHeld(end, "Bandung")
	facts, err := plan.store.ListActive(t.Context(), "owner", "identity", "city")
	if err != nil || len(facts) != 1 {
		t.Fatalf("active = %+v (%v)", facts, err)
	}
	again := facts[0]
	if again.ID == home.ID || again.Origin != home.Origin || !again.OwnerVerified || again.Sentence != home.Sentence || !again.CreatedAt.Equal(home.CreatedAt) {
		t.Fatalf("continued = %+v, want it to match %+v", again, home)
	}
	before, err := plan.store.ListEvidence(t.Context(), home.ID)
	if err != nil {
		t.Fatal(err)
	}
	after, err := plan.store.ListEvidence(t.Context(), again.ID)
	if err != nil || len(before) != 3 || len(after) != len(before) || after[0].SourceEventID != "home-chat" {
		t.Fatalf("evidence = %+v, want %+v (%v)", after, before, err)
	}
	links, err := plan.store.ListFactEntities(t.Context(), again.ID)
	if err != nil || len(links) != 1 || links[0].CanonicalName != "Bandung" {
		t.Fatalf("links = %+v (%v)", links, err)
	}
	if got := plan.fact(question.ID); got.ConflictsWithID != again.ID {
		t.Fatalf("the open question is about %s, want %s", got.ConflictsWithID, again.ID)
	}
}

func TestErasingAChatDuringAStay(t *testing.T) {
	erase := func(p *planRig, chat string) {
		p.t.Helper()
		if _, err := p.store.DeleteSingleSourceSessionFacts(p.t.Context(), "owner", "main/app/"+chat); err != nil {
			p.t.Fatal(err)
		}
	}
	// Erasing works by the real clock.
	rig := func(t *testing.T) *planRig {
		t.Helper()
		plan := emptyPlanRig(t)
		plan.now = time.Now().UTC().Add(-time.Hour)
		// The memory module owns this table.
		if _, err := plan.db.ExecContext(t.Context(), `CREATE TABLE IF NOT EXISTS memory_document (id TEXT PRIMARY KEY, session_id TEXT)`); err != nil {
			t.Fatal(err)
		}
		return plan
	}
	t.Run("that taught the temporary value", func(t *testing.T) {
		plan := rig(t)
		plan.set("Bandung", nil, nil)
		end := plan.days(10)
		trip := plan.learn("Jakarta", "trip-chat", &end)
		if _, err := plan.svc.AcceptFactWithOptions(t.Context(), "owner", nil, trip.ID, true, plan.now); err != nil {
			t.Fatal(err)
		}
		plan.wantHeld(plan.now, "Jakarta")
		erase(plan, "trip-chat")
		plan.wantHeld(time.Now(), "Bandung")
	})
	t.Run("that taught the value it interrupts", func(t *testing.T) {
		plan := rig(t)
		plan.set("Bandung", nil, nil)
		bali := plan.days(20)
		middle := plan.learn("Bali", "bali-chat", &bali)
		if _, err := plan.svc.AcceptFactWithOptions(t.Context(), "owner", nil, middle.ID, true, plan.now); err != nil {
			t.Fatal(err)
		}
		end := plan.days(10)
		plan.stay("Jakarta", end)
		erase(plan, "bali-chat")
		plan.wantHeld(end.Add(time.Hour), "Bandung")
	})
}

func TestWaitingValuesKeepTheirEntities(t *testing.T) {
	plan := emptyPlanRig(t)
	home := plan.learn("Bandung", "home-chat", nil)
	links, err := plan.store.ListFactEntities(t.Context(), home.ID)
	if err != nil || len(links) != 1 {
		t.Fatalf("links = %+v (%v)", links, err)
	}
	plan.stay("Jakarta", plan.days(7))
	orphans, err := plan.store.ListOrphanedEntityIDs(t.Context(), "owner", []string{links[0].EntityID})
	if err != nil || len(orphans) != 0 {
		t.Fatalf("orphans = %v (%v)", orphans, err)
	}
}

func TestTheScopedSweepReportsOnlyItsOwn(t *testing.T) {
	plan := emptyPlanRig(t)
	end := plan.days(3)
	for _, owner := range []string{"owner", "other"} {
		for _, input := range []profile.SetFactInput{{Value: "Bandung"}, {Value: "Jakarta", ValidUntil: &end}} {
			input.OwnerID, input.Category, input.Key = owner, "identity", "city"
			if _, err := plan.svc.SetTemporalFact(t.Context(), &input, plan.now); err != nil {
				t.Fatal(err)
			}
		}
	}
	ended, err := plan.svc.ExpireScopedFacts(t.Context(), "owner", []string{"main"}, end)
	if err != nil || len(ended) != 1 || ended[0].OwnerID != "owner" || ended[0].Value != "Jakarta" {
		t.Fatalf("ended = %+v (%v)", ended, err)
	}
}

func TestTheSweepReportsStaysThatEnded(t *testing.T) {
	plan := emptyPlanRig(t)
	plan.set("Bandung", nil, nil)
	end := plan.days(3)
	trip := plan.stay("Jakarta", end)
	ended, err := plan.svc.ExpireFacts(t.Context(), end)
	if err != nil || len(ended) != 1 || ended[0].ID != trip.ID || ended[0].Status != profile.StatusExpired {
		t.Fatalf("ended = %+v (%v)", ended, err)
	}
	plan.wantHeld(end, "Bandung")
}

func TestTheApprovalCardSaysWhatReturns(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	week, month := now.AddDate(0, 0, 7), now.AddDate(0, 1, 0)
	set := func(until time.Time) string {
		if until.IsZero() {
			return `{"category":"identity","key":"city","value":"Surabaya"}`
		}
		return `{"category":"identity","key":"city","value":"Surabaya","valid_until":"` + until.Format(time.RFC3339) + `"}`
	}
	for name, tc := range map[string]struct {
		stay  bool
		tool  string
		input func(stayID string) string
		want  []string
		not   string
	}{
		"a stay":               {false, "profile.set", func(string) string { return set(week) }, []string{"Holds again after " + week.Format(time.DateOnly), "Bandung"}, ""},
		"for good":             {false, "profile.set", func(string) string { return set(time.Time{}) }, []string{"Supersedes active fact", "Bandung"}, ""},
		"a longer stay":        {true, "profile.set", func(string) string { return set(month) }, []string{"Supersedes active fact", "Jakarta", "Holds again after " + month.Format(time.DateOnly), "Bandung"}, ""},
		"forgetting a stay":    {true, "profile.forget", func(id string) string { return `{"id":"` + id + `"}` }, []string{"Holds again at once", "Bandung"}, ""},
		"rejecting a stay":     {true, "profile.reject", func(id string) string { return `{"id":"` + id + `"}` }, []string{"Holds again at once", "Bandung"}, ""},
		"forgetting all of it": {true, "profile.forget", func(string) string { return `{"category":"identity","key":"city"}` }, []string{"Jakarta"}, "Holds again"},
		"ending a stay early": {true, "profile.date", func(id string) string {
			return `{"id":"` + id + `","valid_until":"` + now.Add(-time.Minute).Format(time.RFC3339) + `"}`
		}, []string{"Holds again at once", "Bandung"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var card string
			rig := newOpsRigAnswering(t, func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
				card = fmt.Sprintf("%+v", *prompt)
				return false, nil
			})
			svc := rig.module.Service()
			if _, err := svc.SetFact(t.Context(), principal.OwnerID, "identity", "city", "Bandung", nil, now.Add(-2*time.Hour)); err != nil {
				t.Fatal(err)
			}
			var stay profile.Fact
			if tc.stay {
				var err error
				if stay, err = svc.SetFact(t.Context(), principal.OwnerID, "identity", "city", "Jakarta", &week, now.Add(-time.Hour)); err != nil {
					t.Fatal(err)
				}
			}
			outcome := rig.tool(tc.tool, tc.input(stay.ID))
			if tc.not != "" && strings.Contains(card, tc.not) {
				t.Fatalf("card = %s, want no %q", card, tc.not)
			}
			for _, want := range tc.want {
				if !strings.Contains(card, want) {
					t.Fatalf("card = %s, want %q (%+v)", card, want, outcome)
				}
			}
		})
	}
}

func TestStaysSurviveAnOwnerMoveAndAnArchive(t *testing.T) {
	plan := emptyPlanRig(t)
	plan.now = time.Now().UTC().Add(-time.Hour)
	plan.set("Bandung", nil, nil)
	end := plan.days(7)
	plan.stay("Jakarta", end)
	rows, err := plan.store.ListOwnerFactsForArchive(t.Context(), "owner")
	if err != nil {
		t.Fatal(err)
	}

	rekeyer, err := profile.NewRekeyer(plan.db)
	if err != nil {
		t.Fatal(err)
	}
	if err := rekeyer.RekeyOwner(t.Context(), &principal.RekeyState{}, principal.OwnerMove{From: "owner", To: "renamed"}); err != nil {
		t.Fatal(err)
	}
	part, err := plan.svc.Retrieve(t.Context(), &profile.RetrieveQuery{OwnerID: "renamed", MaxFacts: 10, MaxTokens: 1000}, end)
	if err != nil || len(part.Facts) != 1 || part.Facts[0].Value != "Bandung" {
		t.Fatalf("after the move = %+v (%v)", part.Facts, err)
	}

	other := emptyPlanRig(t)
	for i := range rows {
		if _, err := other.store.ImportArchiveFact(t.Context(), &rows[i]); err != nil {
			t.Fatal(err)
		}
	}
	for i := range rows {
		r := &rows[i]
		if err := other.store.UpdateArchiveFactLinks(t.Context(), "owner", r.ID, r.ConflictsWithID, r.SupersededByID, r.ResumesID, r.ResumesUntil); err != nil {
			t.Fatal(err)
		}
	}
	other.wantHeld(end.Add(-time.Hour), "Jakarta")
	other.wantHeld(end, "Bandung")
}

func TestAnArchivedPlanWithoutLengthIsHistory(t *testing.T) {
	plan := emptyPlanRig(t)
	ahead := sqlite.FormatTime(time.Now().AddDate(1, 0, 0))
	if _, err := plan.store.ImportArchiveFact(t.Context(), &profile.ArchiveFact{
		ID: "old", OwnerID: "owner", AgentID: "main", Category: "workflow", FactKey: "editor", FactValue: "helix", ValueDigest: "d",
		Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1, ConfidencePolicyVersion: "conf-v1",
		ValidFrom: &ahead, ValidUntil: &ahead, CreatedAt: ahead, UpdatedAt: ahead,
	}); err != nil {
		t.Fatal(err)
	}
	if got := plan.fact("old"); got.Status != profile.StatusSuperseded {
		t.Fatalf("imported as %s", got.Status)
	}
}

func TestUpgradeDoesNotReviveOldValues(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	steps, err := sqlite.History(turnstore.Schema(), profile.Schema())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(ctx, t.TempDir()+"/upgrade.db", sqlite.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := sqlite.Migrate(ctx, db, slices.DeleteFunc(slices.Clone(steps), func(m sqlite.Migration) bool { return m.Version >= 194 })); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	at := func(days int) string { return sqlite.FormatTime(now.AddDate(0, 0, days)) }
	for _, row := range [][]any{
		{"new", "Jakarta", "active", at(-1), nil},
		{"old", "Bandung", "superseded", at(-20), "new"},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO profile_fact (id, owner_id, category, fact_key, fact_value, value_digest, status, origin, owner_verified,
			confidence, confidence_policy_version, valid_until, superseded_by_id, created_at, updated_at)
			VALUES (?, 'owner', 'identity', 'city', ?, 'd', ?, 'owner', 1, 1, 'conf-v1', ?, ?, ?, ?)`,
			row[0], row[1], row[2], row[3], row[4], at(-30), at(-20)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sqlite.Migrate(ctx, db, steps); err != nil {
		t.Fatal(err)
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatal(err)
	}
	if hits, err := store.SearchFacts(ctx, "owner", "", "", false, 5, now); err != nil || len(hits) != 0 {
		t.Fatalf("held after the upgrade = %+v (%v)", hits, err)
	}
}
