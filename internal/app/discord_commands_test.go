package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/terminal"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type parityPorts struct{}

func (parityPorts) EventCount(context.Context, string) (int, error) { return 12, nil }

func (parityPorts) Create(_ context.Context, caller *command.Caller) (command.Session, error) {
	return command.Session{ID: caller.SessionID + "~next", OwnerID: caller.PrincipalID, AgentID: caller.AgentID}, nil
}

func (parityPorts) Switch(_ context.Context, caller *command.Caller, id string) (command.Session, error) {
	return command.Session{ID: id, OwnerID: caller.PrincipalID, AgentID: caller.AgentID}, nil
}

func (parityPorts) CancelActive(context.Context, string) (turnID string, cancelled bool, err error) {
	return "turn-7", true, nil
}

func (parityPorts) CancelTurn(_ context.Context, _, turnID string) (bool, error) {
	return turnID == "turn-7", nil
}

func (parityPorts) Activity(string) (activeTurnID string, queued int) { return "turn-7", 1 }

func (parityPorts) Activate(_ context.Context, name string) (command.SkillPin, error) {
	return command.SkillPin{SkillID: "local/" + name + "@0123456789ab", Digest: "0123456789abcdef", InvocationID: "inv-parity", PolicyVersion: "1"}, nil
}

func TestCommandParityAcrossTerminalAndDiscord(t *testing.T) {
	t.Parallel()
	registry, err := command.New(terminal.CommandBinding(), discord.CommandBinding())
	if err != nil {
		t.Fatalf("command.New: %v", err)
	}
	ports := parityPorts{}
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{Sessions: ports, Turns: ports, Skills: ports}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	callers := map[string]*command.Caller{
		"terminal":       {Channel: command.ChannelTerminal, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, SessionID: "sess-parity", AgentID: "main"},
		"discord dm":     {Channel: principal.ChannelDiscord, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, ConversationKey: "sess-parity", SessionID: "sess-parity", AgentID: "main"},
		"discord thread": {Channel: principal.ChannelDiscord, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, ConversationKey: "sess-parity", SessionID: "sess-parity", AgentID: "main"},
	}
	for _, text := range []string{"/help", "/status", "/session", "/new", "/cancel", "/session sess-parity", "/skill pdf check the auth module"} {
		results := map[string][]string{}
		turns := map[string]command.TurnStart{}
		for name, caller := range callers {
			inv, ok := command.Parse(text)
			if !ok {
				t.Fatalf("Parse(%q)", text)
			}
			result := dispatcher.Execute(t.Context(), caller, &inv)
			if result.Code != command.ErrorCodeOK {
				t.Fatalf("%s %s = %+v", name, text, result)
			}
			results[name] = result.Lines
			if result.Turn != nil {
				turns[name] = command.TurnStart{Text: result.Turn.Text, Skill: result.Turn.Skill}
			}
		}
		if text == "/help" {
			continue
		}
		if !slices.Equal(results["discord dm"], results["discord thread"]) {
			t.Errorf("%s discord results diverge: %q", text, results)
		}
		if strings.HasPrefix(text, "/skill") && !slices.Equal(results["terminal"], results["discord dm"]) {
			t.Errorf("%s results diverge: %q", text, results)
		}
		if len(turns) != 0 && len(turns) != len(callers) {
			t.Errorf("%s started a turn in only some bindings: %+v", text, turns)
		}
		for name, turn := range turns {
			want := turns["terminal"]
			if turn.Text != want.Text || turn.Skill == nil || *turn.Skill != *want.Skill {
				t.Errorf("%s %s turn = %+v, want %+v", name, text, turn, want)
			}
		}
	}
	rows := func(channel string) map[string]string {
		out := map[string]string{}
		for _, line := range registry.Help(channel, principal.ClassOwner, true)[1:] {
			fields := strings.Fields(line)
			out[fields[0]] = strings.Join(fields, " ")
		}
		return out
	}
	terminalRows, discordRows := rows(command.ChannelTerminal), rows(principal.ChannelDiscord)
	for name, row := range discordRows {
		if terminalRows[name] != row {
			t.Errorf("help row %s: terminal %q, discord %q", name, terminalRows[name], row)
		}
	}
}

type stubActivity struct {
	cancelled      []string
	cancelledTurns []string
}

func (s *stubActivity) CancelActive(_ context.Context, sessionID string) (turnID string, cancelled bool, err error) {
	s.cancelled = append(s.cancelled, sessionID)
	return "turn-1", true, nil
}

func (s *stubActivity) CancelTurn(_ context.Context, sessionID, turnID string) (bool, error) {
	s.cancelledTurns = append(s.cancelledTurns, sessionID+":"+turnID)
	return turnID == "turn-1", nil
}

func (s *stubActivity) SessionActivity(string) (activeTurnID string, queued int) { return "turn-1", 3 }

func newCommandStore(t *testing.T) (turnstore.SessionService, turnstore.EventStore, turnstore.ConversationSessionStore, *sql.DB) {
	t.Helper()
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	return turnstore.NewSessionService(db), turnstore.NewEventStore(db), turnstore.NewConversationSessionStore(db), db
}

func seedCommandSession(t *testing.T, sessions turnstore.SessionService, id, owner, agent string) {
	t.Helper()
	now := time.Now().UTC()
	sess := turn.Session{ID: id, OwnerID: owner, AgentID: agent, Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}
	if err := sessions.Create(t.Context(), &sess); err != nil {
		t.Fatalf("create session %s: %v", id, err)
	}
}

func TestDiscordCommandSessionsAgainstTheStore(t *testing.T) {
	t.Parallel()
	sessions, events, pointers, db := newCommandStore(t)
	key := "main/discord:owner/dm:111"
	seedCommandSession(t, sessions, key, principal.OwnerID, "main")
	seedCommandSession(t, sessions, "main/discord:owner/dm:222", "discord:222", "main")
	seedCommandSession(t, sessions, key+"~engineer", principal.OwnerID, "engineer")
	seedCommandSession(t, sessions, key+"~foreign", "discord:222", "main")
	now := time.Now().UTC()
	for i := range 2 {
		if _, err := events.AppendSequenced(t.Context(), key, &turn.Event{ID: "ev-" + strconv.Itoa(i), SessionID: key, Kind: "message.completed", SchemaVersion: 1, Payload: json.RawMessage(`{}`), CreatedAt: now}); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	port := &discordCommandSessions{sessions: sessions, events: events, pointers: pointers}
	resolver, err := access.NewConversationResolver(pointers)
	if err != nil {
		t.Fatalf("NewConversationResolver: %v", err)
	}
	if n, err := port.EventCount(t.Context(), key); err != nil || n != 2 {
		t.Errorf("EventCount = %d %v, want 2", n, err)
	}
	caller := &command.Caller{Channel: principal.ChannelDiscord, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, ConversationKey: key, SessionID: key, AgentID: "main"}

	created, err := port.Create(t.Context(), caller)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !regexp.MustCompile(`^`+regexp.QuoteMeta(key)+`~[a-z2-7]{16}$`).MatchString(created.ID) || created.OwnerID != principal.OwnerID || created.AgentID != "main" {
		t.Fatalf("created = %+v", created)
	}
	if active, err := resolver.ActiveSession(t.Context(), key); err != nil || active != created.ID {
		t.Fatalf("active after /new = %q %v, want %s", active, err, created.ID)
	}
	second, err := port.Create(t.Context(), caller)
	if err != nil || second.ID == created.ID {
		t.Fatalf("second Create = %+v %v", second, err)
	}

	if sess, err := port.Switch(t.Context(), caller, created.ID); err != nil || sess.ID != created.ID {
		t.Fatalf("Switch to own pointed session = %+v %v", sess, err)
	}
	if active, _ := resolver.ActiveSession(t.Context(), key); active != created.ID {
		t.Fatalf("active after switch = %q", active)
	}
	for _, id := range []string{"main/discord:owner/dm:222", "sess_terminal", key + "~engineer", key + "~foreign", key + "~missing", key + "x"} {
		if _, err := port.Switch(t.Context(), caller, id); !isNotSwitchable(err) {
			t.Errorf("Switch(%s) error = %v, want not switchable", id, err)
		}
		if active, _ := resolver.ActiveSession(t.Context(), key); active != created.ID {
			t.Errorf("Switch(%s) moved the pointer to %s", id, active)
		}
	}
	if sess, err := port.Switch(t.Context(), caller, key); err != nil || sess.ID != key {
		t.Fatalf("Switch back to base = %+v %v", sess, err)
	}
	if _, found, _ := pointers.Resolve(t.Context(), key); found {
		t.Fatal("switching to the base key kept the pointer")
	}

	if _, err := port.Switch(t.Context(), caller, second.ID); err != nil {
		t.Fatalf("Switch(second): %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM session WHERE id = ?`, second.ID); err != nil {
		t.Fatalf("gc pointed session: %v", err)
	}
	if active, err := resolver.ActiveSession(t.Context(), key); err != nil || active != key {
		t.Fatalf("active after gc = %q %v, want the base key", active, err)
	}
	if _, err := port.Switch(t.Context(), caller, second.ID); !isNotSwitchable(err) {
		t.Errorf("Switch to a collected session error = %v", err)
	}

	if _, err := port.Switch(t.Context(), caller, created.ID); err != nil {
		t.Fatalf("Switch back to the live pointed session: %v", err)
	}
	if _, err := db.ExecContext(t.Context(), `DELETE FROM session WHERE id = ?`, key); err != nil {
		t.Fatalf("drop base session row: %v", err)
	}
	sess, err := port.Switch(t.Context(), caller, key)
	if err != nil || sess.ID != key || sess.OwnerID != principal.OwnerID || sess.AgentID != "main" {
		t.Fatalf("Switch to the base key with the base row absent = %+v %v", sess, err)
	}
	if _, found, _ := pointers.Resolve(t.Context(), key); found {
		t.Fatal("switching to the base key with the base row absent kept the pointer")
	}
	ensurer, err := access.NewSessionEnsurer(sessions)
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	if err := ensurer.EnsureSession(t.Context(), key, principal.OwnerID, "main"); err != nil {
		t.Fatalf("next message re-ensures the base session: %v", err)
	}
	if _, err := sessions.Get(t.Context(), key); err != nil {
		t.Fatalf("base session row after re-ensure: %v", err)
	}
}

func isNotSwitchable(err error) bool {
	code, ok := fault.CodeOf[command.ErrorCode](err)
	return ok && code == command.ErrorCodeNotSwitchable
}

func TestDiscordCommandWiringDelegatesToTheEngine(t *testing.T) {
	t.Parallel()
	activity := &stubActivity{}
	recorder := &wireRecorder{}
	turns := &deferredCommandTurns{}
	skills := &deferredCommandSkills{}
	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{turns: turns, skills: skills, recorder: recorder})
	if err != nil || dispatcher == nil {
		t.Fatalf("newChatCommandDispatcher() = %v, %v", dispatcher, err)
	}

	if id, cancelled, err := turns.CancelActive(t.Context(), "s"); cancelled || id != "" || !fault.HasCode(err, command.ErrorCodeUnavailable) {
		t.Errorf("unbound CancelActive = %q %v %v, want command_unavailable", id, cancelled, err)
	}
	if cancelled, err := turns.CancelTurn(t.Context(), "s", "turn-1"); cancelled || !fault.HasCode(err, command.ErrorCodeUnavailable) {
		t.Errorf("unbound CancelTurn = %v %v, want command_unavailable", cancelled, err)
	}
	if active, queued := turns.Activity("s"); active != "" || queued != 0 {
		t.Errorf("unbound Activity = %q %d, want zero", active, queued)
	}

	turns.bind(activity)
	if id, cancelled, err := turns.CancelActive(t.Context(), "s"); err != nil || !cancelled || id != "turn-1" || !slices.Equal(activity.cancelled, []string{"s"}) {
		t.Errorf("CancelActive = %q %v %v", id, cancelled, err)
	}
	if cancelled, err := dispatcher.CancelTurn(t.Context(), "s", "turn-1"); err != nil || !cancelled || !slices.Equal(activity.cancelledTurns, []string{"s:turn-1"}) {
		t.Errorf("CancelTurn = %v %v %v", cancelled, err, activity.cancelledTurns)
	}
	if active, queued := turns.Activity("s"); active != "turn-1" || queued != 3 {
		t.Errorf("Activity = %q %d", active, queued)
	}

	if _, err := skills.Activate(t.Context(), "pdf"); err == nil || err.Error() != "skill support is not available" {
		t.Errorf("unbound Activate error = %v, want skill support is not available", err)
	}
	skills.bind(parityPorts{})
	if pin, err := skills.Activate(t.Context(), "pdf"); err != nil || pin.SkillID != "local/pdf@0123456789ab" {
		t.Errorf("bound Activate = %+v, %v", pin, err)
	}
}

func TestChatCommandDispatcherLocalizesRepliesFromRegistry(t *testing.T) {
	t.Parallel()
	registry, err := auraagent.Build([]auraagent.Persona{{
		ID:           "kuma",
		Name:         "Kuma",
		Description:  "Helper",
		Instructions: "Help.",
		Messages:     map[string]string{auraagent.MessageCommandNew: "Siap, obrolan baru."},
	}}, nil, nil, nil, auraagent.MessageLanguageID)
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	sessions, events, pointers, _ := newCommandStore(t)
	key := "main/telegram:owner/chat:1"
	seedCommandSession(t, sessions, key, principal.OwnerID, "main")
	kumaKey := "kuma/telegram:owner/chat:1"
	seedCommandSession(t, sessions, kumaKey, principal.OwnerID, "kuma")

	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{
		sessions: sessions,
		events:   events,
		pointers: pointers,
		turns:    &deferredCommandTurns{},
		skills:   &deferredCommandSkills{},
		texts:    commandTexts{registry: registry},
		recorder: wireRecorder{},
		catalogs: operationCatalogs(),
	})
	if err != nil {
		t.Fatalf("newChatCommandDispatcher: %v", err)
	}

	exec := func(agentID, sessionID, text string) []string {
		inv, ok := command.Parse(text)
		if !ok {
			t.Fatalf("Parse(%q)", text)
		}
		return dispatcher.Execute(t.Context(), &command.Caller{
			Channel:         principal.ChannelTelegram,
			PrincipalID:     principal.OwnerID,
			Class:           principal.ClassOwner,
			ConversationKey: sessionID,
			SessionID:       sessionID,
			AgentID:         agentID,
			Direct:          true,
		}, &inv).Lines
	}

	if got := exec("main", key, "/status"); !slices.Equal(got, []string{"Persona: Aura", "Tidak ada yang sedang berjalan."}) {
		t.Errorf("main /status = %q", got)
	}
	if got := exec("main", key, "/new"); !slices.Equal(got, []string{"Percakapan baru dimulai."}) {
		t.Errorf("main /new = %q", got)
	}
	if got := exec("kuma", kumaKey, "/new"); !slices.Equal(got, []string{"Siap, obrolan baru."}) {
		t.Errorf("kuma /new = %q", got)
	}
	if got := exec("ghost", key, "/status"); !slices.Equal(got, []string{"Persona: ghost", "Nothing is running."}) {
		t.Errorf("ghost /status = %q", got)
	}
	helpID := strings.Join(exec("main", key, "/help"), "\n")
	if !strings.HasPrefix(helpID, "Perintah:\n") || !strings.Contains(helpID, "Tampilkan daftar perintah") || !strings.Contains(helpID, "Kelola tugas terjadwal berulang") {
		t.Errorf("main id /help = %q", helpID)
	}
	helpGhost := strings.Join(exec("ghost", key, "/help"), "\n")
	if !strings.HasPrefix(helpGhost, "Commands:\n") || !strings.Contains(helpGhost, "Show available commands") || !strings.Contains(helpGhost, "Manage scheduled recurring jobs") {
		t.Errorf("ghost fallback /help = %q", helpGhost)
	}
}

func TestEveryChatCommandAndOperationGroupHasLocalizedSummary(t *testing.T) {
	t.Parallel()
	groups := operation.ChatGroups(operationCatalogs())
	if len(groups) == 0 {
		t.Fatal("operation.ChatGroups returned no chat groups")
	}
	for i := range groups {
		if groups[i].Name == "workspace" {
			t.Fatal("CLI-only workspace group must not be projected to chat")
		}
	}

	names := append([]string{}, command.MessengerNames()...)
	for i := range groups {
		names = append(names, groups[i].Name)
	}

	for _, lang := range []string{auraagent.DefaultMessageLanguage, auraagent.MessageLanguageID} {
		registry, err := auraagent.Build(nil, nil, nil, nil, lang)
		if err != nil {
			t.Fatalf("agent.Build(%q): %v", lang, err)
		}
		mainDef, ok := registry.Lookup(auraagent.DefaultID)
		if !ok {
			t.Fatalf("missing default persona for %q", lang)
		}
		for _, name := range names {
			key := auraagent.CommandSummaryKey(name)
			if key == "" {
				t.Errorf("empty summary key for %q", name)
				continue
			}
			text := mainDef.Message(key)
			if text == "" {
				t.Errorf("lang %q missing localized summary key %q for command %q", lang, key, name)
				continue
			}
			if n := utf8.RuneCountInString(text); n < auraagent.MinCommandSummaryRunes || n > auraagent.MaxCommandSummaryRunes {
				t.Errorf("lang %q key %q rune count = %d, want [%d, %d]", lang, key, n, auraagent.MinCommandSummaryRunes, auraagent.MaxCommandSummaryRunes)
			}
		}
	}
}

type wireRecorder struct{}

func (wireRecorder) Start(ctx context.Context, _, _, _ string) (spanCtx context.Context, finish func(string)) {
	return ctx, func(string) {}
}
