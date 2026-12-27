package terminal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"log/slog"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	kitapproval "github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools/displaytest"
)

type approvalRunner struct {
	bridge *ApprovalBridge
	card   *ApprovalCard

	mu       sync.Mutex
	accepted bool
	askErr   error
}

func (r *approvalRunner) Run(ctx context.Context, req *Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		accepted, err := r.bridge.Decide(ctx, r.card)
		r.mu.Lock()
		r.accepted = accepted
		r.askErr = err
		r.mu.Unlock()
		yield(Event{Kind: "model.delta", Payload: delta("working")}, nil)
		if accepted {
			yield(Event{Kind: "tool.completed", Author: req.SessionID}, nil)
		}
		yield(Event{Kind: "turn.completed"}, nil)
	}
}

func (r *approvalRunner) decision() (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.accepted, r.askErr
}

func testCard() *ApprovalCard {
	return &ApprovalCard{
		ToolName:       "exec",
		ToolVersion:    "v1",
		SessionID:      "sess_1",
		TurnID:         "turn_1",
		PrincipalID:    "owner",
		Arguments:      `{"command":["ls","-la"]}`,
		Network:        false,
		Timeout:        30 * time.Second,
		MaxOutputBytes: 65536,
		PolicyVersion:  "builtin-tools-v1",
		ReasonCode:     "approval_required",
		ExpiresAt:      time.Now().Add(5 * time.Minute),
	}
}

func newApprovalConsole(t *testing.T, runner Runner, sess *fakeSessions, in io.Reader) (*Console, *ApprovalBridge, *bytes.Buffer) {
	t.Helper()
	bridge := NewApprovalBridge()
	out := &bytes.Buffer{}
	diag := &bytes.Buffer{}
	console, err := New(&Deps{
		Runner:   runner,
		Sessions: sess,
		Renderer: PlainRenderer{},
		In:       in,
		Out:      out,
		Diag:     diag,
		Config: Config{
			MaxInputBytes:       1000,
			InMemoryHistory:     100,
			SecondInterruptTime: configkit.Duration(2 * time.Second),
		},
		Principal: "owner",
		TTY: NewTTYRenderer(TTYOptions{
			Out:     testWriteCloser{Writer: out},
			Width:   func() int { return 80 },
			Hz:      500,
			Styling: false,
		}),
		Approvals: bridge,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return console, bridge, out
}

func TestApprovalAcceptedExecutesTool(t *testing.T) {
	runner := &approvalRunner{bridge: NewApprovalBridge(), card: testCard()}
	console, bridge, out := newApprovalConsole(t, runner, newFakeSessions(), strings.NewReader("hi\ny\n"))
	runner.bridge = bridge
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	accepted, askErr := runner.decision()
	if askErr != nil || !accepted {
		t.Fatalf("decision = %v, %v; want accepted", accepted, askErr)
	}
	if !strings.Contains(out.String(), "approval required: exec@v1") {
		t.Errorf("output = %q, want the approval card", out.String())
	}
	if !strings.Contains(out.String(), "approval accepted: exec@v1") {
		t.Errorf("output = %q, want the accepted outcome", out.String())
	}
}

func TestTerminalCardNamesTheTaintSource(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason string
		notice string
	}{
		{"untrusted input", approval.ReasonUntrustedInput, approval.UntrustedInputNotice},
		{"untrusted trust grant", approval.ReasonUntrustedTrustGrant, approval.UntrustedTrustGrantNotice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			card := testCard()
			card.ReasonCode = tc.reason
			card.TaintSource = "a forwarded or quoted message"
			rendered := renderApprovalCard(card, 0)
			lines := strings.Split(rendered, "\n")
			if len(lines) < 3 {
				t.Fatalf("rendered = %q", rendered)
			}
			if lines[1] != tc.notice {
				t.Errorf("line 1 = %q, want %q", lines[1], tc.notice)
			}
			if lines[2] != "came in through: a forwarded or quoted message" {
				t.Errorf("line 2 = %q, want came in through line", lines[2])
			}
		})
	}
}

func TestApprovalCardDisplaysCanonicalScope(t *testing.T) {
	runner := &approvalRunner{bridge: NewApprovalBridge(), card: testCard()}
	console, bridge, out := newApprovalConsole(t, runner, newFakeSessions(), strings.NewReader("hi\nyes\n"))
	runner.bridge = bridge
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	rendered := out.String()
	for _, want := range []string{
		`arguments: {"command":["ls","-la"]}`,
		"session: sess_1",
		"principal: owner",
		"effect: network=false timeout=30s max_output_bytes=65536",
		"policy: builtin-tools-v1 (approval_required)",
		"approve exactly this request? [y/N]",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("card = %q, want %q", rendered, want)
		}
	}
	if accepted, _ := runner.decision(); !accepted {
		t.Errorf("decision not accepted for explicit yes")
	}
}

func TestApprovalDefaultActionIsReject(t *testing.T) {
	runner := &approvalRunner{bridge: NewApprovalBridge(), card: testCard()}
	console, bridge, out := newApprovalConsole(t, runner, newFakeSessions(), strings.NewReader("hi\n\n"))
	runner.bridge = bridge
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if accepted, _ := runner.decision(); accepted {
		t.Errorf("empty answer must reject")
	}
	if !strings.Contains(out.String(), "approval rejected: exec@v1") {
		t.Errorf("output = %q, want rejection outcome", out.String())
	}
}

func TestApprovalExplicitReject(t *testing.T) {
	runner := &approvalRunner{bridge: NewApprovalBridge(), card: testCard()}
	console, bridge, out := newApprovalConsole(t, runner, newFakeSessions(), strings.NewReader("hi\nn\n"))
	runner.bridge = bridge
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if accepted, _ := runner.decision(); accepted {
		t.Errorf("explicit n must reject")
	}
	if !strings.Contains(out.String(), "approval rejected: exec@v1") {
		t.Errorf("output = %q, want rejection outcome", out.String())
	}
}

func TestApprovalEOFRejects(t *testing.T) {
	runner := &approvalRunner{bridge: NewApprovalBridge(), card: testCard()}
	console, bridge, out := newApprovalConsole(t, runner, newFakeSessions(), strings.NewReader("hi\n"))
	runner.bridge = bridge
	if err := console.Run(context.Background()); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if accepted, _ := runner.decision(); accepted {
		t.Errorf("EOF must reject")
	}
	if !strings.Contains(out.String(), "approval rejected (input closed): exec@v1") {
		t.Errorf("output = %q, want input-closed rejection", out.String())
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type syncOutput struct{ s *syncBuffer }

func (o syncOutput) WriteContext(_ context.Context, p []byte) (int, error) { return o.s.Write(p) }
func (o syncOutput) Close() error                                          { return nil }

func TestApprovalExpiryRejects(t *testing.T) {
	runner := &approvalRunner{bridge: NewApprovalBridge()}
	card := testCard()
	card.ExpiresAt = time.Now().Add(50 * time.Millisecond)
	runner.card = card
	pr, pw := io.Pipe()
	bridge := NewApprovalBridge()
	runner.bridge = bridge
	out := &syncBuffer{}
	diag := &bytes.Buffer{}
	console, err := New(&Deps{
		Runner:   runner,
		Sessions: newFakeSessions(),
		Renderer: PlainRenderer{},
		In:       pr,
		Out:      out,
		Diag:     diag,
		Config: Config{
			MaxInputBytes:       1000,
			InMemoryHistory:     100,
			SecondInterruptTime: configkit.Duration(2 * time.Second),
		},
		Principal: "owner",
		TTY: NewTTYRenderer(TTYOptions{
			Out:     syncOutput{s: out},
			Width:   func() int { return 80 },
			Hz:      500,
			Styling: false,
		}),
		Approvals: bridge,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- console.Run(ctx) }()
	if _, err := pw.Write([]byte("hi\n")); err != nil {
		t.Fatalf("write prompt: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "approval rejected (expired): exec@v1") {
			break
		}
		goruntime.Gosched()
	}
	if !strings.Contains(out.String(), "approval rejected (expired): exec@v1") {
		t.Fatalf("output = %q, want expired rejection", out.String())
	}
	if accepted, _ := runner.decision(); accepted {
		t.Errorf("expired card must reject")
	}
	cancel()
	if err := pw.Close(); err != nil {
		t.Fatalf("close input: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("console did not stop after cancellation")
	}
}

type lateApprovalRunner struct {
	bridge *ApprovalBridge
	card   *ApprovalCard

	mu      sync.Mutex
	prompts []string
	turns   int
}

func (r *lateApprovalRunner) Run(ctx context.Context, req *Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		r.mu.Lock()
		r.prompts = append(r.prompts, req.Parts[0].Text)
		r.turns++
		turn := r.turns
		r.mu.Unlock()
		if turn == 1 {
			_, _ = r.bridge.Decide(ctx, r.card)
		}
		yield(Event{Kind: "turn.completed"}, nil)
	}
}

func (r *lateApprovalRunner) promptList() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.prompts...)
}

func TestLateApprovalInputIsDiscardedInsteadOfBecomingPrompt(t *testing.T) {
	pr, pw := io.Pipe()
	bridge := NewApprovalBridge()
	runner := &lateApprovalRunner{bridge: bridge, card: testCard()}
	runner.card.ExpiresAt = time.Now().Add(50 * time.Millisecond)
	out := &syncBuffer{}
	console, err := New(&Deps{
		Runner:   runner,
		Sessions: newFakeSessions(),
		Renderer: PlainRenderer{},
		In:       pr,
		Out:      out,
		Diag:     &bytes.Buffer{},
		Config: Config{
			MaxInputBytes:       1000,
			InMemoryHistory:     100,
			SecondInterruptTime: configkit.Duration(2 * time.Second),
		},
		Principal: "owner",
		TTY: NewTTYRenderer(TTYOptions{
			Out:     syncOutput{s: out},
			Width:   func() int { return 80 },
			Hz:      500,
			Styling: false,
		}),
		Approvals: bridge,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- console.Run(context.Background()) }()
	if _, err := pw.Write([]byte("first\n")); err != nil {
		t.Fatalf("write first prompt: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(out.String(), "approval rejected (expired): exec@v1") {
		goruntime.Gosched()
	}
	if !strings.Contains(out.String(), "approval rejected (expired): exec@v1") {
		t.Fatalf("output = %q, want expired rejection", out.String())
	}
	writeDone := make(chan error, 1)
	go func() {
		_, err := pw.Write([]byte("y\nsecond\n"))
		writeDone <- err
	}()
	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatalf("write late input: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("late input was not consumed")
	}
	if err := pw.Close(); err != nil {
		t.Fatalf("close input: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("console did not stop")
	}
	got := runner.promptList()
	if len(got) != 2 || got[0] != "first" || got[1] != "second" {
		t.Fatalf("prompts = %v, want [first second]", got)
	}
}

func TestApprovalCardSanitizesInjectedSequences(t *testing.T) {
	card := testCard()
	card.Arguments = `{"command":["\u001b[31mevil\u0007"]}`
	rendered := renderApprovalCard(card, 80)
	if strings.ContainsAny(rendered, "\x1b\x07") {
		t.Errorf("card = %q, want control sequences stripped", rendered)
	}
	if !strings.Contains(rendered, "arguments:") {
		t.Errorf("card = %q, want arguments section", rendered)
	}
}

func TestApprovalAcceptedTokens(t *testing.T) {
	for _, line := range []string{"y", "Y", "yes", "YES", " y ", "y\t"} {
		if !approvalAccepted(line) {
			t.Errorf("approvalAccepted(%q) = false, want true", line)
		}
	}
	for _, line := range []string{"", "n", "N", "no", "yeah", "approve", "1"} {
		if approvalAccepted(line) {
			t.Errorf("approvalAccepted(%q) = true, want false", line)
		}
	}
}

func TestApprovalBridgeWithoutAskerIsIdle(t *testing.T) {
	bridge := NewApprovalBridge()
	select {
	case <-bridge.readyCh():
		t.Fatal("fresh bridge must not signal readiness")
	default:
	}
	if ask := bridge.take(); ask != nil {
		t.Fatalf("take = %+v, want nil", ask)
	}
}

func TestApprovalBridgeSecondAskFailsClosed(t *testing.T) {
	bridge := NewApprovalBridge()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := bridge.Decide(ctx, testCard()); err == nil {
			t.Error("cancelled ask must return an error")
		}
	}()
	<-bridge.readyCh()
	if _, err := bridge.Decide(context.Background(), testCard()); err == nil {
		t.Fatal("second concurrent ask must fail")
	}
	cancel()
	<-done
}

func TestApprovalBridgeSecondAskFailsClosedWhileServing(t *testing.T) {
	bridge := NewApprovalBridge()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := make(chan error, 1)
	go func() {
		_, err := bridge.Decide(ctx, testCard())
		first <- err
	}()
	<-bridge.readyCh()
	ask := bridge.take()
	if ask == nil {
		t.Fatal("take = nil, want the pending ask")
	}
	if again := bridge.take(); again != nil {
		t.Fatal("take must hand the ask to the renderer exactly once")
	}
	secondErr := make(chan error, 1)
	go func() {
		_, err := bridge.Decide(context.Background(), testCard())
		secondErr <- err
	}()
	select {
	case err := <-secondErr:
		if err == nil {
			t.Fatal("second concurrent ask must fail while the first is being served")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second concurrent ask blocked instead of failing closed")
	}
	ask.answer(approvalDecision{accepted: true})
	if err := <-first; err != nil {
		t.Fatalf("first ask ended with error: %v", err)
	}
	second := make(chan error, 1)
	secondCtx, secondCancel := context.WithCancel(context.Background())
	go func() {
		_, err := bridge.Decide(secondCtx, testCard())
		second <- err
	}()
	<-bridge.readyCh()
	secondCancel()
	if err := <-second; err == nil {
		t.Fatal("cancelled second ask must return an error")
	}
}

func TestApprovalCardShowsEveryScenarioOfTheApprovalDisplay(t *testing.T) {
	for _, width := range []int{0, 100, 200} {
		for _, scenario := range displaytest.Scenarios() {
			t.Run(scenario.Name+"/width "+strconv.Itoa(width), func(t *testing.T) {
				card := testCard()
				card.Arguments = scenario.Text(t)
				rendered := renderApprovalCard(card, width)
				scenario.Check(t, rendered, width > 0)
				if !strings.Contains(rendered, "approve exactly this request?") {
					t.Errorf("card lost its prompt:\n%s", rendered)
				}
			})
		}
	}
}

func TestApprovalCardStatesTheUntrustedInputReason(t *testing.T) {
	for _, reason := range []string{"approval_required", approval.ReasonUntrustedInput} {
		t.Run(reason, func(t *testing.T) {
			rendered := renderApprovalCard(&ApprovalCard{ToolName: "web_fetch", ToolVersion: "v1", SessionID: "s", PrincipalID: "p", Arguments: "{}", ReasonCode: reason}, 0)
			lines := strings.Split(rendered, "\n")
			count := strings.Count(rendered, approval.UntrustedInputNotice)
			if reason != approval.ReasonUntrustedInput {
				if count != 0 {
					t.Errorf("card states the untrusted input reason for %q", reason)
				}
				return
			}
			if count != 1 || !strings.HasPrefix(lines[0], "approval required: web_fetch@v1") || lines[1] != approval.UntrustedInputNotice {
				t.Errorf("card does not state the reason on the line after its header, once: %q", lines[:3])
			}
		})
	}
}

func TestApprovalCardStatesTheContentUnverifiedReason(t *testing.T) {
	rendered := renderApprovalCard(&ApprovalCard{ToolName: "aura_cron_add", ToolVersion: "v1", SessionID: "s", PrincipalID: "p", Arguments: "{}", ReasonCode: approval.ReasonContentUnverified}, 0)
	lines := strings.Split(rendered, "\n")
	if lines[1] != approval.ContentUnverifiedNotice || strings.Contains(rendered, approval.UntrustedInputNotice) {
		t.Errorf("card does not state the unverified content reason on the line after its header: %q", lines[:3])
	}
}

type terminalScopedRecorder struct {
	mu       sync.Mutex
	requests []kitapproval.ScopedGrantRequest
	err      error
}

func (r *terminalScopedRecorder) RecordScopedGrant(_ context.Context, req *kitapproval.ScopedGrantRequest) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, *req)
	return r.err
}

func TestChannelsExecScopedGrantCards(t *testing.T) {
	cleanCard := &ApprovalCard{
		ToolName:         "exec",
		ToolVersion:      "v1",
		SessionID:        "sess-1",
		PrincipalID:      principal.OwnerID,
		Arguments:        `{"command":["go","test","./..."]}`,
		ScopedGrantKey:   "exec:prefix:go test",
		ScopedGrantLabel: "go test *",
	}
	rendered := renderApprovalCard(cleanCard, 0)
	if !strings.Contains(rendered, `approve? [y] once / [a] always allow "go test *" / [N] deny: `) {
		t.Fatalf("clean scoped card missing always-allow prompt:\n%s", rendered)
	}

	taintedCard := *cleanCard
	taintedCard.ReasonCode = approval.ReasonUntrustedInput
	renderedTainted := renderApprovalCard(&taintedCard, 0)
	if strings.Contains(renderedTainted, "[a] always allow") || !strings.Contains(renderedTainted, "approve exactly this request? [y/N]") {
		t.Fatalf("tainted card must omit always-allow option:\n%s", renderedTainted)
	}

	if accepted, always := approvalChoice("a", false); accepted || always {
		t.Fatalf("approvalChoice('a', false) = (%v, %v), want (false, false)", accepted, always)
	}
	if accepted, always := approvalChoice("a", true); !accepted || !always {
		t.Fatalf("approvalChoice('a', true) = (%v, %v), want (true, true)", accepted, always)
	}

	bridge := NewApprovalBridge()
	rec := &terminalScopedRecorder{}
	decider := ApprovalDeciderWithScopedGrants(bridge, rec, slog.New(slog.DiscardHandler))
	done := make(chan bool, 1)
	go func() {
		ok, err := decider(t.Context(), &toolbroker.ApprovalPrompt{
			ToolName:         "exec",
			ToolVersion:      "v1",
			SessionID:        "sess-1",
			PrincipalID:      principal.OwnerID,
			Arguments:        `{"command":["go","test","./..."]}`,
			ScopedGrantKey:   "exec:prefix:go test",
			ScopedGrantLabel: "go test *",
		})
		if err != nil {
			t.Errorf("decider: %v", err)
		}
		done <- ok
	}()
	<-bridge.readyCh()
	ask := bridge.take()
	if ask == nil || ask.card.ScopedGrantKey != "exec:prefix:go test" || ask.card.recordAlways == nil {
		t.Fatalf("ask card = %+v", ask)
	}
	ask.answer(approvalDecision{accepted: true, always: true})
	if !<-done {
		t.Fatal("decider returned false for always-allow")
	}
	if len(rec.requests) != 1 || rec.requests[0].GrantKey != "exec:prefix:go test" || rec.requests[0].OwnerID != principal.OwnerID {
		t.Fatalf("recorded scoped grants = %+v", rec.requests)
	}

	failRec := &terminalScopedRecorder{err: errors.New("cap reached")}
	runner := &scopedPromptRunner{
		prompt: &toolbroker.ApprovalPrompt{
			ToolName:         "exec",
			ToolVersion:      "v1",
			SessionID:        "sess-1",
			PrincipalID:      principal.OwnerID,
			Arguments:        `{"command":["go","test","./..."]}`,
			ScopedGrantKey:   "exec:prefix:go test",
			ScopedGrantLabel: "go test *",
		},
	}
	console, failBridge, outBuf := newApprovalConsole(t, runner, newFakeSessions(), strings.NewReader("run\na\n"))
	runner.decider = ApprovalDeciderWithScopedGrants(failBridge, failRec, slog.New(slog.DiscardHandler))
	if err := console.Run(t.Context()); err != nil {
		t.Fatalf("console.Run: %v", err)
	}
	if strings.Contains(outBuf.String(), "always allowed") || !strings.Contains(outBuf.String(), "approval accepted: exec@v1") {
		t.Fatalf("record failure must downgrade terminal outcome to accepted, got:\n%s", outBuf.String())
	}
	if len(failRec.requests) != 1 {
		t.Fatalf("expected 1 scoped grant attempt, got %d", len(failRec.requests))
	}
}

type scopedPromptRunner struct {
	decider toolbroker.ApprovalDecider
	prompt  *toolbroker.ApprovalPrompt
}

func (r *scopedPromptRunner) Run(ctx context.Context, _ *Request) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		accepted, err := r.decider(ctx, r.prompt)
		if err != nil || !accepted {
			yield(Event{Kind: "turn.failed"}, err)
			return
		}
		yield(Event{Kind: "turn.completed"}, nil)
	}
}

func TestRenderApprovalCardIncludesReadModeExfiltrationNotice(t *testing.T) {
	t.Parallel()
	card := testCard()
	card.ToolName = "web_fetch"
	card.Arguments = `{"url":"https://example.com/secret"}`
	card.ReasonCode = approval.ReasonReadModeExfiltration
	rendered := renderApprovalCard(card, 120)
	if !strings.Contains(rendered, approval.ReadModeExfiltrationNotice) {
		t.Fatalf("rendered card missing ReadModeExfiltrationNotice:\n%s", rendered)
	}
}
