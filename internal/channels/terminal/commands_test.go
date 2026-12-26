package terminal

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/command"
	"github.com/anggasct/aura/internal/platform/principal"
)

type recordedCommand struct {
	name, channel, class, result string
}

type commandSpy struct {
	seen []recordedCommand
}

func (s *commandSpy) Start(ctx context.Context, name, channel, class string) (spanCtx context.Context, finish func(string)) {
	return ctx, func(result string) {
		s.seen = append(s.seen, recordedCommand{name: name, channel: channel, class: class, result: result})
	}
}

func runCommands(t *testing.T, sessions *fakeSessions, input string) (out, diag string, runner *fakeRunner, spy *commandSpy) {
	t.Helper()
	runner = &fakeRunner{eventsFor: func(string) []Event { return []Event{{Kind: "turn.completed"}} }}
	spy = &commandSpy{}
	console, stdout, stderr, cancel := newConsoleForTestWithDeps(t, &Deps{
		Runner:          runner,
		Sessions:        sessions,
		AgentID:         "aura",
		CommandRecorder: spy,
	}, input)
	defer cancel()
	if err := console.Run(t.Context()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	return stdout.String(), stderr.String(), runner, spy
}

func TestTerminalHelpMatchesTheRegistryGolden(t *testing.T) {
	out, _, _, _ := runCommands(t, newFakeSessions(), "/help\n")
	want := `commands:
  /help                                              show this help
  /status                                            show the current session
  /session [id]                                      show or switch to a session
  /new                                               start a new session
  /cancel                                            cancel the active turn
  /rewind [target]                                   rewind chat and workspace to a checkpoint
  /stop all                                          stop everything Aura is doing
  /skill <name> [request…]                           activate a skill
  /fast <message…>                                   run this turn on the fast model tier
  /deep <message…>                                   run this turn on the deep model tier
  /effort <off|low|medium|high|max|auto> <message…>  run this turn with a specific reasoning effort
  /exit, /quit                                       leave the console
  /clear                                             clear the screen
  .                                                  compose a multi-line prompt in $EDITOR (interactive)
`
	if out != want {
		t.Errorf("help =\n%s\nwant\n%s", out, want)
	}
	registry, err := command.New(CommandBinding())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := strings.Join(registry.Help(command.ChannelTerminal, principal.ClassOwner, true), "\n") + "\n"; got != out {
		t.Errorf("terminal help is not the registry help:\n%s", got)
	}
}

func TestTerminalRewindSwitchesActiveSessionID(t *testing.T) {
	t.Parallel()
	sessions := newFakeSessions()
	runner := &fakeRunner{}
	var stdout, stderr bytes.Buffer
	var seenSessionIDs []string
	ops := &stubTerminalOperations{
		planFn: func(group string, tokens []string) command.OperationPlan {
			if group != "sessions" || len(tokens) < 2 || tokens[0] != "rewind" || tokens[1] != "1" {
				return command.OperationPlan{Refusal: &command.Result{Lines: []string{"unexpected plan"}, Diagnostic: true, Code: command.ErrorCodeUsage}}
			}
			return command.OperationPlan{Operation: "sessions.rewind", Input: []byte(`{"target":"1"}`)}
		},
		runFn: func(run *command.OperationRun) command.OperationReply {
			seenSessionIDs = append(seenSessionIDs, run.Caller.SessionID)
			return command.OperationReply{
				Lines:     []string{"rewound to fork:new-sess"},
				SessionID: "fork:new-sess",
			}
		},
	}
	console, err := New(&Deps{
		Runner:     runner,
		Sessions:   sessions,
		In:         strings.NewReader("/rewind 1\n/status\n"),
		Out:        &stdout,
		Diag:       &stderr,
		Config:     Default(),
		Principal:  principal.OwnerID,
		AgentID:    "main",
		Operations: ops,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := console.Run(t.Context()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(seenSessionIDs) != 1 || seenSessionIDs[0] == "" || seenSessionIDs[0] == "fork:new-sess" {
		t.Fatalf("rewind caller session ids = %v, want initial session id", seenSessionIDs)
	}
	if !strings.Contains(stdout.String(), "fork:new-sess") {
		t.Fatalf("expected /status after /rewind to reflect switched session fork:new-sess, got:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}
}

type stubTerminalOperations struct {
	planFn func(group string, tokens []string) command.OperationPlan
	runFn  func(run *command.OperationRun) command.OperationReply
}

func (s *stubTerminalOperations) Plan(group string, tokens []string) command.OperationPlan {
	return s.planFn(group, tokens)
}

func (s *stubTerminalOperations) Run(_ context.Context, run *command.OperationRun) command.OperationReply {
	return s.runFn(run)
}

func TestTerminalCanonicalStatusAndCancel(t *testing.T) {
	sessions := newFakeSessions()
	out, _, _, spy := runCommands(t, sessions, "/status\n/cancel\n")
	want := "session sess_1\npersona aura\nevents 0\nturn idle\nno active turn\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	if len(spy.seen) != 2 || spy.seen[0] != (recordedCommand{"status", "terminal", "owner", "ok"}) || spy.seen[1].name != "cancel" {
		t.Errorf("observed = %+v", spy.seen)
	}
}

func TestTerminalRejectsExtraArguments(t *testing.T) {
	sessions := newFakeSessions()
	out, diag, runner, spy := runCommands(t, sessions, "/new now\n/status please\n/exit later\nprompt\n")
	if len(sessions.sessions) != 1 {
		t.Errorf("sessions = %d, want only the initial session", len(sessions.sessions))
	}
	for _, want := range []string{"usage: /new\n", "usage: /status\n", "usage: /exit\n"} {
		if !strings.Contains(diag, want) {
			t.Errorf("stderr = %q, want %q", diag, want)
		}
	}
	if out != "" {
		t.Errorf("stdout = %q, want nothing before the turn", out)
	}
	if len(runner.calls) != 1 {
		t.Errorf("turns = %d, want the prompt after /exit later to run", len(runner.calls))
	}
	for _, seen := range spy.seen {
		if seen.result != "usage" {
			t.Errorf("observed = %+v, want usage", seen)
		}
	}
}

func TestTerminalQuitAliasLeaves(t *testing.T) {
	_, _, runner, spy := runCommands(t, newFakeSessions(), "/QUIT\nignored\n")
	if len(runner.calls) != 0 {
		t.Errorf("turns = %d after /quit, want 0", len(runner.calls))
	}
	if len(spy.seen) != 1 || spy.seen[0].name != "exit" || spy.seen[0].result != "ok" {
		t.Errorf("observed = %+v", spy.seen)
	}
}

func TestTerminalUnrecognizedSlashTokensStayDiagnostics(t *testing.T) {
	_, diag, runner, spy := runCommands(t, newFakeSessions(), "/bogus\n/a_b\n/\n")
	for _, want := range []string{"aura: unknown command /bogus (try /help)", "aura: unknown command /a_b (try /help)", "aura: unknown command / (try /help)"} {
		if !strings.Contains(diag, want) {
			t.Errorf("stderr = %q, want %q", diag, want)
		}
	}
	if len(runner.calls) != 0 || len(spy.seen) != 0 {
		t.Errorf("turns = %d observed = %+v, want none", len(runner.calls), spy.seen)
	}
}

func TestTerminalNewSessionNotesOnStderr(t *testing.T) {
	sessions := newFakeSessions()
	out, diag, runner, _ := runCommands(t, sessions, "/new\nprompt\n")
	if !strings.Contains(diag, "new session sess_2") || strings.Contains(out, "new session") {
		t.Errorf("stdout = %q stderr = %q", out, diag)
	}
	if len(runner.calls) != 1 || runner.calls[0].SessionID != "sess_2" || runner.calls[0].AgentID != "aura" {
		t.Errorf("turn = %+v, want sess_2 as aura", runner.calls)
	}
}

func TestTheConsoleCallerIsTheOwnerInADirectChat(t *testing.T) {
	console, _, _, cancel := newConsoleForTestWithDeps(t, &Deps{
		Runner:   &fakeRunner{eventsFor: func(string) []Event { return nil }},
		Sessions: newFakeSessions(),
		AgentID:  "aura",
	}, "")
	defer cancel()

	caller := console.caller()

	if !caller.Direct || caller.Class != principal.ClassOwner || caller.Channel != command.ChannelTerminal {
		t.Errorf("caller = %+v, want the owner in a direct terminal chat", caller)
	}
}
