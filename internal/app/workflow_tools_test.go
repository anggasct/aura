package app

import (
	"database/sql"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/github"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret/secrettest"
)

func acceptToolCall(string, json.RawMessage) error { return nil }

func acceptStepAllowed(string, principal.Class, string) (allowed, personaKnown bool) {
	return true, true
}

func waitingSpec(id, goal string) *workflow.Spec {
	event := id + ".done"
	return &workflow.Spec{
		ID: id, Goal: goal, Version: 1, Source: workflow.SourceDefined,
		Steps: []workflow.StepSpec{{ID: "hold", Executor: workflow.ExecutorSpec{Kind: workflow.KindWait, Event: &event}, Timeout: time.Minute}},
	}
}

func builtinRegistry(t *testing.T) *auraagent.Registry {
	t.Helper()
	registry, err := auraagent.Build(nil, definitionNames(), appconfig.BuiltinToolDefinitions(), nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func workflowToolFixture(t *testing.T, allowlist ...string) (*workflow.Controller, *workflow.Store, *sql.DB) {
	t.Helper()
	specs := []*workflow.Spec{waitingSpec("book_visit", "Book a visit"), waitingSpec("refund", "Issue a refund")}
	return workflowFixtureFor(t, &workflow.Options{Logger: slog.New(slog.DiscardHandler)}, specs, allowlist...)
}

func workflowFixtureFor(t *testing.T, options *workflow.Options, specs []*workflow.Spec, allowlist ...string) (*workflow.Controller, *workflow.Store, *sql.DB) {
	t.Helper()
	db := openAccessDB(t, writePersonaEvalConfig(t, "x", "web_search"))
	runs := mustWorkflowStore(t, db)
	fake := durabletest.NewFake()
	t.Cleanup(fake.Close)
	interpreter := mustWorkflowInterpreter(t, runs, fake, options)
	registry, err := auraagent.Build([]auraagent.Persona{{
		ID: "lobby", Description: "front desk", Instructions: "You help visitors.", Audience: auraagent.AudiencePublic,
		Tools: []string{"workflow_start"}, PublicTools: []string{"workflow_start"}, Workflows: allowlist,
	}}, definitionNames(), appconfig.BuiltinToolDefinitions(), nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	deps := &workflow.ValidationDeps{Agents: registry, KnownTools: definitionNames(), EffectfulTools: effectfulToolNames(), CheckToolCall: acceptToolCall, StepAllowed: acceptStepAllowed}
	for _, spec := range specs {
		if err := interpreter.Install(t.Context(), []*workflow.Spec{spec}, deps); err != nil {
			t.Fatal(err)
		}
	}
	controller, err := workflow.NewController(&workflow.ControllerDeps{
		Interpreter: interpreter,
		Runs:        runs,
		Registry:    registry,
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller, runs, db
}

func caller(class principal.Class, id string) *workflow.Caller {
	return &workflow.Caller{SessionID: "lobby/discord:" + id + "/dm", PrincipalID: id, PrincipalClass: class, AgentID: "lobby"}
}

func listedIDs(t *testing.T, controller *workflow.Controller, who *workflow.Caller) string {
	t.Helper()
	workflows, err := controller.List(t.Context(), who)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(workflows))
	for _, info := range workflows {
		ids = append(ids, info.ID)
	}
	return strings.Join(ids, ",")
}

func TestOwnerStartsAnyLoadedWorkflowAndReadsItsSteps(t *testing.T) {
	t.Parallel()
	controller, runs, _ := workflowToolFixture(t, "book_visit")
	owner := caller(principal.ClassOwner, principal.OwnerID)
	if got := listedIDs(t, controller, owner); got != "book_visit,refund" {
		t.Fatalf("owner list = %q", got)
	}
	started, err := controller.Start(t.Context(), owner, "refund", "  refund order 42  ")
	if err != nil || started.RunID == "" || started.WorkflowID != "refund" {
		t.Fatalf("Start = %+v, %v", started, err)
	}
	run, err := runs.Run(t.Context(), started.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Origin != (workflow.RunOrigin{PrincipalID: principal.OwnerID, PrincipalClass: string(principal.ClassOwner), AgentID: "lobby", SessionID: owner.SessionID}) {
		t.Fatalf("origin = %+v", run.Origin)
	}
	input, err := runs.RunInputFor(t.Context(), started.RunID)
	if err != nil || input.Objective != "refund order 42" || len(input.Permissions) != 0 || len(input.Resources) != 0 {
		t.Fatalf("run input = %+v, %v", input, err)
	}
	status, err := controller.Status(t.Context(), owner, started.RunID)
	if err != nil || status.WorkflowID != "refund" || len(status.Steps) != 1 || status.Steps[0].ID != "hold" {
		t.Fatalf("Status = %+v, %v", status, err)
	}
	if _, err := controller.Start(t.Context(), owner, "missing", ""); err == nil || fault.HasCode(err, workflow.ErrorCodeNotPermitted) {
		t.Fatalf("owner start of an unloaded workflow = %v", err)
	}
}

func TestNonOwnersStartOnlyAllowlistedWorkflowsAndSeeOnlyTheirRuns(t *testing.T) {
	t.Parallel()
	controller, _, _ := workflowToolFixture(t, "book_visit")
	visitor := caller(principal.ClassPublic, "discord:111")
	other := caller(principal.ClassTrusted, "discord:222")
	owner := caller(principal.ClassOwner, principal.OwnerID)
	if got := listedIDs(t, controller, visitor); got != "book_visit" {
		t.Fatalf("public list = %q", got)
	}
	for _, id := range []string{"refund", "missing"} {
		if _, err := controller.Start(t.Context(), visitor, id, ""); !fault.HasCode(err, workflow.ErrorCodeNotPermitted) {
			t.Fatalf("public start of %q = %v, want workflow_not_permitted", id, err)
		}
	}
	started, err := controller.Start(t.Context(), visitor, "book_visit", "Saturday 10am")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controller.Status(t.Context(), visitor, started.RunID); err != nil {
		t.Fatalf("own status: %v", err)
	}
	if _, err := controller.Status(t.Context(), owner, started.RunID); err != nil {
		t.Fatalf("owner status of a visitor run: %v", err)
	}
	ownerRun, err := controller.Start(t.Context(), owner, "book_visit", "")
	if err != nil {
		t.Fatal(err)
	}
	for label, probe := range map[string]struct {
		who   *workflow.Caller
		runID string
	}{
		"another principal's run":   {other, started.RunID},
		"the owner's run":           {visitor, ownerRun.RunID},
		"a run that does not exist": {visitor, "run_nope"},
	} {
		if _, err := controller.Status(t.Context(), probe.who, probe.runID); !fault.HasCode(err, workflow.ErrorCodeRunNotFound) {
			t.Fatalf("status of %s = %v, want workflow_run_not_found", label, err)
		}
		if _, err := controller.Cancel(t.Context(), probe.who, probe.runID); !fault.HasCode(err, workflow.ErrorCodeRunNotFound) {
			t.Fatalf("cancel of %s = %v, want workflow_run_not_found", label, err)
		}
	}
	if _, err := controller.Cancel(t.Context(), visitor, started.RunID); err != nil {
		t.Fatalf("own cancel: %v", err)
	}
}

func TestAllowlistNamingAnUnloadedWorkflowFailsStartup(t *testing.T) {
	t.Parallel()
	db := openAccessDB(t, writePersonaEvalConfig(t, "x", "web_search"))
	runs := mustWorkflowStore(t, db)
	interpreter := mustWorkflowInterpreter(t, runs, durabletest.NewFake(), &workflow.Options{Logger: slog.New(slog.DiscardHandler)})
	registry, err := auraagent.Build([]auraagent.Persona{{ID: "lobby", Description: "d", Instructions: "x", Workflows: []string{"ghost"}}}, definitionNames(), appconfig.BuiltinToolDefinitions(), nil, "en")
	if err != nil {
		t.Fatal(err)
	}
	_, err = workflow.NewController(&workflow.ControllerDeps{Interpreter: interpreter, Runs: runs, Registry: registry})
	if !fault.HasCode(err, auraagent.ErrorCodePersonaInvalid) || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("startup with an unknown allowlisted workflow = %v", err)
	}
}

func toolStepSpec(tool string) *workflow.Spec {
	approvalTimeout := 5 * time.Second
	return &workflow.Spec{
		ID: "tool-only", Goal: "call one tool", Version: 1, Source: workflow.SourceDefined,
		Steps: []workflow.StepSpec{
			{ID: "approve", Executor: workflow.ExecutorSpec{Kind: workflow.KindApproval}, Timeout: approvalTimeout},
			{ID: "call", DependsOn: []string{"approve"}, Executor: workflow.ExecutorSpec{Kind: workflow.KindTool, ToolID: &tool}, Timeout: approvalTimeout},
		},
	}
}

func TestWorkflowStepsMayNotCallWorkflowOrHandoffTools(t *testing.T) {
	t.Parallel()
	forbidden := []string{
		"handoff_to_owner", "workflow_list", "workflow_start", "workflow_status",
		"workflow_cancel",
	}
	operationTools := []string{"aura_workflow_propose", "aura_workflow_save_routine"}
	configured := appconfig.Default()
	configured.Tools.GitHub.Credentials = []github.Credential{{Name: "ci", Ref: secrettest.Ref("env://AURA_TEST_GITHUB_TOKEN")}}
	deps, err := workflowValidationDeps(&configured)
	if err != nil {
		t.Fatalf("workflowValidationDeps: %v", err)
	}
	for _, name := range []string{"read_file", "email_send", "github_create_pr", "github_merge", "github_comment"} {
		if !slices.Contains(deps.KnownTools, name) {
			t.Errorf("KnownTools lacks %q", name)
		}
	}
	for _, name := range append(slices.Clone(forbidden), operationTools...) {
		if slices.Contains(deps.KnownTools, name) {
			t.Errorf("KnownTools holds %q", name)
		}
	}
	for _, name := range append(slices.Clone(forbidden), "github.comment") {
		err := workflow.Validate(toolStepSpec(name), deps)
		if !fault.HasCode(err, workflow.ErrorCodeExecutorInvalid) || !strings.Contains(err.Error(), "references unknown tool") {
			t.Errorf("Validate with %q = %v, want executor_invalid references unknown tool", name, err)
		}
	}
	for _, name := range operationTools {
		err := workflow.Validate(toolStepSpec(name), deps)
		if !fault.HasCode(err, workflow.ErrorCodeSpecInvalid) || !strings.Contains(err.Error(), "operation tool") {
			t.Errorf("Validate with %q = %v, want spec_invalid operation tool", name, err)
		}
	}
	commentStep := toolStepSpec("github_comment")
	commentStep.Steps[1].Executor.ToolArgs = json.RawMessage(`{"repo":"org/repo","number":7,"body":"hi","credential_name":"ci"}`)
	if err := workflow.Validate(commentStep, deps); err != nil {
		t.Errorf("Validate with github_comment behind an approval step: %v", err)
	}

	bare := appconfig.Default()
	bareDeps, err := workflowValidationDeps(&bare)
	if err != nil {
		t.Fatalf("workflowValidationDeps without credentials: %v", err)
	}
	for _, name := range bareDeps.KnownTools {
		if strings.HasPrefix(name, "github") {
			t.Errorf("KnownTools without credentials holds %q", name)
		}
	}
	err = workflow.Validate(toolStepSpec("github_comment"), bareDeps)
	if !fault.HasCode(err, workflow.ErrorCodeExecutorInvalid) || !strings.Contains(err.Error(), "references unknown tool") {
		t.Errorf("Validate with github_comment and no credentials = %v, want references unknown tool", err)
	}
}
