package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
)

type scriptedWorkflows struct {
	callers []Caller
	calls   []string
	err     error
}

func (s *scriptedWorkflows) record(caller *Caller, call string) {
	s.callers = append(s.callers, *caller)
	s.calls = append(s.calls, call)
}

func (s *scriptedWorkflows) List(_ context.Context, caller *Caller) ([]Info, error) {
	s.record(caller, "list")
	return nil, s.err
}

func (s *scriptedWorkflows) Start(_ context.Context, caller *Caller, id, objective string) (RunState, error) {
	s.record(caller, "start "+id+" "+objective)
	return RunState{RunID: "run_1", WorkflowID: id, Status: "queued"}, s.err
}

func (s *scriptedWorkflows) Status(_ context.Context, caller *Caller, runID string) (RunState, error) {
	s.record(caller, "status "+runID)
	return RunState{RunID: runID, Status: "running", Steps: []StepState{{ID: "hold", Status: "running"}}}, s.err
}

func (s *scriptedWorkflows) Cancel(_ context.Context, caller *Caller, runID string) (RunState, error) {
	s.record(caller, "cancel "+runID)
	return RunState{RunID: runID, Status: "cancelled"}, s.err
}

func workflowToolRequest(class principal.Class, tool, args string) *toolbroker.ToolRequest {
	return &toolbroker.ToolRequest{
		SessionID:      "lobby/discord:owner/dm:601",
		PrincipalID:    "discord:601",
		PrincipalClass: class,
		AgentID:        "lobby",
		ToolName:       tool,
		ToolVersion:    tools.Version,
		Arguments:      json.RawMessage(args),
	}
}

func runWorkflowTool(t *testing.T, provider toolbroker.ToolProvider, request *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	t.Helper()
	regs := provider.Tools()
	for i := range regs {
		if regs[i].Definition.Name == request.ToolName && regs[i].Definition.Version == request.ToolVersion {
			return regs[i].Adapter(t.Context(), request, approval.Constraints{})
		}
	}
	t.Fatalf("tool %s@%s not registered by provider", request.ToolName, request.ToolVersion)
	return toolbroker.ToolResult{}, nil
}

func TestNewToolProviderRejectsNilController(t *testing.T) {
	provider, err := NewToolProvider(nil)
	if provider != nil || !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("NewToolProvider(nil) = %v, %v; want %s", provider, err, ErrorCodeInvalidArgument)
	}
	broker, err := toolbroker.New(&toolbroker.Options{Adapters: map[string]toolbroker.Adapter{}})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	for name, args := range map[string]string{
		ListToolName:   `{}`,
		StartToolName:  `{"id":"x"}`,
		StatusToolName: `{"run_id":"r"}`,
		CancelToolName: `{"run_id":"r"}`,
	} {
		req := workflowToolRequest(principal.ClassOwner, name, args)
		req.RequestID = "req-" + name
		req.TurnID = "turn-1"
		req.Trust = approval.TrustOwnerInput
		_, err := broker.Execute(t.Context(), req)
		if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
			t.Fatalf("%s on broker without workflow provider = %v, want %s", name, err, toolbroker.ResultPolicyDenied)
		}
	}
}

func TestWorkflowToolsMatchBuiltinCatalog(t *testing.T) {
	defs := ToolDefinitions()
	rules := ToolRules()
	if len(defs) != 4 || len(rules) != 4 {
		t.Fatalf("definitions=%d rules=%d, want 4 each", len(defs), len(rules))
	}

	payloadMatrix := map[string][]struct {
		name string
		raw  string
		ok   bool
	}{
		ListToolName: {
			{name: "empty object", raw: `{}`, ok: true},
			{name: "unknown key", raw: `{"id":"x"}`, ok: false},
			{name: "not object", raw: `[]`, ok: false},
			{name: "trailing data", raw: `{} {}`, ok: false},
		},
		StartToolName: {
			{name: "id only", raw: `{"id":"book_visit"}`, ok: true},
			{name: "id and objective", raw: `{"id":"book_visit","objective":"Saturday"}`, ok: true},
			{name: "max objective runes", raw: `{"id":"x","objective":"` + strings.Repeat("é", MaxObjectiveRunes) + `"}`, ok: true},
			{name: "over max objective runes", raw: `{"id":"x","objective":"` + strings.Repeat("é", MaxObjectiveRunes+1) + `"}`, ok: false},
			{name: "missing id", raw: `{}`, ok: false},
			{name: "empty id", raw: `{"id":""}`, ok: false},
			{name: "non-string objective", raw: `{"id":"x","objective":7}`, ok: false},
			{name: "unknown key", raw: `{"id":"x","version":2}`, ok: false},
		},
		StatusToolName: {
			{name: "valid", raw: `{"run_id":"run_1"}`, ok: true},
			{name: "missing run_id", raw: `{}`, ok: false},
			{name: "empty run_id", raw: `{"run_id":""}`, ok: false},
			{name: "unknown key", raw: `{"run_id":"r","id":"x"}`, ok: false},
		},
		CancelToolName: {
			{name: "valid", raw: `{"run_id":"run_1"}`, ok: true},
			{name: "empty run_id", raw: `{"run_id":""}`, ok: false},
			{name: "unknown key", raw: `{"run_id":"r","force":true}`, ok: false},
		},
	}

	for i := range defs {
		got := defs[i]
		if got.Validator == nil {
			t.Fatalf("%s Validator must not be nil", got.Key())
		}
		if got.Name == StatusToolName && !got.UntrustedOutput {
			t.Fatalf("%s must set UntrustedOutput", got.Name)
		}
		wantRule := toolbroker.DefaultRule(&got)
		if !reflect.DeepEqual(rules[i], wantRule) {
			t.Fatalf("%s rule mismatch:\n got: %+v\nwant: %+v", got.Name, rules[i], wantRule)
		}
		for _, tc := range payloadMatrix[got.Name] {
			t.Run(got.Name+"/"+tc.name, func(t *testing.T) {
				gotOut, gotErr := got.Validate(json.RawMessage(tc.raw))
				if (gotErr == nil) != tc.ok {
					t.Fatalf("got.Validate(%s) err = %v, want ok=%t", tc.raw, gotErr, tc.ok)
				}
				if tc.ok && !json.Valid(gotOut) {
					t.Fatalf("validated output is not valid JSON: %s", gotOut)
				}
			})
		}
	}
}

func TestWorkflowAdaptersPassTheCallerAndShapeResults(t *testing.T) {
	controller := &scriptedWorkflows{}
	provider, err := NewToolProvider(controller)
	if err != nil {
		t.Fatalf("NewToolProvider: %v", err)
	}
	result, err := runWorkflowTool(t, provider, workflowToolRequest(principal.ClassPublic, ListToolName, `{}`))
	if err != nil || string(result.Output) != `{"workflows":[]}` {
		t.Fatalf("list = %s, %v", result.Output, err)
	}
	result, err = runWorkflowTool(t, provider, workflowToolRequest(principal.ClassPublic, StartToolName, `{"id":"book_visit","objective":"Saturday"}`))
	if err != nil || string(result.Output) != `{"run_id":"run_1","workflow_id":"book_visit","status":"queued"}` {
		t.Fatalf("start = %s, %v", result.Output, err)
	}
	result, err = runWorkflowTool(t, provider, workflowToolRequest(principal.ClassPublic, StatusToolName, `{"run_id":"run_1"}`))
	if err != nil || string(result.Output) != `{"run_id":"run_1","status":"running","steps":[{"id":"hold","status":"running"}]}` {
		t.Fatalf("status = %s, %v", result.Output, err)
	}
	if _, err := runWorkflowTool(t, provider, workflowToolRequest("", CancelToolName, `{"run_id":"run_1"}`)); err != nil {
		t.Fatal(err)
	}
	want := Caller{SessionID: "lobby/discord:owner/dm:601", PrincipalID: "discord:601", PrincipalClass: principal.ClassPublic, AgentID: "lobby"}
	if controller.callers[0] != want || controller.callers[3].PrincipalClass != principal.ClassOwner {
		t.Fatalf("callers = %+v", controller.callers)
	}
	if strings.Join(controller.calls, "|") != "list|start book_visit Saturday|status run_1|cancel run_1" {
		t.Fatalf("calls = %v", controller.calls)
	}
}

func TestWorkflowAdaptersMapControllerErrors(t *testing.T) {
	controller := &scriptedWorkflows{}
	provider, err := NewToolProvider(controller)
	if err != nil {
		t.Fatalf("NewToolProvider: %v", err)
	}
	for _, tc := range []struct {
		err   error
		class toolbroker.ResultClass
		code  string
	}{
		{codedError(ErrorCodeNotPermitted, "denied"), toolbroker.ResultPolicyDenied, string(ErrorCodeNotPermitted)},
		{codedError(ErrorCodeRunNotFound, "missing"), toolbroker.ResultInvalidArgument, string(ErrorCodeRunNotFound)},
		{errors.New("ingress unreachable"), toolbroker.ResultExecutionFailed, "workflow request failed"},
	} {
		controller.err = tc.err
		_, err := runWorkflowTool(t, provider, workflowToolRequest(principal.ClassTrusted, StartToolName, `{"id":"refund"}`))
		if !fault.HasCode(err, tc.class) || !strings.Contains(err.Error(), tc.code) {
			t.Fatalf("controller error %v surfaced as %v", tc.err, err)
		}
	}
}

func TestWorkflowDefinitionsAreReadTierOptInAndStrict(t *testing.T) {
	byName := map[string]tools.Definition{}
	for _, def := range ToolDefinitions() {
		byName[def.Name] = def
		if def.Effectful || def.RequiresApproval || !def.OptIn {
			t.Fatalf("%s = %+v, want read tier and opt-in", def.Name, def)
		}
	}
	if !byName[StartToolName].ExternalSink || byName[StartToolName].StateChanging {
		t.Fatalf("%s flags = %+v, want ExternalSink only", StartToolName, byName[StartToolName])
	}
	if !byName[CancelToolName].StateChanging || byName[CancelToolName].ExternalSink {
		t.Fatalf("%s flags = %+v, want StateChanging only", CancelToolName, byName[CancelToolName])
	}
	for _, name := range []string{ListToolName, StatusToolName} {
		if byName[name].ExternalSink || byName[name].StateChanging {
			t.Fatalf("%s must not declare ExternalSink or StateChanging", name)
		}
	}
	for tool, cases := range map[string]map[string]bool{
		ListToolName: {`{}`: true, `{"id":"x"}`: false},
		StartToolName: {
			`{"id":"book_visit"}`: true, `{"id":"book_visit","objective":"Saturday"}`: true,
			`{}`: false, `{"id":""}`: false, `{"id":"x","version":2}`: false, `{"id":"x","permissions":["exec"]}`: false,
			`{"id":"x","objective":7}`: false, `{"id":"x","objective":"` + strings.Repeat("é", MaxObjectiveRunes+1) + `"}`: false,
			`{"id":"x","objective":"` + strings.Repeat("é", MaxObjectiveRunes) + `"}`: true,
		},
		StatusToolName: {`{"run_id":"run_1"}`: true, `{}`: false, `{"run_id":"r","id":"x"}`: false},
		CancelToolName: {`{"run_id":"run_1"}`: true, `{"run_id":""}`: false},
	} {
		definition := byName[tool]
		for raw, valid := range cases {
			if _, err := definition.Validate(json.RawMessage(raw)); (err == nil) != valid {
				t.Errorf("%s Validate(%.60s) err = %v, want valid=%t", tool, raw, err, valid)
			}
		}
	}
}
