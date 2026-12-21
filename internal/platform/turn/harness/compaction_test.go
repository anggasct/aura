package harness

import (
	"context"
	"errors"
	"github.com/anggasct/aura/internal/platform/llm"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	auratools "github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type stubCompactor struct {
	res     *CompactionResult
	err     error
	lastReq *CompactionRequest
}

func (s *stubCompactor) Compact(_ context.Context, req *CompactionRequest) (*CompactionResult, error) {
	s.lastReq = req
	if s.err != nil {
		return nil, s.err
	}
	return s.res, nil
}

func TestCompactWithJournalRejectsCorruptPayloads(t *testing.T) {
	priorRow := turn.Event{ID: "ev-1", Sequence: 1, TurnID: "t1", Kind: turnstore.EventKindMessage}
	priorEvent := &llm.Event{
		ID:     "ev-1",
		Author: "aura",
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{Text: "plain"},
					{FunctionResponse: &llm.FunctionResponse{ID: "call_1", Name: "fs_read", Response: map[string]any{"output": "big"}}},
				},
			},
		},
	}
	nilContentEvent := &llm.Event{ID: "ev-2", Author: "aura"}
	priorBySeq := map[uint64]*llm.Event{1: priorEvent, 2: nilContentEvent}

	cases := map[string]struct {
		raw   string
		prior []turn.Event
	}{
		"null":                        {raw: `null`, prior: []turn.Event{priorRow}},
		"empty object":                {raw: `{}`, prior: []turn.Event{priorRow}},
		"empty items with prior":      {raw: `{"items":[]}`, prior: []turn.Event{priorRow}},
		"invalid json":                {raw: `{broken`, prior: []turn.Event{priorRow}},
		"unknown kind":                {raw: `{"items":[{"kind":"bogus"}]}`, prior: []turn.Event{priorRow}},
		"missing sequence":            {raw: `{"items":[{"kind":"event"}]}`, prior: []turn.Event{priorRow}},
		"unknown sequence":            {raw: `{"items":[{"kind":"event","sequence":99}]}`, prior: []turn.Event{priorRow}},
		"empty summary id":            {raw: `{"items":[{"kind":"summary","summary_text":"hello"}]}`, prior: []turn.Event{priorRow}},
		"empty summary text":          {raw: `{"items":[{"kind":"summary","summary_id":"ctxsum-1"}]}`, prior: []turn.Event{priorRow}},
		"negative part index":         {raw: `{"items":[{"kind":"event","sequence":1,"projections":[{"part_index":-1}]}]}`, prior: []turn.Event{priorRow}},
		"out of range part index":     {raw: `{"items":[{"kind":"event","sequence":1,"projections":[{"part_index":5}]}]}`, prior: []turn.Event{priorRow}},
		"non function response part":  {raw: `{"items":[{"kind":"event","sequence":1,"projections":[{"part_index":0}]}]}`, prior: []turn.Event{priorRow}},
		"projected event nil content": {raw: `{"items":[{"kind":"event","sequence":2,"projections":[{"part_index":0}]}]}`, prior: []turn.Event{priorRow}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			inv := &journalInvocation{journal: map[string][]byte{"compact-1": []byte(tc.raw)}}
			ctx := scopedContext(t, inv)
			cfg := &sessionCompaction{
				compactor: &stubCompactor{err: errors.New("should replay from journal")},
				turnID:    "turn-live",
			}
			res, err := compactWithJournal(ctx, cfg, "sess-1", 1, tc.prior, nil, nil)
			if err == nil {
				_, err = materializeCompactedEvents(res, priorBySeq)
			}
			if err == nil {
				t.Fatalf("expected error for corrupt payload %s, got nil", tc.raw)
			}
			if !fault.HasCode(err, turn.ErrorCodeRuntimeInternal) {
				t.Errorf("err = %v, want code %s", err, turn.ErrorCodeRuntimeInternal)
			}
		})
	}
}

func TestCompactionToolTextIncludesPriorLoadedOperations(t *testing.T) {
	db, sessions, eventStore := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-op-tooltext")
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	appendMessage := func(turnID string, ev *llm.Event) {
		re, err := turnstore.RuntimeEventFromLLM("sess-op-tooltext", turnID, ev)
		if err != nil {
			t.Fatalf("RuntimeEventFromLLM: %v", err)
		}
		if _, err := eventStore.AppendSequenced(t.Context(), "sess-op-tooltext", &re); err != nil {
			t.Fatalf("AppendSequenced: %v", err)
		}
	}
	appendMessage("prior-1", &llm.Event{
		ID: "op-call-1", Timestamp: base, InvocationID: "inv-1", Author: "aura",
		LLMResponse: llm.LLMResponse{Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{{
			FunctionCall: &llm.FunctionCall{ID: "call_prior_search", Name: auratools.OperationSearchToolName, Args: map[string]any{"group": "notes"}},
		}}}},
	})
	appendMessage("prior-1", &llm.Event{
		ID: "op-resp-1", Timestamp: base.Add(time.Second), InvocationID: "inv-1", Author: "aura",
		LLMResponse: llm.LLMResponse{Content: &llm.Content{Role: llm.RoleUser, Parts: []*llm.Part{{
			FunctionResponse: &llm.FunctionResponse{
				ID:       "call_prior_search",
				Name:     auratools.OperationSearchToolName,
				Response: map[string]any{"loaded": []any{"aura_notes_create"}},
			},
		}}}},
	})

	loadedTool, err := NewFunctionTool(
		"aura_notes_create",
		"Create a structured note entry",
		nil,
		func(context.Context, *CallMeta, map[string]any) (map[string]any, error) { return map[string]any{}, nil },
	)
	if err != nil {
		t.Fatalf("NewFunctionTool: %v", err)
	}

	compactor := &stubCompactor{
		res: &CompactionResult{
			Items: []CompactionItem{
				{Kind: CompactionItemEvent, Sequence: 1},
				{Kind: CompactionItemEvent, Sequence: 2},
			},
		},
	}
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	svc.compaction = &sessionCompaction{
		compactor: compactor,
		turnID:    "turn-2",
		operationPlan: &operationPlan{
			visible: func(name string) bool { return name == "aura_notes_create" },
		},
		operationBinding: &operationBinding{
			tools: map[string]Tool{"aura_notes_create": loadedTool},
		},
	}

	got, err := svc.Get(t.Context(), "sess-op-tooltext")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	userEv := &llm.Event{
		ID:     "turn-2-u",
		Author: userAuthor,
		LLMResponse: llm.LLMResponse{
			Content: llm.NewContentFromText("create a note", llm.RoleUser),
		},
	}
	if err := svc.AppendEvent(t.Context(), got, userEv); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if _, err := svc.CurrentEvents("sess-op-tooltext"); err != nil {
		t.Fatalf("CurrentEvents: %v", err)
	}
	if compactor.lastReq == nil {
		t.Fatal("compactor was not called")
	}
	if !strings.Contains(compactor.lastReq.ToolText, "aura_notes_create") {
		t.Errorf("ToolText = %q, want prior loaded operation tool included", compactor.lastReq.ToolText)
	}
}

func TestTurnMessageEventsLoadErrorPropagatesOnLenAndAt(t *testing.T) {
	wantErr := errors.New("session store read failed")
	for _, method := range []string{"Len", "At", "All"} {
		t.Run(method, func(t *testing.T) {
			var reported error
			events := &sessionEventsView{
				load: func() ([]*llm.Event, error) {
					return nil, wantErr
				},
				onErr: func(err error) {
					reported = err
				},
			}
			switch method {
			case "Len":
				if n := events.Len(); n != 0 {
					t.Errorf("Len() = %d, want 0", n)
				}
			case "At":
				if ev := events.At(0); ev != nil {
					t.Errorf("At(0) = %v, want nil", ev)
				}
			case "All":
				for range events.All() {
					t.Fatal("All() yielded event despite load error")
				}
			}
			if !errors.Is(reported, wantErr) {
				t.Errorf("reported error = %v, want %v", reported, wantErr)
			}
		})
	}
}

func TestCloneEventWithProjectionsValidatesInputs(t *testing.T) {
	ev := &llm.Event{
		ID:     "ev-valid",
		Author: "aura",
		LLMResponse: llm.LLMResponse{
			Content: &llm.Content{
				Role: llm.RoleUser,
				Parts: []*llm.Part{
					{FunctionResponse: &llm.FunctionResponse{ID: "call_1", Name: "fs_read", Response: map[string]any{"output": "large"}}},
				},
			},
		},
	}
	cloned, err := cloneEventWithProjections(ev, []CompactionToolProjection{{
		PartIndex:   0,
		Digest:      strings.Repeat("a", 64),
		Bytes:       500,
		Excerpt:     "ex",
		RefSequence: 3,
	}})
	if err != nil {
		t.Fatalf("cloneEventWithProjections valid: %v", err)
	}
	if cloned.Content.Parts[0].FunctionResponse.Response["projected"] != true {
		t.Errorf("cloned response = %+v", cloned.Content.Parts[0].FunctionResponse.Response)
	}
	if ev.Content.Parts[0].FunctionResponse.Response["output"] != "large" {
		t.Errorf("original event mutated: %+v", ev.Content.Parts[0].FunctionResponse.Response)
	}
}

type countingCompactor struct {
	calls int
	used  int
	eff   int
}

func (c *countingCompactor) Compact(_ context.Context, req *CompactionRequest) (*CompactionResult, error) {
	c.calls++
	items := make([]CompactionItem, 0, len(req.PriorEvents))
	for i := range req.PriorEvents {
		items = append(items, CompactionItem{Kind: CompactionItemEvent, Sequence: req.PriorEvents[i].Sequence})
	}
	return &CompactionResult{
		Items:      items,
		Compacted:  false,
		UsedTokens: c.used,
		Effective:  c.eff,
	}, nil
}

func TestMidTurnCompactionSkipsNoOpScansBelowHighWaterAndRunsWhenThresholdCrossed(t *testing.T) {
	db, sessions, eventStore := newSessionTestDB(t)
	mustCreateSession(t, db, "sess-midturn-skip")
	priorEv := &llm.Event{
		ID: "prior-1", Timestamp: time.Now().UTC(), InvocationID: "inv-0", Author: userAuthor,
		LLMResponse: llm.LLMResponse{Content: llm.NewContentFromText("prior hello", llm.RoleUser)},
	}
	re, err := turnstore.RuntimeEventFromLLM("sess-midturn-skip", "turn-0", priorEv)
	if err != nil {
		t.Fatalf("RuntimeEventFromLLM: %v", err)
	}
	if _, err := eventStore.AppendSequenced(t.Context(), "sess-midturn-skip", &re); err != nil {
		t.Fatalf("AppendSequenced: %v", err)
	}

	compactor := &countingCompactor{used: 100, eff: 1000}
	svc, err := NewSessionService(sessions)
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	svc.compaction = &sessionCompaction{
		compactor:      compactor,
		turnID:         "turn-1",
		highWaterRatio: 0.90,
	}

	inv := &journalInvocation{}
	ctx := scopedContext(t, inv)
	sess, err := svc.Get(ctx, "sess-midturn-skip")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	userEv := &llm.Event{
		ID: "u1", Author: userAuthor,
		LLMResponse: llm.LLMResponse{Content: llm.NewContentFromText("check files", llm.RoleUser)},
	}
	if err := svc.AppendEvent(ctx, sess, userEv); err != nil {
		t.Fatalf("AppendEvent u1: %v", err)
	}
	if _, err := svc.CurrentEvents("sess-midturn-skip"); err != nil {
		t.Fatalf("CurrentEvents step 1: %v", err)
	}
	if compactor.calls != 1 {
		t.Fatalf("compactor calls on turn start = %d, want 1", compactor.calls)
	}

	callEv := &llm.Event{
		ID: "m1", Author: "aura",
		LLMResponse: llm.LLMResponse{Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{
			{FunctionCall: &llm.FunctionCall{ID: "c1", Name: "read_file", Args: map[string]any{"path": "a.txt"}}},
		}}},
	}
	respEv := &llm.Event{
		ID: "r1", Author: "aura",
		LLMResponse: llm.LLMResponse{Content: &llm.Content{Role: llm.RoleUser, Parts: []*llm.Part{
			{FunctionResponse: &llm.FunctionResponse{ID: "c1", Name: "read_file", Response: map[string]any{"body": "short"}}},
		}}},
	}
	if err := svc.AppendEvent(ctx, sess, callEv); err != nil {
		t.Fatalf("AppendEvent callEv: %v", err)
	}
	if err := svc.AppendEvent(ctx, sess, respEv); err != nil {
		t.Fatalf("AppendEvent respEv: %v", err)
	}
	if _, err := svc.CurrentEvents("sess-midturn-skip"); err != nil {
		t.Fatalf("CurrentEvents step 2: %v", err)
	}
	if compactor.calls != 1 {
		t.Fatalf("compactor calls after small tool round = %d, want 1 (skipped below high-water)", compactor.calls)
	}
	if _, exists := inv.journal["compact-2"]; exists {
		t.Fatal("compact-2 was journaled despite being well below high-water")
	}

	bigCallEv := &llm.Event{
		ID: "m2", Author: "aura",
		LLMResponse: llm.LLMResponse{Content: &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{
			{FunctionCall: &llm.FunctionCall{ID: "c2", Name: "read_file", Args: map[string]any{"path": "big.txt"}}},
		}}},
	}
	bigRespEv := &llm.Event{
		ID: "r2", Author: "aura",
		LLMResponse: llm.LLMResponse{Content: &llm.Content{Role: llm.RoleUser, Parts: []*llm.Part{
			{FunctionResponse: &llm.FunctionResponse{ID: "c2", Name: "read_file", Response: map[string]any{"body": strings.Repeat("x", 4000)}}},
		}}},
	}
	if err := svc.AppendEvent(ctx, sess, bigCallEv); err != nil {
		t.Fatalf("AppendEvent bigCallEv: %v", err)
	}
	if err := svc.AppendEvent(ctx, sess, bigRespEv); err != nil {
		t.Fatalf("AppendEvent bigRespEv: %v", err)
	}
	if _, err := svc.CurrentEvents("sess-midturn-skip"); err != nil {
		t.Fatalf("CurrentEvents step 3: %v", err)
	}
	if compactor.calls != 2 {
		t.Fatalf("compactor calls after crossing high-water = %d, want 2", compactor.calls)
	}
	if _, exists := inv.journal["compact-2"]; !exists {
		t.Fatal("compact-2 was not journaled after crossing high-water")
	}
}
