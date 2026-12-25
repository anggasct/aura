package appchannel

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/toolbroker/ask"
)

func TestToApprovalViewDecodesAskJSONSetsFullViewAndFallsBackOnEmpty(t *testing.T) {
	t.Parallel()

	fullArgs := strings.Repeat("X", 4096)
	withAsk := &durable.ApprovalCard{
		TokenID:           "tok-1",
		ApprovalID:        "apr-1",
		Kind:              durable.ApprovalKindTurn,
		ToolName:          "write_file",
		ToolVersion:       "v1",
		ArgumentsDigest:   strings.Repeat("b", 64),
		CardText:          `{"path":"doc.md"}`,
		FullArgumentsText: &fullArgs,
		State:             durable.ApprovalCardStatePending,
		AskJSON:           `{"title":"Change doc.md?","detail":"path: doc.md","detail_truncated":true}`,
	}
	listView := toApprovalView(withAsk, false)
	if !listView.FullViewRequired {
		t.Fatal("expected listView.FullViewRequired = true when FullArgumentsText != nil")
	}
	if listView.FullArguments != "" {
		t.Fatal("expected listView.FullArguments to stay empty on list view")
	}
	var decoded ask.Card
	if err := json.Unmarshal(listView.Ask, &decoded); err != nil {
		t.Fatalf("unmarshal listView.Ask: %v", err)
	}
	if decoded.Title != "Change doc.md?" || !decoded.DetailTruncated {
		t.Fatalf("decoded ask = %+v", decoded)
	}

	detailView := toApprovalView(withAsk, true)
	if detailView.FullArguments != fullArgs {
		t.Fatalf("detailView.FullArguments len = %d, want %d", len(detailView.FullArguments), len(fullArgs))
	}

	legacy := &durable.ApprovalCard{
		TokenID:         "tok-legacy",
		ApprovalID:      "apr-legacy",
		Kind:            durable.ApprovalKindTurn,
		ToolName:        "exec",
		ToolVersion:     "v1",
		ArgumentsDigest: strings.Repeat("c", 64),
		CardText:        `{"command":"ls"}`,
		TaintSource:     "web page",
		State:           durable.ApprovalCardStatePending,
	}
	legacyView := toApprovalView(legacy, false)
	var fallback ask.Card
	if err := json.Unmarshal(legacyView.Ask, &fallback); err != nil {
		t.Fatalf("unmarshal fallback ask: %v", err)
	}
	if fallback.Title == "" || !strings.Contains(fallback.Detail, "ls") || !fallback.Outside {
		t.Fatalf("unexpected fallback ask card: %+v", fallback)
	}

	longCardText := strings.Repeat("L", 3000)
	longLegacy := &durable.ApprovalCard{
		TokenID:         "tok-legacy-long",
		ApprovalID:      "apr-legacy-long",
		Kind:            durable.ApprovalKindTurn,
		ToolName:        "write_file",
		ToolVersion:     "v1",
		ArgumentsDigest: strings.Repeat("d", 64),
		CardText:        longCardText,
		State:           durable.ApprovalCardStatePending,
	}
	longListView := toApprovalView(longLegacy, false)
	if !longListView.FullViewRequired || longListView.FullArguments != "" {
		t.Fatalf("long legacy list view: fullView=%v fullArgsLen=%d, want true and 0", longListView.FullViewRequired, len(longListView.FullArguments))
	}
	longDetailView := toApprovalView(longLegacy, true)
	if !longDetailView.FullViewRequired || longDetailView.FullArguments != longCardText {
		t.Fatalf("long legacy detail view: fullView=%v fullArgsLen=%d, want true and %d", longDetailView.FullViewRequired, len(longDetailView.FullArguments), len(longCardText))
	}
}
