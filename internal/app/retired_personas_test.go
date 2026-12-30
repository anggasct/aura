package app

import (
	"bytes"
	"database/sql"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/httpchat"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

// seedFormerTeam stores one reference of each kind that an installation of the
// release with engineer, reviewer and researcher could hold.
func seedFormerTeam(t *testing.T, db *sql.DB) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	exec(`INSERT INTO api_key (id, key_sha256, persona_id, class, label, created_at) VALUES ('abcdefghijkl', ?, 'engineer', 'owner', 'ci', ?)`, strings.Repeat("a", 64), now)
	exec(`INSERT INTO goal (id, owner_id, agent_id, title, intent, status, budget_micros, created_at, updated_at) VALUES ('g1', 'owner', 'researcher', 'watch', 'watch prices', 'active', 1, ?, ?)`, now, now)
	exec(`INSERT INTO project (id, owner_id, slug, name, default_persona_id, created_at, updated_at) VALUES ('p1', 'owner', 'site', 'Site', 'engineer', ?, ?)`, now, now)
	exec(`INSERT INTO workflow_definition (id, version, goal, source, spec_json, spec_sha256, created_at) VALUES ('w1', 1, 'review', 'defined', '{"steps":[{"executor":{"agent_id":"reviewer"}}]}', 'x', ?)`, now)
	turns := turnstore.NewTurnStore(db)
	for id, origin := range map[string]string{"owner/app/chat-1": "app", "owner/discord:42": "discord"} {
		if err := turns.CreateSession(t.Context(), &turn.Session{ID: id, OwnerID: "owner", AgentID: "engineer", Origin: origin}); err != nil {
			t.Fatalf("create session %s: %v", id, err)
		}
	}
	exec(`UPDATE session SET approval_mode = 'auto_safe', sandbox_mode = 'none', sandbox_expires_at = ? WHERE id = 'owner/app/chat-1'`, now)
}

func TestRetiredPersonasInAStoredDatabase(t *testing.T) {
	db := openFullMigratedDB(t)
	seedFormerTeam(t, db)
	cfg := appconfig.Config{}
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	reconcileRetiredPersonas(t.Context(), db, registry, logger)

	for _, place := range []string{"api_key", "goal", "project", "chat", "workflow_definition"} {
		if got := strings.Count(logs.String(), "place="+place+" "); got != 1 {
			t.Errorf("warnings for %s = %d, want 1\n%s", place, got, logs.String())
		}
	}
	one := func(query string) (out string) {
		t.Helper()
		if err := db.QueryRowContext(t.Context(), query).Scan(&out); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return out
	}
	if got := one(`SELECT default_persona_id FROM project WHERE id = 'p1'`); got != "" {
		t.Errorf("project default persona = %q, want none", got)
	}
	if got := one(`SELECT agent_id FROM session WHERE id = 'owner/app/chat-1'`); got != auraagent.DefaultID {
		t.Errorf("app chat persona = %q, want main", got)
	}
	if got := one(`SELECT COALESCE(approval_mode, '') || COALESCE(approval_expires_at, '') || COALESCE(sandbox_mode, '') || COALESCE(sandbox_expires_at, '') FROM session WHERE id = 'owner/app/chat-1'`); got != "" {
		t.Errorf("modes of the moved chat = %q, want the defaults", got)
	}
	if got := one(`SELECT agent_id FROM session WHERE id = 'owner/discord:42'`); got != "engineer" {
		t.Errorf("channel session persona = %q, a switched off binding must not reach Aura", got)
	}
	if got := one(`SELECT payload_json FROM runtime_event WHERE session_id = 'owner/app/chat-1'`); !strings.Contains(got, "Engineer is no longer a separate assistant") {
		t.Errorf("chat notice = %s", got)
	}
	// Refused when used, never moved to Aura.
	if got := one(`SELECT agent_id FROM goal WHERE id = 'g1'`); got != "researcher" {
		t.Errorf("goal persona = %q, want it untouched", got)
	}
	gone := "researcher"
	if _, err := registry.Resolve(nil, &gone); err == nil {
		t.Errorf("a retired persona still resolves")
	}
	keys := &apiKeyDirectory{keys: principal.NewAPIKeyStore(db), registry: registry}
	key, found, err := keys.GetByID(t.Context(), "abcdefghijkl")
	if err != nil || !found {
		t.Fatalf("GetByID = %v, %v", found, err)
	}
	if !key.PersonaMissing || key.PersonaID != "engineer" {
		t.Errorf("key = %+v, want it refused and still bound to engineer", httpchat.Key{PersonaID: key.PersonaID, PersonaMissing: key.PersonaMissing})
	}

	reconcileRetiredPersonas(t.Context(), db, registry, logger)
	if got := one(`SELECT COUNT(*) FROM runtime_event WHERE session_id = 'owner/app/chat-1'`); got != "1" {
		t.Errorf("events after a second start = %s, want the one notice", got)
	}
}

func TestAnAdoptedPersonaKeepsItsStoredReferences(t *testing.T) {
	db := openFullMigratedDB(t)
	seedFormerTeam(t, db)
	cfg := appconfig.Config{}
	cfg.Agents = &auraagent.Config{Definitions: []auraagent.Persona{{ID: "engineer", Description: "My engineer"}}}
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	var logs bytes.Buffer
	reconcileRetiredPersonas(t.Context(), db, registry, slog.New(slog.NewTextHandler(&logs, nil)))
	if strings.Contains(logs.String(), "agent_id=engineer") {
		t.Errorf("an own persona was reported as missing:\n%s", logs.String())
	}
	keys := &apiKeyDirectory{keys: principal.NewAPIKeyStore(db), registry: registry}
	if key, _, err := keys.GetByID(t.Context(), "abcdefghijkl"); err != nil || key.PersonaMissing {
		t.Errorf("key of an own persona: missing = %v, err = %v", key.PersonaMissing, err)
	}
}

func TestRetiredPersonasInTheConfigFile(t *testing.T) {
	cfg := appconfig.Config{}
	cfg.Agents = &auraagent.Config{Definitions: []auraagent.Persona{{ID: "lead", Name: "Lead", Description: "Leads", Instructions: "Lead the work.", DelegatesTo: []string{"reviewer"}}}}
	cfg.Bindings = auraagent.Bindings{{Persona: "engineer", Channel: auraagent.BindingChannelDiscord, Account: "a", ChannelID: "1"}}
	cfg.Channels.Slack.Persona = "reviewer"
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	var places []string
	for _, ref := range retiredConfigRefs(&cfg, registry) {
		places = append(places, ref.place+"="+ref.id)
	}
	want := []string{"agents.definitions[0].delegates_to=reviewer", "bindings[0].persona=engineer", "channels.slack.persona=reviewer"}
	if !slices.Equal(places, want) {
		t.Fatalf("places = %v, want %v", places, want)
	}
	if got := cfg.Agents.Definitions[0].DelegatesTo; !slices.Equal(got, []string{"reviewer"}) {
		t.Fatalf("the config was rewritten: %v", got)
	}
}

func TestANewInstallationListsMainAndGeneral(t *testing.T) {
	cfg := appconfig.Default()
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	var listed []string
	for _, persona := range (&appPersonaLookup{registry: registry}).ListPersonas() {
		listed = append(listed, persona.ID)
	}
	slices.Sort(listed)
	if want := []string{auraagent.GeneralID, auraagent.DefaultID}; !slices.Equal(listed, want) {
		t.Fatalf("personas = %v, want %v", listed, want)
	}
}

func TestGeneralIsNotAChatPartnerOrAKeyOwner(t *testing.T) {
	cfg := appconfig.Default()
	registry, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	lookup := &appPersonaLookup{registry: registry}
	if lookup.HasAgent(auraagent.GeneralID) || !lookup.HasAgent(auraagent.DefaultID) {
		t.Error("app chats must accept main and refuse General")
	}
	if _, err := auraagent.ResolveChatPersona(t.Context(), registry, nil, "", auraagent.GeneralID); err == nil {
		t.Error("terminal chat accepted General")
	}
	preferred, err := registry.Resolve(nil, nil)
	if err != nil || preferred.ID == auraagent.GeneralID {
		t.Errorf("routing without a preference picked %q, err = %v", preferred.ID, err)
	}
}

func TestProactiveWorkNeverRunsAsTheWorkerOrADroppedPersona(t *testing.T) {
	disabled := new(bool)
	for name, test := range map[string]struct {
		definitions []auraagent.Persona
		want        string
	}{
		"General switched off": {[]auraagent.Persona{{ID: auraagent.GeneralID, Enabled: disabled}}, auraagent.DefaultID},
		"dropped built-in":     {[]auraagent.Persona{{ID: "researcher", Enabled: disabled}}, auraagent.DefaultID},
		"own persona":          {[]auraagent.Persona{{ID: "writer", Description: "Writes"}}, "writer"},
		"adopted built-in":     {[]auraagent.Persona{{ID: "researcher", Description: "Mine"}}, "researcher"},
	} {
		cfg := appconfig.Config{Agents: &auraagent.Config{Definitions: test.definitions}}
		if got := defaultProactiveAgentID(&cfg); got != test.want {
			t.Errorf("%s: proactive persona = %q, want %q", name, got, test.want)
		}
	}
}
