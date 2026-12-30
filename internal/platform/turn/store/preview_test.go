package turnstore_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

var previewBase = time.Date(2026, 12, 9, 2, 0, 0, 0, time.UTC)

func messageEvent(sessionID string, seq uint64, role, text string, at time.Time) *turn.Event {
	payload, err := json.Marshal(map[string]any{
		"content": map[string]any{"role": role, "parts": []map[string]any{{"text": text}}},
	})
	if err != nil {
		panic(err)
	}
	return &turn.Event{
		ID:            fmt.Sprintf("%s-%d", sessionID, seq),
		SessionID:     sessionID,
		Sequence:      seq,
		TurnID:        "t1",
		Author:        role,
		Kind:          turnstore.EventKindMessage,
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     at,
	}
}

func listIDs(t *testing.T, ts *turnstore.TurnStore, filter *turnstore.ListSessionsFilter) []string {
	t.Helper()
	filter.OwnerID = principal.OwnerID
	page, err := ts.ListOwnerSessions(t.Context(), filter)
	if err != nil {
		t.Fatalf("ListOwnerSessions(%+v): %v", filter, err)
	}
	ids := make([]string, len(page.Sessions))
	for i := range page.Sessions {
		ids[i] = page.Sessions[i].ID
	}
	return ids
}

func openListStore(t *testing.T, sessions []turn.Session) *turnstore.TurnStore {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	ts := turnstore.NewTurnStore(db)
	for i := range sessions {
		if err := ts.CreateSession(t.Context(), &sessions[i]); err != nil {
			t.Fatalf("CreateSession(%s): %v", sessions[i].ID, err)
		}
	}
	return ts
}

func ownerSession(id, origin, title string, minute int) turn.Session {
	at := previewBase.Add(time.Duration(minute) * time.Minute)
	return turn.Session{ID: id, OwnerID: principal.OwnerID, AgentID: "main", Origin: origin, Title: title, CreatedAt: at, UpdatedAt: at}
}

func TestListOwnerSessionsViews(t *testing.T) {
	ts := openListStore(t, []turn.Session{
		ownerSession("main/app/a", "app", "App", 1),
		ownerSession("main/terminal/t", "terminal", "Terminal", 2),
		ownerSession("main/telegram:bot/chat:1", "telegram:bot", "Telegram", 3),
		ownerSession("main/discord:home/dm:1", "discord", "Discord", 4),
		ownerSession("proactive:watch:1", "proactive", "Proactive", 5),
		ownerSession("smarthome:escalate:1", "internal", "Home event", 6),
		ownerSession("ambient:escalate:1", "internal", "Ambient", 7),
		ownerSession("cron:job", "schedule", "Schedule", 8),
		ownerSession("child/c1", "child", "Worker", 9),
	})

	for _, tc := range []struct {
		name   string
		filter turnstore.ListSessionsFilter
		want   []string
	}{
		{"default", turnstore.ListSessionsFilter{}, []string{"main/discord:home/dm:1", "main/telegram:bot/chat:1", "main/terminal/t", "main/app/a"}},
		{"interactive", turnstore.ListSessionsFilter{View: "interactive"}, []string{"main/terminal/t", "main/app/a"}},
		{"channels", turnstore.ListSessionsFilter{View: "channels"}, []string{"main/discord:home/dm:1", "main/telegram:bot/chat:1"}},
		{"one channel", turnstore.ListSessionsFilter{View: "channels", Origin: "telegram"}, []string{"main/telegram:bot/chat:1"}},
		{"one source", turnstore.ListSessionsFilter{View: "telegram"}, []string{"main/telegram:bot/chat:1"}},
		{"background", turnstore.ListSessionsFilter{View: "background"}, []string{"child/c1", "cron:job", "ambient:escalate:1", "smarthome:escalate:1", "proactive:watch:1"}},
		{"only ids", turnstore.ListSessionsFilter{OnlyIDs: []string{"main/app/a", "cron:job"}}, []string{"main/app/a"}},
		{"no ids", turnstore.ListSessionsFilter{OnlyIDs: []string{}}, []string{}},
	} {
		if got := listIDs(t, ts, &tc.filter); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestListOwnerSessionsSearch(t *testing.T) {
	visitor := turn.Session{ID: "main/telegram:bot/chat:9", OwnerID: "telegram:9", AgentID: "main", Origin: "telegram:bot", Title: "lights visitor", CreatedAt: previewBase, UpdatedAt: previewBase}
	ts := openListStore(t, []turn.Session{
		ownerSession("main/app/title", "app", "Kitchen lights", 1),
		ownerSession("main/app/said", "app", "Evening", 2),
		ownerSession("main/app/percent", "app", "50% off_now \\ later", 3),
		ownerSession("main/app/plain", "app", "50 offXnow later", 4),
		visitor,
	})
	ctx := t.Context()
	at := previewBase.Add(time.Hour)
	if err := ts.AppendEvent(ctx, messageEvent("main/app/said", 1, "user", "Turn the  LIGHTS\noff, key sk-ant-abcdefghijklmnopqrstuvwxyz0123456789", at)); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"lights", []string{"main/app/said", "main/app/title"}},
		{"lights off", []string{"main/app/said"}},
		{"50%", []string{"main/app/percent"}},
		{"off_", []string{"main/app/percent"}},
		{`\ la`, []string{"main/app/percent"}},
		{"abcdefghijklmnop", []string{}},
	} {
		if got := listIDs(t, ts, &turnstore.ListSessionsFilter{Query: tc.query}); !slices.Equal(got, tc.want) {
			t.Errorf("q=%q: got %v, want %v", tc.query, got, tc.want)
		}
	}
	if _, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{OwnerID: principal.OwnerID, Query: " a "}); err == nil {
		t.Error("a query of one character was accepted")
	}
	found, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{OwnerID: principal.OwnerID, Query: "lights off"})
	if err != nil || len(found.Sessions) != 1 {
		t.Fatalf("ListOwnerSessions = %+v, %v", found, err)
	}
	if got := found.Sessions[0].Preview; !strings.HasPrefix(got, "Turn the LIGHTS off, key ") || strings.Contains(got, "abcdefghijklmnop") {
		t.Errorf("preview = %q", got)
	}
}

func TestListOwnerSessionsSortAndCursor(t *testing.T) {
	ts := openListStore(t, []turn.Session{
		ownerSession("main/app/old", "app", "Old", 1),
		ownerSession("main/app/new", "app", "New", 2),
	})
	ctx := t.Context()
	if err := ts.AppendEvent(ctx, messageEvent("main/app/old", 1, "model", "Done.", previewBase.Add(time.Hour))); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}

	if got := listIDs(t, ts, &turnstore.ListSessionsFilter{}); !slices.Equal(got, []string{"main/app/old", "main/app/new"}) {
		t.Errorf("by activity = %v", got)
	}
	if got := listIDs(t, ts, &turnstore.ListSessionsFilter{Sort: "created"}); !slices.Equal(got, []string{"main/app/new", "main/app/old"}) {
		t.Errorf("by creation = %v", got)
	}

	first, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{OwnerID: principal.OwnerID, Sort: "created", Limit: 1})
	if err != nil || !first.HasMore {
		t.Fatalf("first page: %+v %v", first, err)
	}
	if got := listIDs(t, ts, &turnstore.ListSessionsFilter{Sort: "created", Limit: 1, Cursor: first.NextCursor}); !slices.Equal(got, []string{"main/app/old"}) {
		t.Errorf("second page = %v", got)
	}
	_, err = ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{OwnerID: principal.OwnerID, Cursor: first.NextCursor})
	if err == nil {
		t.Error("a cursor of the creation order was accepted for the activity order")
	}
}

func TestSessionPreviewIgnoresWhatWasNotSaid(t *testing.T) {
	ts := openListStore(t, []turn.Session{ownerSession("main/app/a", "app", "", 1)})
	ctx := t.Context()
	for i, payload := range []string{
		`{"content":{"role":"model","parts":[{"text":"secretthought","thought":true}]}}`,
		`{"content":{"role":"model","parts":[{"text":"halfanswer"}]},"partial":true}`,
		`{"content":{"role":"user","parts":[{"text":"wakeupnote"}]},"wakeup":{"kind":"x"}}`,
		`{"content":{"role":"tool","parts":[{"text":"toolresult"}]}}`,
	} {
		ev := messageEvent("main/app/a", uint64(i+1), "user", "x", previewBase.Add(time.Hour))
		ev.Payload = json.RawMessage(payload)
		if err := ts.AppendEvent(ctx, ev); err != nil {
			t.Fatalf("AppendEvent: %v", err)
		}
	}
	for _, query := range []string{"secretthought", "halfanswer", "wakeupnote", "toolresult"} {
		if got := listIDs(t, ts, &turnstore.ListSessionsFilter{Query: query}); len(got) != 0 {
			t.Errorf("q=%q found %v", query, got)
		}
	}
}

func TestBackfillSessionPreviews(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	ts := turnstore.NewTurnStore(db)
	sess := ownerSession("main/app/a", "app", "", 1)
	if err := ts.CreateSession(ctx, &sess); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := ts.AppendEvent(ctx, messageEvent("main/app/a", 1, "user", "about the garden", previewBase.Add(time.Hour))); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE session SET preview = '', updated_at = ?`, sqlite.FormatTime(previewBase)); err != nil {
		t.Fatalf("reset: %v", err)
	}

	for i, want := range []int{1, 0} {
		filled, err := turnstore.BackfillSessionPreviews(ctx, db)
		if err != nil || filled != want {
			t.Fatalf("run %d: filled %d %v, want %d", i, filled, err, want)
		}
	}
	page, err := ts.ListOwnerSessions(ctx, &turnstore.ListSessionsFilter{OwnerID: principal.OwnerID, Query: "garden"})
	if err != nil || len(page.Sessions) != 1 {
		t.Fatalf("search after backfill: %+v %v", page, err)
	}
	if got := page.Sessions[0].UpdatedAt; !got.Equal(previewBase.Add(time.Hour)) {
		t.Errorf("updated_at = %v, want the time of the last message", got)
	}
}

func TestSearchAcrossTenThousandSessions(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	filler := strings.Repeat("ordinary words about nothing in particular ", 10)
	if _, err := db.ExecContext(ctx, `
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10000)
		INSERT INTO session (id, owner_id, agent_id, origin, title, preview, created_at, updated_at)
		SELECT 'main/app/' || i, ?, 'main', 'app', 'Chat ' || i, ? || CASE WHEN i = 17 THEN 'needle' ELSE '' END,
		       '2026-12-09T02:00:00Z', '2026-12-09T02:00:00Z' FROM n`, principal.OwnerID, filler); err != nil {
		t.Fatalf("seed: %v", err)
	}
	ts := turnstore.NewTurnStore(db)
	start := time.Now()
	got := listIDs(t, ts, &turnstore.ListSessionsFilter{Query: "needle"})
	elapsed := time.Since(start)
	if !slices.Equal(got, []string{"main/app/17"}) {
		t.Fatalf("got %v", got)
	}
	// The race detector slows the pure-Go SQLite engine about tenfold, on shared
	// CI runners more than that: there the bound only catches a runaway query.
	limit := 100 * time.Millisecond
	if raceEnabled {
		limit = 10 * time.Second
	}
	if elapsed > limit {
		t.Errorf("search took %v, want at most %v", elapsed, limit)
	}
}

func TestSaidMessageKeepsOnlyWhatWasSaid(t *testing.T) {
	attached := "[attached file: notes (old).pdf (application/pdf, 12 bytes) artifact_id=art1]\n\n--- extracted_content ---\nTHE FILE BODY\n--- end_extracted_content ---"
	parts := []map[string]any{
		{"text": "look at this"},
		{"text": turn.RenderUntrustedInput(turn.PartSourceAttachment, attached)},
		{"text": turn.RenderUntrustedVoiceTranscript("", json.RawMessage(`{"artifact_id":"art2","duration_ms":900}`), "water the plants")},
		{"text": turn.RenderUntrustedInput(turn.PartSourceInboxContext, "INTERNAL INBOX DETAIL")},
		{"text": turn.RenderUntrustedRecall(&turn.UntrustedRecall{Summary: "OLD SESSION"})},
		{"fileData": map[string]any{"fileUri": "artifact://art3", "mimeType": "image/png"}},
	}
	payload, err := json.Marshal(map[string]any{"content": map[string]any{"role": "user", "parts": parts}})
	if err != nil {
		t.Fatal(err)
	}
	role, text := turnstore.SaidMessage(payload)
	want := "look at this\n\nAttached file: notes (old).pdf\n\nwater the plants\n\nAttached image"
	if role != "user" || text != want {
		t.Errorf("SaidMessage = %q, %q; want %q", role, text, want)
	}
}

func TestSaidMessageNamesFilesFromChatChannels(t *testing.T) {
	cases := map[string]struct {
		parts []string
		want  string
	}{
		"kept document":  {[]string{`[attachment "r.pdf" application/pdf 12 bytes artifact:art1]`}, "Attached file: r.pdf"},
		"slack":          {[]string{"[attachment plan v2.docx (application/msword, 9 bytes, ref=art2)]"}, "Attached file: plan v2.docx"},
		"no name":        {[]string{"[attachment]", "[attachment]"}, "Attached file"},
		"bare file name": {[]string{"holiday.zip"}, "Attached file"},
		"named and not":  {[]string{`[attachment "r.pdf" application/pdf 12 bytes artifact:art1]`, "extracted words"}, "Attached file: r.pdf"},
	}
	for name, tc := range cases {
		parts := make([]map[string]any, 0, len(tc.parts))
		for _, part := range tc.parts {
			parts = append(parts, map[string]any{"text": turn.RenderUntrustedInput(turn.PartSourceAttachment, part)})
		}
		payload, err := json.Marshal(map[string]any{"content": map[string]any{"role": "user", "parts": parts}})
		if err != nil {
			t.Fatal(err)
		}
		if _, text := turnstore.SaidMessage(payload); text != tc.want {
			t.Errorf("%s: SaidMessage = %q, want %q", name, text, tc.want)
		}
	}
}

func TestSaidMessageSkipsStopHookFeedback(t *testing.T) {
	event := llm.NewEvent("inv")
	event.ID = turn.StopFeedbackEventPrefix + "1"
	event.Author = "user"
	event.Content = llm.NewContentFromText("tests still fail", llm.RoleUser)
	stored, err := turnstore.RuntimeEventFromLLM("main/app/1", "turn", event)
	if err != nil {
		t.Fatal(err)
	}
	if role, text := turnstore.SaidMessage(stored.Payload); text != "" {
		t.Errorf("SaidMessage = %q, %q; want nothing", role, text)
	}
}

func TestOwnerHasChatsBeforeTheirPreviewIsFilled(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, turnstore.Schema())
	if _, err := db.ExecContext(ctx, `
		INSERT INTO session (id, owner_id, agent_id, origin, title, preview, created_at, updated_at)
		VALUES ('main/app/1', ?, 'main', 'app', '', '', '2026-12-09T02:00:00Z', '2026-12-09T02:00:00Z')`, principal.OwnerID); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	has, err := turnstore.OwnerHasChats(ctx, db, principal.OwnerID)
	if err != nil || has {
		t.Fatalf("empty chat: has = %t, %v", has, err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO runtime_event (id, session_id, sequence, turn_id, invocation_id, branch, author, kind, schema_version, payload_json, created_at)
		VALUES ('e1', 'main/app/1', 1, '', '', '', 'user', ?, 1, '{}', '2026-12-09T02:00:00Z')`, turnstore.EventKindMessage); err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if has, err = turnstore.OwnerHasChats(ctx, db, principal.OwnerID); err != nil || !has {
		t.Errorf("chat with a message: has = %t, %v", has, err)
	}
}
