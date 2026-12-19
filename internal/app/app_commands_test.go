package app

import (
	"regexp"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestAppCommandSessionsCreateNativeSessionsAndRefuseForeignOnes(t *testing.T) {
	t.Parallel()
	sessions, events, _, _ := newCommandStore(t)
	seedCommandSession(t, sessions, "main/app/abcdefghijklmnopqrstuvwxyz", principal.OwnerID, "main")
	seedCommandSession(t, sessions, "main/app/zzzzzzzzzzzzzzzzzzzzzzzzzz", "discord:222", "main")
	seedCommandSession(t, sessions, "cron:daily", principal.OwnerID, "main")
	port := &appCommandSessions{sessions: sessions, events: events}
	caller := &command.Caller{Channel: appchannel.CommandChannel, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, SessionID: "main/app/abcdefghijklmnopqrstuvwxyz", AgentID: "main", Direct: true}

	created, err := port.Create(t.Context(), caller)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !regexp.MustCompile(`^main/app/[a-z2-7]{26}$`).MatchString(created.ID) || created.OwnerID != principal.OwnerID {
		t.Fatalf("created = %+v", created)
	}
	stored, err := sessions.Get(t.Context(), created.ID)
	if err != nil || stored.Origin != "app" || stored.OwnerID != principal.OwnerID {
		t.Fatalf("stored = %+v %v", stored, err)
	}
	if sess, err := port.Switch(t.Context(), caller, created.ID); err != nil || sess.ID != created.ID {
		t.Fatalf("Switch own = %+v %v", sess, err)
	}
	for _, id := range []string{"main/app/zzzzzzzzzzzzzzzzzzzzzzzzzz", "cron:daily", "main/app/missingmissingmissingmiss"} {
		if _, err := port.Switch(t.Context(), caller, id); !isNotSwitchable(err) {
			t.Errorf("Switch(%s) err = %v, want not switchable", id, err)
		}
	}
}

func TestChatCommandDispatcherBindsTheAppChannelWithOperationGroups(t *testing.T) {
	t.Parallel()
	dispatcher, err := newChatCommandDispatcher(&chatCommandDeps{
		turns: &deferredCommandTurns{}, skills: &deferredCommandSkills{}, operations: &deferredCommandOperations{},
		recorder: wireRecorder{}, catalogs: operationCatalogs(),
	})
	if err != nil {
		t.Fatalf("newChatCommandDispatcher: %v", err)
	}
	registry := dispatcher.Registry()
	for _, name := range []string{"help", "status", "session", "new", "cancel", "skill", "fast", "deep", "cron", "memory", "plugin"} {
		if !registry.Bound(appchannel.CommandChannel, name) {
			t.Errorf("/%s is not bound on the app channel", name)
		}
	}
	if registry.Bound(appchannel.CommandChannel, command.NameForgetMe) {
		t.Error("/forgetme must not be bound on the owner app")
	}
	if !registry.Recognized(appchannel.CommandChannel, "exit") || registry.Bound(appchannel.CommandChannel, "exit") {
		t.Error("/exit must be recognized as terminal-only, never bound")
	}
}
