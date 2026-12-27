package app

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/handoff"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/schedule"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type chatRigE2E struct {
	*registryRig
	dispatcher *command.Dispatcher
	messages   int
}

func newChatRigE2E(t *testing.T) *chatRigE2E {
	t.Helper()
	rig := newRegistryRig(t, nil)
	if _, err := rig.DB.ExecContext(t.Context(), `DELETE FROM scheduled_job`); err != nil {
		t.Fatalf("clear seeded jobs: %v", err)
	}
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry, Capabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	operations := &deferredCommandOperations{}
	if err := operations.bind(chat); err != nil {
		t.Fatalf("bind: %v", err)
	}
	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{turns: &deferredCommandTurns{}, skills: &deferredCommandSkills{}, operations: operations, recorder: wireRecorder{}, catalogs: operationCatalogs()})
	if err != nil {
		t.Fatalf("newChatCommandDispatcher: %v", err)
	}
	return &chatRigE2E{registryRig: rig, dispatcher: dispatcher}
}

type chatSender struct {
	channel string
	class   principal.Class
	direct  bool
}

func (r *chatRigE2E) say(t *testing.T, sender chatSender, text string) []string {
	t.Helper()
	r.messages++
	inv, ok := command.Parse(text)
	if !ok {
		t.Fatalf("Parse(%q) is not a command", text)
	}
	caller := &command.Caller{
		Channel: sender.channel, PrincipalID: sender.channel + ":" + string(sender.class), Class: sender.class,
		ConversationKey: "conv", SessionID: operationtest.SessionID, AgentID: "main", Direct: sender.direct,
	}
	outcome, err := chatcommand.Execute(t.Context(), &chatcommand.Run{
		Effects: r.Executor, Dispatcher: r.dispatcher, Logger: slog.New(slog.DiscardHandler),
		Caller: caller, Invocation: &inv, IdempotencyKey: fmt.Sprintf("%s:%d", sender.channel, r.messages), EffectSession: operationtest.SessionID,
	})
	if err != nil {
		t.Fatalf("Execute(%q): %v", text, err)
	}
	if outcome.Receipt == nil {
		t.Fatalf("Execute(%q) replied nothing", text)
	}
	return outcome.Receipt.Lines
}

func (r *chatRigE2E) jobs(t *testing.T) string {
	t.Helper()
	var jobs string
	if err := r.DB.QueryRowContext(t.Context(), `SELECT COALESCE(group_concat(id || ':' || state), '') FROM (SELECT id, state FROM scheduled_job ORDER BY id)`).Scan(&jobs); err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	return jobs
}

func TestOperationChatCommandsOnlyInDirectChats(t *testing.T) {
	t.Parallel()
	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		owner := chatSender{channel: channel, class: principal.ClassOwner, direct: true}
		t.Run(channel+" owner in a direct chat", func(t *testing.T) {
			rig := newChatRigE2E(t)

			added := rig.say(t, owner, `/cron add --name nightly --schedule "0 21 * * *" --timezone UTC --prompt "summarize the day" --context full --channel telegram --destination me`)
			id, found := strings.CutPrefix(added[0], "id: ")
			if !found || len(added) != 1 {
				t.Fatalf("add replied %q, want the new job id", added)
			}
			listed := rig.say(t, owner, "/cron list")
			if len(listed) != 2 || !strings.HasPrefix(listed[0], "ID\tNAME\t") || !strings.Contains(listed[1], id+"\tnightly\t") {
				t.Fatalf("list replied %q, want the table with the job", listed)
			}
			paused := rig.say(t, owner, "/cron pause "+id)
			if !slices.Equal(paused, []string{"id: " + id, "state: paused"}) || rig.jobs(t) != id+":paused" {
				t.Fatalf("pause replied %q with jobs %q, want the paused job", paused, rig.jobs(t))
			}
		})
		t.Run(channel+" refuses a group or guild channel", func(t *testing.T) {
			rig := newChatRigE2E(t)
			direct := rig.say(t, owner, `/cron add --name nightly --schedule "0 21 * * *" --timezone UTC --prompt "summarize the day" --context full --channel telegram --destination me`)
			id := strings.TrimPrefix(direct[0], "id: ")
			before := rig.jobs(t)

			for _, text := range []string{"/cron list", "/cron pause " + id, "/cron nonsense"} {
				got := rig.say(t, chatSender{channel: channel, class: principal.ClassOwner}, text)
				if !slices.Equal(got, []string{command.ReplyDirectOnly}) {
					t.Errorf("%q outside a direct chat replied %q, want only the scope refusal", text, got)
				}
			}
			if rig.jobs(t) != before {
				t.Errorf("jobs changed from %q to %q", before, rig.jobs(t))
			}
		})
		t.Run(channel+" refuses other principals in a direct chat", func(t *testing.T) {
			rig := newChatRigE2E(t)
			direct := rig.say(t, owner, `/cron add --name nightly --schedule "0 21 * * *" --timezone UTC --prompt "summarize the day" --context full --channel telegram --destination me`)
			id := strings.TrimPrefix(direct[0], "id: ")
			before := rig.jobs(t)

			for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
				for _, text := range []string{"/cron list", "/cron pause " + id} {
					got := rig.say(t, chatSender{channel: channel, class: class, direct: true}, text)
					if !slices.Equal(got, []string{command.ReplyDenied}) {
						t.Errorf("%q from a %s principal replied %q, want only the denial", text, class, got)
					}
				}
			}
			if rig.jobs(t) != before {
				t.Errorf("jobs changed from %q to %q", before, rig.jobs(t))
			}
		})
	}
}

func TestChatOperationCommandsAreAnsweredOnceWhenAMessageIsRedelivered(t *testing.T) {
	t.Parallel()
	rig := newChatRigE2E(t)
	owner := chatSender{channel: principal.ChannelTelegram, class: principal.ClassOwner, direct: true}
	added := rig.say(t, owner, `/cron add --name nightly --schedule "0 21 * * *" --timezone UTC --prompt "summarize the day" --context full --channel telegram --destination me`)
	id := strings.TrimPrefix(added[0], "id: ")
	rig.messages = 40

	first := rig.say(t, owner, "/cron pause "+id)
	rig.messages = 40
	second := rig.say(t, owner, "/cron pause "+id)

	if !slices.Equal(first, second) || rig.jobs(t) != id+":paused" {
		t.Fatalf("first %q second %q jobs %q, want the same journaled reply for the redelivered message", first, second, rig.jobs(t))
	}
	if runs := rig.handlers.handled("cron.pause"); runs != 1 {
		t.Errorf("the pause handler ran %d times for one message, want once", runs)
	}
}

func TestDeferredCommandOperationsFailClosedUntilBoundAndBindOnce(t *testing.T) {
	t.Parallel()
	deferred := &deferredCommandOperations{}
	plan := deferred.Plan("cron", []string{"list"})
	if plan.Refusal == nil || plan.Refusal.Code != command.ErrorCodeUnavailable || plan.Operation != "" {
		t.Fatalf("unbound Plan = %+v, want an unavailable refusal", plan)
	}
	reply := deferred.Run(t.Context(), &command.OperationRun{})
	if reply.Code != command.ErrorCodeUnavailable || !slices.Equal(reply.Lines, []string{command.ReplyOperationsUnavailable}) {
		t.Fatalf("unbound Run = %+v, want unavailable", reply)
	}
	rig := newRegistryRig(t, nil)
	if _, err := rig.DB.ExecContext(t.Context(), `DELETE FROM scheduled_job`); err != nil {
		t.Fatalf("clear seeded jobs: %v", err)
	}
	chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	if err := deferred.bind(chat); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := deferred.bind(chat); err == nil {
		t.Error("a second bind was accepted")
	}
	if err := deferred.bind(nil); err == nil {
		t.Error("binding nothing was accepted")
	}
	if plan := deferred.Plan("cron", []string{"list"}); plan.Refusal != nil || plan.Operation != "cron.list" {
		t.Errorf("bound Plan = %+v, want the list operation", plan)
	}
}

func TestChatCommandRegistryListsEveryOperationGroupOnBothMessengers(t *testing.T) {
	t.Parallel()
	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{turns: &deferredCommandTurns{}, skills: &deferredCommandSkills{}, operations: &deferredCommandOperations{}, recorder: wireRecorder{}, catalogs: operationCatalogs()})
	if err != nil {
		t.Fatalf("newChatCommandDispatcher: %v", err)
	}
	groups := operation.ChatGroups(operationCatalogs())
	if len(groups) == 0 {
		t.Fatal("the shipped catalogs project no chat group")
	}
	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		bound := dispatcher.Registry().Definitions(channel)
		for i := range groups {
			if !slices.ContainsFunc(bound, func(d command.Definition) bool { return d.Name == groups[i].Name && d.Kind == command.KindOperation }) {
				t.Errorf("%s does not bind the %s group", channel, groups[i].Name)
			}
		}
	}
	if _, err := newChatCommandDispatcher(nil); err == nil {
		t.Error("a dispatcher was built without its ports")
	}
}

func TestChatCommandsAreNamedOnlyWhereTheOwnerCanUseThem(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		identity []string
		telegram *telegram.Config
		discord  *discord.Config
		want     bool
	}{
		{"nothing enabled", []string{"telegram:1", "discord:2"}, nil, nil, false},
		{"telegram with an owner identity", []string{"telegram:1"}, &telegram.Config{Enabled: true, Accounts: []telegram.Account{{Name: "main"}}}, nil, true},
		{"telegram without an owner identity", []string{"discord:2"}, &telegram.Config{Enabled: true, Accounts: []telegram.Account{{Name: "main"}}}, nil, false},
		{"telegram without accounts", []string{"telegram:1"}, &telegram.Config{Enabled: true}, nil, false},
		{"telegram disabled", []string{"telegram:1"}, &telegram.Config{Accounts: []telegram.Account{{Name: "main"}}}, nil, false},
		{"discord accepting direct messages", []string{"discord:2"}, nil, &discord.Config{Enabled: true, Accounts: []discord.Account{{Name: "main", AcceptDMs: true}}}, true},
		{"discord refusing direct messages", []string{"discord:2"}, nil, &discord.Config{Enabled: true, Accounts: []discord.Account{{Name: "main"}}}, false},
		{"discord without an owner identity", []string{"telegram:1"}, nil, &discord.Config{Enabled: true, Accounts: []discord.Account{{Name: "main", AcceptDMs: true}}}, false},
		{"one account accepting direct messages among others", []string{"discord:2"}, nil, &discord.Config{Enabled: true, Accounts: []discord.Account{{Name: "a"}, {Name: "b", AcceptDMs: true}}}, true},
		{"discord refusing but telegram reachable", []string{"telegram:1", "discord:2"}, &telegram.Config{Enabled: true, Accounts: []telegram.Account{{Name: "main"}}}, &discord.Config{Enabled: true, Accounts: []discord.Account{{Name: "main"}}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := appconfig.Default()
			cfg.Owner = &principal.Owner{Identities: tt.identity}
			if tt.telegram != nil {
				cfg.Channels.Telegram = *tt.telegram
			}
			if tt.discord != nil {
				cfg.Channels.Discord = *tt.discord
			}
			owners, err := ownerResolver(&cfg)
			if err != nil {
				t.Fatalf("ownerResolver: %v", err)
			}
			if got := ownerReachableInChat(&cfg, owners); got != tt.want {
				t.Errorf("ownerReachableInChat = %t, want %t", got, tt.want)
			}
		})
	}
	if ownerReachableInChat(nil, nil) {
		t.Error("a missing config reported a reachable owner")
	}
}

func TestOperationDescriptionOnAMessengerTurnNamesTheChatCommandsAndNew(t *testing.T) {
	t.Parallel()
	rig := newRegistryRig(t, nil)
	if _, err := rig.DB.ExecContext(t.Context(), `DELETE FROM scheduled_job`); err != nil {
		t.Fatalf("clear seeded jobs: %v", err)
	}
	chat, err := operation.NewDiscovery(&operation.DiscoveryDeps{Registry: rig.Registry, ChatCommands: true})
	if err != nil {
		t.Fatalf("NewDiscovery: %v", err)
	}
	for _, origin := range []turn.Origin{"telegram:main", "discord:main"} {
		for _, kind := range []operation.TurnKind{operation.TurnAttended, operation.TurnUnattended} {
			text, err := chat.Describe(&operation.DescriptionInput{Turn: operation.Turn{Origin: origin, Kind: kind}, Search: true})
			if err != nil {
				t.Fatalf("Describe(%s, %s): %v", origin, kind, err)
			}
			for _, want := range []string{"the chat command /<group> <verb>", "compact the session with /compact (or sessions.compact) or start a new one with /new."} {
				if !strings.Contains(text, want) {
					t.Errorf("%s %s description lacks %q:\n%s", origin, kind, want, text)
				}
			}
		}
	}
}

func TestChatCommandRegistryAndHelpOfferOnlyTheEnabledGroups(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Memory.Enabled = false
	cfg.Profile = nil
	cfg.Children = nil
	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{
		turns: &deferredCommandTurns{}, skills: &deferredCommandSkills{}, operations: &deferredCommandOperations{},
		recorder: wireRecorder{}, catalogs: enabledOperationCatalogs(&cfg),
	})
	if err != nil {
		t.Fatalf("newChatCommandDispatcher: %v", err)
	}
	disabled := []string{memory.GroupName, profile.GroupName, child.GroupName}
	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		for _, definition := range dispatcher.Registry().Definitions(channel) {
			if slices.Contains(disabled, definition.Name) {
				t.Errorf("%s binds the disabled group %s", channel, definition.Name)
			}
		}
		help := strings.Join(dispatcher.Registry().Help(channel, principal.ClassOwner, true), "\n")
		for _, name := range disabled {
			if strings.Contains(help, "/"+name+" ") || strings.Contains(help, "/"+name+"\n") {
				t.Errorf("%s help offers the disabled group %s:\n%s", channel, name, help)
			}
		}
		if !strings.Contains(help, "/"+schedule.GroupName) {
			t.Errorf("%s help lacks the always-on %s group:\n%s", channel, schedule.GroupName, help)
		}
	}
}

func TestBroadcastHandoffChildrenChatCommandsOnlyInDirectChatsForTheOwner(t *testing.T) {
	t.Parallel()
	commands := []string{
		"/broadcast status",
		"/broadcast reconcile bcst-1",
		"/handoff list",
		"/handoff release sess-h1",
		"/handoff reply sess-h1 hello",
		"/children list",
		"/children show ch-1",
		"/children cancel ch-1",
	}
	for _, channel := range []string{principal.ChannelTelegram, principal.ChannelDiscord} {
		t.Run(channel+" refuses group or guild channels", func(t *testing.T) {
			rig := newChatRigE2E(t)
			for _, text := range commands {
				got := rig.say(t, chatSender{channel: channel, class: principal.ClassOwner}, text)
				if !slices.Equal(got, []string{command.ReplyDirectOnly}) {
					t.Errorf("%q outside a direct chat replied %q, want scope refusal", text, got)
				}
			}
		})
		t.Run(channel+" refuses non-owners in direct chats", func(t *testing.T) {
			rig := newChatRigE2E(t)
			for _, class := range []principal.Class{principal.ClassTrusted, principal.ClassPublic} {
				for _, text := range commands {
					got := rig.say(t, chatSender{channel: channel, class: class, direct: true}, text)
					if !slices.Equal(got, []string{command.ReplyDenied}) {
						t.Errorf("%q for %s replied %q, want denial", text, class, got)
					}
				}
			}
		})
		t.Run(channel+" runs in owner direct chat", func(t *testing.T) {
			rig := newChatRigE2E(t)
			owner := chatSender{channel: channel, class: principal.ClassOwner, direct: true}
			for _, text := range []string{"/broadcast status", "/handoff list", "/children list"} {
				got := rig.say(t, owner, text)
				if len(got) == 0 || !strings.Contains(got[0], "\t") {
					t.Errorf("%q replied %q, want a table header", text, got)
				}
			}
		})
	}
}

func TestBroadcastHandoffChildrenChatCommandsAreAnsweredOnceWhenAMessageIsRedelivered(t *testing.T) {
	t.Parallel()
	rig := newChatRigE2E(t)
	owner := chatSender{channel: principal.ChannelTelegram, class: principal.ClassOwner, direct: true}

	if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES ('sess-h-chat','owner-1','{}','2026-11-29T12:00:00Z','2026-11-29T12:00:00Z')`); err != nil {
		t.Fatalf("seed handoff session: %v", err)
	}
	hStore, err := handoff.NewSQLiteStore(rig.DB)
	if err != nil {
		t.Fatalf("handoff.NewSQLiteStore: %v", err)
	}
	if err := hStore.Open(t.Context(), &handoff.Handoff{
		SessionID: "sess-h-chat", Reason: "support", PrincipalID: "discord:9", AgentID: "main", Account: "office",
		Channel: handoff.ChannelDiscord, ReplyChannelID: "4400", OpenedAt: rig.Clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("Open handoff: %v", err)
	}

	rig.messages = 100
	firstRelease := rig.say(t, owner, "/handoff release sess-h-chat")
	rig.messages = 100
	secondRelease := rig.say(t, owner, "/handoff release sess-h-chat")
	if !slices.Equal(firstRelease, secondRelease) || !slices.Equal(firstRelease, []string{"released: sess-h-chat"}) {
		t.Fatalf("handoff release redelivery: first=%q second=%q", firstRelease, secondRelease)
	}
	if runs := rig.handlers.handled("handoff.release"); runs != 1 {
		t.Errorf("handoff.release ran %d times for one message, want 1", runs)
	}

	for _, id := range []string{"sess-p-chat", "sess-c-chat"} {
		if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES (?, 'owner-1', '{}', '2026-11-29T12:00:00Z', '2026-11-29T12:00:00Z')`, id); err != nil {
			t.Fatalf("seed child session: %v", err)
		}
	}
	cStore, err := child.NewSQLiteStore(rig.DB)
	if err != nil {
		t.Fatalf("child.NewSQLiteStore: %v", err)
	}
	now := rig.Clock.Now().UTC()
	if err := cStore.InsertRun(t.Context(), &child.Run{
		ID: "ch-chat", IdempotencyKey: "k-ch-chat", ParentSessionID: "sess-p-chat", ParentTurnID: "t1", ParentInvocation: "inv-1",
		ChildSessionID: "sess-c-chat", DurableKey: child.DurableChildKey("ch-chat"), ContextDigest: "d1",
		GrantsJSON: `[]`, BudgetJSON: `{}`, State: child.StatusQueued, Deadline: now.Add(time.Hour), CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}

	rig.messages = 200
	firstCancel := rig.say(t, owner, "/children cancel ch-chat")
	rig.messages = 200
	secondCancel := rig.say(t, owner, "/children cancel ch-chat")
	if !slices.Equal(firstCancel, secondCancel) || !slices.Equal(firstCancel, []string{"id: ch-chat", "state: cancelled"}) {
		t.Fatalf("children cancel redelivery: first=%q second=%q", firstCancel, secondCancel)
	}
	if runs := rig.handlers.handled("children.cancel"); runs != 1 {
		t.Errorf("children.cancel ran %d times for one message, want 1", runs)
	}
}

func TestChatPreSideEffectRefusalsSettleFailedWithZeroUnknownIntents(t *testing.T) {
	t.Parallel()
	rig := newChatRigE2E(t)
	owner := chatSender{channel: principal.ChannelTelegram, class: principal.ClassOwner, direct: true}

	if _, err := rig.DB.ExecContext(t.Context(), `INSERT OR IGNORE INTO session (id, owner_id, metadata_json, created_at, updated_at) VALUES ('sess-h-blank','owner-1','{}','2026-11-29T12:00:00Z','2026-11-29T12:00:00Z')`); err != nil {
		t.Fatalf("seed handoff session: %v", err)
	}
	hStore, err := handoff.NewSQLiteStore(rig.DB)
	if err != nil {
		t.Fatalf("handoff.NewSQLiteStore: %v", err)
	}
	if err := hStore.Open(t.Context(), &handoff.Handoff{
		SessionID: "sess-h-blank", Reason: "support", PrincipalID: "discord:9", AgentID: "main", Account: "office",
		Channel: handoff.ChannelDiscord, ReplyChannelID: "4400", OpenedAt: rig.Clock.Now().UTC(),
	}); err != nil {
		t.Fatalf("Open handoff: %v", err)
	}

	linesMissing := rig.say(t, owner, "/handoff reply sess-missing hello")
	linesBlank := rig.say(t, owner, `/handoff reply sess-h-blank "   "`)
	linesReconcile := rig.say(t, owner, "/broadcast reconcile missing")
	if len(linesMissing) == 0 || !strings.HasPrefix(linesMissing[0], string(operation.ErrorCodeFailed)) {
		t.Errorf("missing handoff lines = %q, want %s refusal", linesMissing, operation.ErrorCodeFailed)
	}
	if len(linesBlank) == 0 || !strings.Contains(linesBlank[0], "reply text must not be empty") {
		t.Errorf("blank reply lines = %q, want safe input detail", linesBlank)
	}
	if len(linesReconcile) == 0 || !strings.HasPrefix(linesReconcile[0], string(operation.ErrorCodeFailed)) {
		t.Errorf("missing broadcast lines = %q, want %s refusal", linesReconcile, operation.ErrorCodeFailed)
	}

	unknown, err := rig.Executor.Journal().ListByState(t.Context(), effect.StateUnknown, 10)
	if err != nil {
		t.Fatalf("List unknown intents: %v", err)
	}
	if len(unknown) != 0 {
		t.Fatalf("unknown intents = %d, want 0 (%+v)", len(unknown), unknown)
	}

	chat, err := operation.NewChat(&operation.ChatDeps{Registry: rig.Registry, Capabilities: capabilitytest.Host(t)})
	if err != nil {
		t.Fatalf("NewChat: %v", err)
	}
	for _, tc := range []struct {
		name  string
		group string
		args  []string
	}{
		{"handoff not open", "handoff", []string{"reply", "sess-missing", "hello"}},
		{"handoff blank reply", "handoff", []string{"reply", "sess-h-blank", "   "}},
		{"broadcast not found", "broadcast", []string{"reconcile", "missing"}},
	} {
		plan := chat.Plan(tc.group, tc.args)
		if plan.Refusal != nil {
			t.Fatalf("%s plan refused: %+v", tc.name, plan.Refusal)
		}
		reply := chat.Run(t.Context(), &command.OperationRun{
			Caller:         &command.Caller{PrincipalID: operationtest.OwnerID, Class: principal.ClassOwner, Direct: true},
			Plan:           &plan,
			IdempotencyKey: "fate-" + tc.name,
		})
		if reply.Fate != command.FateNotPerformed {
			t.Errorf("%s fate = %q, want not_performed (lines=%q)", tc.name, reply.Fate, reply.Lines)
		}
	}
}
