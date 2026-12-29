package child

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type recordingTurnRunner struct {
	calls atomic.Int32
}

func (r *recordingTurnRunner) Execute(_ context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	r.calls.Add(1)
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{}, nil)
	}
}

func TestChildTurnsInheritParentClass(t *testing.T) {
	cases := map[string]struct {
		owner string
		class principal.Class
	}{
		"owner parent":   {owner: principal.OwnerID, class: principal.ClassOwner},
		"trusted parent": {owner: "discord:111", class: principal.ClassTrusted},
		"legacy parent":  {owner: "cron", class: principal.ClassTrusted},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			req := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{ownerID: tc.owner})
			if req.PrincipalID != tc.owner || req.PrincipalClass != tc.class {
				t.Fatalf("child principal = %q/%q, want %q/%q", req.PrincipalID, req.PrincipalClass, tc.owner, tc.class)
			}
			if req.TurnID != "ch-1:g1" || req.IdempotencyKey != "ch-1:g1" {
				t.Fatalf("child turn id = %q/%q, want ch-1:g1", req.TurnID, req.IdempotencyKey)
			}
			if req.ToolRestriction == nil || len(req.ToolRestriction.Allowed) != 0 {
				t.Fatalf("child ToolRestriction = %+v, want non-nil empty slice", req.ToolRestriction)
			}
		})
	}
	if req := childTurnRequest("sess-child-1", "", 2, "work", time.Time{}, &childProjection{ownerID: principal.OwnerID}); req.TurnID != "sess-child-1:g2" || req.IdempotencyKey != "sess-child-1:g2" {
		t.Fatalf("anonymous child turn = %+v, want session-keyed generation ids", req)
	}
}

func TestChildTurnsInheritParentTaintOnlyWhenParentIsTainted(t *testing.T) {
	clean := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{
		ownerID:       principal.OwnerID,
		parentTainted: false,
		grants:        []Grant{{Capability: "read_file"}},
		maxTokens:     1000,
		tokensUsed:    250,
		maxTools:      5,
	})
	if clean.Origin != turn.OriginChild || clean.Tainted() {
		t.Fatalf("clean child turn origin = %q tainted = %v, want child and clean", clean.Origin, clean.Tainted())
	}
	if clean.Budget.MaxTokens != 750 || clean.Budget.MaxTools != 5 {
		t.Fatalf("clean child budget = %+v, want remaining 750 tokens and 5 tools", clean.Budget)
	}
	if clean.ToolRestriction == nil || !slices.Equal(clean.ToolRestriction.Allowed, []string{"read_file"}) {
		t.Fatalf("clean child ToolRestriction = %+v, want [read_file]", clean.ToolRestriction)
	}

	tainted := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{
		ownerID:           principal.OwnerID,
		parentTainted:     true,
		parentTaintSource: "tool_result",
	})
	mark, isTainted := tainted.AdmissionTaint()
	if !isTainted || mark.Source != turn.TaintSourceParentChild || mark.Label() != "parent conversation" {
		t.Fatalf("tainted child AdmissionTaint() = (%+v, %v), want TaintSourceParentChild", mark, isTainted)
	}
}

func TestChildTurnRequestUsesRequestedGenerationNotRowGeneration(t *testing.T) {
	req := childTurnRequest("sess-child-1", "ch-1", 1, "work", time.Now().Add(time.Minute), &childProjection{
		ownerID:    principal.OwnerID,
		generation: 2,
	})
	if req.TurnID != "ch-1:g1" || req.IdempotencyKey != "ch-1:g1" {
		t.Fatalf("stale generation TurnID = %q / %q, want ch-1:g1", req.TurnID, req.IdempotencyKey)
	}
}

func TestSessionRunnerAbortsSupersededGeneration(t *testing.T) {
	store, db := newTestStore(t)
	ctx := t.Context()
	sessions := turnstore.NewSessionService(db)
	events := turnstore.NewEventStore(db)
	run := testChildRun("ch-stale")
	run.Generation = 2
	run.State = StatusRunning
	seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
	if err := store.InsertRun(ctx, run); err != nil {
		t.Fatalf("InsertRun: %v", err)
	}
	turns := &recordingTurnRunner{}
	runner, err := NewSessionRunner(&SessionRunnerDeps{
		Store:    store,
		Sessions: sessions,
		Events:   events,
		Turns:    turns,
	})
	if err != nil {
		t.Fatalf("NewSessionRunner: %v", err)
	}
	_, err = runner.RunSession(ctx, &RunRequest{
		ChildID:    run.ID,
		SessionID:  run.ChildSessionID,
		Generation: 1,
		Deadline:   time.Now().UTC().Add(time.Minute),
		Task:       "stale gen work",
	})
	if !errors.Is(err, errGenerationSuperseded) {
		t.Fatalf("RunSession superseded gen = %v, want %v", err, errGenerationSuperseded)
	}
	if got := turns.calls.Load(); got != 0 {
		t.Fatalf("TurnRunner calls = %d, want 0", got)
	}
	var eventCount int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM runtime_event WHERE session_id = ?`, run.ChildSessionID).Scan(&eventCount); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if eventCount != 0 {
		t.Fatalf("persisted events for superseded gen = %d, want 0", eventCount)
	}
}

func TestSessionRunnerFailsClosedOnMalformedBudgetOrStoreError(t *testing.T) {
	t.Run("malformed budget JSON fails closed before invoking model", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		run := testChildRun("ch-bad-budget")
		seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE child_run SET budget_json = ? WHERE id = ?`, `{bad`, run.ID); err != nil {
			t.Fatalf("corrupt budget_json: %v", err)
		}
		turns := &recordingTurnRunner{}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    turns,
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: run.ID, SessionID: run.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "work",
		})
		if !fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession malformed budget = %v, want %s", err, ErrorCodeChildInvalid)
		}
		if got := turns.calls.Load(); got != 0 {
			t.Fatalf("TurnRunner calls = %d, want 0", got)
		}
	})

	t.Run("negative budget JSON fails closed before invoking model", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		run := testChildRun("ch-neg-budget-runner")
		run.BudgetJSON = `{"max_tokens":-5}`
		seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		turns := &recordingTurnRunner{}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    turns,
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: run.ID, SessionID: run.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "work",
		})
		if !fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession negative budget = %v, want %s", err, ErrorCodeChildInvalid)
		}
		if got := turns.calls.Load(); got != 0 {
			t.Fatalf("TurnRunner calls = %d, want 0", got)
		}
	})

	t.Run("store read error propagates without invoking model", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		if err := db.Close(); err != nil {
			t.Fatalf("db.Close: %v", err)
		}
		turns := &recordingTurnRunner{}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    turns,
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: "ch-closed", SessionID: "sess-closed", Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "work",
		})
		if err == nil {
			t.Fatal("RunSession on closed DB must fail")
		}
		if fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession swallowed DB error as %v", err)
		}
		if got := turns.calls.Load(); got != 0 {
			t.Fatalf("TurnRunner calls = %d, want 0", got)
		}
	})
}

type staticTextTurnRunner struct {
	text string
}

func (r staticTextTurnRunner) Execute(_ context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	type textPart struct {
		Text string `json:"text"`
	}
	type textContent struct {
		Parts []textPart `json:"parts"`
	}
	payload, err := json.Marshal(struct {
		Content textContent `json:"content"`
	}{
		Content: textContent{Parts: []textPart{{Text: r.text}}},
	})
	return func(yield func(turn.Event, error) bool) {
		if err != nil {
			yield(turn.Event{}, err)
			return
		}
		yield(turn.Event{Payload: payload}, nil)
	}
}

func TestContainsPseudoToolMarkupAndUTF8Truncation(t *testing.T) {
	cases := []struct {
		name     string
		output   string
		hasTools bool
		want     bool
	}{
		{name: "fullwidth DSML invoke with zero tools", output: `Checking files <｜DSML｜invoke name="read_file">`, hasTools: false, want: true},
		{name: "fullwidth DSML invoke even with tools", output: `Checking files <｜DSML｜invoke name="read_file">`, hasTools: true, want: true},
		{name: "ascii DSML function_calls with tools", output: `<|DSML|function_calls><|DSML|invoke name="ls">`, hasTools: true, want: true},
		{name: "closing DSML marker", output: `result </｜DSML｜invoke>`, hasTools: true, want: true},
		{name: "zero-tool paired tool_call XML", output: `<tool_call>{"name":"read_file"}</tool_call>`, hasTools: false, want: true},
		{name: "zero-tool paired function_calls XML", output: `<function_calls><invoke name="read_file"/></function_calls>`, hasTools: false, want: true},
		{name: "zero-tool paired minimax XML", output: `<minimax:tool_call>call</minimax:tool_call>`, hasTools: false, want: true},
		{name: "zero-tool invoke attribute syntax", output: `<invoke name="read_file">`, hasTools: false, want: true},
		{name: "zero-tool section begin marker", output: `<|tool_calls_section_begin|>`, hasTools: false, want: true},
		{name: "inline backtick prose mentioning tool_call does not false positive", output: "Avoid emitting `<tool_call>foo</tool_call>` or `<｜DSML｜invoke name=\"read_file\">` tags in replies.", hasTools: false, want: false},
		{name: "fenced block containing leaked DSML still rejected", output: "```\n<｜DSML｜invoke name=\"read_file\">\n```", hasTools: false, want: true},
		{name: "unpaired tool_call mention in prose does not false positive", output: "The <tool_call> tag is XML-like.", hasTools: false, want: false},
		{name: "normal prose succeeds", output: "Summary of findings: all checks passed.", hasTools: false, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := containsPseudoToolMarkup(tc.output, tc.hasTools); got != tc.want {
				t.Fatalf("containsPseudoToolMarkup(%q, %v) = %v, want %v", tc.output, tc.hasTools, got, tc.want)
			}
		})
	}

	t.Run("RunSession fails closed on pseudo-tool markup even past 8192 bytes", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		run := testChildRun("ch-markup")
		run.GrantsJSON = `[]`
		seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		leaked := strings.Repeat("a", 8200) + "\n<tool_call>{\"name\":\"read_file\"}</tool_call>"
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    staticTextTurnRunner{text: leaked},
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		_, err = runner.RunSession(ctx, &RunRequest{
			ChildID: run.ID, SessionID: run.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "summarize",
		})
		if !fault.HasCode(err, ErrorCodeChildInvalid) {
			t.Fatalf("RunSession leaked markup err = %v, want %s", err, ErrorCodeChildInvalid)
		}
	})

	t.Run("RunSession truncates long multi-byte UTF-8 safely", func(t *testing.T) {
		store, db := newTestStore(t)
		ctx := t.Context()
		run := testChildRun("ch-utf8")
		run.GrantsJSON = `[]`
		run.BudgetJSON = `{"max_tokens":10000}`
		seedChildSessions(t, db, run.ParentSessionID, run.ChildSessionID)
		if err := store.InsertRun(ctx, run); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		longUTF8 := strings.Repeat("a", 8190) + "日本語テスト"
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    staticTextTurnRunner{text: longUTF8},
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		res, err := runner.RunSession(ctx, &RunRequest{
			ChildID: run.ID, SessionID: run.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "summarize",
		})
		if err != nil {
			t.Fatalf("RunSession UTF-8: %v", err)
		}
		if len(res.Output) > 8192 || !utf8.ValidString(res.Output) {
			t.Fatalf("truncated output invalid UTF-8 or >8192 bytes: len=%d valid=%v", len(res.Output), utf8.ValidString(res.Output))
		}
		if len(res.Output) != 8190 {
			t.Fatalf("truncated output len = %d, want 8190 (rune boundary before 3-byte char)", len(res.Output))
		}
	})
}

func TestChildTextPartsExcludesThoughtAndUsageIncludesCacheWrite(t *testing.T) {
	parts := childTextParts([]byte(`{"content":{"role":"model","parts":[{"text":"internal trace","thought":true},{"text":"final output"}]}}`))
	if len(parts) != 1 || parts[0] != "final output" {
		t.Fatalf("childTextParts = %v, want [final output]", parts)
	}

	total, u := childUsageFromRaw(json.RawMessage(`{"promptTokenCount":100,"cachedContentTokenCount":400,"cacheCreationTokenCount":50,"candidatesTokenCount":60,"thoughtsTokenCount":20}`))
	if u.InputTokens != 100 || u.CacheTokens != 400 || u.CacheWriteTokens != 50 || u.OutputTokens != 60 || u.ReasoningTokens != 20 || total != 630 {
		t.Fatalf("childUsageFromRaw = (total=%d, usage=%+v)", total, u)
	}
}

func TestChildTurnRequestDefaultsEmptyAccessToReadAndForwardsConfinedWorkDir(t *testing.T) {
	reqEmpty := childTurnRequest("child:c-empty", "c-empty", 1, "inspect", time.Now().Add(time.Minute), &childProjection{
		childID:         "c-empty",
		ownerID:         principal.OwnerID,
		parentSessionID: "sess-p1",
		agentID:         "researcher",
		access:          "",
		confinedWorkDir: "/tmp/proj/sub1",
	})
	if reqEmpty.Delegation == nil || reqEmpty.Delegation.Access != "read" || reqEmpty.Delegation.ConfinedWorkDir != "/tmp/proj/sub1" {
		t.Fatalf("Delegation = %+v, want Access=read ConfinedWorkDir=/tmp/proj/sub1", reqEmpty.Delegation)
	}

	reqWrite := childTurnRequest("child:c-write", "c-write", 1, "edit", time.Now().Add(time.Minute), &childProjection{
		childID:         "c-write",
		ownerID:         principal.OwnerID,
		parentSessionID: "sess-p1",
		agentID:         "coder",
		access:          "write",
	})
	if reqWrite.Delegation == nil || reqWrite.Delegation.Access != "write" {
		t.Fatalf("Delegation = %+v, want Access=write", reqWrite.Delegation)
	}
}

type echoTurnRunner struct {
	reply string
}

func (r echoTurnRunner) Execute(_ context.Context, req *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		contents := []*llm.Content{{Role: llm.RoleUser, Parts: []*llm.Part{llm.NewPartFromText(req.Parts[0].Text)}}}
		if r.reply != "" {
			contents = append(contents, &llm.Content{Role: llm.RoleModel, Parts: []*llm.Part{llm.NewPartFromText(r.reply)}})
		}
		for _, content := range contents {
			payload, err := json.Marshal(map[string]any{"content": content})
			if !yield(turn.Event{Payload: payload}, err) {
				return
			}
		}
	}
}

func TestRunSessionOutputExcludesTheBriefSentToTheWorker(t *testing.T) {
	run := func(t *testing.T, workspaceRoot, reply string) (Result, error) {
		t.Helper()
		store, db := newTestStore(t)
		ctx := t.Context()
		record := testChildRun("ch-brief")
		record.GrantsJSON = `[]`
		record.BudgetJSON = `{"max_tokens":10000}`
		record.WorkspaceRoot = workspaceRoot
		record.WorktreeBranch = "aura/wt/ch-brief"
		seedChildSessions(t, db, record.ParentSessionID, record.ChildSessionID)
		if err := store.InsertRun(ctx, record); err != nil {
			t.Fatalf("InsertRun: %v", err)
		}
		runner, err := NewSessionRunner(&SessionRunnerDeps{
			Store:    store,
			Sessions: turnstore.NewSessionService(db),
			Turns:    echoTurnRunner{reply: reply},
		})
		if err != nil {
			t.Fatalf("NewSessionRunner: %v", err)
		}
		return runner.RunSession(ctx, &RunRequest{
			ChildID: record.ID, SessionID: record.ChildSessionID, Generation: 1,
			Deadline: time.Now().UTC().Add(time.Minute), Task: "write a notes file",
		})
	}

	for name, workspaceRoot := range map[string]string{"shared folder": "", "separate copy": t.TempDir()} {
		t.Run(name, func(t *testing.T) {
			res, err := run(t, workspaceRoot, "I wrote the notes file.")
			if err != nil {
				t.Fatalf("RunSession: %v", err)
			}
			if res.Output != "I wrote the notes file." {
				t.Fatalf("output = %q, want only the worker's reply", res.Output)
			}

			_, err = run(t, workspaceRoot, "")
			if !fault.HasCode(err, ErrorCodeChildInvalid) {
				t.Fatalf("RunSession without a reply err = %v, want %s", err, ErrorCodeChildInvalid)
			}
		})
	}
}
