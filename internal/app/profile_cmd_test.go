package app

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func writeProfileCLIConfig(t *testing.T) string {
	t.Helper()
	dataRoot := t.TempDir()
	path := dataRoot + "/config.yaml"
	content := `version: 1
storage:
  path: ` + dataRoot + `
tools:
  workspace: ` + t.TempDir() + `
skills:
  roots: [` + dataRoot + `]
context:
  recent_complete_turns: 5
profile: {}
children:
  recovery: interrupt
`
	if err := writeFileForTest(path, content); err != nil {
		t.Fatal(err)
	}
	seedConfiguredStorage(t, path)
	return path
}

func writeFileForTest(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}

func runProfileCommand(t *testing.T, cfg string, args ...string) (string, error) {
	t.Helper()
	restoreDefaultLogger(t)
	cmd := operationGroupCommand(&GlobalFlags{ConfigPath: cfg}, "profile")
	out := &bytes.Buffer{}
	errOut := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(errOut)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func TestProfileCLIListEmpty(t *testing.T) {
	out, err := runProfileCommand(t, writeProfileCLIConfig(t), "list")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 1 || !strings.HasPrefix(lines[0], "ID\t") {
		t.Errorf("out = %q, want only the table header", out)
	}
}

func TestProfileCLISetShowAcceptRejectDelete(t *testing.T) {
	cfg := writeProfileCLIConfig(t)
	out, err := runProfileCommand(t, cfg, "set", "--category", "communication", "--key", "backend", "--value", "Go")
	if err != nil {
		t.Fatalf("set: %v (%s)", err, out)
	}
	id := strings.TrimPrefix(strings.TrimSpace(out), "set: ")
	if id == "" || !strings.HasPrefix(id, "pf-") {
		t.Fatalf("set out = %q", out)
	}
	out, err = runProfileCommand(t, cfg, "show", id)
	if err != nil {
		t.Fatalf("show: %v", err)
	}
	for _, want := range []string{"category: communication", "key: backend", "value: Go", "origin: owner", "verified: true"} {
		if !strings.Contains(out, want) {
			t.Errorf("show missing %q:\n%s", want, out)
		}
	}
	out, err = runProfileCommand(t, cfg, "list", "--status", "active")
	if err != nil || !strings.Contains(out, id) {
		t.Errorf("list active = %q, %v", out, err)
	}
	candidate := seedProfileCandidate(t, cfg)
	out, err = runProfileCommand(t, cfg, "show", candidate)
	if err != nil || !strings.Contains(out, "evidence:\n  - event=evt-prof-1 model=p/m prompt=v1\n") {
		t.Errorf("show of a learned fact = %q, %v, want one evidence item per line", out, err)
	}
	out, err = runProfileCommand(t, cfg, "review")
	if err != nil || !strings.Contains(out, candidate) {
		t.Errorf("review = %q, %v", out, err)
	}
	if pos := strings.Index(out, candidate); pos == -1 {
		t.Errorf("review missing candidate")
	}
	out, err = runProfileCommand(t, cfg, "accept", candidate)
	if err != nil || !strings.HasPrefix(out, "accepted: "+candidate+"\n") || !strings.Contains(out, "value: neovim") {
		t.Errorf("accept = %q, %v", out, err)
	}
	rival := seedProfileConflictingCandidate(t, cfg)
	out, err = runProfileCommand(t, cfg, "review")
	if err != nil || !strings.Contains(out, "conflict\t"+rival) || !strings.Contains(out, id) {
		t.Errorf("review conflict = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "reject", rival)
	if err != nil || strings.TrimSpace(out) != "rejected: "+rival {
		t.Errorf("reject = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "date", id, "--valid-from", "2026-01-01T00:00:00Z")
	if err != nil || !strings.Contains(out, "2026-01-01T00:00:00Z") {
		t.Errorf("date = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "query", "Go")
	if err != nil || !strings.Contains(out, id) {
		t.Errorf("positional query = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "timeline", "--category", "communication", "--key", "backend")
	if err != nil || !strings.Contains(out, id) {
		t.Errorf("timeline = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "entities")
	if err != nil {
		t.Errorf("entities = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "review", "--agent", "main")
	if err != nil {
		t.Errorf("review --agent = %q, %v", out, err)
	}
	out, err = runProfileCommand(t, cfg, "forget", id)
	if err != nil || !strings.Contains(out, "dry-run: would forget") || !strings.Contains(out, id) {
		t.Errorf("forget without --apply = %q, %v, want a preview", out, err)
	}
	if shown, err := runProfileCommand(t, cfg, "show", id); err != nil || !strings.Contains(shown, "status: active") {
		t.Errorf("the preview changed the fact: %q, %v", shown, err)
	}
	out, err = runProfileCommand(t, cfg, "forget", id, "--apply")
	if err != nil || !strings.Contains(out, "forgotten 1 fact(s)") {
		t.Errorf("forget = %q, %v", out, err)
	}
}

func seedProfileCandidate(t *testing.T, cfg string) string {
	t.Helper()
	loaded, err := appconfig.Load(cfg)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(t.Context(), loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	defer func() { _ = db.Close() }()
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-prof", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`)}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	events := turnstore.NewEventStore(db)
	if _, err := events.AppendSequenced(t.Context(), "sess-prof", &turn.Event{
		ID: "evt-prof-1", SessionID: "sess-prof", TurnID: "t1", InvocationID: "inv-1",
		Author: principal.OwnerID, Kind: "message.completed", SchemaVersion: 1,
		Payload: []byte(`{"text":"i use neovim"}`), CreatedAt: now,
	}); err != nil {
		t.Fatalf("AppendSequenced: %v", err)
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	service, err := profile.NewService(store, profile.ServiceOptions{MinConfidence: 0.99})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	fact, err := service.ProposeFact(t.Context(), principal.OwnerID, "workflow", "editor", "neovim", &profile.Evidence{
		SourceEventID: "evt-prof-1", SourceDigest: profile.ValueDigest("i use neovim"),
		Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("ProposeFact: %v", err)
	}
	return fact.ID
}

func seedProfileConflictingCandidate(t *testing.T, cfg string) string {
	t.Helper()
	loaded, err := appconfig.Load(cfg)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(t.Context(), loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	defer func() { _ = db.Close() }()
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{ID: "sess-conf", OwnerID: principal.OwnerID, CreatedAt: now, UpdatedAt: now, Metadata: []byte(`{}`)}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	events := turnstore.NewEventStore(db)
	if _, err := events.AppendSequenced(t.Context(), "sess-conf", &turn.Event{
		ID: "evt-conf-1", SessionID: "sess-conf", TurnID: "t1", InvocationID: "inv-1",
		Author: principal.OwnerID, Kind: "message.completed", SchemaVersion: 1,
		Payload: []byte(`{"text":"switching to rust"}`), CreatedAt: now,
	}); err != nil {
		t.Fatalf("AppendSequenced: %v", err)
	}
	store, err := profile.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	service, err := profile.NewService(store, profile.ServiceOptions{MinConfidence: 0.99})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	fact, err := service.ProposeFact(t.Context(), principal.OwnerID, "communication", "backend", "Rust", &profile.Evidence{
		SourceEventID: "evt-conf-1", SourceDigest: profile.ValueDigest("switching to rust"),
		Provider: "p", Model: "m", PromptVersion: "v1", ObservedAt: now,
	}, now)
	if err != nil {
		t.Fatalf("ProposeFact: %v", err)
	}
	return fact.ID
}

func TestProfileCLISetUsageErrors(t *testing.T) {
	cfg := writeProfileCLIConfig(t)
	for name, args := range map[string][]string{
		"missing category":   {"set", "--key", "k", "--value", "v"},
		"missing value":      {"set", "--category", "workflow", "--key", "k"},
		"inverted validity":  {"set", "--category", "workflow", "--key", "k", "--value", "v", "--valid-from", "2026-06-01T00:00:00Z", "--valid-until", "2026-05-01T00:00:00Z"},
		"bad valid_until":    {"set", "--category", "workflow", "--key", "k", "--value", "v", "--valid-until", "soon"},
		"bad valid_from":     {"set", "--category", "workflow", "--key", "k", "--value", "v", "--valid-from", "yesterday"},
		"bad category":       {"set", "--category", "mood", "--key", "k", "--value", "v"},
		"bad date arguments": {"date", "pf-1", "--valid-from", "2026-01-01T00:00:00Z", "--clear-valid-from"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := runProfileCommand(t, cfg, args...)
			if err == nil {
				t.Errorf("expected usage error")
			}
		})
	}
}

func TestProfileCLIShowNotFound(t *testing.T) {
	_, err := runProfileCommand(t, writeProfileCLIConfig(t), "show", "pf-missing")
	if err == nil {
		t.Errorf("expected error")
	}
}

func TestProfileCLIRequiresEnabled(t *testing.T) {
	dataRoot := t.TempDir()
	path := dataRoot + "/config.yaml"
	content := `version: 1
storage:
  path: ` + dataRoot + `
tools:
  workspace: ` + t.TempDir() + `
skills:
  roots: [` + dataRoot + `]
context:
  recent_complete_turns: 5
`
	if err := writeFileForTest(path, content); err != nil {
		t.Fatal(err)
	}
	_, err := runProfileCommand(t, path, "list")
	if err == nil || !strings.Contains(err.Error(), "profiling") {
		t.Errorf("err = %v", err)
	}
}

func TestProfileActionSinkRecordsEvents(t *testing.T) {
	t.Parallel()
	cfg := writeProfileCLIConfig(t)
	loaded, err := appconfig.Load(cfg)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	db, err := openStorage(t.Context(), loaded.Config)
	if err != nil {
		t.Fatalf("openStorage: %v", err)
	}
	defer func() { _ = db.Close() }()
	sink, err := profile.NewActionSink(turnstore.NewSessionService(db), turnstore.NewEventStore(db))
	if err != nil {
		t.Fatalf("NewActionSink: %v", err)
	}
	action := &profile.OwnerAction{OwnerID: principal.OwnerID, FactID: "pf-1", Action: "accept", Category: "workflow", Key: "editor", At: time.Now().UTC()}
	if err := sink.RecordOwnerAction(t.Context(), action); err != nil {
		t.Fatalf("RecordOwnerAction: %v", err)
	}
	if err := sink.RecordOwnerAction(t.Context(), action); err != nil {
		t.Fatalf("idempotent RecordOwnerAction: %v", err)
	}
	if err := sink.RecordOwnerAction(t.Context(), nil); err == nil {
		t.Errorf("expected nil rejection")
	}
	var count int
	if err := db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM runtime_event WHERE kind = 'profile.owner_action.v1'`,
	).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 1 {
		t.Errorf("events = %d, want 1 (idempotent)", count)
	}
}
