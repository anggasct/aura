package command

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/principal"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

func TestFastAndDeepCommandsOwnerOnly(t *testing.T) {
	reg, err := New(
		Binding{Channel: ChannelTerminal, Style: StyleTerminal, Names: []string{"fast", "deep"}},
		Binding{Channel: "telegram", Style: StyleMessenger, Names: MessengerNames()},
	)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	dispatcher, err := NewDispatcher(reg, &Ports{Sessions: &spyPorts{}}, nil)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	owner := &Caller{Channel: ChannelTerminal, PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Direct: true}
	guest := &Caller{Channel: "telegram", PrincipalID: "telegram:guest", Class: principal.ClassPublic, Direct: true}

	fastRes := dispatcher.Execute(t.Context(), owner, &Invocation{Name: "fast", Args: []string{"hello", "world"}, Text: "/fast hello world"})
	if fastRes.Code != "" || fastRes.Turn == nil || fastRes.Turn.TierHint != runtimeingress.TierHintFast || fastRes.Turn.Text != "hello world" {
		t.Fatalf("owner /fast = %+v, want TurnStart{Text: hello world, TierHint: fast}", fastRes)
	}
	deepRes := dispatcher.Execute(t.Context(), owner, &Invocation{Name: "deep", Args: []string{"analyze", "this"}, Text: "/deep analyze this"})
	if deepRes.Code != "" || deepRes.Turn == nil || deepRes.Turn.TierHint != runtimeingress.TierHintDeep || deepRes.Turn.Text != "analyze this" {
		t.Fatalf("owner /deep = %+v, want TurnStart{Text: analyze this, TierHint: deep}", deepRes)
	}

	for _, name := range []string{"fast", "deep"} {
		denied := dispatcher.Execute(t.Context(), guest, &Invocation{Name: name, Args: []string{"hi"}, Text: "/" + name + " hi"})
		if denied.Code != ErrorCodeDenied || denied.Turn != nil {
			t.Errorf("guest /%s = %+v, want ErrorCodeDenied and nil Turn", name, denied)
		}
	}
}
