//go:build durable

package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"

	"google.golang.org/genai"

	"github.com/anggasct/aura/internal/modules/child"
	githubadapter "github.com/anggasct/aura/internal/modules/github"
	"github.com/anggasct/aura/internal/modules/workflow"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	gatewaywebhook "github.com/anggasct/aura/internal/platform/webhook"
)

func TestDurableRunFirstLife(t *testing.T) {
	raw := os.Getenv(runFirstLifeEnv)
	if raw == "" {
		t.Skip("runs only as the first life of a killed-process suite")
	}
	var plan runPlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		t.Fatalf("decode the first life plan: %v", err)
	}
	plan.Life = 1
	life := openRunLife(t, plan)
	life.scenario.firstLife(t, life)
	<-t.Context().Done()
}

func TestDurableWorkflowSkipsCompletedStepsAfterAKilledProcess(t *testing.T) {
	suite := startRunSuite(t, runStart{scenario: "defined"})
	suite.waitSuspendedAfterOneBuild(t)
	suite.child.kill(t)
	suite.requireResumedAtTheHold(t)
}

func TestDurableWorkflowGeneratedRunResumesFromTheStoreAfterAKilledProcess(t *testing.T) {
	suite := startRunSuite(t, runStart{scenario: "generated"})
	suite.waitSuspendedAfterOneBuild(t)
	suite.child.kill(t)
	suite.requireResumedAtTheHold(t)
}

func TestDurableWorkflowWaitConditionTaintSurvivesAKilledProcess(t *testing.T) {
	suite := startRunSuite(t, runStart{scenario: "wait-condition-taint"})
	disk := mustWorkflowStore(t, suite.db)
	suite.child.waitKillPoint(t, "hold succeeded and run suspended on hold2", func() bool {
		return suite.stepSucceeded(t, "hold") && workflowStatus(t, disk, suite.plan.Run) == workflow.RunSuspended
	})
	suite.child.kill(t)

	life := suite.openSecondLife(t)
	life.signal(t, "wait.hold2", []byte(`{"go":true}`))

	suite.requireRunSucceeded(t)
	if status := workflowStatus(t, disk, suite.plan.Run); status != workflow.RunFailed {
		t.Fatalf("workflow run status = %q, want %q (tainted ship step must refuse silent attach)", status, workflow.RunFailed)
	}
	steps, err := disk.Steps(t.Context(), suite.plan.Run)
	if err != nil {
		t.Fatalf("Steps: %v", err)
	}
	var holdTainted bool
	var shipCode string
	for _, s := range steps {
		switch s.StepID {
		case "hold":
			holdTainted = s.Tainted
		case "ship":
			shipCode = s.ErrorCode
		}
	}
	if !holdTainted {
		t.Errorf("hold step tainted = false, want true")
	}
	if shipCode != string(workflow.ErrorCodeApprovalRejected) {
		t.Errorf("ship step error code = %q, want %s", shipCode, workflow.ErrorCodeApprovalRejected)
	}
	suite.ledger.requireCount(t, executions(stubBuildTool), 1)
	suite.ledger.requireCount(t, executions(stubShipTool), 0)
}

func (s *runSuite) waitSuspendedAfterOneBuild(t *testing.T) {
	t.Helper()
	disk := mustWorkflowStore(t, s.db)
	s.child.waitKillPoint(t, "the run is suspended after one stub-build", func() bool {
		return workflowStatus(t, disk, s.plan.Run) == workflow.RunSuspended && len(s.ledger.records(t, executions(stubBuildTool))) == 1
	})
}

func (s *runSuite) requireResumedAtTheHold(t *testing.T) {
	t.Helper()
	disk := mustWorkflowStore(t, s.db)
	life := s.openSecondLife(t)
	life.signal(t, holdSignal, []byte(`{"ci":"green"}`))

	s.requireRunSucceeded(t)
	s.requireWorkflowHandler(t)
	if status := workflowStatus(t, disk, s.plan.Run); status != workflow.RunSucceeded {
		t.Errorf("workflow run status = %q, want %q", status, workflow.RunSucceeded)
	}
	requireStepsSucceeded(t, disk, s.plan.Run)
	s.ledger.requireCount(t, executions(stubBuildTool), 1)
	s.ledger.requireCount(t, executions(stubShipTool), 1)
}

func TestDurableWorkflowWithGitHubToolsSurvivesAKilledProcess(t *testing.T) {
	t.Setenv(proofTokenEnv, proofToken)
	api := startGitHubStub(t)
	suite := startRunSuite(t, runStart{scenario: "github", github: api.server.URL})
	disk := mustWorkflowStore(t, suite.db)
	suite.child.waitKillPoint(t, "the run is suspended at the CI wait with its pull request created and bound", func() bool {
		return api.creates.Load() == 1 && workflowStatus(t, disk, suite.plan.Run) == workflow.RunSuspended && suite.stepSucceeded(t, "open_pr") && len(correlations(t, disk, suite.plan.Run)) == 1
	})
	if rows := correlations(t, disk, suite.plan.Run); rows[0].ExternalID != proofPullID {
		t.Fatalf("bindings = %+v, want the create_pr external identity %s", rows, proofPullID)
	}

	suite.child.kill(t)
	life := suite.openSecondLife(t)
	deliverCICompletion(t, life)
	life.signal(t, mergeSignal, []byte(approveOutcome))

	suite.requireRunSucceeded(t)
	suite.requireWorkflowHandler(t)
	if status := workflowStatus(t, disk, suite.plan.Run); status != workflow.RunSucceeded {
		t.Errorf("workflow run status = %q, want %q", status, workflow.RunSucceeded)
	}
	requireStepsSucceeded(t, disk, suite.plan.Run)
	for name, calls := range map[string]int64{"create pull request": api.creates.Load(), "comment": api.notes.Load(), "merge": api.merges.Load()} {
		if calls != 1 {
			t.Errorf("%s calls = %d, want exactly one across the killed process", name, calls)
		}
	}
	requireCIFamily(t, correlations(t, disk, suite.plan.Run))
	requireOneEffectPerOperation(t, suite.db)
}

func (s *runSuite) stepSucceeded(t *testing.T, stepID string) bool {
	t.Helper()
	steps, err := mustWorkflowStore(t, s.db).Steps(t.Context(), s.plan.Run)
	if err != nil {
		t.Fatalf("Steps: %v", err)
	}
	for _, step := range steps {
		if step.StepID == stepID {
			return step.Status == workflow.StepSucceeded
		}
	}
	return false
}

func correlations(t *testing.T, disk *workflow.Store, runID string) []workflow.Correlation {
	t.Helper()
	rows, err := disk.ListCorrelationsByRun(t.Context(), runID)
	if err != nil {
		t.Fatalf("ListCorrelationsByRun: %v", err)
	}
	return rows
}

func deliverCICompletion(t *testing.T, life *runLife) {
	t.Helper()
	adapter, err := githubadapter.NewAdapter(newWorkflowCorrelationStore(life.workflows), life.runtime, nil)
	if err != nil {
		t.Fatalf("github adapter: %v", err)
	}
	body := []byte(`{"action":"completed","repository":{"full_name":"org/repo"},` +
		`"check_suite":{"status":"completed","conclusion":"success","head_sha":"abc123",` +
		`"html_url":"https://github.com/org/repo/suites/1","pull_requests":[{"number":42}]}}`)
	event := &gatewaywebhook.AcceptedEvent{KeyID: "github", Nonce: "nonce-abcdefghijklmnop", BodyDigest: "digest-ci-proof-1", Body: body}
	handled, ref, err := adapter.Handle(t.Context(), event)
	if err != nil || !handled || ref.ExecutionID != life.plan.Run {
		t.Fatalf("Handle CI event = %v, %+v, %v; want run %s", handled, ref, err, life.plan.Run)
	}
	if _, _, err := adapter.Handle(t.Context(), event); err != nil {
		t.Fatalf("duplicate Handle: %v", err)
	}
}

func requireCIFamily(t *testing.T, rows []workflow.Correlation) {
	t.Helper()
	var bindings, deliveries int
	for _, row := range rows {
		if row.SignalName != "wait.hold_ci" || row.ExternalID != proofPullID {
			t.Errorf("correlation row = %+v, want the CI binding family", row)
		}
		if row.DedupeKey == "" {
			bindings++
		} else {
			deliveries++
		}
	}
	if bindings != 1 || deliveries != 1 {
		t.Errorf("bindings = %d, deliveries = %d; want one of each", bindings, deliveries)
	}
}

func requireOneEffectPerOperation(t *testing.T, db *sql.DB) {
	t.Helper()
	effects, err := newChannelEffects(db, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewChannelEffects: %v", err)
	}
	intents, err := effects.Journal().ListByState(t.Context(), effect.StateSucceeded, 0)
	if err != nil {
		t.Fatalf("list the succeeded effect intents: %v", err)
	}
	seen := map[string]int{}
	for i := range intents {
		if intents[i].Classification == effect.ClassificationEffectful {
			seen[intents[i].Operation]++
		}
	}
	for _, operation := range githubadapter.ToolNames() {
		if seen[operation] != 1 {
			t.Errorf("succeeded effectful intents for %s = %d, want 1", operation, seen[operation])
		}
	}
}

func TestDurableChildResumesAfterAKilledProcess(t *testing.T) {
	suite := startRunSuite(t, runStart{scenario: "child"})
	suite.child.waitKillPoint(t, "tool-b is entered", suite.ledger.exists(t, "tool-b.entered"))
	if n := len(suite.ledger.records(t, modelCalls)); n != 2 {
		t.Fatalf("model calls at the kill = %d, want 2", n)
	}
	if n := len(suite.ledger.records(t, executions("tool-a"))); n != 1 {
		t.Fatalf("tool-a executions at the kill = %d, want 1", n)
	}

	suite.child.kill(t)
	suite.openSecondLife(t)
	suite.release(t, "tool-b")

	suite.requireRunSucceeded(t)
	childStore, err := child.NewSQLiteStore(suite.db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	run, found, err := childStore.GetRun(t.Context(), suite.plan.Run)
	if err != nil || !found {
		t.Fatalf("GetRun = %+v, %v, %v", run, found, err)
	}
	if run.State != child.StatusSucceeded || run.ResultOutput != scriptedAnswerText {
		t.Errorf("child run state = %q with the output %q, want %q with the model's final text %q", run.State, run.ResultOutput, child.StatusSucceeded, scriptedAnswerText)
	}
	if run.TokensUsed != 6 || run.CostMicros != 90 {
		t.Errorf("child run usage = (%d tokens, %d micros), want (6, 90)", run.TokensUsed, run.CostMicros)
	}
	events, err := turnstore.NewDedupeStore(suite.db).ListTurnEvents(t.Context(), childSession, child.ChildTurnID(childID, 1))
	if err != nil {
		t.Fatalf("ListTurnEvents: %v", err)
	}
	if len(events) < 4 {
		t.Errorf("persisted child runtime events = %d, want at least 4", len(events))
	}
	suite.ledger.requireCount(t, modelCalls, 3)
	suite.ledger.requireCount(t, executions("tool-a"), 1)
	suite.ledger.requireCount(t, executions("tool-b"), 1)
}

func TestDurableChildBudgetEnforcedFromRowAcrossRestart(t *testing.T) {
	suite := startRunSuite(t, runStart{scenario: "child-budget-exceeded"})
	suite.child.waitKillPoint(t, "tool-b is entered", suite.ledger.exists(t, "tool-b.entered"))
	suite.child.kill(t)
	life := suite.openSecondLife(t)
	suite.release(t, "tool-b")

	var status durable.RunStatus
	waitUntil(t, "durable child settles failed on budget cap", func() bool {
		var err error
		status, err = life.runtime.Status(t.Context(), durable.RunRef{Key: suite.plan.Key})
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		return status.State != durable.RunRunning
	})
	if status.State != durable.RunFailed {
		t.Fatalf("durable state = %q detail=%q, want failed", status.State, status.Detail)
	}
	if strings.Contains(status.Detail, "reservation is not found") {
		t.Fatalf("unexpected missing reservation error across restart: %q", status.Detail)
	}
	childStore, err := child.NewSQLiteStore(suite.db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	run, found, err := childStore.GetRun(t.Context(), suite.plan.Run)
	if err != nil || !found {
		t.Fatalf("GetRun = %+v, %v, %v", run, found, err)
	}
	if run.State != child.StatusFailed {
		t.Fatalf("child run state = %q, want %q", run.State, child.StatusFailed)
	}
}

func TestDurableWorkflowAgentStepResumesAfterAKilledProcess(t *testing.T) {
	suite := startRunSuite(t, runStart{scenario: "agent-step"})
	suite.child.waitKillPoint(t, "the agent step's tool result is about to be persisted", suite.ledger.exists(t, agentStepToolResult+".entered"))
	prefix := "run/" + suite.plan.Run + "/step/" + agentStepID + "/attempt/0/agent/"
	for _, action := range []string{prefix + "model-1", prefix + "call-1-0/execution"} {
		if n := countRows(t, suite.db, `SELECT COUNT(*) FROM durable_action WHERE run_key = ? AND action_key = ?`, suite.plan.Key, action); n != 1 {
			t.Fatalf("journal actions %q at the kill = %d, want 1", action, n)
		}
	}
	if n := countRows(t, suite.db, `SELECT COUNT(*) FROM durable_action WHERE run_key = ? AND action_key = ?`, suite.plan.Key, prefix+"model-2"); n != 0 {
		t.Fatalf("journal actions %q at the kill = %d, want 0", prefix+"model-2", n)
	}
	suite.ledger.requireCount(t, modelCalls, 1)
	suite.ledger.requireCount(t, executions(agentStepReadTool), 1)

	suite.child.kill(t)
	suite.openSecondLife(t)
	suite.requireRunSucceeded(t)

	afterKill := 0
	for _, record := range suite.ledger.records(t, modelCalls) {
		if record.Life != 2 {
			continue
		}
		afterKill++
		var request agentModelRequest
		if err := json.Unmarshal([]byte(record.Text), &request); err != nil {
			t.Fatalf("decode the model request after the kill: %v", err)
		}
		if len(request.Results) != 1 || request.Results[0] != agentStepReadTool+` {"ok":true}` {
			t.Errorf("the model request after the kill carries %v, want the recorded %s result", request.Results, agentStepReadTool)
		}
	}
	if afterKill != 1 {
		t.Errorf("model calls after the kill = %d, want exactly 1", afterKill)
	}
	suite.ledger.requireCount(t, modelCalls, 2)
	suite.ledger.requireCount(t, executions(agentStepReadTool), 1)

	disk := mustWorkflowStore(t, suite.db)
	requireStepsSucceeded(t, disk, suite.plan.Run)
	sessionID := workflow.StepSessionID(suite.plan.Run, agentStepID, 0)
	events, err := turnstore.NewDedupeStore(suite.db).ListTurnEvents(t.Context(), sessionID, sessionID)
	if err != nil {
		t.Fatalf("list the step session events: %v", err)
	}
	var calls, results, answers, inputs int
	for i := range events {
		if want := fmt.Sprintf("%s-ev-%d", sessionID, i+1); events[i].ID != want {
			t.Errorf("event %d id = %q, want %q", i+1, events[i].ID, want)
		}
		decoded, err := turnstore.RuntimeEventToADK(&events[i])
		if err != nil {
			t.Fatalf("decode %s: %v", events[i].ID, err)
		}
		for _, part := range decoded.Content.Parts {
			switch {
			case part.FunctionCall != nil:
				calls++
			case part.FunctionResponse != nil:
				results++
			case part.Text == agentStepFinalText:
				answers++
			case decoded.Content.Role == genai.RoleUser:
				inputs++
			}
		}
	}
	if len(events) != 4 || calls != 1 || results != 1 || answers != 1 || inputs != 1 {
		t.Errorf("step session holds %d events: %d input, %d function call, %d result, %d final answer; want 4 events with one of each", len(events), inputs, calls, results, answers)
	}
	if n := countRows(t, suite.db, `SELECT COUNT(*) FROM usage_reservation WHERE state = 'settled'`); n != 2 {
		t.Errorf("settled usage reservations = %d, want one per model call (2)", n)
	}
	if n := countRows(t, suite.db, `SELECT COUNT(*) FROM usage_reservation`); n != 2 {
		t.Errorf("usage reservations = %d, want 2", n)
	}
}
