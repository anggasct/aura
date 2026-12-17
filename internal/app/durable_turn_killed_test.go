//go:build durable

package app

import (
	"database/sql"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/turn"
)

func TestDurableTurnFirstLife(t *testing.T) {
	t.Parallel()
	raw := os.Getenv(firstLifeEnv)
	if raw == "" {
		t.Skip("runs only as the first life of a killed-process suite")
	}
	var plan lifePlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatalf("decode the first life plan: %v", err)
	}
	plan.Life = 1
	life := openLife(t, plan)
	if life.scenario.firstLife != nil {
		life.scenario.firstLife(t, life)
	} else {
		for i := range life.scenario.requests {
			life.submit(t, &life.scenario.requests[i])
		}
	}
	<-t.Context().Done()
}

func TestDurableTurnToolsSurviveAKilledProcess(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "tools")
	suite.child.waitKillPoint(t, "tool-b is entered", suite.ledger.exists(t, "tool-b.entered"))
	if n := len(suite.ledger.records(t, modelCalls)); n != 2 {
		t.Fatalf("model calls at the kill = %d, want 2", n)
	}

	life := suite.resume(t)
	life.requireActivity(t, "turn-1", 0)
	suite.release(t, "tool-b")

	suite.requireResumed(t, life)
	suite.ledger.requireCount(t, modelCalls, 3)
	suite.ledger.requireCount(t, executions("tool-a"), 1)
	suite.ledger.requireCount(t, executions("tool-b"), 1)
}

func TestDurableTurnApprovalSurvivesAKilledProcess(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "approval")
	suite.child.waitKillPoint(t, "tool-c is entered after its approval", suite.ledger.exists(t, "tool-c.entered"))
	suite.ledger.requireCount(t, approvalCalls, 1)
	suite.ledger.requireCount(t, executions("tool-c"), 0)

	life := suite.resume(t)
	suite.release(t, "tool-c")

	suite.requireResumed(t, life)
	if questions := suite.ledger.records(t, approvalCalls); len(questions) != 1 || questions[0].Life != 1 {
		t.Errorf("approval questions = %+v, want one, asked by the first life", questions)
	}
	if effects := suite.ledger.records(t, executions("tool-c")); len(effects) != 1 || effects[0].Life != 2 {
		t.Errorf("tool-c effects = %+v, want one, recorded by the second life", effects)
	}
	if n := countKind(turnEvents(t, suite.db, "turn-1"), turn.EventKindApprovalRequired); n != 0 {
		t.Errorf("approval.required events = %d, want none", n)
	}
}

const effectReturnedKey = "turn/session-1/turn-1/call-1-0"

func requireOneToolEffect(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT state, idempotency_key FROM effect_intent WHERE operation = ?`, "tool-e")
	if err != nil {
		t.Fatalf("read the effect intents of tool-e: %v", err)
	}
	defer func() { _ = rows.Close() }()
	type intent struct{ state, key string }
	var intents []intent
	for rows.Next() {
		var found intent
		if err := rows.Scan(&found.state, &found.key); err != nil {
			t.Fatalf("scan an effect intent: %v", err)
		}
		intents = append(intents, found)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the effect intents of tool-e: %v", err)
	}
	want := intent{state: string(effect.StateSucceeded), key: effectReturnedKey}
	if len(intents) != 1 || intents[0] != want {
		t.Fatalf("effect intents of tool-e = %+v, want exactly %+v", intents, want)
	}
}

func TestDurableTurnDoesNotRepeatAnEffectThatSucceededBeforeAKill(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "effect-returned")
	suite.child.waitKillPoint(t, "tool-e has succeeded", suite.ledger.exists(t, "tool-e-succeeded.entered"))
	suite.ledger.requireCount(t, executions("tool-e"), 1)
	requireOneToolEffect(t, suite.db)
	const executionRow = `SELECT COUNT(*) FROM durable_action WHERE run_key = ? AND action_key = ?`
	if n := countRows(t, suite.db, executionRow, "turn-1", "call-1-0/execution"); n != 0 {
		t.Fatalf("call-1-0/execution rows at the kill = %d, want 0", n)
	}

	life := suite.resume(t)
	suite.release(t, "tool-e-succeeded")

	suite.requireResumed(t, life)
	suite.ledger.requireCount(t, executions("tool-e"), 1)
	requireOneToolEffect(t, suite.db)
	var raw []byte
	if err := suite.db.QueryRowContext(t.Context(), `SELECT result FROM durable_action WHERE run_key = ? AND action_key = ?`, "turn-1", "call-1-0/execution").Scan(&raw); err != nil {
		t.Fatalf("read the recorded execution of call-1-0: %v", err)
	}
	var outcome struct {
		Result struct {
			Output json.RawMessage `json:"output"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &outcome); err != nil {
		t.Fatalf("decode the recorded execution %s: %v", raw, err)
	}
	if string(outcome.Result.Output) != `{"ok":true}` {
		t.Errorf("recorded execution = %s, want a result whose output is {\"ok\":true}", raw)
	}
}

func TestDurableTurnSkillActivatesOnceAcrossAKilledProcess(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "skill")
	suite.child.waitKillPoint(t, "tool-a is entered", suite.ledger.exists(t, "tool-a.entered"))

	life := suite.resume(t)
	suite.release(t, "tool-a")

	suite.requireResumed(t, life)
	var activations []turn.SkillActivation
	for _, ev := range turnEvents(t, suite.db, "turn-1") {
		if ev.Kind != turn.EventKindSkillActivated {
			continue
		}
		var activation turn.SkillActivation
		if err := json.Unmarshal(ev.Payload, &activation); err != nil {
			t.Fatalf("decode the skill activation: %v", err)
		}
		activations = append(activations, activation)
	}
	if len(activations) != 1 {
		t.Fatalf("skill.activated events = %d, want 1", len(activations))
	}
	if got := activations[0]; got.Body != originalSkillBody || got.InvocationID != pinnedInvocation || got.TurnID != "turn-1" {
		t.Errorf("skill activation = %+v, want the original body, the pin's invocation id and turn-1", got)
	}
	suite.ledger.requireCount(t, skillRenders, 1)
	suite.ledger.requireCount(t, skillContextCalls, 1)
}

type retrievedPayload struct {
	ChunkIDs []string `json:"chunk_ids"`
	Mode     string   `json:"mode"`
	Outcome  string   `json:"outcome"`
	Counts   struct {
		Retrieved int `json:"retrieved"`
	} `json:"counts"`
}

func retrievals(t *testing.T, events []turn.Event) []retrievedPayload {
	t.Helper()
	var payloads []retrievedPayload
	for i := range events {
		if events[i].Kind != knowledge.EventKindRetrieved {
			continue
		}
		if strings.Contains(string(events[i].Payload), originalKnowledge) {
			t.Errorf("the kb.retrieved.v1 payload carries passage text: %s", events[i].Payload)
		}
		var payload retrievedPayload
		if err := json.Unmarshal(events[i].Payload, &payload); err != nil {
			t.Fatalf("decode the kb.retrieved.v1 payload: %v", err)
		}
		payloads = append(payloads, payload)
	}
	return payloads
}

func TestDurableTurnKnowledgeIsRetrievedOnceAcrossAKilledProcess(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "knowledge")
	suite.child.waitKillPoint(t, "tool-a is entered", suite.ledger.exists(t, "tool-a.entered"))

	life := suite.resume(t)
	suite.release(t, "tool-a")

	suite.requireResumed(t, life)
	calls := suite.ledger.records(t, knowledgeCalls)
	if len(calls) != 1 || calls[0].Text != `["support"]` {
		t.Errorf("knowledge provider calls = %+v, want one call that saw the scope [\"support\"]", calls)
	}
	events := turnEvents(t, suite.db, "turn-1")
	retrieved := retrievals(t, events)
	if len(retrieved) != 1 {
		t.Fatalf("kb.retrieved.v1 events = %d, want 1", len(retrieved))
	}
	if got := retrieved[0]; got.Outcome != "ok" || !slices.Equal(got.ChunkIDs, []string{originalChunk, "kbc_extra_1"}) || got.Counts.Retrieved != knowledgeRetrievals {
		t.Errorf("kb.retrieved.v1 payload = %+v, want the recorded original retrieval", got)
	}
	requests := suite.ledger.records(t, modelCalls)
	if len(requests) < 2 {
		t.Fatalf("model requests = %d, want at least 2", len(requests))
	}
	for i, rec := range requests {
		if !strings.Contains(rec.Text, originalKnowledge) || strings.Contains(rec.Text, changedKnowledge) {
			t.Errorf("model request %d lacks the recorded knowledge block or holds the changed one:\n%s", i+1, rec.Text)
		}
	}
	for i := range events {
		if strings.Contains(string(events[i].Payload), originalKnowledge) {
			t.Errorf("event %s of kind %s stores the knowledge text", events[i].ID, events[i].Kind)
		}
	}
}

func TestDurableTurnKnowledgeReplayMakesNoEmbeddingCall(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "embedding")
	suite.child.waitKillPoint(t, "tool-a is entered", suite.ledger.exists(t, "tool-a.entered"))

	life := suite.resume(t)
	suite.release(t, "tool-a")

	suite.requireResumed(t, life)
	suite.ledger.requireCount(t, embeddingCalls, 1)
	suite.ledger.requireCount(t, lexicalSearches, 1)
	for i, rec := range suite.ledger.records(t, modelCalls) {
		if !strings.Contains(rec.Text, semanticKnowledge) || !strings.Contains(rec.Text, lexicalKnowledge) {
			t.Errorf("model request %d lacks the recorded hybrid block:\n%s", i+1, rec.Text)
		}
	}
	retrieved := retrievals(t, turnEvents(t, suite.db, "turn-1"))
	if len(retrieved) != 1 {
		t.Fatalf("kb.retrieved.v1 events = %d, want 1", len(retrieved))
	}
	if got := retrieved[0]; got.Mode != knowledge.ModeHybrid || got.Outcome != "ok" {
		t.Errorf("kb.retrieved.v1 payload = %+v, want the recorded hybrid retrieval", got)
	}
}

func TestDurableTurnQueuedBehindAKilledTurnRunsAfterIt(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "queued")
	suite.child.waitKillPoint(t, "turn-2 is queued behind turn-1", suite.ledger.exists(t, queuedMarker))

	life := suite.resume(t)
	life.requireActivity(t, "turn-1", 0)
	status, err := life.sessions.Status(t.Context(), suiteSession)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Active == nil || status.Active.Descriptor.TurnID != "turn-1" || status.QueueDepth != 1 {
		t.Fatalf("store status = %+v, want turn-1 active and a queue depth of 1", status)
	}
	suite.release(t, "tool-a")

	suite.requireResumed(t, life)
	firstTerminals := terminalEvents(turnEvents(t, suite.db, "turn-1"))
	if len(firstTerminals) != 1 {
		t.Fatalf("terminal events of turn-1 = %d, want 1", len(firstTerminals))
	}
	for _, ev := range turnEvents(t, suite.db, "turn-2") {
		if ev.Kind == turn.EventKindTurnAccepted {
			continue
		}
		if ev.Sequence <= firstTerminals[0].Sequence {
			t.Errorf("turn-2 event %s has the sequence %d, want it after the terminal event of turn-1 at %d", ev.Kind, ev.Sequence, firstTerminals[0].Sequence)
		}
		break
	}
	suite.ledger.requireCount(t, modelCalls, 3)
	suite.ledger.requireCount(t, executions("tool-a"), 1)
	status, err = life.sessions.Status(t.Context(), suiteSession)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Active != nil || status.ActiveTurnID != "" || status.QueueDepth != 0 {
		t.Errorf("store status = %+v, want no active turn and an empty queue", status)
	}
}

func TestDurableTurnFailedToolIsNotRunAgainAfterAKilledProcess(t *testing.T) {
	t.Parallel()
	suite := startKilledSuite(t, "failed-tool")
	suite.child.waitKillPoint(t, "tool-b is entered", suite.ledger.exists(t, "tool-b.entered"))

	life := suite.resume(t)
	suite.release(t, "tool-b")

	suite.requireResumed(t, life)
	suite.ledger.requireCount(t, executions("tool-a"), 1)
	suite.ledger.requireCount(t, executions("tool-b"), 1)
	suite.ledger.requireCount(t, modelCalls, 3)
}
