package memory

import (
	"testing"

	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/turn"
)

// General knows only what Aura puts into the task: nothing from another chat is
// recalled for it, even when its persona were given something to read.
func TestGeneralRecallsAndStoresNothing(t *testing.T) {
	const marker = "marker-from-another-chat"
	store := newFakeDocumentStore()
	sink := &observationSink{}
	service := providerService(t, store, sink)
	seedProviderDocument(t, service, "sess-other", 1, "the nightly backup "+marker)
	provider, err := NewProvider(service, &ProviderConfig{Scopes: staticScopes{"main": {"main"}, auraagent.GeneralID: {"main"}}})
	if err != nil {
		t.Fatalf("NewProvider(): %v", err)
	}
	request := turnRequest("sess-work", "nightly backup")
	if evidence, err := provider.RecallTurn(t.Context(), request); err != nil || evidence == nil {
		t.Fatalf("Aura recalls the document: evidence = %+v, err = %v", evidence, err)
	}
	request.AgentID = auraagent.GeneralID
	evidence, err := provider.RecallTurn(t.Context(), request)
	if err != nil || evidence != nil {
		t.Fatalf("General recall = %+v, %v; want nothing", evidence, err)
	}

	before := len(store.records)
	events := []turn.Event{{
		ID: "ev-general", SessionID: "sess-work", Sequence: 2, Author: "user", Kind: "turn.message",
		Payload: messagePayload(t, "user", "remember "+marker, false),
	}}
	if err := runAfterTurn(t.Context(), service, nil, nil, nil, request, events); err != nil {
		t.Fatalf("runAfterTurn: %v", err)
	}
	if len(store.records) != before {
		t.Fatalf("documents = %d after a turn of General, want %d", len(store.records), before)
	}
}
