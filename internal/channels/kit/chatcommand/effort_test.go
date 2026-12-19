package chatcommand

import (
	"log/slog"
	"testing"

	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func TestExecuteEffortCommandReceipt(t *testing.T) {
	registry, err := command.New(command.Binding{Channel: testChannel, Style: command.StyleMessenger, Names: command.MessengerNames()})
	if err != nil {
		t.Fatalf("command.New: %v", err)
	}
	dispatcher, err := command.NewDispatcher(registry, &command.Ports{Sessions: noSessions{}}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}

	for _, tc := range []struct {
		line string
		want runtimeingress.EffortLevel
	}{
		{"/effort high analyze this", runtimeingress.EffortHigh},
		{"/effort off quick reply", runtimeingress.EffortOff},
		{"/effort auto normal reply", runtimeingress.EffortAuto},
	} {
		inv, ok := command.Parse(tc.line)
		if !ok {
			t.Fatalf("Parse(%q) failed", tc.line)
		}
		outcome, err := Execute(t.Context(), &Run{
			Effects:        &scriptedEffects{invoke: true},
			Dispatcher:     dispatcher,
			Logger:         slog.New(slog.DiscardHandler),
			Caller:         &command.Caller{Channel: testChannel, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, ConversationKey: "conv", SessionID: "sess", AgentID: "main"},
			Invocation:     &inv,
			IdempotencyKey: "src:effort:" + tc.line,
			EffectSession:  "sess",
		})
		if err != nil {
			t.Fatalf("Execute(%q): %v", tc.line, err)
		}
		if outcome.Receipt == nil || !outcome.Receipt.Turn || outcome.Receipt.EffortHint != tc.want {
			t.Fatalf("Execute(%q) receipt = %+v, want Turn=true EffortHint=%q", tc.line, outcome.Receipt, tc.want)
		}
	}
}
