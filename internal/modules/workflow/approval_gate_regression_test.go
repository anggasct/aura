package workflow

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
)

type unreceivedSignalInvocation struct {
	key     string
	payload []byte
	timerCh chan time.Time
}

func (u *unreceivedSignalInvocation) Run() durable.RunRef {
	return durable.RunRef{Key: u.key}
}
func (u *unreceivedSignalInvocation) Payload() []byte { return u.payload }
func (u *unreceivedSignalInvocation) Timer(time.Duration) <-chan time.Time {
	if u.timerCh != nil {
		return u.timerCh
	}
	return make(chan time.Time)
}
func (u *unreceivedSignalInvocation) Sleep(time.Duration) error { return nil }
func (u *unreceivedSignalInvocation) Signal(context.Context, string) ([]byte, bool) {
	return nil, false
}
func (u *unreceivedSignalInvocation) Wait(context.Context, string, time.Duration) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}
func (u *unreceivedSignalInvocation) WaitUntil(context.Context, string, time.Time) (payload []byte, timedOut, ok bool) {
	return nil, false, false
}
func (u *unreceivedSignalInvocation) RunAction(ctx context.Context, _ string, fn func(context.Context) ([]byte, error)) ([]byte, error) {
	return fn(ctx)
}

func approvalGatedWorkflowSpec(id string, gateKind Kind, timeout time.Duration) *Spec {
	toolID := "write_file"
	gateExec := ExecutorSpec{Kind: gateKind}
	if gateKind == KindWait {
		toolID = "read_file"
		ev := "deployment.ready"
		gateExec.Event = &ev
	}
	return &Spec{
		ID:      id,
		Version: 1,
		Name:    id,
		Goal:    "verify approval and wait gate enforcement",
		Source:  SourceDefined,
		Steps: []StepSpec{
			{
				ID:       "gate",
				Executor: gateExec,
				Timeout:  timeout,
				Retry:    RetryPolicy{Attempts: 0, Backoff: time.Millisecond},
			},
			{
				ID:        "after_gate",
				DependsOn: []string{"gate"},
				Executor:  ExecutorSpec{Kind: KindTool, ToolID: &toolID, ToolArgs: json.RawMessage(`{"path":"out.txt"}`)},
				Timeout:   5 * time.Second,
				Retry:     RetryPolicy{Attempts: 0, Backoff: time.Millisecond},
			},
		},
	}
}

func TestWorkflowApprovalAndWaitTimeoutNeverBypassGate(t *testing.T) {
	for _, driverTC := range []struct {
		name   string
		driver Driver
	}{
		{name: "concurrent", driver: DriverConcurrent},
		{name: "serial", driver: DriverSerial},
	} {
		for _, kindTC := range []struct {
			name string
			kind Kind
		}{
			{name: "approval", kind: KindApproval},
			{name: "wait", kind: KindWait},
		} {
			t.Run(driverTC.name+"/"+kindTC.name, func(t *testing.T) {
				tools := &fakeToolRunner{}
				interpreter, fake, disk := driverTestSetup(t, tools, driverTC.driver)
				spec := approvalGatedWorkflowSpec("wf_timeout_"+driverTC.name+"_"+kindTC.name, kindTC.kind, 20*time.Millisecond)
				installAll(t, interpreter, spec)

				run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
				if err != nil {
					t.Fatalf("newRun: %v", err)
				}

				if driverTC.driver == DriverSerial {
					inv, _ := holdInvocation(t, fake, "serial-timeout-"+run.ID)
					terminal, driveErr := interpreter.DriveSerial(t.Context(), inv, run.ID)
					if driveErr != nil {
						t.Fatalf("DriveSerial: %v", driveErr)
					}
					if terminal != RunFailed {
						t.Fatalf("DriveSerial terminal = %q, want %q", terminal, RunFailed)
					}
				} else {
					if _, err := fake.Start(t.Context(), durable.StartRequest{
						Handler: HandlerName,
						Key:     "workflow/" + run.ID,
						Payload: mustEncode(tickPayload{RunID: run.ID, DefinitionID: spec.ID, Version: spec.Version}),
					}); err != nil {
						t.Fatalf("Start: %v", err)
					}
					waitForRunStatus(t, disk, run.ID, RunFailed, 5*time.Second)
				}

				gotRun, err := disk.Run(t.Context(), run.ID)
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if gotRun.Status != RunFailed || gotRun.ErrorCode != string(ErrorCodeStepTimeout) {
					t.Fatalf("run = (status=%q error=%q), want (failed, %s)", gotRun.Status, gotRun.ErrorCode, ErrorCodeStepTimeout)
				}
				steps, err := disk.Steps(t.Context(), run.ID)
				if err != nil {
					t.Fatalf("Steps: %v", err)
				}
				for _, s := range steps {
					if s.StepID == "gate" && (s.Status != StepFailed || s.ErrorCode != string(ErrorCodeStepTimeout)) {
						t.Fatalf("gate step = (status=%q error=%q), want (failed, %s)", s.Status, s.ErrorCode, ErrorCodeStepTimeout)
					}
					if s.StepID == "after_gate" && s.Status == StepSucceeded {
						t.Fatalf("downstream step after_gate succeeded despite gate timeout: %+v", s)
					}
				}
				tools.mu.Lock()
				called := len(tools.called)
				tools.mu.Unlock()
				if called != 0 {
					t.Fatalf("downstream tool called %d times after gate timeout, want 0", called)
				}
			})
		}
	}
}

func TestWorkflowUnreceivedGateSignalNeverBypassGate(t *testing.T) {
	for _, driverTC := range []struct {
		name   string
		driver Driver
	}{
		{name: "concurrent", driver: DriverConcurrent},
		{name: "serial", driver: DriverSerial},
	} {
		for _, kindTC := range []struct {
			name string
			kind Kind
		}{
			{name: "approval", kind: KindApproval},
			{name: "wait", kind: KindWait},
		} {
			t.Run(driverTC.name+"/"+kindTC.name, func(t *testing.T) {
				tools := &fakeToolRunner{}
				interpreter, _, disk := driverTestSetup(t, tools, driverTC.driver)
				spec := approvalGatedWorkflowSpec("wf_unreceived_"+driverTC.name+"_"+kindTC.name, kindTC.kind, time.Minute)
				installAll(t, interpreter, spec)

				run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
				if err != nil {
					t.Fatalf("newRun: %v", err)
				}

				if driverTC.driver == DriverSerial {
					inv := &unreceivedSignalInvocation{key: "serial-unreceived-" + run.ID}
					terminal, driveErr := interpreter.DriveSerial(t.Context(), inv, run.ID)
					if driveErr != nil {
						t.Fatalf("DriveSerial: %v", driveErr)
					}
					if terminal != RunFailed {
						t.Fatalf("DriveSerial terminal = %q, want %q", terminal, RunFailed)
					}
				} else {
					inv := &unreceivedSignalInvocation{
						key:     "workflow/" + run.ID,
						payload: mustEncode(tickPayload{RunID: run.ID, DefinitionID: spec.ID, Version: spec.Version}),
					}
					if err := interpreter.handleInvocation(t.Context(), inv); err != nil {
						t.Fatalf("handleInvocation: %v", err)
					}
				}

				gotRun, err := disk.Run(t.Context(), run.ID)
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if gotRun.Status != RunFailed || gotRun.ErrorCode != string(ErrorCodeStepFailed) {
					t.Fatalf("run = (status=%q error=%q), want (failed, %s)", gotRun.Status, gotRun.ErrorCode, ErrorCodeStepFailed)
				}
				steps, err := disk.Steps(t.Context(), run.ID)
				if err != nil {
					t.Fatalf("Steps: %v", err)
				}
				for _, s := range steps {
					if s.StepID == "gate" && (s.Status != StepFailed || s.ErrorCode == "") {
						t.Fatalf("gate step = (status=%q error=%q), want failed with non-empty error code", s.Status, s.ErrorCode)
					}
					if s.StepID == "after_gate" && s.Status == StepSucceeded {
						t.Fatalf("downstream step after_gate succeeded despite unreceived gate signal: %+v", s)
					}
				}
				tools.mu.Lock()
				called := len(tools.called)
				tools.mu.Unlock()
				if called != 0 {
					t.Fatalf("downstream tool called %d times after unreceived signal, want 0", called)
				}
			})
		}
	}
}

func TestWorkflowConcurrentApprovalTimeoutRaceNeverMarksSucceeded(t *testing.T) {
	var executed atomic.Int32
	tools := &fakeToolRunner{
		output: func(string) json.RawMessage {
			executed.Add(1)
			return json.RawMessage(`{"ok":true}`)
		},
	}
	interpreter, _, disk := driverTestSetup(t, tools, DriverConcurrent)
	spec := approvalGatedWorkflowSpec("wf_timeout_race", KindApproval, 5*time.Millisecond)
	installAll(t, interpreter, spec)

	for range 10 {
		run, err := disk.newRun(t.Context(), spec, &RunInput{}, ownerOrigin())
		if err != nil {
			t.Fatalf("newRun: %v", err)
		}
		timerCh := make(chan time.Time)
		close(timerCh)
		wrapped := &unreceivedSignalInvocation{
			key:     "race-" + run.ID,
			payload: mustEncode(tickPayload{RunID: run.ID, DefinitionID: spec.ID, Version: spec.Version}),
			timerCh: timerCh,
		}
		if err := interpreter.handleInvocation(t.Context(), wrapped); err != nil {
			t.Fatalf("handleInvocation: %v", err)
		}
		gotRun, err := disk.Run(t.Context(), run.ID)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if gotRun.Status == RunSucceeded {
			t.Fatalf("run %s unexpectedly succeeded on approval timeout race", run.ID)
		}
		if gotRun.Status != RunFailed {
			t.Fatalf("run %s status = %q, want %q", run.ID, gotRun.Status, RunFailed)
		}
	}
	if got := executed.Load(); got != 0 {
		t.Fatalf("downstream tool executed %d times across timeout races, want 0", got)
	}
}
