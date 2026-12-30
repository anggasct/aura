package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type homeBody struct {
	OwnerName string `json:"owner_name"`
	Needs     *struct {
		Count int `json:"count"`
	} `json:"needs"`
	Finished    []appchannel.HomeFinished   `json:"finished"`
	Next        []appchannel.HomeNext       `json:"next"`
	Features    []appchannel.HomeFeature    `json:"features"`
	Suggestions []appchannel.HomeSuggestion `json:"suggestions"`
	HasChats    bool                        `json:"has_chats"`
	AsOf        time.Time                   `json:"as_of"`
	Unavailable []string                    `json:"unavailable"`
}

func (r *testRig) call(t *testing.T, method, path, credential, body string) (status int, header http.Header, raw []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, r.server.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, raw
}

func (r *testRig) home(t *testing.T, credential string) homeBody {
	t.Helper()
	status, _, raw := r.call(t, http.MethodGet, "/v1/app/home", credential, "")
	if status != http.StatusOK {
		t.Fatalf("home = %d %s", status, raw)
	}
	var body homeBody
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func staticHome(name string, part appchannel.HomePart) appchannel.HomeAdapter {
	return appchannel.HomeAdapter{Name: name, Read: func(context.Context, appchannel.HomeRequest) (appchannel.HomePart, error) {
		return part, nil
	}}
}

func homeFixture() []appchannel.HomeAdapter {
	now := time.Now().UTC()
	return []appchannel.HomeAdapter{
		staticHome("features", appchannel.HomePart{
			OwnerName: "Sam",
			Features: []appchannel.HomeFeature{
				{ID: "team", Availability: appchannel.HomeFeatureEnabled, SettingsPath: "/settings/personas"},
				{ID: "meetings", Availability: appchannel.HomeFeatureDisabled, SettingsPath: "/settings/voice_media"},
			},
		}),
		staticHome("needs", appchannel.HomePart{Needs: &appchannel.HomeNeeds{Count: 2}}),
		staticHome("later", appchannel.HomePart{Next: []appchannel.HomeNext{
			{ID: "d", NextAt: now.Add(4 * time.Hour)}, {ID: "b", NextAt: now.Add(2 * time.Hour)},
		}}),
		staticHome("sooner", appchannel.HomePart{Next: []appchannel.HomeNext{
			{ID: "c", NextAt: now.Add(3 * time.Hour)}, {ID: "a", NextAt: now.Add(time.Hour)},
		}}),
		staticHome("number", appchannel.HomePart{States: []appchannel.HomeFeatureState{
			{ID: "team", State: "1 working", Tone: appchannel.HomeToneRunning},
			{ID: "meetings", State: "3", Tone: appchannel.HomeToneInfo},
		}}),
		staticHome("problem", appchannel.HomePart{States: []appchannel.HomeFeatureState{
			{ID: "team", State: "Needs you", Tone: appchannel.HomeToneProblem},
		}}),
		staticHome("tips", appchannel.HomePart{Suggestions: []string{
			appchannel.HomeSuggestionConnectApp, appchannel.HomeSuggestionPairPhone,
			appchannel.HomeSuggestionMorningBrief, appchannel.HomeSuggestionProjectFolder,
		}}),
	}
}

func suggestionIDs(body *homeBody) []string {
	ids := make([]string, 0, len(body.Suggestions))
	for _, suggestion := range body.Suggestions {
		ids = append(ids, suggestion.ID)
	}
	return ids
}

func TestHomeDoesNotWaitForASlowOrBrokenSource(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	adapters := append(homeFixture(),
		appchannel.HomeAdapter{Name: "hangs", Read: func(context.Context, appchannel.HomeRequest) (appchannel.HomePart, error) {
			<-release
			return appchannel.HomePart{}, nil
		}},
		appchannel.HomeAdapter{Name: "breaks", Read: func(context.Context, appchannel.HomeRequest) (appchannel.HomePart, error) {
			return appchannel.HomePart{OwnerName: "never shown"}, errors.New("broken")
		}},
	)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) { opts.HomeAdapters = adapters })
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	started := time.Now()
	body := rig.home(t, credential)
	if elapsed := time.Since(started); elapsed > 700*time.Millisecond {
		t.Errorf("home took %s, want under 700ms", elapsed)
	}
	if !slices.Equal(body.Unavailable, []string{"hangs", "breaks"}) {
		t.Errorf("unavailable = %v", body.Unavailable)
	}
	if body.OwnerName != "Sam" || len(body.Features) != 2 {
		t.Errorf("other parts are missing: %+v", body)
	}
	if body.Needs != nil {
		t.Error("needs shown to a device without approvals")
	}
	for _, feature := range body.Features {
		if feature.SettingsPath != "" {
			t.Errorf("settings path shown to a device without config_admin: %+v", feature)
		}
	}
}

func TestHomeMergesSourcesAndKeepsDismissalsAway(t *testing.T) {
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) { opts.HomeAdapters = homeFixture() })
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals, appdevice.CapabilityConfigAdmin})

	body := rig.home(t, credential)
	if body.AsOf.IsZero() {
		t.Error("as_of is missing")
	}
	if body.Needs == nil || body.Needs.Count != 2 {
		t.Errorf("needs = %+v", body.Needs)
	}
	var next []string
	for _, item := range body.Next {
		next = append(next, item.ID)
	}
	if !slices.Equal(next, []string{"a", "b", "c"}) {
		t.Errorf("next = %v, want the three soonest", next)
	}
	if body.Features[0].State != "Needs you" || body.Features[0].Tone != appchannel.HomeToneProblem {
		t.Errorf("team = %+v, want the problem", body.Features[0])
	}
	if body.Features[1].State != "" {
		t.Errorf("a feature that is off has a state: %+v", body.Features[1])
	}
	if body.Features[1].SettingsPath != "/settings/voice_media" {
		t.Errorf("settings path = %q", body.Features[1].SettingsPath)
	}
	// The paired device is a phone, so it is not asked to pair a phone.
	want := []string{appchannel.HomeSuggestionProjectFolder, appchannel.HomeSuggestionMorningBrief, appchannel.HomeSuggestionConnectApp}
	if got := suggestionIDs(&body); !slices.Equal(got, want) {
		t.Errorf("suggestions = %v, want %v", got, want)
	}

	if status, _, raw := rig.call(t, http.MethodPost, "/v1/app/home/dismiss", credential, `{"suggestion":"nonsense"}`); status != http.StatusBadRequest {
		t.Errorf("unknown suggestion = %d %s", status, raw)
	}
	for range 2 {
		if status, _, raw := rig.call(t, http.MethodPost, "/v1/app/home/dismiss", credential, `{"suggestion":"morning_brief"}`); status != http.StatusNoContent {
			t.Fatalf("dismiss = %d %s", status, raw)
		}
	}
	after := rig.home(t, credential)
	if got := suggestionIDs(&after); slices.Contains(got, appchannel.HomeSuggestionMorningBrief) {
		t.Errorf("dismissed suggestion is back: %v", got)
	}
}

type stubExporter struct{ owner, session string }

func (s *stubExporter) ExportSession(_ context.Context, ownerID, sessionID string) (appchannel.SessionExport, error) {
	s.owner, s.session = ownerID, sessionID
	return appchannel.SessionExport{SessionID: sessionID, Title: "Trip", Markdown: "# Trip\n", HasPrivateWork: true}, nil
}

func TestSessionTranscriptIsNeverCached(t *testing.T) {
	exporter := &stubExporter{}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) { opts.SessionExporter = exporter })
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	status, header, raw := rig.call(t, http.MethodGet, "/v1/app/sessions/main/app/abc/transcript?format=markdown", credential, "")
	if status != http.StatusOK {
		t.Fatalf("transcript = %d %s", status, raw)
	}
	if header.Get("Cache-Control") != "no-store" || header.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers = %v", header)
	}
	if exporter.session != "main/app/abc" || exporter.owner == "" {
		t.Errorf("exporter got owner %q session %q", exporter.owner, exporter.session)
	}
	if !bytes.Contains(raw, []byte(`"has_private_work":true`)) {
		t.Errorf("body = %s", raw)
	}
	if status, _, _ := rig.call(t, http.MethodGet, "/v1/app/sessions/main/app/abc/transcript?format=pdf", credential, ""); status != http.StatusBadRequest {
		t.Errorf("pdf = %d, want 400", status)
	}
}

func TestSessionListFiltersByRunningAndOrigin(t *testing.T) {
	rig := newTestRig(t)
	_, credential, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sessions := &testSessionStore{db: rig.db, ss: turnstore.NewSessionService(rig.db)}
	for i, session := range []struct{ id, origin string }{
		{"main/app/idle", "app"},
		{"main/app/busy", "app"},
		{"main/telegram:bot/chat:1", "telegram:bot"},
		{"proactive:morning", "proactive"},
	} {
		at := now.Add(time.Duration(i) * time.Minute)
		if err := sessions.Create(t.Context(), &turn.Session{
			ID: session.id, OwnerID: principal.OwnerID, AgentID: "main", Origin: session.origin, CreatedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatalf("create %s: %v", session.id, err)
		}
	}
	list := func(query string) []string {
		t.Helper()
		status, _, raw := rig.call(t, http.MethodGet, "/v1/app/sessions"+query, credential, "")
		if status != http.StatusOK {
			t.Fatalf("list %q = %d %s", query, status, raw)
		}
		var body struct {
			Sessions []struct {
				ID string `json:"id"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, session := range body.Sessions {
			ids = append(ids, session.ID)
		}
		slices.Sort(ids)
		return ids
	}
	check := func(query string, want ...string) {
		t.Helper()
		if got := list(query); !slices.Equal(got, append([]string{}, want...)) {
			t.Errorf("list %q = %v, want %v", query, got, want)
		}
	}
	check("?running=true")
	rig.turns.mu.Lock()
	rig.turns.active = map[string]bool{"main/app/busy": true}
	rig.turns.mu.Unlock()
	check("?running=true", "main/app/busy")
	check("", "main/app/busy", "main/app/idle", "main/telegram:bot/chat:1")
	check("?origins=interactive", "main/app/busy", "main/app/idle")
	check("?origins=channels", "main/telegram:bot/chat:1")
	check("?origins=background", "proactive:morning")
}
