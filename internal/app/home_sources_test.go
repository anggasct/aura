package app

import (
	"context"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/modules/apps"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

type homeInboxStub struct {
	appchannel.InboxService
	views map[string]appchannel.InboxListResponse
}

func (s homeInboxStub) Open(_ context.Context, req appchannel.InboxListRequest) (appchannel.InboxListResponse, error) {
	return s.views[req.View], nil
}

type homeGoalsStub struct {
	appchannel.GoalsService
	items []appchannel.GoalView
}

func (s homeGoalsStub) List(context.Context, string) (*appchannel.GoalsListResponse, error) {
	return &appchannel.GoalsListResponse{Items: s.items}, nil
}

type homeTeamStub struct {
	appchannel.TeamService
	groups []appchannel.TeamGroup
}

func (s homeTeamStub) ListGroups(context.Context, *appchannel.TeamGroupFilter) ([]appchannel.TeamGroup, error) {
	return s.groups, nil
}

type homeAutomationsStub struct {
	appchannel.AutomationsService
	items []appchannel.AutomationItemView
}

func (s homeAutomationsStub) List(context.Context, string) (*appchannel.AutomationsListResponse, error) {
	return &appchannel.AutomationsListResponse{Items: s.items}, nil
}

func oneState(t *testing.T, part appchannel.HomePart, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if len(part.States) == 0 {
		return ""
	}
	return part.States[0].Tone + ":" + part.States[0].State
}

func TestHomeStatesFollowTheirSources(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	req := appchannel.HomeRequest{OwnerID: "owner", Now: now}

	working := []appchannel.TeamGroup{{State: "working"}, {State: "done"}}
	team := &homeSources{team: homeTeamStub{groups: working}}
	part, err := team.readTeam(ctx, req)
	if got := oneState(t, part, err); got != "running:1 working" {
		t.Errorf("team = %q", got)
	}
	team.team = homeTeamStub{groups: append(working, appchannel.TeamGroup{State: "done", NeedsYou: true})}
	part, err = team.readTeam(ctx, req)
	if got := oneState(t, part, err); got != "problem:Needs you" {
		t.Errorf("team that asks = %q", got)
	}

	goalSources := &homeSources{goals: homeGoalsStub{items: []appchannel.GoalView{{State: "active"}, {State: "watching"}, {State: "completed"}}}}
	part, err = goalSources.readGoals(ctx, req)
	if got := oneState(t, part, err); got != "info:2 running" {
		t.Errorf("goals = %q", got)
	}
	goalSources.goals = homeGoalsStub{items: []appchannel.GoalView{{State: "active"}, {State: "waiting_answer", Question: &appchannel.GoalQuestionView{}}}}
	part, err = goalSources.readGoals(ctx, req)
	if got := oneState(t, part, err); got != "problem:1 needs you" {
		t.Errorf("goals with a question = %q", got)
	}

	soon := now.Add(time.Hour)
	automations := &homeSources{automations: homeAutomationsStub{items: []appchannel.AutomationItemView{
		{ID: "job", Source: "job", State: "active", NextAt: &soon},
		{ID: "remind", Source: "reminder", State: "active", NextAt: &soon},
		{ID: "off", Source: "job", State: "paused", NextAt: &soon},
	}}}
	part, err = automations.readAutomations(ctx, req)
	if got := oneState(t, part, err); got != "info:1 on" {
		t.Errorf("automations = %q", got)
	}
	if len(part.Next) != 2 || part.Next[0].Kind != "schedule" || part.Next[1].Kind != "reminder" {
		t.Errorf("next = %+v", part.Next)
	}
}

func TestHomeNeedsAndFinished(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	req := appchannel.HomeRequest{OwnerID: "owner", Now: now}
	update := func(id string, unseen bool, at time.Time) appchannel.InboxItem {
		return appchannel.InboxItem{ID: id, Kind: "update", CreatedAt: at, Update: &appchannel.InboxUpdateDetail{Unseen: unseen}}
	}
	inboxStub := homeInboxStub{views: map[string]appchannel.InboxListResponse{
		"needs": {Needs: 3, Items: []appchannel.InboxItem{{ID: "a", Kind: "permission", Title: "Send?", Subtitle: "to Sam"}, {ID: "b", Kind: "automation"}, {ID: "c", Kind: "automation"}}},
		"updates": {Items: []appchannel.InboxItem{
			update("new", true, now.Add(-48*time.Hour)), update("seen-today", false, now), update("old", false, now.Add(-48*time.Hour)),
		}},
	}}
	sources := &homeSources{inbox: inboxStub, cfg: &appconfig.Config{}}

	part, err := sources.readNeeds(ctx, req)
	if got := oneState(t, part, err); got != "problem:2 to fix" {
		t.Errorf("automations to fix = %q", got)
	}
	if part.Needs.Count != 3 || part.Needs.First == nil || part.Needs.First.ID != "a" || part.Needs.First.Detail != "to Sam" {
		t.Errorf("needs = %+v", part.Needs)
	}
	part, err = sources.readFinished(ctx, req)
	if err != nil || len(part.Finished) != 1 || part.Finished[0].ID != "new" {
		t.Errorf("finished with an unseen one = %+v, %v", part.Finished, err)
	}
	inboxStub.views["updates"] = appchannel.InboxListResponse{Items: []appchannel.InboxItem{update("seen-today", false, now), update("old", false, now.Add(-48*time.Hour))}}
	part, err = sources.readFinished(ctx, req)
	if err != nil || len(part.Finished) != 1 || part.Finished[0].ID != "seen-today" {
		t.Errorf("finished once all is seen = %+v, %v", part.Finished, err)
	}
}

func TestHomeAppStates(t *testing.T) {
	ctx := t.Context()
	store, err := apps.NewStore(sqlitetest.OpenMigrated(t, apps.Schema()))
	if err != nil {
		t.Fatal(err)
	}
	sources := &homeSources{appStates: store}
	part, err := sources.readApps(ctx, appchannel.HomeRequest{})
	if err != nil || len(part.States) != 0 || len(part.Suggestions) != 1 {
		t.Fatalf("no apps = %+v, %v", part, err)
	}
	now := time.Now().UTC()
	for id, state := range map[string]string{"gmail": apps.StateConnected, "github": apps.StateSignIn} {
		if err := store.UpsertState(ctx, &apps.AppState{AppID: id, State: state, Since: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	part, err = sources.readApps(ctx, appchannel.HomeRequest{})
	if got := oneState(t, part, err); got != "problem:1 to fix" || len(part.Suggestions) != 0 {
		t.Errorf("apps = %q, suggestions %v", got, part.Suggestions)
	}
}

func TestHomeNextBriefTime(t *testing.T) {
	loc := time.FixedZone("test", 7*60*60)
	now := time.Date(2026, 12, 1, 1, 0, 0, 0, time.UTC) // 08:00 there
	for clock, want := range map[string]time.Time{
		"09:30": time.Date(2026, 12, 1, 2, 30, 0, 0, time.UTC),
		"07:00": time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	} {
		if got, ok := nextClockTime(now, loc, clock); !ok || !got.Equal(want) {
			t.Errorf("nextClockTime(%s) = %v, %v; want %v", clock, got, ok, want)
		}
	}
	if _, ok := nextClockTime(now, loc, ""); ok {
		t.Error("an unset time has a next moment")
	}
}

func TestHomeMemoryFollowsItsSetting(t *testing.T) {
	cfg := &appconfig.Config{}
	sources := &homeSources{cfg: cfg, memory: true}
	if got, _ := sources.featureAvailability("memory"); got != appchannel.HomeFeatureDisabled {
		t.Errorf("memory turned off = %q", got)
	}
	cfg.Memory.Enabled = true
	if got, _ := sources.featureAvailability("memory"); got != appchannel.HomeFeatureEnabled {
		t.Errorf("memory turned on = %q", got)
	}
}
