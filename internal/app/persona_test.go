package app

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/terminal"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/turn/store"
)

func writePersonaCLIConfig(t *testing.T, soul string) string {
	t.Helper()
	path := writeAgentsConfig(t, `storage:
  path: `+t.TempDir()+`
agents:
  definitions:
    - id: kuma
      description: Casual assistant
      soul_file: personas/kuma.md
      tools: [read_file]
`)
	if err := os.MkdirAll(filepath.Join(filepath.Dir(path), "personas"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "personas", "kuma.md"), []byte(soul), 0o600); err != nil {
		t.Fatalf("write soul: %v", err)
	}
	seedConfiguredStorage(t, path)
	return path
}

func personaRegistry(t *testing.T, configPath string) *auraagent.Registry {
	t.Helper()
	result, err := appconfig.Load(configPath)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	registry, err := buildAgentRegistry(result.Config)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	return registry
}

func TestPersonaListShowsSoulSourceAndDigest(t *testing.T) {
	gf := &GlobalFlags{ConfigPath: writePersonaCLIConfig(t, "You are Kuma.")}
	cmd := newPersonaCmd(gf)
	out := &bytes.Buffer{}
	cmd.SetOut(out)
	cmd.SetErr(out)
	cmd.SetArgs([]string{"list"})
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("persona list: %v", err)
	}
	digest := auraagent.Definition{Instructions: "You are Kuma."}
	want := regexp.MustCompile(`(?m)^kuma\s+kuma\s+personas/kuma\.md\s+` + digest.Fingerprint().SoulSHA256[:soulDigestDisplayLength] + `\s+runtime default\s*$`)
	if !want.MatchString(out.String()) {
		t.Fatalf("persona list output lacks the kuma soul row:\n%s", out)
	}
	if !regexp.MustCompile(`(?m)^ID\tNAME\tSOUL\tSOUL_SHA256\tMODEL_ROUTE$`).MatchString(out.String()) {
		t.Errorf("persona list header:\n%s", out)
	}
	for _, row := range []string{`(?m)^main\s+Aura\s+\(none\)`, `(?m)^engineer\s+Engineer\s+inline`, `(?m)^reviewer\s+Reviewer\s+inline`, `(?m)^researcher\s+Researcher\s+inline`} {
		if !regexp.MustCompile(row).MatchString(out.String()) {
			t.Errorf("persona list output lacks %s:\n%s", row, out)
		}
	}
}

func TestPersonaFingerprintFollowsSoulFile(t *testing.T) {
	t.Parallel()
	path := writePersonaCLIConfig(t, "You are Kuma.")
	before, ok := auraagent.RegistryPersonas{Registry: personaRegistry(t, path)}.Fingerprint("kuma")
	if !ok {
		t.Fatal("kuma has no fingerprint")
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "personas", "kuma.md"), []byte("You are Kuma, now formal."), 0o600); err != nil {
		t.Fatal(err)
	}
	after, _ := auraagent.RegistryPersonas{Registry: personaRegistry(t, path)}.Fingerprint("kuma")
	if after.SoulSHA256 == before.SoulSHA256 || after.ToolsSHA256 != before.ToolsSHA256 || after.AgentID != "kuma" {
		t.Fatalf("fingerprint before %+v after %+v, want only the soul digest to change", before, after)
	}
	if _, ok := (auraagent.RegistryPersonas{Registry: personaRegistry(t, path)}).Fingerprint("ghost"); ok {
		t.Fatal("unknown persona has a fingerprint")
	}
}

func TestResolveChatPersona(t *testing.T) {
	t.Parallel()
	registry := personaRegistry(t, writePersonaCLIConfig(t, "You are Kuma."))
	db := discordTestDB(t)
	sessions := turnstore.NewSessionService(db)
	now := time.Now().UTC()
	if err := sessions.Create(t.Context(), &turn.Session{ID: "term-kuma", OwnerID: "local-owner", AgentID: "kuma", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, session, requested, want string
		code                           turn.ErrorCode
	}{
		{name: "default", want: auraagent.DefaultID},
		{name: "requested", requested: "engineer", want: "engineer"},
		{name: "unknown", requested: "ghost", code: turn.ErrorCodePersonaNotFound},
		{name: "resume keeps session persona", session: "term-kuma", want: "kuma"},
		{name: "resume with same persona", session: "term-kuma", requested: "kuma", want: "kuma"},
		{name: "resume with other persona", session: "term-kuma", requested: "engineer", code: turn.ErrorCodePersonaMismatch},
		{name: "unknown session falls back", session: "term-new", requested: "engineer", want: "engineer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolveChatPersona(t.Context(), registry, sessions, tc.session, tc.requested)
			if tc.code != "" {
				if code, ok := fault.CodeOf[turn.ErrorCode](err); !ok || code != tc.code {
					t.Fatalf("error = %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("persona = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestTerminalRunsAndRecordsChosenPersona(t *testing.T) {
	t.Parallel()
	engine := &captureEngine{}
	runner, err := terminal.NewRuntimeRunner(engine, "main")
	if err != nil {
		t.Fatalf("NewRuntimeRunner: %v", err)
	}
	for range runner.Run(t.Context(), &terminal.Request{SessionID: "sess-1", PrincipalID: "local-owner", AgentID: "engineer", Parts: []terminal.Input{{Text: "hi"}}}) {
	}
	if engine.got == nil || engine.got.AgentID != "engineer" {
		t.Fatalf("terminal turn = %+v, want request persona engineer", engine.got)
	}

	db := discordTestDB(t)
	svc := turnstore.NewSessionService(db)
	sessions, err := terminal.NewTurnSessions(svc, "engineer")
	if err != nil {
		t.Fatalf("NewTurnSessions: %v", err)
	}
	created, err := sessions.Create(t.Context(), "local-owner", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	stored, err := svc.Get(t.Context(), created.ID)
	if err != nil || stored.AgentID != "engineer" {
		t.Fatalf("stored session persona = %q, %v; want engineer", stored.AgentID, err)
	}
	if created.AgentID != "engineer" {
		t.Fatalf("created session persona = %q, want engineer", created.AgentID)
	}
}

func TestChatRejectsUnknownPersona(t *testing.T) {
	restoreDefaultLogger(t)
	t.Setenv("AURA_TEST_MODEL_KEY", "test-key")
	path := writePersonaCLIConfig(t, "You are Kuma.")
	result, err := appconfig.Load(path)
	if err != nil {
		t.Fatalf("appconfig.Load: %v", err)
	}
	opts := chatCompositionOptions(&result, io.Discard)
	opts.Chat.Persona = "ghost"
	_, err = Build(t.Context(), opts)
	if !fault.HasCode(err, turn.ErrorCodePersonaNotFound) {
		t.Fatalf("chat --persona ghost error = %v, want persona_not_found", err)
	}
}

func TestUnifiedPersonaConfigLifecycleAndDisabledEnforcement(t *testing.T) {
	t.Parallel()
	path := writeAgentsConfig(t, `storage:
  path: `+t.TempDir()+`
agents:
  definitions:
    - id: engineer
      name: Staff Engineer
      show_in_chat: true
    - id: reviewer
      enabled: false
    - id: writer
      name: Writer & Editor
      description: Drafts and polishes prose
      soul: Write clearly and concisely.
      model_route: ""
      audience: owner
      enabled: true
      show_in_chat: true
      limits:
        budget_tokens: 24000
`)
	registry := personaRegistry(t, path)
	lookup := &appPersonaLookup{registry: registry}

	if !lookup.HasAgent("engineer") || !lookup.HasAgent("writer") {
		t.Fatal("expected enabled engineer and custom writer to be available")
	}
	if lookup.HasAgent("reviewer") {
		t.Fatal("disabled reviewer must not pass HasAgent")
	}

	listed := lookup.ListPersonas()
	byID := make(map[string]int, len(listed))
	for i := range listed {
		byID[listed[i].ID] = i
	}
	eng := listed[byID["engineer"]]
	if !eng.IsBuiltin || !eng.IsCustomized || !eng.ShowInChat || eng.Name != "Staff Engineer" {
		t.Fatalf("engineer summary = %+v", eng)
	}
	rev := listed[byID["reviewer"]]
	if rev.Enabled {
		t.Fatalf("reviewer summary should report enabled=false: %+v", rev)
	}
	writer := listed[byID["writer"]]
	if writer.IsBuiltin || !writer.Enabled || !writer.ShowInChat || writer.ModelRoute != "" {
		t.Fatalf("writer summary = %+v", writer)
	}
}
