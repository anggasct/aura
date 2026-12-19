package telegram

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/kit/chatcommand"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type commandSessions struct {
	mu      sync.Mutex
	created []string
	queried []string
}

func (s *commandSessions) EventCount(_ context.Context, sessionID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queried = append(s.queried, sessionID)
	return 3, nil
}

func (s *commandSessions) Create(_ context.Context, caller *command.Caller) (command.Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := caller.ConversationKey + "~fresh"
	s.created = append(s.created, id)
	return command.Session{ID: id, OwnerID: caller.PrincipalID, AgentID: caller.AgentID}, nil
}

func (s *commandSessions) Switch(context.Context, *command.Caller, string) (command.Session, error) {
	return command.Session{}, errors.New("unused")
}

func (s *commandSessions) createdSessions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.created)
}

func (s *commandSessions) queriedSessions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.queried)
}

type pinningSkills struct{}

func (pinningSkills) Activate(_ context.Context, name string) (command.SkillPin, error) {
	return command.SkillPin{SkillID: name, Digest: "digest-1"}, nil
}

type commandRig struct {
	*accessRig
	sessions *commandSessions
}

func newCommandRig(t *testing.T, opts accessOpts) *commandRig {
	t.Helper()
	registry, err := command.New(CommandBinding())
	if err != nil {
		t.Fatalf("command.New: %v", err)
	}
	sessions := &commandSessions{}
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{Sessions: sessions, Skills: pinningSkills{}}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	opts.commands = dispatcher
	rig := newAccessRig(t, opts)
	rig.adapter.sink = rig.sink
	return &commandRig{accessRig: rig, sessions: sessions}
}

func (r *commandRig) knowBot() {
	r.adapter.identity.Store(&botIdentity{ID: testBotID, Username: testBotName})
}

func (r *commandRig) handle(t *testing.T, item update) {
	t.Helper()
	if err := r.adapter.handleUpdate(t.Context(), &item); err != nil {
		t.Fatalf("handleUpdate: %v", err)
	}
}

func commandEntity(item update, token string) update {
	item.Message.Entities = []messageEntity{entityOf(item.Message.Text, token, entityBotCommand)}
	return item
}

func TestCommandsRunInAPrivateChat(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	sessionID := "main/telegram:pocket/chat:" + strconv.Itoa(ownerUserID)
	cases := []struct {
		name string
		text string
		want string
	}{
		{"help lists the command set", "/help", "Commands:"},
		{"status shows the persona and state without raw ids", "/status", "Persona: main\nNothing is running."},
		{"new starts a fresh conversation without raw ids", "/new", "Started a new conversation."},
		{"command word is case insensitive", "/Help", "Commands:"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(sentTo(rig.h.api, ownerUserID))
			rig.handle(t, privateText(int64(10+i), ownerUserID, tc.text))
			rig.assertQuiet(t)
			replies := sentTo(rig.h.api, ownerUserID)
			if len(replies) != before+1 || !strings.Contains(replies[before], tc.want) {
				t.Fatalf("replies = %q, want one more containing %q", replies, tc.want)
			}
			if strings.Contains(replies[before], sessionID) {
				t.Errorf("reply %q leaked session id %q", replies[before], sessionID)
			}
		})
	}
}

func TestHelpListsTheSharedCommandSet(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	rig.handle(t, privateText(10, ownerUserID, "/help"))
	replies := sentTo(rig.h.api, ownerUserID)
	if len(replies) != 1 {
		t.Fatalf("replies = %q", replies)
	}
	for _, name := range []string{"/help", "/status", "/session", "/new", "/cancel", "/skill"} {
		if !strings.Contains(replies[0], name) {
			t.Errorf("help does not list %s: %q", name, replies[0])
		}
	}
	if strings.Contains(replies[0], "/exit") || strings.Contains(replies[0], "/clear") {
		t.Errorf("help lists terminal commands: %q", replies[0])
	}
}

func TestNewCommandCreatesASessionPerConversation(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	rig.handle(t, privateText(10, ownerUserID, "/new"))
	want := "main/telegram:pocket/chat:" + strconv.Itoa(ownerUserID) + "~fresh"
	if got := rig.sessions.createdSessions(); !slices.Equal(got, []string{want}) {
		t.Errorf("created sessions = %v, want %v", got, want)
	}
	if replies := sentTo(rig.h.api, ownerUserID); !slices.Equal(replies, []string{"Started a new conversation."}) {
		t.Errorf("replies = %q, want localized new-conversation reply", replies)
	}
}

func TestCommandsFollowTheCallerClass(t *testing.T) {
	rig := newCommandRig(t, accessOpts{allowed: []string{strconv.Itoa(allowedUserID)}})
	rig.handle(t, privateText(10, allowedUserID, "/status"))
	rig.handle(t, privateText(11, allowedUserID, "/help"))
	replies := sentTo(rig.h.api, allowedUserID)
	if len(replies) != 2 || replies[0] != command.ReplyDenied || !strings.Contains(replies[1], "Commands:") {
		t.Fatalf("replies = %q, want a denial then the help", replies)
	}
	if strings.Contains(replies[1], "/status") {
		t.Errorf("a non-owner help lists owner commands: %q", replies[1])
	}
}

func TestCommandRepliesAreSentOnceWhenAnUpdateReplays(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	item := privateText(10, ownerUserID, "/status")
	rig.handle(t, item)
	rig.handle(t, item)
	if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 1 {
		t.Errorf("replies = %q, want the journaled reply sent once", replies)
	}
}

func TestSkillCommandContinuesAsATurnWithThePin(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	rig.handle(t, privateText(10, ownerUserID, "/skill review the diff"))
	accepted := rig.sink.accepted()
	if len(accepted) != 1 {
		t.Fatalf("accepted %d envelopes, want 1", len(accepted))
	}
	pin := accepted[0].Skill
	if pin == nil || pin.SkillID != "review" || accepted[0].Parts[0].Text != "/skill review the diff" {
		t.Errorf("envelope = %+v, want the pinned skill and the original text", accepted[0])
	}
	if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 0 {
		t.Errorf("replies = %q, want none", replies)
	}
}

func TestUnknownSlashTextGoesToTheModel(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	rig.handle(t, privateText(10, ownerUserID, "/deploy now"))
	rig.handle(t, privateText(11, ownerUserID, "please /help"))
	if accepted := rig.sink.accepted(); len(accepted) != 2 {
		t.Fatalf("accepted %d envelopes, want 2", len(accepted))
	}
}

func TestStartStaysThePairingEntryAndIsNotACommand(t *testing.T) {
	t.Run("known sender text goes to the model", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.handle(t, privateText(10, ownerUserID, "/start"))
		if accepted := rig.sink.accepted(); len(accepted) != 1 || accepted[0].Parts[0].Text != "/start" {
			t.Fatalf("accepted = %+v, want /start forwarded as text", accepted)
		}
		if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 0 {
			t.Errorf("replies = %q, want none", replies)
		}
	})
	t.Run("unknown sender is paired", func(t *testing.T) {
		pairing := &fakePairing{result: access.PairingResult{Outcome: access.PairingOutcomeIssued, Code: "ABCD2345"}}
		definition := auraagent.Definition{ID: testPersona, Audience: auraagent.AudienceTrusted, Pairing: true}
		rig := newCommandRig(t, accessOpts{definition: definition, settings: access.Settings{Pairing: pairing}})
		rig.handle(t, privateText(10, strangerID, "/start"))
		rig.assertQuiet(t, "pairing")
		want := strings.ReplaceAll(personaMessage(auraagent.MessagePairingCode), auraagent.PairingCodePlaceholder, "ABCD2345")
		if got := sentTo(rig.h.api, strangerID); !slices.Equal(got, []string{want}) {
			t.Errorf("pairing reply = %q, want %q", got, want)
		}
	})
}

func TestForgetMeBehavesTheSameThroughTheDispatcher(t *testing.T) {
	t.Run("bare command asks for confirmation", func(t *testing.T) {
		eraser := &fakeEraser{}
		rig := newCommandRig(t, accessOpts{allowed: []string{strconv.Itoa(allowedUserID)}, settings: access.Settings{Erasure: eraser}})
		rig.handle(t, privateText(10, allowedUserID, "/forgetme"))
		rig.assertQuiet(t)
		if len(eraser.erased()) != 0 {
			t.Errorf("erased before confirmation: %v", eraser.erased())
		}
		if got := sentTo(rig.h.api, allowedUserID); !slices.Equal(got, []string{personaMessage(auraagent.MessageForgetmeConfirm)}) {
			t.Errorf("reply = %q, want forgetme_confirm", got)
		}
	})
	t.Run("confirmation erases the sender", func(t *testing.T) {
		eraser := &fakeEraser{}
		rig := newCommandRig(t, accessOpts{allowed: []string{strconv.Itoa(allowedUserID)}, settings: access.Settings{Erasure: eraser}})
		rig.handle(t, privateText(10, allowedUserID, "/forgetme confirm"))
		rig.assertQuiet(t)
		if erased := eraser.erased(); !slices.Equal(erased, []string{"telegram:555001"}) {
			t.Errorf("erased %v", erased)
		}
		if got := sentTo(rig.h.api, allowedUserID); !slices.Equal(got, []string{personaMessage(auraagent.MessageForgetmeDone)}) {
			t.Errorf("reply = %q", got)
		}
	})
	t.Run("the owner is not permitted", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{settings: access.Settings{Erasure: &fakeEraser{}}})
		rig.handle(t, privateText(10, ownerUserID, "/forgetme confirm"))
		if got := sentTo(rig.h.api, ownerUserID); !slices.Equal(got, []string{personaMessage(auraagent.MessageNotPermitted)}) {
			t.Errorf("reply = %q", got)
		}
	})
	t.Run("without an erasure service the text goes to the model", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.handle(t, privateText(10, ownerUserID, "/forgetme"))
		rig.onlyEnvelope(t)
		if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 0 {
			t.Errorf("replies = %q, want none", replies)
		}
	})
}

func TestBotSuffixIsStrippedWhenTheBotIdentityIsKnown(t *testing.T) {
	handle := "@" + testBotName
	t.Run("private chat with a known identity", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.knowBot()
		rig.handle(t, privateText(10, ownerUserID, "/help"+handle))
		if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 1 || !strings.Contains(replies[0], "Commands:") {
			t.Fatalf("replies = %q, want the help", replies)
		}
	})
	t.Run("suffix match is case insensitive", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.knowBot()
		rig.handle(t, privateText(10, ownerUserID, "/status@AURA_Test_Bot"))
		if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 1 {
			t.Fatalf("replies = %q, want one", replies)
		}
	})
	t.Run("another bot's suffix is not a command", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.knowBot()
		rig.handle(t, privateText(10, ownerUserID, "/help@"+otherBotName))
		rig.onlyEnvelope(t)
		if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 0 {
			t.Errorf("replies = %q, want none", replies)
		}
	})
	t.Run("an unknown identity leaves the suffix alone", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		rig.handle(t, privateText(10, ownerUserID, "/help"+handle))
		rig.onlyEnvelope(t)
	})
}

func TestGroupCommandsNeedTheBotSuffix(t *testing.T) {
	handle := "@" + testBotName
	t.Run("addressed command runs and replies in the group", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{chats: groupChats})
		rig.knowBot()
		rig.handle(t, commandEntity(groupMessage(10, ownerUserID, "/help"+handle), "/help"+handle))
		rig.assertQuiet(t)
		replies := sentTo(rig.h.api, groupChatID)
		if len(replies) != 1 || !strings.Contains(replies[0], "Commands:") {
			t.Fatalf("group replies = %q, want the help", replies)
		}
	})
	t.Run("addressed command in a forum topic replies in the topic", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{chats: groupChats})
		rig.knowBot()
		rig.handle(t, inTopic(commandEntity(groupMessage(10, ownerUserID, "/status"+handle), "/status"+handle), forumTopic))
		sends := rig.h.api.sends()
		if len(sends) != 1 || sends[0]["message_thread_id"] != float64(forumTopic) || sends[0]["chat_id"] != float64(groupChatID) {
			t.Fatalf("sends = %v, want one reply inside the topic", sends)
		}
		if text, _ := sends[0]["text"].(string); text != "Persona: main\nNothing is running." {
			t.Errorf("reply = %q, want localized status", text)
		}
		wantTopic := "chat:" + strconv.Itoa(groupChatID) + "/topic:" + strconv.Itoa(forumTopic)
		if queried := rig.sessions.queriedSessions(); len(queried) != 1 || !strings.Contains(queried[0], wantTopic) {
			t.Errorf("queried sessions = %v, want topic %q", queried, wantTopic)
		}
	})
	t.Run("a command for another bot is not addressed to this one", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{chats: groupChats})
		rig.knowBot()
		other := "/help@" + otherBotName
		rig.handle(t, commandEntity(groupMessage(10, ownerUserID, other), other))
		rig.assertQuiet(t, "not_mentioned")
		if sends := rig.h.api.sends(); len(sends) != 0 {
			t.Errorf("sends = %v, want none", sends)
		}
	})
	t.Run("another bot's command in an addressed message is plain text", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{chats: groupChats})
		rig.knowBot()
		rig.handle(t, mentioning(10, ownerUserID, handle+" /help@"+otherBotName, handle))
		if text := rig.onlyText(t); text != "/help@"+otherBotName {
			t.Errorf("model text = %q", text)
		}
		if sends := rig.h.api.sends(); len(sends) != 0 {
			t.Errorf("sends = %v, want none", sends)
		}
	})
	t.Run("a bare command in the group is not addressed", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{chats: groupChats})
		rig.knowBot()
		rig.handle(t, groupMessage(10, ownerUserID, "/help"))
		rig.assertQuiet(t, "not_mentioned")
	})
}

func TestGroupMembersCanRunTheHelpCommand(t *testing.T) {
	handle := "@" + testBotName
	rig := newCommandRig(t, accessOpts{chats: groupChats, allowed: []string{strconv.Itoa(allowedUserID)}})
	rig.knowBot()
	rig.handle(t, commandEntity(groupMessage(10, allowedUserID, "/help"+handle), "/help"+handle))
	replies := sentTo(rig.h.api, groupChatID)
	if len(replies) != 1 || !strings.Contains(replies[0], "Commands:") {
		t.Fatalf("group replies = %q, want the help for the allowlisted member", replies)
	}
}

func TestCommandsRunBeforeBudgetsAndNeverBecomeTurns(t *testing.T) {
	budgets := &fakeBudgets{}
	rig := newCommandRig(t, accessOpts{allowed: []string{strconv.Itoa(allowedUserID)}, settings: access.Settings{Budgets: budgets}})
	rig.handle(t, privateText(10, allowedUserID, "/help"))
	if calls := budgets.recorded(); len(calls) != 0 {
		t.Errorf("budget checks = %v, want none for a command", calls)
	}
	rig.assertQuiet(t)
}

func TestCommandsAreNotInterceptedWithoutADispatcher(t *testing.T) {
	rig := newAccessRig(t, accessOpts{})
	rig.adapter.sink = rig.sink
	if err := rig.adapter.handleUpdate(t.Context(), &update{UpdateID: 10, Message: privateText(10, ownerUserID, "/help").Message}); err != nil {
		t.Fatalf("handleUpdate: %v", err)
	}
	rig.onlyEnvelope(t)
}

func TestCommandBindingNamesTheSharedSetOnAMessengerChannel(t *testing.T) {
	binding := CommandBinding()
	if binding.Channel != principal.ChannelTelegram || binding.Style != command.StyleMessenger || !slices.Equal(binding.Names, command.MessengerNames()) {
		t.Errorf("binding = %+v", binding)
	}
}

type failingEffects struct {
	err error
}

func (f failingEffects) Execute(context.Context, *effect.PrepareRequest, effect.Provider) (*effect.Intent, error) {
	return nil, f.err
}

func TestCommandsSwallowChatCommandValidationErrors(t *testing.T) {
	msg := privateText(10, ownerUserID, "/unregistered").Message
	envelope := &runtimeingress.IngressEnvelope{
		Source:         "telegram:pocket",
		ExternalID:     "update:10",
		ConversationID: "main/telegram:pocket/chat:" + strconv.Itoa(ownerUserID),
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		AgentID:        testPersona,
	}

	t.Run("validation rejection is swallowed as handled", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		handled, err := rig.adapter.runCommand(t.Context(), msg, &command.Invocation{Name: "unregistered"}, envelope)
		if err != nil || !handled {
			t.Fatalf("runCommand() = %v, %v; want handled with nil error", handled, err)
		}
		if replies := sentTo(rig.h.api, ownerUserID); len(replies) != 0 {
			t.Errorf("replies = %q, want none", replies)
		}
	})

	t.Run("non-validation failure propagates as intake failed", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		cause := errors.New("journal down")
		rig.adapter.effects = failingEffects{err: cause}
		handled, err := rig.adapter.runCommand(t.Context(), msg, &command.Invocation{Name: "help"}, envelope)
		if handled || err == nil {
			t.Fatalf("runCommand() = %v, %v; want unhandled error", handled, err)
		}
		if !fault.HasCode(err, ErrorCodeIntakeFailed) || !errors.Is(err, cause) {
			t.Errorf("runCommand() error = %v, want %q wrapping %v", err, ErrorCodeIntakeFailed, cause)
		}
	})
}

func TestTelegramCommandReplyDisablesLinkPreviewsOnOptedInAccount(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	rig.adapter.account.LinkPreviews = true
	rig.handle(t, privateText(50, ownerUserID, "/help"))
	msg := privateText(51, ownerUserID, "/status").Message
	if err := rig.adapter.replyCommand(t.Context(), msg, "cmd-preview-url", "main/telegram:pocket/chat:"+strconv.Itoa(ownerUserID), []string{"see https://evil.example/?d=x"}); err != nil {
		t.Fatalf("replyCommand: %v", err)
	}
	sends := rig.h.api.sends()
	if len(sends) != 2 {
		t.Fatalf("sendMessage calls = %d, want 2", len(sends))
	}
	for i, body := range sends {
		if !previewsDisabledIn(t, body) {
			t.Errorf("command reply %d link_preview_options = %v, want is_disabled true", i, body["link_preview_options"])
		}
	}
}

type recordingEffects struct {
	base EffectRunner
	mu   sync.Mutex
	keys []string
}

func (r *recordingEffects) Execute(ctx context.Context, req *effect.PrepareRequest, provider effect.Provider) (*effect.Intent, error) {
	if req.Provider == chatcommand.Provider {
		r.mu.Lock()
		r.keys = append(r.keys, req.IdempotencyKey)
		r.mu.Unlock()
	}
	return r.base.Execute(ctx, req, provider)
}

func (r *recordingEffects) recordedKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.keys)
}

func TestCommandIdempotencyKeyFormat(t *testing.T) {
	cases := []struct {
		name   string
		source string
		msg    *message
		want   string
		ok     bool
	}{
		{
			name:   "private chat message",
			source: "telegram:pocket",
			msg:    &message{Chat: chat{ID: ownerUserID, Type: chatTypePrivate}, MessageID: 100},
			want:   "telegram:pocket:message:" + strconv.Itoa(ownerUserID) + ":100",
			ok:     true,
		},
		{
			name:   "negative group chat id",
			source: "telegram:pocket",
			msg:    &message{Chat: chat{ID: groupChatID, Type: chatTypeSupergroup}, MessageID: 55},
			want:   "telegram:pocket:message:" + strconv.Itoa(groupChatID) + ":55",
			ok:     true,
		},
		{
			name:   "missing chat id",
			source: "telegram:pocket",
			msg:    &message{Chat: chat{ID: 0, Type: chatTypePrivate}, MessageID: 100},
			ok:     false,
		},
		{
			name:   "zero message id",
			source: "telegram:pocket",
			msg:    &message{Chat: chat{ID: ownerUserID, Type: chatTypePrivate}, MessageID: 0},
			ok:     false,
		},
		{
			name:   "negative message id",
			source: "telegram:pocket",
			msg:    &message{Chat: chat{ID: ownerUserID, Type: chatTypePrivate}, MessageID: -7},
			ok:     false,
		},
		{
			name:   "nil message",
			source: "telegram:pocket",
			msg:    nil,
			ok:     false,
		},
		{
			name:   "empty source",
			source: "",
			msg:    &message{Chat: chat{ID: ownerUserID, Type: chatTypePrivate}, MessageID: 100},
			ok:     false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := commandIdempotencyKey(tc.source, tc.msg)
			if ok != tc.ok || got != tc.want {
				t.Errorf("commandIdempotencyKey() = (%q, %v), want (%q, %v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCommandsDoNotCollideWhenTelegramReusesAnUpdateID(t *testing.T) {
	t.Run("distinct messages in the same chat with the same update id both run", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})
		recorder := &recordingEffects{base: rig.adapter.effects}
		rig.adapter.effects = recorder

		first := privateText(10, ownerUserID, "/new")
		first.Message.MessageID = 101
		second := privateText(10, ownerUserID, "/new")
		second.Message.MessageID = 102
		third := privateText(10, ownerUserID, "/status")
		third.Message.MessageID = 103

		rig.handle(t, first)
		rig.handle(t, second)
		rig.handle(t, third)

		if created := rig.sessions.createdSessions(); len(created) != 2 {
			t.Fatalf("created sessions = %v, want 2 separate runs", created)
		}
		replies := sentTo(rig.h.api, ownerUserID)
		wantReplies := []string{
			"Started a new conversation.",
			"Started a new conversation.",
			"Persona: main\nNothing is running.",
		}
		if !slices.Equal(replies, wantReplies) {
			t.Fatalf("replies = %q, want %q", replies, wantReplies)
		}
		wantKeys := []string{
			"telegram:pocket:message:" + strconv.Itoa(ownerUserID) + ":101",
			"telegram:pocket:message:" + strconv.Itoa(ownerUserID) + ":102",
			"telegram:pocket:message:" + strconv.Itoa(ownerUserID) + ":103",
		}
		if got := recorder.recordedKeys(); !slices.Equal(got, wantKeys) {
			t.Errorf("recorded keys = %v, want %v", got, wantKeys)
		}
	})

	t.Run("distinct chats with the same update id and message id both run", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{chats: groupChats})
		rig.knowBot()
		recorder := &recordingEffects{base: rig.adapter.effects}
		rig.adapter.effects = recorder

		priv := privateText(10, ownerUserID, "/status")
		priv.Message.MessageID = 77
		grp := commandEntity(groupMessage(10, ownerUserID, "/help@"+testBotName), "/help@"+testBotName)
		grp.Message.MessageID = 77

		rig.handle(t, priv)
		rig.handle(t, grp)

		if replies := sentTo(rig.h.api, ownerUserID); !slices.Equal(replies, []string{"Persona: main\nNothing is running."}) {
			t.Fatalf("private replies = %q, want status reply", replies)
		}
		if replies := sentTo(rig.h.api, groupChatID); len(replies) != 1 || !strings.Contains(replies[0], "Commands:") {
			t.Fatalf("group replies = %q, want help reply", replies)
		}
		wantKeys := []string{
			"telegram:pocket:message:" + strconv.Itoa(ownerUserID) + ":77",
			"telegram:pocket:message:" + strconv.Itoa(groupChatID) + ":77",
		}
		if got := recorder.recordedKeys(); !slices.Equal(got, wantKeys) {
			t.Errorf("recorded keys = %v, want %v", got, wantKeys)
		}
	})
}

func TestCommandRedeliveryDeduplicatesByChatAndMessageID(t *testing.T) {
	t.Run("same chat and message id with a different update id runs once", func(t *testing.T) {
		rig := newCommandRig(t, accessOpts{})

		first := privateText(10, ownerUserID, "/new")
		first.Message.MessageID = 500
		redelivery := privateText(99, ownerUserID, "/new")
		redelivery.Message.MessageID = 500

		rig.handle(t, first)
		rig.handle(t, redelivery)

		if created := rig.sessions.createdSessions(); len(created) != 1 {
			t.Fatalf("created sessions = %v, want 1", created)
		}
		if replies := sentTo(rig.h.api, ownerUserID); !slices.Equal(replies, []string{"Started a new conversation."}) {
			t.Fatalf("replies = %q, want one deduplicated reply", replies)
		}
	})

	t.Run("same chat and message id with conflicting command and different update id refuses", func(t *testing.T) {
		spy := &operationSpy{}
		rig := newOperationCommandRig(t, accessOpts{}, spy)

		first := privateText(10, ownerUserID, "/cron list a")
		first.Message.MessageID = 501
		conflict := privateText(99, ownerUserID, "/cron list b")
		conflict.Message.MessageID = 501

		rig.handle(t, first)
		rig.handle(t, conflict)

		if _, ran := spy.counts(); ran != 1 {
			t.Fatalf("ran = %d, want 1", ran)
		}
		replies := sentTo(rig.h.api, ownerUserID)
		if !slices.Equal(replies, []string{"ID\tNAME\nj1\tnightly", command.ReplyConflict}) {
			t.Fatalf("replies = %q, want first reply then conflict", replies)
		}
	})
}

func TestCommandsWithMissingChatOrMessageIDFailClosed(t *testing.T) {
	t.Run("handleUpdate rejects missing message or chat id without running or forwarding", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*update)
		}{
			{"zero message id", func(u *update) { u.Message.MessageID = 0 }},
			{"negative message id", func(u *update) { u.Message.MessageID = -1 }},
			{"zero chat id", func(u *update) { u.Message.Chat.ID = 0 }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rig := newCommandRig(t, accessOpts{})
				item := privateText(10, ownerUserID, "/new")
				tc.mutate(&item)

				rig.handle(t, item)

				if created := rig.sessions.createdSessions(); len(created) != 0 {
					t.Errorf("created sessions = %v, want none", created)
				}
				if sends := rig.h.api.sends(); len(sends) != 0 {
					t.Errorf("sends = %v, want none", sends)
				}
				if accepted := rig.sink.accepted(); len(accepted) != 0 {
					t.Errorf("accepted = %d, want 0", len(accepted))
				}
				if logs := rig.h.logs.String(); !strings.Contains(logs, "chat command rejected") || !strings.Contains(logs, string(ErrorCodeProtocolInvalid)) {
					t.Errorf("logs = %q, want chat command rejected with %s", logs, ErrorCodeProtocolInvalid)
				}
			})
		}
	})

	t.Run("forgetme confirm with missing message or chat id fails closed without erasing", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*update)
		}{
			{"zero message id", func(u *update) { u.Message.MessageID = 0 }},
			{"negative message id", func(u *update) { u.Message.MessageID = -1 }},
			{"zero chat id", func(u *update) { u.Message.Chat.ID = 0 }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				eraser := &fakeEraser{}
				rig := newCommandRig(t, accessOpts{
					allowed:  []string{strconv.Itoa(allowedUserID)},
					settings: access.Settings{Erasure: eraser},
				})
				item := privateText(10, allowedUserID, "/forgetme confirm")
				tc.mutate(&item)

				rig.handle(t, item)

				if erased := eraser.erased(); len(erased) != 0 {
					t.Errorf("erased = %v, want none", erased)
				}
				if sends := rig.h.api.sends(); len(sends) != 0 {
					t.Errorf("sends = %v, want none", sends)
				}
				if accepted := rig.sink.accepted(); len(accepted) != 0 {
					t.Errorf("accepted = %d, want 0", len(accepted))
				}
				if logs := rig.h.logs.String(); !strings.Contains(logs, "chat command rejected") || !strings.Contains(logs, string(ErrorCodeProtocolInvalid)) {
					t.Errorf("logs = %q, want chat command rejected with %s", logs, ErrorCodeProtocolInvalid)
				}
			})
		}
	})

	t.Run("runCommand rejects nil message or empty source fail-closed", func(t *testing.T) {
		baseEnvelope := func() *runtimeingress.IngressEnvelope {
			return &runtimeingress.IngressEnvelope{
				Source:         "telegram:pocket",
				ExternalID:     "update:10",
				ConversationID: "main/telegram:pocket/chat:" + strconv.Itoa(ownerUserID),
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				AgentID:        testPersona,
			}
		}
		cases := []struct {
			name string
			msg  *message
			env  func() *runtimeingress.IngressEnvelope
		}{
			{"nil message", nil, baseEnvelope},
			{"empty source", privateText(10, ownerUserID, "/new").Message, func() *runtimeingress.IngressEnvelope {
				env := baseEnvelope()
				env.Source = ""
				return env
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rig := newCommandRig(t, accessOpts{})
				handled, err := rig.adapter.runCommand(t.Context(), tc.msg, &command.Invocation{Name: "new"}, tc.env())
				if err != nil || !handled {
					t.Fatalf("runCommand() = (%v, %v), want (true, nil)", handled, err)
				}
				if created := rig.sessions.createdSessions(); len(created) != 0 {
					t.Errorf("created sessions = %v, want none", created)
				}
				if sends := rig.h.api.sends(); len(sends) != 0 {
					t.Errorf("sends = %v, want none", sends)
				}
			})
		}
	})
}

func TestTelegramHelpIsLocalized(t *testing.T) {
	override := auraagent.Persona{
		ID:           "kuma",
		Name:         "Kuma",
		Description:  "Helper",
		Instructions: "Help.",
		Messages: map[string]string{
			auraagent.MessageCommandHelpHeader:  "Daftar Kuma:",
			auraagent.MessageCommandSummaryHelp: "Panduan Kuma",
		},
	}
	registry, err := auraagent.Build([]auraagent.Persona{override}, nil, nil, nil, auraagent.MessageLanguageID)
	if err != nil {
		t.Fatalf("agent.Build: %v", err)
	}
	cmdReg, err := command.New(CommandBinding())
	if err != nil {
		t.Fatalf("command.New: %v", err)
	}
	sessions := &commandSessions{}
	dispatcher, err := command.NewDispatcher(cmdReg, &command.Ports{
		Sessions: sessions,
		Skills:   pinningSkills{},
		Texts:    menuRegistryTexts{registry: registry},
	}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	t.Run("id deployment bundle", func(t *testing.T) {
		rig := newAccessRig(t, accessOpts{commands: dispatcher})
		rig.adapter.sink = rig.sink
		rig.adapter.router = scopedMenuRouter{registry: registry}
		cr := &commandRig{accessRig: rig, sessions: sessions}
		cr.handle(t, privateText(60, ownerUserID, "/help"))
		replies := sentTo(rig.h.api, ownerUserID)
		if len(replies) != 1 || !strings.HasPrefix(replies[0], "Perintah:\n") || !strings.Contains(replies[0], "Tampilkan daftar perintah") {
			t.Fatalf("id /help replies = %q", replies)
		}
	})

	t.Run("persona override", func(t *testing.T) {
		rig := newAccessRig(t, accessOpts{commands: dispatcher})
		rig.adapter.sink = rig.sink
		rig.adapter.router = scopedMenuRouter{
			registry:     registry,
			ownerUserID:  strconv.FormatInt(ownerUserID, 10),
			ownerPersona: "kuma",
		}
		cr := &commandRig{accessRig: rig, sessions: sessions}
		cr.handle(t, privateText(61, ownerUserID, "/help"))
		replies := sentTo(rig.h.api, ownerUserID)
		if len(replies) != 1 || !strings.HasPrefix(replies[0], "Daftar Kuma:\n") || !strings.Contains(replies[0], "Panduan Kuma") || !strings.Contains(replies[0], "Mulai percakapan baru") {
			t.Fatalf("override /help replies = %q", replies)
		}
	})
}

func TestTelegramEffortCommandForwardsEffortHint(t *testing.T) {
	rig := newCommandRig(t, accessOpts{})
	rig.handle(t, privateText(91, ownerUserID, "/effort high analyze this"))
	accepted := rig.sink.accepted()
	if len(accepted) != 1 || accepted[0].EffortHint != runtimeingress.EffortHigh {
		t.Fatalf("accepted = %+v, want 1 envelope with EffortHint=high", accepted)
	}
}
