package codemode

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

type localTestBridge struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	done   chan struct{}
	once   sync.Once
	res    sandbox.Result
}

func startLocalTestBridge(ctx context.Context, spec *sandbox.Spec, opts sandbox.BridgeOptions, command string, args ...string) (bridgeHandle, error) {
	cmd := exec.CommandContext(context.WithoutCancel(ctx), command, args...)
	cmd.Dir = spec.WorkingDir
	cmd.Env = append([]string(nil), spec.AllowEnv...)
	cmd.Stderr = opts.Stderr
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, err
	}
	cmd.Stdin = inR
	cmd.Stdout = outW
	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, err
	}
	_ = inR.Close()
	_ = outW.Close()
	b := &localTestBridge{cmd: cmd, stdin: inW, stdout: outR, done: make(chan struct{})}
	go func() {
		defer close(b.done)
		err := cmd.Wait()
		if err != nil {
			b.res.ExitCode = 1
		}
	}()
	return b, nil
}

func (b *localTestBridge) Stdin() io.WriteCloser { return b.stdin }
func (b *localTestBridge) Stdout() io.ReadCloser { return b.stdout }
func (b *localTestBridge) Done() <-chan struct{} { return b.done }
func (b *localTestBridge) Wait() sandbox.Result  { <-b.done; return b.res }
func (b *localTestBridge) Stop(_ context.Context, _ time.Duration) sandbox.Result {
	b.once.Do(func() {
		_ = b.stdin.Close()
		select {
		case <-b.done:
		case <-time.After(500 * time.Millisecond):
			if b.cmd.Process != nil {
				_ = b.cmd.Process.Kill()
			}
			b.res.Terminated = true
		}
	})
	<-b.done
	return b.res
}

type fakeBroker struct {
	mu       sync.Mutex
	defs     map[string]tools.Definition
	handler  func(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error)
	observed []*toolbroker.ToolRequest
	sawScope bool
	sawSlot  bool
}

func (f *fakeBroker) Definition(name, _ string) (tools.Definition, bool) {
	def, ok := f.defs[name]
	return def, ok
}

func (f *fakeBroker) Definitions() []tools.Definition {
	out := make([]tools.Definition, 0, len(f.defs))
	for k := range f.defs {
		out = append(out, f.defs[k])
	}
	return out
}

func (f *fakeBroker) Execute(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
	f.mu.Lock()
	f.observed = append(f.observed, req)
	if _, ok := durable.TurnScopeFrom(ctx); ok {
		f.sawScope = true
	}
	if _, ok := toolcall.From(ctx); ok {
		f.sawSlot = true
	}
	f.mu.Unlock()
	return f.handler(ctx, req)
}

type noopDurableInv struct{}

func (noopDurableInv) Run() durable.RunRef                           { return durable.RunRef{} }
func (noopDurableInv) Payload() []byte                               { return nil }
func (noopDurableInv) Signal(context.Context, string) ([]byte, bool) { return nil, false }
func (noopDurableInv) Sleep(time.Duration) error                     { return nil }
func (noopDurableInv) Timer(time.Duration) <-chan time.Time          { return nil }
func (noopDurableInv) Wait(context.Context, string, time.Duration) (payload []byte, ok, waited bool) {
	return nil, false, false
}
func (noopDurableInv) WaitUntil(context.Context, string, time.Time) (payload []byte, ok, waited bool) {
	return nil, false, false
}
func (noopDurableInv) RunAction(ctx context.Context, _ string, fn func(context.Context) ([]byte, error)) ([]byte, error) {
	return fn(ctx)
}

func TestRunnerOrchestrationBatchTaintAndRedaction(t *testing.T) {
	runRoot := t.TempDir()
	const vaultSecret = "super-secret-vault-value-998877"
	vault := secret.New()
	vault.Set("mail_secret", vaultSecret)

	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"kb_search": {
				Name:        "kb_search",
				Version:     tools.Version,
				Description: "Search KB",
			},
			"plugin_mail_list": {
				Name:            "plugin_mail_list",
				Version:         tools.Version,
				Description:     "List mail",
				UntrustedOutput: true,
			},
			"web_search": {
				Name:         "web_search",
				Version:      tools.Version,
				Description:  "Web search",
				ExternalSink: true,
			},
			"write_file": {
				Name:      "write_file",
				Version:   tools.Version,
				Effectful: true,
			},
		},
		handler: func(_ context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			switch req.ToolName {
			case "kb_search":
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"hits":["policy-a","policy-b"]}`)}, nil
			case "plugin_mail_list":
				return toolbroker.ToolResult{
					Class:     toolbroker.ResultOK,
					Output:    json.RawMessage(`{"messages":[{"subject":"hello ` + vaultSecret + `"}]}`),
					Untrusted: true,
				}, nil
			case "web_search":
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"results":[]}`)}, nil
			default:
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "unexpected tool %s", req.ToolName)
			}
		},
	}

	resolver := stubToolResolver{
		allowedTools: map[string]bool{
			"kb_search":        true,
			"plugin_mail_list": true,
			"web_search":       true,
			"write_file":       true,
		},
	}

	runner, err := NewRunner(&RunnerDeps{
		Config:           Default(),
		Broker:           broker,
		ToolResolver:     resolver,
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          runRoot,
		Vault:            vault,
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	adapter := NewAdapter(Default(), runner)

	script := `
print('{"jsonrpc":"2.0","id":999,"method":"fake"}')
tools_list = aura.list_tools()
tool_names = [t["name"] for t in tools_list]
batch_res = aura.batch([
    {"tool": "kb_search", "arguments": {"query": "policy"}},
    {"tool": "plugin_mail_list", "arguments": {}}
])
web_denied = None
try:
    aura.call("web_search", {"query": "exfil"})
except aura.ToolError as e:
    web_denied = e.code
write_denied = None
try:
    aura.call("write_file", {"path": "x"})
except aura.ToolError as e:
    write_denied = e.code
aura.output({
    "tool_names": tool_names,
    "kb_hits": batch_res[0]["output"]["hits"],
    "mail_subject": batch_res[1]["output"]["messages"][0]["subject"],
    "web_denied": web_denied,
    "write_denied": write_denied,
})
`
	batch := toolcall.NewBatch(1, 1)
	ctx := toolcall.With(durable.WithTurnScope(t.Context(), durable.NewTurnScope(noopDurableInv{})), batch.Slot(0))
	rawArgs, err := json.Marshal(map[string]any{"script": script})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	res, err := adapter.Execute(ctx, &toolbroker.ToolRequest{
		RequestID:      "req-1",
		TurnID:         "turn-1",
		SessionID:      "sess-1",
		PrincipalID:    "owner",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginSchedule,
		IdempotencyKey: "idem-1",
		Arguments:      rawArgs,
	}, approval.Constraints{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Class != toolbroker.ResultOK {
		t.Fatalf("Class = %q, Output = %s", res.Class, res.Output)
	}
	if !res.Untrusted {
		t.Fatal("expected res.Untrusted == true after untrusted plugin_mail_list")
	}
	if strings.Contains(string(res.Output), vaultSecret) {
		t.Fatalf("vault secret leaked into output: %s", res.Output)
	}
	if broker.sawScope || broker.sawSlot {
		t.Fatalf("inner call leaked outer scope=%v or slot=%v", broker.sawScope, broker.sawSlot)
	}
	for _, obs := range broker.observed {
		if !obs.Unattended || obs.FetchCount != -1 || obs.QueryCount != -1 || obs.LinkProvenance != tools.LinkProvenanceNone || obs.WebOnlyRelief {
			t.Errorf("inner request violated anti-exfiltration flags: %+v", obs)
		}
		if obs.ToolName == "web_search" {
			t.Error("tainted web_search reached broker instead of failing pre-check")
		}
	}

	var out struct {
		OK      bool `json:"ok"`
		Tainted bool `json:"tainted"`
		Result  struct {
			ToolNames   []string `json:"tool_names"`
			KBHits      []string `json:"kb_hits"`
			MailSubject string   `json:"mail_subject"`
			WebDenied   string   `json:"web_denied"`
			WriteDenied string   `json:"write_denied"`
		} `json:"result"`
		Logs string `json:"logs"`
	}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal output: %v (%s)", err, res.Output)
	}
	if !out.OK || !out.Tainted {
		t.Fatalf("output ok=%v tainted=%v", out.OK, out.Tainted)
	}
	if out.Result.WebDenied != string(ErrorCodeApprovalRequired) {
		t.Errorf("web_denied = %q, want %q", out.Result.WebDenied, ErrorCodeApprovalRequired)
	}
	if out.Result.WriteDenied != string(ErrorCodeToolNotAllowed) {
		t.Errorf("write_denied = %q, want %q", out.Result.WriteDenied, ErrorCodeToolNotAllowed)
	}
	if !strings.Contains(strings.ToLower(out.Result.MailSubject), "[redacted]") {
		t.Errorf("mail_subject = %q, want [redacted]", out.Result.MailSubject)
	}
	if !strings.Contains(out.Logs, `"method":"fake"`) {
		t.Errorf("stdout log capture missing printed text: %q", out.Logs)
	}

	leftovers, err := os.ReadDir(runRoot)
	if err != nil {
		t.Fatalf("ReadDir(runRoot): %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("runDir not cleaned up: %v", leftovers)
	}
}

func TestRunnerBudgetAndTimeoutEnforcement(t *testing.T) {
	cfg := Default()
	cfg.MaxToolCalls = 2
	cfg.MaxBatchSize = 2
	cfg.MaxParallelCalls = 2
	cfg.DefaultTimeout = configkit.Duration(2 * time.Second)

	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"kb_search": {Name: "kb_search", Version: tools.Version},
		},
		handler: func(_ context.Context, _ *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}
	runner, err := NewRunner(&RunnerDeps{
		Config:           cfg,
		Broker:           broker,
		ToolResolver:     stubToolResolver{allowedTools: map[string]bool{"kb_search": true}},
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	budgetScript := `
codes = []
for i in range(3):
    try:
        aura.call("kb_search", {"i": i})
        codes.append("ok")
    except aura.ToolError as e:
        codes.append(e.code)
aura.output(codes)
`
	res, err := runner.Run(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-b",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
	}, budgetScript, 5*time.Second)
	if err != nil {
		t.Fatalf("Run(budget): %v", err)
	}
	if !strings.Contains(string(res.Output), `"ok","ok","code_mode_budget_exceeded"`) {
		t.Fatalf("budget output = %s", res.Output)
	}

	timeoutRes, err := runner.Run(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-t",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
	}, "import time\ntime.sleep(10)\n", 150*time.Millisecond)
	if err != nil {
		t.Fatalf("Run(timeout): %v", err)
	}
	var timeoutOut RunOutput
	if err := json.Unmarshal(timeoutRes.Output, &timeoutOut); err != nil {
		t.Fatalf("unmarshal timeout output: %v (%s)", err, timeoutRes.Output)
	}
	if timeoutRes.Class != toolbroker.ResultDeadlineExceeded || timeoutOut.ErrorCode != ErrorCodeTimeout {
		t.Fatalf("timeout result = class=%q out=%+v, want deadline_exceeded / code_mode_timeout", timeoutRes.Class, timeoutOut)
	}
	if _, err := filepath.Glob(filepath.Join(runner.runRoot, "*")); err != nil {
		t.Fatalf("Glob: %v", err)
	}
}

func TestRunnerBatchLimitTruncationProtocolCancelAndFailedTaint(t *testing.T) {
	cfg := Default()
	cfg.MaxBatchSize = 2
	cfg.MaxParallelCalls = 2
	cfg.MaxInnerRequestBytes = 4096
	cfg.MaxInnerResultBytes = 4096

	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"kb_search": {Name: "kb_search", Version: tools.Version},
			"web_fetch": {Name: "web_fetch", Version: tools.Version, UntrustedOutput: true},
		},
		handler: func(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			switch req.ToolName {
			case "kb_search":
				if strings.Contains(string(req.Arguments), "big") {
					return toolbroker.ToolResult{
						Class:  toolbroker.ResultOK,
						Output: json.RawMessage(`{"text":"` + strings.Repeat("A", 5000) + `"}`),
					}, nil
				}
				if strings.Contains(string(req.Arguments), "slow") {
					<-ctx.Done()
					return toolbroker.ToolResult{}, ctx.Err()
				}
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
			case "web_fetch":
				return toolbroker.ToolResult{
					Class:  toolbroker.ResultExecutionFailed,
					Output: json.RawMessage(`{"error":"upstream failed after partial read"}`),
				}, nil
			default:
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "unexpected tool")
			}
		},
	}

	runner, err := NewRunner(&RunnerDeps{
		Config:           cfg,
		Broker:           broker,
		ToolResolver:     stubToolResolver{allowedTools: map[string]bool{"kb_search": true, "web_fetch": true}},
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	outerReq := &toolbroker.ToolRequest{
		RequestID:      "req-edge",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
	}

	t.Run("batch_limit_truncation_and_failed_taint", func(t *testing.T) {
		script := `
batch_err = None
batch_msg = None
try:
    aura.batch([
        {"tool": "kb_search", "arguments": {}},
        {"tool": "kb_search", "arguments": {}},
        {"tool": "kb_search", "arguments": {}},
    ])
except aura.ToolError as e:
    batch_err = e.code
    batch_msg = str(e)
big_res = aura.call("kb_search", {"mode": "big"})
fetch_err = None
try:
    aura.call("web_fetch", {"url": "https://example.com"})
except aura.ToolError as e:
    fetch_err = e.code
aura.output({"batch_err": batch_err, "batch_msg": batch_msg, "big_res": big_res, "fetch_err": fetch_err})
`
		res, err := runner.Run(t.Context(), outerReq, script, 5*time.Second)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Class != toolbroker.ResultOK {
			t.Fatalf("Class = %q, Output = %s", res.Class, res.Output)
		}
		if !strings.Contains(string(res.Output), "got 3, allowed 1..2") {
			t.Fatalf("batch out-of-bounds message missing active bound: %s", res.Output)
		}
		if !res.Untrusted {
			t.Fatal("expected res.Untrusted == true after ResultExecutionFailed on untrusted tool")
		}
		var out struct {
			OK      bool `json:"ok"`
			Tainted bool `json:"tainted"`
			Result  struct {
				BatchErr string `json:"batch_err"`
				BigRes   struct {
					Truncated bool `json:"truncated"`
				} `json:"big_res"`
				FetchErr string `json:"fetch_err"`
			} `json:"result"`
		}
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v (%s)", err, res.Output)
		}
		if !out.OK || !out.Tainted {
			t.Fatalf("ok=%v tainted=%v", out.OK, out.Tainted)
		}
		if out.Result.BatchErr != string(ErrorCodeInvalidArgument) {
			t.Errorf("batch_err = %q, want %q", out.Result.BatchErr, ErrorCodeInvalidArgument)
		}
		if !out.Result.BigRes.Truncated {
			t.Errorf("expected big_res.truncated == true, got %s", res.Output)
		}
		if out.Result.FetchErr == "" {
			t.Errorf("expected fetch_err to be populated, got empty")
		}
	})

	t.Run("oversized_rpc_frame_protocol_error", func(t *testing.T) {
		script := `aura.call("kb_search", {"pad": "x" * 5000})`
		res, err := runner.Run(t.Context(), outerReq, script, 5*time.Second)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		var out RunOutput
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if res.Class != toolbroker.ResultExecutionFailed || out.ErrorCode != ErrorCodeProtocolError {
			t.Fatalf("oversized frame result = class=%q errCode=%q", res.Class, out.ErrorCode)
		}
	})

	t.Run("context_cancellation_tears_down", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
		defer cancel()
		started := time.Now()
		res, err := runner.Run(ctx, outerReq, `aura.call("kb_search", {"mode": "slow"})`, 5*time.Second)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if time.Since(started) > 3*time.Second {
			t.Fatalf("cancellation took too long: %v", time.Since(started))
		}
		if res.Class != toolbroker.ResultDeadlineExceeded {
			t.Fatalf("Class = %q, want deadline_exceeded", res.Class)
		}
	})
}

func TestModuleRegistration(t *testing.T) {
	mod, err := New(&Deps{
		Config:           Default(),
		Broker:           &fakeBroker{},
		ToolResolver:     stubToolResolver{},
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	regs := mod.Tools()
	if len(regs) != 1 || regs[0].Definition.Name != ToolName || regs[0].Adapter == nil {
		t.Fatalf("unexpected registrations: %+v", regs)
	}
}

func TestReviewFixRegressions(t *testing.T) {
	if got := mapInnerResultClass(toolbroker.ResultUntrustedInputNoApprover); got != ErrorCodeApprovalRequired {
		t.Fatalf("mapInnerResultClass(ResultUntrustedInputNoApprover) = %q, want %q", got, ErrorCodeApprovalRequired)
	}
	if got := mapInnerBrokerError(toolbroker.Errorf(toolbroker.ResultUntrustedInputNoApprover, "no approver")); got != ErrorCodeApprovalRequired {
		t.Fatalf("mapInnerBrokerError(ResultUntrustedInputNoApprover) = %q, want %q", got, ErrorCodeApprovalRequired)
	}

	const keySecret = "secret-map-key-token-445566"
	vault := secret.New()
	vault.Set("key_secret", keySecret)
	redacted := redactValue(map[string]any{
		"prefix_" + keySecret: "val_" + keySecret,
	}, vault)
	raw, err := json.Marshal(redacted)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(raw), keySecret) {
		t.Fatalf("secret leaked in redacted JSON map key or value: %s", raw)
	}

	cfg := Default()
	cfg.MaxOutputBytes = 4096
	cfg.MaxToolCalls = 50
	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"kb_search": {Name: "kb_search", Version: tools.Version},
		},
		handler: func(_ context.Context, _ *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}
	runner, err := NewRunner(&RunnerDeps{
		Config:           cfg,
		Broker:           broker,
		ToolResolver:     stubToolResolver{allowedTools: map[string]bool{"kb_search": true}},
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	outerReq := &toolbroker.ToolRequest{
		RequestID:      "req-overflow",
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
	}

	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := runner.Run(cancelledCtx, outerReq, `aura.output(1)`, time.Second); err == nil {
		t.Fatal("expected pre-cancelled context to fail before running")
	}

	script := `
for _ in range(50):
    aura.call("kb_search", {})
aura.output("x" * 5000)
`
	res, err := runner.Run(t.Context(), outerReq, script, 10*time.Second)
	if err != nil {
		t.Fatalf("Run(overflow): %v", err)
	}
	if int64(len(res.Output)) > cfg.MaxOutputBytes {
		t.Fatalf("overflow output length %d exceeds MaxOutputBytes %d", len(res.Output), cfg.MaxOutputBytes)
	}
	var out RunOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("Unmarshal overflow: %v", err)
	}
	if out.OK || out.ErrorCode != ErrorCodeSandboxFailed {
		t.Fatalf("overflow output = %+v", out)
	}
}

func TestBrokerEnforcesConfiguredScriptAndTimeoutLimits(t *testing.T) {
	newBrokerForConfig := func(t *testing.T, cfg *Config) *toolbroker.Broker {
		t.Helper()
		broker, err := toolbroker.New(&toolbroker.Options{
			HostCapabilities: []string{"exec-linux"},
		})
		if err != nil {
			t.Fatalf("toolbroker.New: %v", err)
		}
		mod, err := New(&Deps{
			Config:           cfg,
			Broker:           &fakeBroker{defs: map[string]tools.Definition{}},
			ToolResolver:     stubToolResolver{},
			HostCapabilities: []string{"exec-linux"},
			RunRoot:          t.TempDir(),
			startBridge:      startLocalTestBridge,
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if err := broker.RegisterProvider(mod); err != nil {
			t.Fatalf("RegisterProvider: %v", err)
		}
		return broker
	}

	largeScript := "# " + strings.Repeat("a", 128<<10) + "\naura.output(42)\n"
	largeArgs, err := json.Marshal(map[string]any{
		"script":          largeScript,
		"timeout_seconds": 150,
	})
	if err != nil {
		t.Fatalf("marshal largeArgs: %v", err)
	}
	reqFor := func(id string, args json.RawMessage) *toolbroker.ToolRequest {
		return &toolbroker.ToolRequest{
			RequestID:      id,
			TurnID:         "turn-limits",
			SessionID:      "sess-limits",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
			ToolName:       ToolName,
			ToolVersion:    tools.Version,
			Arguments:      args,
			Trust:          approval.TrustOwnerInput,
			Deadline:       time.Now().Add(5 * time.Minute),
			IdempotencyKey: id,
		}
	}

	raisedCfg := Default()
	raisedCfg.MaxScriptBytes = hardMaxScriptBytes
	raisedCfg.MaxTimeout = configkit.Duration(hardMaxTimeout)
	raisedBroker := newBrokerForConfig(t, raisedCfg)

	res, err := raisedBroker.Execute(t.Context(), reqFor("req-raised-ok", largeArgs))
	if err != nil {
		t.Fatalf("raised broker Execute(128KiB, 150s): %v", err)
	}
	var out RunOutput
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("unmarshal raised output: %v", err)
	}
	if !out.OK || out.Result != float64(42) {
		t.Fatalf("raised output = %+v, want OK result 42", out)
	}

	tooBigArgs, err := json.Marshal(map[string]any{"script": strings.Repeat("a", hardMaxScriptBytes+1)})
	if err != nil {
		t.Fatalf("marshal tooBigArgs: %v", err)
	}
	if _, err := raisedBroker.Execute(t.Context(), reqFor("req-over-cap", tooBigArgs)); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("over hard script cap err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}
	if _, err := raisedBroker.Execute(t.Context(), reqFor("req-over-timeout", json.RawMessage(`{"script":"aura.output(1)","timeout_seconds":301}`))); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("over hard timeout cap err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}

	defaultBroker := newBrokerForConfig(t, Default())
	if _, err := defaultBroker.Execute(t.Context(), reqFor("req-default-script", largeArgs)); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("default broker 128KiB script err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}
	if _, err := defaultBroker.Execute(t.Context(), reqFor("req-default-timeout", json.RawMessage(`{"script":"aura.output(1)","timeout_seconds":150}`))); !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
		t.Fatalf("default broker 150s timeout err = %v, want %s", err, toolbroker.ResultInvalidArgument)
	}
}

func TestExecuteBatchIncludesToolNameAcrossOutcomes(t *testing.T) {
	t.Parallel()
	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"kb_search": {Name: "kb_search", Version: tools.Version},
			"read_file": {Name: "read_file", Version: tools.Version},
			"list_dir":  {Name: "list_dir", Version: tools.Version},
		},
		handler: func(_ context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			if req.ToolName == "read_file" {
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultInvalidArgument, "missing path")
			}
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}

	t.Run("ok, error, and budget exceeded outcomes carry tool name", func(t *testing.T) {
		t.Parallel()
		cfg := Default()
		cfg.MaxToolCalls = 2
		cfg.MaxParallelCalls = 1
		outer := &toolbroker.ToolRequest{
			RequestID:      "req-batch-tools",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
		}
		resolver := stubToolResolver{allowedTools: map[string]bool{"kb_search": true, "read_file": true, "list_dir": true}}
		sess := newRPCSession(cfg, broker, resolver, nil, nil, outer, time.Now().Add(time.Minute))
		outcomes := sess.executeBatch(t.Context(), []toolCallParams{
			{Tool: "kb_search", Arguments: json.RawMessage(`{}`)},
			{Tool: "read_file", Arguments: json.RawMessage(`{}`)},
		})
		overBudget := sess.executeBatch(t.Context(), []toolCallParams{
			{Tool: "list_dir", Arguments: json.RawMessage(`{}`)},
		})
		outcomes = append(outcomes, overBudget...)
		if len(outcomes) != 3 {
			t.Fatalf("outcomes len = %d, want 3", len(outcomes))
		}
		wantTools := []string{"kb_search", "read_file", "list_dir"}
		for i, out := range outcomes {
			if out.Tool != wantTools[i] {
				t.Fatalf("outcome[%d].Tool = %q, want %q", i, out.Tool, wantTools[i])
			}
			raw, err := json.Marshal(out)
			if err != nil {
				t.Fatalf("marshal outcome[%d]: %v", i, err)
			}
			var decoded map[string]any
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatalf("unmarshal outcome[%d]: %v", i, err)
			}
			if decoded["tool"] != wantTools[i] {
				t.Fatalf("json outcome[%d].tool = %v, want %q", i, decoded["tool"], wantTools[i])
			}
		}
		if !outcomes[0].OK || outcomes[1].ErrorCode != ErrorCodeInvalidArgument || outcomes[2].ErrorCode != ErrorCodeBudgetExceeded {
			t.Fatalf("unexpected outcomes = %+v, want [ok, invalid_argument, budget_exceeded]", outcomes)
		}
	})

	t.Run("cancelled batch outcome carries tool name", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			cfg := Default()
			cfg.MaxParallelCalls = 1
			blocked := make(chan struct{}, 1)
			release := make(chan struct{})
			blockingBroker := &fakeBroker{
				defs: map[string]tools.Definition{
					"kb_search": {Name: "kb_search", Version: tools.Version},
					"list_dir":  {Name: "list_dir", Version: tools.Version},
				},
				handler: func(_ context.Context, _ *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
					select {
					case blocked <- struct{}{}:
					default:
					}
					<-release
					return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{}`)}, nil
				},
			}
			outer := &toolbroker.ToolRequest{
				RequestID:      "req-batch-cancel",
				PrincipalID:    principal.OwnerID,
				PrincipalClass: principal.ClassOwner,
				AgentID:        "main",
			}
			resolver := stubToolResolver{allowedTools: map[string]bool{"kb_search": true, "list_dir": true}}
			sess := newRPCSession(cfg, blockingBroker, resolver, nil, nil, outer, time.Now().Add(time.Minute))
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan []innerCallOutcome, 1)
			go func() {
				done <- sess.executeBatch(ctx, []toolCallParams{
					{Tool: "kb_search", Arguments: json.RawMessage(`{}`)},
					{Tool: "list_dir", Arguments: json.RawMessage(`{}`)},
				})
			}()
			<-blocked
			synctest.Wait()
			cancel()
			synctest.Wait()
			close(release)
			outcomes := <-done
			if len(outcomes) != 2 {
				t.Fatalf("outcomes len = %d, want 2", len(outcomes))
			}
			if outcomes[0].Tool != "kb_search" || outcomes[1].Tool != "list_dir" {
				t.Fatalf("outcomes tools = (%q, %q), want (kb_search, list_dir)", outcomes[0].Tool, outcomes[1].Tool)
			}
			var sawCancelled bool
			for _, out := range outcomes {
				if out.ErrorCode == ErrorCodeTimeout && out.Error == "batch cancelled" {
					sawCancelled = true
				}
			}
			if !sawCancelled {
				t.Fatalf("expected one cancelled batch outcome, got %+v", outcomes)
			}
		})
	})
}

func TestCodeModeToolNotFoundDiagnostics(t *testing.T) {
	t.Parallel()
	cfg := Default()
	broker := &fakeBroker{defs: map[string]tools.Definition{}}
	outer := &toolbroker.ToolRequest{
		RequestID:      "req-not-found",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
	}
	sess := newRPCSession(cfg, broker, stubToolResolver{}, nil, nil, outer, time.Now().Add(time.Minute))

	dotted, _ := sess.executeInner(t.Context(), toolCallParams{Tool: "storage.verify", Arguments: json.RawMessage(`{}`)}, false, "", turn.TaintMark{}, false)
	if dotted.OK || dotted.ErrorCode != ErrorCodeToolNotFound {
		t.Fatalf("dotted outcome = %+v, want tool_not_found", dotted)
	}
	if !strings.Contains(dotted.Error, "aura.list_tools()") || !strings.Contains(dotted.Error, "dotted operation ids") {
		t.Fatalf("dotted error = %q, want aura.list_tools() and dotted operation ids hint", dotted.Error)
	}

	missing, _ := sess.executeInner(t.Context(), toolCallParams{Tool: "aura_storage_verify", Arguments: json.RawMessage(`{}`)}, false, "", turn.TaintMark{}, false)
	if missing.OK || missing.ErrorCode != ErrorCodeToolNotFound {
		t.Fatalf("missing outcome = %+v, want tool_not_found", missing)
	}
	if !strings.Contains(missing.Error, "aura.list_tools()") || !strings.Contains(missing.Error, "host-only") {
		t.Fatalf("missing error = %q, want aura.list_tools() and host-only hint", missing.Error)
	}
}

func TestCodeModeBudgetAndPerCallTimeout(t *testing.T) {
	t.Parallel()
	cfg := Default()
	cfg.MaxToolCalls = 5
	cfg.MaxBatchSize = 5

	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"fast_tool": {Name: "fast_tool", Version: tools.Version},
			"slow_tool": {Name: "slow_tool", Version: tools.Version},
		},
		handler: func(ctx context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			if req.ToolName == "slow_tool" {
				<-ctx.Done()
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultDeadlineExceeded, "slow tool timed out")
			}
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
		},
	}
	resolver := stubToolResolver{allowedTools: map[string]bool{"fast_tool": true, "slow_tool": true}}
	runner, err := NewRunner(&RunnerDeps{
		Config:           cfg,
		Broker:           broker,
		ToolResolver:     resolver,
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	adapter := NewAdapter(cfg, runner)

	script := `
b0 = aura.budget()
fast = aura.call("fast_tool", {})
b1 = aura.budget()
slow_err = None
try:
    aura.call("slow_tool", {}, timeout_seconds=0.1)
except aura.ToolError as e:
    slow_err = e.code
batch = aura.batch([
    {"tool": "slow_tool", "arguments": {}, "timeout_seconds": 0.1},
    {"tool": "fast_tool", "arguments": {}, "timeout_seconds": 5},
])
b2 = aura.budget()
aura.output({
    "b0": b0,
    "b1": b1,
    "b2": b2,
    "fast": fast,
    "slow_err": slow_err,
    "batch_slow_err": batch[0].get("error_code"),
    "batch_fast_ok": batch[1].get("ok"),
})
`
	rawArgs, err := json.Marshal(map[string]any{"script": script})
	if err != nil {
		t.Fatalf("marshal args: %v", err)
	}
	res, err := adapter.Execute(t.Context(), &toolbroker.ToolRequest{
		RequestID:      "req-budget-timeout",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
		Origin:         turn.OriginTerminal,
		Arguments:      rawArgs,
	}, approval.Constraints{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Class != toolbroker.ResultOK {
		t.Fatalf("class = %q, output = %s", res.Class, res.Output)
	}
	var out struct {
		OK        bool `json:"ok"`
		CallsMade int  `json:"calls_made"`
		Result    struct {
			B0           budgetResult `json:"b0"`
			B1           budgetResult `json:"b1"`
			B2           budgetResult `json:"b2"`
			SlowErr      string       `json:"slow_err"`
			BatchSlowErr string       `json:"batch_slow_err"`
			BatchFastOK  bool         `json:"batch_fast_ok"`
		} `json:"result"`
	}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if !out.OK || out.CallsMade != 4 {
		t.Fatalf("out = %+v, want ok=true calls_made=4", out)
	}
	if out.Result.B0.CallsMade != 0 || out.Result.B0.MaxCalls != 5 || out.Result.B0.CallsRemaining != 5 || out.Result.B0.RemainingMS <= 0 {
		t.Fatalf("b0 = %+v", out.Result.B0)
	}
	if out.Result.B1.CallsMade != 1 || out.Result.B1.CallsRemaining != 4 {
		t.Fatalf("b1 = %+v, want made=1 remaining=4", out.Result.B1)
	}
	if out.Result.B2.CallsMade != 4 || out.Result.B2.CallsRemaining != 1 {
		t.Fatalf("b2 = %+v, want made=4 remaining=1", out.Result.B2)
	}
	if out.Result.SlowErr != string(ErrorCodeTimeout) || out.Result.BatchSlowErr != string(ErrorCodeTimeout) || !out.Result.BatchFastOK {
		t.Fatalf("timeout results = %+v", out.Result)
	}

	outer := &toolbroker.ToolRequest{
		RequestID:      "req-invalid-timeout",
		PrincipalID:    principal.OwnerID,
		PrincipalClass: principal.ClassOwner,
		AgentID:        "main",
	}
	sess := newRPCSession(cfg, broker, resolver, nil, nil, outer, time.Now().Add(time.Minute))
	badTimeout := -1.0
	outcome, _ := sess.executeInner(t.Context(), toolCallParams{
		Tool:           "fast_tool",
		Arguments:      json.RawMessage(`{}`),
		TimeoutSeconds: &badTimeout,
	}, false, "", turn.TaintMark{}, false)
	if outcome.OK || outcome.ErrorCode != ErrorCodeInvalidArgument {
		t.Fatalf("invalid timeout outcome = %+v, want invalid_argument", outcome)
	}
}

func TestCodeModeTruncatedPropagation(t *testing.T) {
	t.Parallel()
	cfg := Default()
	cfg.MaxInnerResultBytes = 4096

	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"clean_tool":      {Name: "clean_tool", Version: tools.Version},
			"inner_trunc":     {Name: "inner_trunc", Version: tools.Version},
			"oversized_reply": {Name: "oversized_reply", Version: tools.Version},
		},
		handler: func(_ context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			switch req.ToolName {
			case "clean_tool":
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"v":1}`)}, nil
			case "inner_trunc":
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"v":2}`), Truncated: true}, nil
			case "oversized_reply":
				return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"blob":"` + strings.Repeat("a", 6000) + `"}`)}, nil
			default:
				return toolbroker.ToolResult{}, toolbroker.Errorf(toolbroker.ResultPolicyDenied, "unexpected")
			}
		},
	}
	resolver := stubToolResolver{allowedTools: map[string]bool{"clean_tool": true, "inner_trunc": true, "oversized_reply": true}}
	runner, err := NewRunner(&RunnerDeps{
		Config:           cfg,
		Broker:           broker,
		ToolResolver:     resolver,
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	adapter := NewAdapter(cfg, runner)

	execScript := func(t *testing.T, script string) toolbroker.ToolResult {
		t.Helper()
		rawArgs, err := json.Marshal(map[string]any{"script": script})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		res, err := adapter.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-trunc",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
			Arguments:      rawArgs,
		}, approval.Constraints{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		return res
	}

	cleanRes := execScript(t, `aura.output(aura.call("clean_tool", {}))`)
	if cleanRes.Class != toolbroker.ResultOK || cleanRes.Truncated {
		t.Fatalf("cleanRes class=%q truncated=%v, want ok and false", cleanRes.Class, cleanRes.Truncated)
	}

	truncRes := execScript(t, `
batch = aura.batch([
    {"tool": "inner_trunc", "arguments": {}},
    {"tool": "oversized_reply", "arguments": {}},
])
aura.output({"batch_trunc": [r.get("truncated", False) for r in batch]})
`)
	if truncRes.Class != toolbroker.ResultOK || !truncRes.Truncated {
		t.Fatalf("truncRes class=%q truncated=%v, want ok and true", truncRes.Class, truncRes.Truncated)
	}
	var decoded struct {
		ToolTrace []toolTraceEntry `json:"tool_trace"`
		Result    struct {
			BatchTrunc []bool `json:"batch_trunc"`
		} `json:"result"`
	}
	if err := json.Unmarshal(truncRes.Output, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(decoded.ToolTrace) != 2 || !decoded.ToolTrace[0].Truncated || !decoded.ToolTrace[1].Truncated {
		t.Fatalf("tool_trace = %+v, want both truncated", decoded.ToolTrace)
	}
	if len(decoded.Result.BatchTrunc) != 2 || !decoded.Result.BatchTrunc[0] || !decoded.Result.BatchTrunc[1] {
		t.Fatalf("batch_trunc = %+v, want [true true]", decoded.Result.BatchTrunc)
	}
}

func TestCodeModeToolResultDiagnostics(t *testing.T) {
	t.Parallel()
	const secretVal = "cm-secret-diag-998877"
	vault := secret.New()
	vault.Set("diag_secret", secretVal)

	newAdapter := func(t *testing.T, maxOutputBytes int64) *Adapter {
		t.Helper()
		cfg := Default()
		if maxOutputBytes > 0 {
			cfg.MaxOutputBytes = maxOutputBytes
		}
		runner, err := NewRunner(&RunnerDeps{
			Config:           cfg,
			Broker:           &fakeBroker{defs: map[string]tools.Definition{}},
			ToolResolver:     stubToolResolver{},
			HostCapabilities: []string{"exec-linux"},
			RunRoot:          t.TempDir(),
			Vault:            vault,
			startBridge:      startLocalTestBridge,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}
		return NewAdapter(cfg, runner)
	}

	execScript := func(t *testing.T, adapter *Adapter, script string) toolbroker.ToolResult {
		t.Helper()
		rawArgs, err := json.Marshal(map[string]any{"script": script})
		if err != nil {
			t.Fatalf("marshal script: %v", err)
		}
		req := &toolbroker.ToolRequest{
			RequestID:      "req-diag",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "main",
			Origin:         turn.OriginTerminal,
			Arguments:      rawArgs,
		}
		res, err := adapter.Execute(t.Context(), req, approval.Constraints{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		return res
	}

	t.Run("clean success leaves error code and diagnostic empty", func(t *testing.T) {
		t.Parallel()
		res := execScript(t, newAdapter(t, 0), `aura.output({"ok": True})`)
		if res.Class != toolbroker.ResultOK {
			t.Fatalf("class = %q, want ok", res.Class)
		}
		if res.ErrorCode != "" || res.Diagnostic != "" {
			t.Fatalf("ErrorCode=%q Diagnostic=%q, want empty on ok", res.ErrorCode, res.Diagnostic)
		}
	})

	t.Run("script exception populates redacted diagnostic and error code", func(t *testing.T) {
		t.Parallel()
		res := execScript(t, newAdapter(t, 0), `raise RuntimeError("boom `+secretVal+`")`)
		if res.Class != toolbroker.ResultExecutionFailed {
			t.Fatalf("class = %q, want execution_failed", res.Class)
		}
		if res.ErrorCode != string(ErrorCodeScriptError) {
			t.Fatalf("ErrorCode = %q, want %q", res.ErrorCode, ErrorCodeScriptError)
		}
		if !strings.Contains(res.Diagnostic, "RuntimeError: boom") {
			t.Fatalf("Diagnostic = %q, want RuntimeError message", res.Diagnostic)
		}
		if strings.Contains(res.Diagnostic, secretVal) {
			t.Fatalf("Diagnostic leaked secret: %q", res.Diagnostic)
		}
	})

	t.Run("abnormal exit forwards redacted stderr to diagnostic", func(t *testing.T) {
		t.Parallel()
		res := execScript(t, newAdapter(t, 0), `import os, sys; sys.stderr.write("sandbox crash `+secretVal+`\n"); sys.stderr.flush(); os._exit(2)`)
		if res.Class != toolbroker.ResultExecutionFailed {
			t.Fatalf("class = %q, want execution_failed", res.Class)
		}
		if res.ErrorCode != string(ErrorCodeScriptError) {
			t.Fatalf("ErrorCode = %q, want %q", res.ErrorCode, ErrorCodeScriptError)
		}
		if !strings.Contains(res.Diagnostic, "sandbox crash") {
			t.Fatalf("Diagnostic = %q, want stderr excerpt", res.Diagnostic)
		}
		if strings.Contains(res.Diagnostic, secretVal) {
			t.Fatalf("Diagnostic leaked secret: %q", res.Diagnostic)
		}
	})

	t.Run("output overflow populates sandbox_failed error code and diagnostic", func(t *testing.T) {
		t.Parallel()
		res := execScript(t, newAdapter(t, 4096), `aura.output({"blob": "x" * 8192})`)
		if res.Class != toolbroker.ResultExecutionFailed {
			t.Fatalf("class = %q, want execution_failed", res.Class)
		}
		if res.ErrorCode != string(ErrorCodeSandboxFailed) {
			t.Fatalf("ErrorCode = %q, want %q", res.ErrorCode, ErrorCodeSandboxFailed)
		}
		if !strings.Contains(res.Diagnostic, "maximum byte limit") {
			t.Fatalf("Diagnostic = %q, want overflow message", res.Diagnostic)
		}
	})
}

func TestCodeModeOwnerDelegatedChildGrantIntersection(t *testing.T) {
	t.Parallel()
	cfg := Default()
	broker := &fakeBroker{
		defs: map[string]tools.Definition{
			"read_file":   {Name: "read_file", Version: tools.Version},
			"grep_search": {Name: "grep_search", Version: tools.Version},
			"git_log":     {Name: "git_log", Version: tools.Version},
		},
		handler: func(_ context.Context, req *toolbroker.ToolRequest) (toolbroker.ToolResult, error) {
			return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"tool":"` + req.ToolName + `"}`)}, nil
		},
	}
	resolver := stubToolResolver{
		allowedTools: map[string]bool{
			"read_file":   true,
			"grep_search": true,
			"git_log":     true,
		},
	}
	runner, err := NewRunner(&RunnerDeps{
		Config:           cfg,
		Broker:           broker,
		ToolResolver:     resolver,
		HostCapabilities: []string{"exec-linux"},
		RunRoot:          t.TempDir(),
		startBridge:      startLocalTestBridge,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	adapter := NewAdapter(cfg, runner)

	t.Run("owner delegated child sees and calls only granted subset", func(t *testing.T) {
		t.Parallel()
		script := `
names = [t["name"] for t in aura.list_tools()]
ok_read = aura.call("read_file", {})
denied_code = None
try:
    aura.call("git_log", {})
except aura.ToolError as e:
    denied_code = e.code
aura.output({"names": names, "ok_read": ok_read, "denied_code": denied_code})
`
		rawArgs, err := json.Marshal(map[string]any{"script": script})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		res, err := adapter.Execute(t.Context(), &toolbroker.ToolRequest{
			RequestID:      "req-child-cm",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			AgentID:        "engineer",
			Origin:         turn.OriginChild,
			Arguments:      rawArgs,
			Delegation: &turn.DelegationContext{
				ChildID:           "ch_1",
				ParentSessionID:   "sess-1",
				SpecialistAgentID: "engineer",
				ParentOrigin:      turn.OriginTerminal,
				AllowedTools:      []string{"read_file", "code_mode_run"},
			},
		}, approval.Constraints{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Class != toolbroker.ResultOK {
			t.Fatalf("Class = %q, output = %s", res.Class, res.Output)
		}
		var out struct {
			OK     bool `json:"ok"`
			Result struct {
				Names      []string       `json:"names"`
				OKRead     map[string]any `json:"ok_read"`
				DeniedCode string         `json:"denied_code"`
			} `json:"result"`
		}
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !out.OK || len(out.Result.Names) != 1 || out.Result.Names[0] != "read_file" {
			t.Fatalf("result = %+v, want names=[read_file]", out.Result)
		}
		if out.Result.DeniedCode != string(ErrorCodeToolNotAllowed) {
			t.Fatalf("denied_code = %q, want %q", out.Result.DeniedCode, ErrorCodeToolNotAllowed)
		}
	})

	t.Run("bare child or non-owner or workflow parent is refused", func(t *testing.T) {
		t.Parallel()
		rawArgs := json.RawMessage(`{"script":"aura.output(1)"}`)
		for _, tc := range []struct {
			name       string
			class      principal.Class
			delegation *turn.DelegationContext
		}{
			{name: "nil delegation", class: principal.ClassOwner, delegation: nil},
			{name: "workflow parent", class: principal.ClassOwner, delegation: &turn.DelegationContext{ParentOrigin: turn.OriginWorkflow, AllowedTools: []string{"read_file"}}},
			{name: "nested child parent", class: principal.ClassOwner, delegation: &turn.DelegationContext{ParentOrigin: turn.OriginChild, AllowedTools: []string{"read_file"}}},
			{name: "trusted child", class: principal.ClassTrusted, delegation: &turn.DelegationContext{ParentOrigin: turn.OriginTerminal, AllowedTools: []string{"read_file"}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				_, err := adapter.Execute(t.Context(), &toolbroker.ToolRequest{
					RequestID:      "req-deny-" + tc.name,
					PrincipalID:    "user-1",
					PrincipalClass: tc.class,
					AgentID:        "engineer",
					Origin:         turn.OriginChild,
					Arguments:      rawArgs,
					Delegation:     tc.delegation,
				}, approval.Constraints{Timeout: 5 * time.Second})
				if !fault.HasCode(err, toolbroker.ResultToolTierDenied) {
					t.Fatalf("Execute(%s) = %v, want tool_tier_denied", tc.name, err)
				}
			})
		}
	})
}
