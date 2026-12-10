package lsptools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sandbox"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn"
)

type pipeTransport struct {
	stdinW  *io.PipeWriter
	stdoutR *io.PipeReader
	closeFn func()
	once    sync.Once
}

func (p *pipeTransport) Stdin() io.WriteCloser { return p.stdinW }
func (p *pipeTransport) Stdout() io.ReadCloser { return p.stdoutR }
func (p *pipeTransport) Close(_ context.Context) error {
	p.once.Do(func() {
		_ = p.stdinW.Close()
		_ = p.stdoutR.Close()
		if p.closeFn != nil {
			p.closeFn()
		}
	})
	return nil
}

type fakeLSPBehavior struct {
	hostileURI        string
	secretDiag        bool
	secretDiagCode    bool
	secretDiagSource  bool
	secretDiagTail    bool
	secretSymbolName  bool
	secretContainer   bool
	secretRPCError    bool
	flatDocSymbols    bool
	sendServerRequest bool
	malformedResponse bool
	oversizedFrame    bool
	duplicateCL       bool
	signedCL          bool
	nonUTF8           bool
	emptyEnvelope     bool
	hangMethod        string
	crashOnCall       bool
	crashOnce         *atomic.Bool
	sawShutdown       *atomic.Bool
	sawCancel         *atomic.Bool
	didChangeCount    *atomic.Int32
	startDelay        time.Duration
	capturedProcCtx   *atomic.Pointer[context.Context]
}

func startFakeLSPServer(wsRoot string, behavior fakeLSPBehavior, startCount *atomic.Int32) StartTransportFunc {
	return func(ctx context.Context, _ *Profile, _, _ string, _ *Config) (StdioTransport, error) {
		if behavior.startDelay > 0 {
			time.Sleep(behavior.startDelay)
		}
		if behavior.capturedProcCtx != nil {
			c := ctx
			behavior.capturedProcCtx.Store(&c)
		}
		if startCount != nil {
			startCount.Add(1)
		}
		clientInR, clientInW := io.Pipe()
		serverOutR, serverOutW := io.Pipe()

		done := make(chan struct{})
		go func() {
			defer close(done)
			defer func() {
				_ = clientInR.Close()
				_ = serverOutW.Close()
			}()
			r := bufio.NewReader(clientInR)
			var writeMu sync.Mutex
			writeFrame := func(msg any) error {
				body, err := json.Marshal(msg)
				if err != nil {
					return err
				}
				writeMu.Lock()
				defer writeMu.Unlock()
				if _, err := fmt.Fprintf(serverOutW, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
					return err
				}
				_, err = serverOutW.Write(body)
				return err
			}
			for {
				payload, err := readJSONRPCFrame(r, 4<<20)
				if err != nil {
					return
				}
				var env rpcEnvelope
				if err := json.Unmarshal(payload, &env); err != nil {
					return
				}
				if env.Method == "" {
					continue
				}
				if env.Method == "$/cancelRequest" {
					if behavior.sawCancel != nil {
						behavior.sawCancel.Store(true)
					}
					continue
				}
				if env.Method == "exit" {
					return
				}
				if env.Method == "shutdown" {
					if behavior.sawShutdown != nil {
						behavior.sawShutdown.Store(true)
					}
					_ = writeFrame(map[string]any{"jsonrpc": "2.0", "id": env.ID, "result": nil})
					continue
				}
				if env.Method == "initialize" {
					if behavior.sendServerRequest {
						_ = writeFrame(map[string]any{
							"jsonrpc": "2.0",
							"id":      999,
							"method":  "workspace/configuration",
							"params":  map[string]any{"items": []any{}},
						})
					}
					_ = writeFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      env.ID,
						"result":  map[string]any{"capabilities": map[string]any{}},
					})
					continue
				}
				if env.Method == "initialized" {
					continue
				}
				if env.Method == "textDocument/didOpen" || env.Method == "textDocument/didChange" {
					if env.Method == "textDocument/didChange" && behavior.didChangeCount != nil {
						behavior.didChangeCount.Add(1)
					}
					var p struct {
						TextDocument struct {
							URI string `json:"uri"`
						} `json:"textDocument"`
					}
					_ = json.Unmarshal(env.Params, &p)
					diagMsg := "undefined: foo"
					diagCode := any("UndeclaredName")
					diagSource := "compiler"
					switch {
					case behavior.secretDiag:
						diagMsg = "leaked super-secret-canary here"
					case behavior.secretDiagTail:
						diagMsg = strings.Repeat("a", maxDiagnosticRunes+10) + "super-secret-canary"
					case behavior.secretDiagCode:
						diagCode = "super-secret-canary"
					case behavior.secretDiagSource:
						diagSource = "super-secret-canary"
					}
					diags := []lspDiagnostic{
						{
							Range:    lspRange{Start: lspPosition{Line: -1, Character: -2}, End: lspPosition{Line: 2, Character: 8}},
							Severity: 1,
							Code:     diagCode,
							Source:   diagSource,
							Message:  diagMsg,
						},
						{
							Range:    lspRange{Start: lspPosition{Line: 4, Character: 0}, End: lspPosition{Line: 4, Character: 3}},
							Severity: 2,
							Source:   "compiler",
							Message:  "unused variable bar",
						},
					}
					_ = writeFrame(map[string]any{
						"jsonrpc": "2.0",
						"method":  "textDocument/publishDiagnostics",
						"params": map[string]any{
							"uri":         p.TextDocument.URI,
							"diagnostics": diags,
						},
					})
					continue
				}
				if behavior.crashOnce != nil && behavior.crashOnce.CompareAndSwap(true, false) {
					return
				}
				if behavior.crashOnCall {
					return
				}
				if behavior.malformedResponse {
					_, _ = io.WriteString(serverOutW, "Content-Length: 12\r\n\r\n{not-valid!!")
					return
				}
				if behavior.oversizedFrame {
					_, _ = fmt.Fprintf(serverOutW, "Content-Length: %d\r\n\r\n", 10<<20)
					return
				}
				if behavior.duplicateCL {
					_, _ = io.WriteString(serverOutW, "Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}")
					return
				}
				if behavior.signedCL {
					_, _ = io.WriteString(serverOutW, "Content-Length: +2\r\n\r\n{}")
					return
				}
				if behavior.nonUTF8 {
					_, _ = io.WriteString(serverOutW, "Content-Length: 2\r\n\r\n\xff\xfe")
					return
				}
				if behavior.emptyEnvelope {
					_ = writeFrame(map[string]any{"jsonrpc": "2.0"})
					return
				}
				if behavior.secretRPCError {
					_ = writeFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      env.ID,
						"error": map[string]any{
							"code":    -32000,
							"message": "internal error with super-secret-canary",
						},
					})
					continue
				}
				if behavior.hangMethod == env.Method {
					continue
				}
				switch env.Method {
				case "textDocument/definition", "textDocument/references":
					uri := filePathToURI(filepath.Join(wsRoot, "main.go"))
					if behavior.hostileURI != "" {
						uri = behavior.hostileURI
					}
					_ = writeFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      env.ID,
						"result": []lspLocation{
							{URI: uri, Range: lspRange{Start: lspPosition{Line: 0, Character: 5}, End: lspPosition{Line: 0, Character: 9}}},
							{URI: uri, Range: lspRange{Start: lspPosition{Line: 6, Character: 1}, End: lspPosition{Line: 6, Character: 5}}},
						},
					})
				case "textDocument/documentSymbol":
					if behavior.flatDocSymbols {
						uri := filePathToURI(filepath.Join(wsRoot, "main.go"))
						_ = writeFrame(map[string]any{
							"jsonrpc": "2.0",
							"id":      env.ID,
							"result": []lspSymbolInformation{
								{
									Name:          "FlatHelper",
									Kind:          12,
									ContainerName: "pkg",
									Location: lspLocation{
										URI:   uri,
										Range: lspRange{Start: lspPosition{Line: 3, Character: 0}, End: lspPosition{Line: 5, Character: 1}},
									},
								},
							},
						})
						continue
					}
					symName := "main"
					if behavior.secretSymbolName {
						symName = "super-secret-canary"
					}
					_ = writeFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      env.ID,
						"result": []lspDocumentSymbol{
							{
								Name:           symName,
								Kind:           12,
								Range:          lspRange{Start: lspPosition{Line: 0, Character: 0}, End: lspPosition{Line: 8, Character: 1}},
								SelectionRange: lspRange{Start: lspPosition{Line: 0, Character: 5}, End: lspPosition{Line: 0, Character: 9}},
								Children: []lspDocumentSymbol{
									{
										Name:           "helper",
										Kind:           12,
										Range:          lspRange{Start: lspPosition{Line: 2, Character: 1}, End: lspPosition{Line: 4, Character: 1}},
										SelectionRange: lspRange{Start: lspPosition{Line: 2, Character: 1}, End: lspPosition{Line: 2, Character: 7}},
									},
								},
							},
						},
					})
				case "workspace/symbol":
					container := "main"
					if behavior.secretContainer {
						container = "super-secret-canary"
					}
					_ = writeFrame(map[string]any{
						"jsonrpc": "2.0",
						"id":      env.ID,
						"result": []lspSymbolInformation{
							{
								Name:          "Serve",
								Kind:          12,
								ContainerName: container,
								Location: lspLocation{
									URI:   filePathToURI(filepath.Join(wsRoot, "main.go")),
									Range: lspRange{Start: lspPosition{Line: 1, Character: 0}, End: lspPosition{Line: 1, Character: 10}},
								},
							},
						},
					})
				}
			}
		}()

		return &pipeTransport{
			stdinW:  clientInW,
			stdoutR: serverOutR,
			closeFn: func() {
				_ = clientInR.Close()
				_ = serverOutW.Close()
				<-done
			},
		}, nil
	}
}

func setupLSPWorkspace(t *testing.T) (wsReal, outsideFile string) {
	t.Helper()
	root := t.TempDir()
	ws := filepath.Join(root, "ws")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatalf("mkdir ws: %v", err)
	}
	wsReal, err := filepath.EvalSymlinks(ws)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wsReal, "main.go"), []byte("package main\n\nfunc main() { _ = foo }\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}
	outsideFile = filepath.Join(root, "outside.go")
	if err := os.WriteFile(outsideFile, []byte("package outside\n"), 0o600); err != nil {
		t.Fatalf("write outside.go: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(wsReal, "escape.go")); err != nil {
		t.Fatalf("symlink escape.go: %v", err)
	}
	return wsReal, outsideFile
}

func TestLSPQueryAllOperationsReuseAndBounds(t *testing.T) {
	wsReal, _ := setupLSPWorkspace(t)
	var starts atomic.Int32
	var sawShutdown atomic.Bool
	var didChanges atomic.Int32
	var capturedProcCtx atomic.Pointer[context.Context]

	cfg := Default()
	cfg.Enabled = true
	cfg.RequestTimeout = configkit.Duration(2 * time.Second)
	cfg.StartupTimeout = configkit.Duration(2 * time.Second)

	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Starter: startFakeLSPServer(wsReal, fakeLSPBehavior{
			sendServerRequest: true,
			sawShutdown:       &sawShutdown,
			didChangeCount:    &didChanges,
			capturedProcCtx:   &capturedProcCtx,
		}, &starts),
		Resolver: func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	diagRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpDiagnostics,
		File:      "main.go",
	})
	if err != nil {
		t.Fatalf("diagnostics query: %v", err)
	}
	if diagRes.Profile != "go" || diagRes.Language != "go" || len(diagRes.SourceDigest) != 64 {
		t.Fatalf("unexpected diagnostics metadata: %+v", diagRes)
	}
	if len(diagRes.Diagnostics) != 2 || diagRes.Diagnostics[0].File != "main.go" || diagRes.Diagnostics[0].Severity != "error" {
		t.Fatalf("unexpected diagnostics: %+v", diagRes.Diagnostics)
	}
	if diagRes.Diagnostics[0].Range.Start.Line != 1 || diagRes.Diagnostics[0].Range.Start.Character != 1 {
		t.Fatalf("negative coordinates should clamp to 1-based origin, got %+v", diagRes.Diagnostics[0].Range.Start)
	}
	if ptr := capturedProcCtx.Load(); ptr == nil || (*ptr).Err() != nil {
		t.Fatalf("server lifetime context must remain active after Query returns")
	}

	defRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:    "owner-1",
		SessionID:  "sess-1",
		Operation:  OpDefinition,
		File:       "main.go",
		Line:       3,
		Column:     19,
		MaxResults: 1,
	})
	if err != nil {
		t.Fatalf("definition query: %v", err)
	}
	if !defRes.Truncated || len(defRes.Locations) != 1 || defRes.Locations[0].File != "main.go" {
		t.Fatalf("unexpected definition result: %+v", defRes)
	}

	refRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpReferences,
		File:      "main.go",
		Line:      3,
		Column:    19,
	})
	if err != nil {
		t.Fatalf("references query: %v", err)
	}
	if len(refRes.Locations) != 2 || refRes.Truncated {
		t.Fatalf("unexpected references result: %+v", refRes)
	}

	docSymRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpSymbols,
		File:      "main.go",
		Symbol:    "helper",
	})
	if err != nil {
		t.Fatalf("document symbols query: %v", err)
	}
	if len(docSymRes.Symbols) != 1 || docSymRes.Symbols[0].Name != "helper" || docSymRes.Symbols[0].Container != "main" {
		t.Fatalf("unexpected document symbols: %+v", docSymRes.Symbols)
	}

	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpSymbols,
		Symbol:    "Serve",
	}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("workspace symbols without profile when multiple profiles enabled err = %v, want invalid_argument", err)
	}

	wsSymRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpSymbols,
		Profile:   "go",
		Symbol:    "Serve",
	})
	if err != nil {
		t.Fatalf("workspace symbols query: %v", err)
	}
	if len(wsSymRes.Symbols) != 1 || wsSymRes.Symbols[0].Name != "Serve" || wsSymRes.Symbols[0].File != "main.go" {
		t.Fatalf("unexpected workspace symbols: %+v", wsSymRes.Symbols)
	}

	if err := os.WriteFile(filepath.Join(wsReal, "app.ts"), []byte("export const x = 1;\n"), 0o600); err != nil {
		t.Fatalf("write app.ts: %v", err)
	}
	tsRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpDiagnostics,
		File:      "app.ts",
	})
	if err != nil {
		t.Fatalf("typescript auto-detect diagnostics query: %v", err)
	}
	if tsRes.Profile != "typescript" || tsRes.Language != "typescript" {
		t.Fatalf("expected typescript auto-detect, got %+v", tsRes)
	}

	if err := os.WriteFile(filepath.Join(wsReal, "main.go"), []byte("package main\n\nfunc main() { _ = bar }\n"), 0o600); err != nil {
		t.Fatalf("update main.go: %v", err)
	}
	updatedRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpDiagnostics,
		File:      "main.go",
	})
	if err != nil {
		t.Fatalf("updated diagnostics query: %v", err)
	}
	if updatedRes.SourceDigest == diagRes.SourceDigest || didChanges.Load() != 1 {
		t.Fatalf("expected source_digest invalidation and didChange=1, got same=%v didChanges=%d", updatedRes.SourceDigest == diagRes.SourceDigest, didChanges.Load())
	}

	if got := starts.Load(); got != 2 {
		t.Fatalf("expected 2 pooled servers (go + typescript) for owner-1, got %d starts", got)
	}

	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-2",
		SessionID: "sess-2",
		Operation: OpDiagnostics,
		File:      "main.go",
	}); err != nil {
		t.Fatalf("owner-2 query: %v", err)
	}
	if got := starts.Load(); got != 3 {
		t.Fatalf("expected isolated server for owner-2, got %d starts", got)
	}

	if err := mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !sawShutdown.Load() {
		t.Fatalf("expected graceful LSP shutdown request on Close")
	}

	flatMgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Starter:   startFakeLSPServer(wsReal, fakeLSPBehavior{flatDocSymbols: true}, nil),
		Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager(flat): %v", err)
	}
	defer func() { _ = flatMgr.Close() }()
	flatRes, err := flatMgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "sess-1",
		Operation: OpSymbols,
		File:      "main.go",
	})
	if err != nil {
		t.Fatalf("flat document symbols query: %v", err)
	}
	if len(flatRes.Symbols) != 1 || flatRes.Symbols[0].Name != "FlatHelper" || flatRes.Symbols[0].Container != "pkg" || flatRes.Symbols[0].Range.Start.Line != 4 {
		t.Fatalf("flat SymbolInformation decoded incorrectly: %+v", flatRes.Symbols)
	}
}

func TestLSPQueryConfinementAndAdversarialResponses(t *testing.T) {
	wsReal, outsideFile := setupLSPWorkspace(t)
	var starts atomic.Int32
	cfg := Default()
	cfg.Enabled = true
	cfg.RequestTimeout = configkit.Duration(250 * time.Millisecond)
	cfg.StartupTimeout = configkit.Duration(2 * time.Second)
	cfg.MaxMessageBytes = MinMaxMessageBytes

	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Starter:   startFakeLSPServer(wsReal, fakeLSPBehavior{}, &starts),
		Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	if _, err := mgr.Query(t.Context(), &QueryRequest{Operation: OpDiagnostics, File: "main.go"}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("missing session err = %v, want invalid_argument", err)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDiagnostics}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("missing file for diagnostics err = %v, want invalid_argument", err)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDefinition, File: "main.go"}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("missing line/column for definition err = %v, want invalid_argument", err)
	}
	if err := os.WriteFile(filepath.Join(wsReal, "notes.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write notes.txt: %v", err)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "notes.txt"}); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("unsupported language err = %v, want capability_unavailable", err)
	}
	if got := starts.Load(); got != 0 {
		t.Fatalf("invalid pre-start queries must not start LSP server, got %d starts", got)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "../outside.go"}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("path traversal err = %v, want policy_denied", err)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "escape.go"}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("symlink escape err = %v, want policy_denied", err)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDiagnostics, Workspace: "..", File: "main.go"}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("workspace traversal err = %v, want policy_denied", err)
	}
	if err := os.WriteFile(filepath.Join(wsReal, "big.go"), bytes.Repeat([]byte("a"), MinMaxMessageBytes), 0o600); err != nil {
		t.Fatalf("write big.go: %v", err)
	}
	_, bigErr := mgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "big.go"})
	if !fault.HasCode(bigErr, ErrorCodeResultTooLarge) {
		t.Fatalf("oversized source file err = %v, want lsp_result_too_large", bigErr)
	}
	if strings.Contains(bigErr.Error(), wsReal) {
		t.Fatalf("error leaked host workspace path: %v", bigErr)
	}

	hostileURIs := []string{
		filePathToURI(outsideFile),
		"file://evil.example" + filepath.ToSlash(filepath.Join(wsReal, "main.go")),
		"file://user:pass@localhost" + filepath.ToSlash(filepath.Join(wsReal, "main.go")),
		filePathToURI(filepath.Join(wsReal, "main.go")) + "?q=1",
		filePathToURI(filepath.Join(wsReal, "main.go")) + "#frag",
		filePathToURI(filepath.Join(wsReal, "main.go")) + "%00",
		filePathToURI(wsReal),
		filePathToURI(filepath.Join(wsReal, "escape.go")),
	}
	for _, rawURI := range hostileURIs {
		if _, err := uriToRelativeWorkspacePath(rawURI, wsReal); !fault.HasCode(err, ErrorCodeResultInvalid) {
			t.Fatalf("hostile URI %q err = %v, want lsp_result_invalid", rawURI, err)
		}
	}

	hostileMgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Starter:   startFakeLSPServer(wsReal, fakeLSPBehavior{hostileURI: filePathToURI(filepath.Join(wsReal, "escape.go"))}, nil),
		Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager(hostile): %v", err)
	}
	defer func() { _ = hostileMgr.Close() }()
	if _, err := hostileMgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDefinition, File: "main.go", Line: 1, Column: 1}); !fault.HasCode(err, ErrorCodeResultInvalid) {
		t.Fatalf("hostile symlink URI err = %v, want lsp_result_invalid", err)
	}

	vault := secret.New()
	vault.Set("canary", "super-secret-canary")
	secretCases := []struct {
		name     string
		behavior fakeLSPBehavior
		req      QueryRequest
	}{
		{name: "diag message", behavior: fakeLSPBehavior{secretDiag: true}, req: QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "main.go"}},
		{name: "diag tail past truncation", behavior: fakeLSPBehavior{secretDiagTail: true}, req: QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "main.go"}},
		{name: "diag code", behavior: fakeLSPBehavior{secretDiagCode: true}, req: QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "main.go"}},
		{name: "diag source", behavior: fakeLSPBehavior{secretDiagSource: true}, req: QueryRequest{SessionID: "s1", Operation: OpDiagnostics, File: "main.go"}},
		{name: "symbol name", behavior: fakeLSPBehavior{secretSymbolName: true}, req: QueryRequest{SessionID: "s1", Operation: OpSymbols, File: "main.go"}},
		{name: "symbol container", behavior: fakeLSPBehavior{secretContainer: true}, req: QueryRequest{SessionID: "s1", Operation: OpSymbols, Profile: "go", Symbol: "Serve"}},
		{name: "rpc error message", behavior: fakeLSPBehavior{secretRPCError: true}, req: QueryRequest{SessionID: "s1", Operation: OpDefinition, File: "main.go", Line: 1, Column: 1}},
	}
	for _, tc := range secretCases {
		t.Run("secret/"+tc.name, func(t *testing.T) {
			sm, err := NewManager(t.Context(), &ManagerOptions{
				Config:    cfg,
				Workspace: wsReal,
				Vault:     vault,
				Starter:   startFakeLSPServer(wsReal, tc.behavior, nil),
				Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer func() { _ = sm.Close() }()
			req := tc.req
			_, err = sm.Query(t.Context(), &req)
			if !fault.HasCode(err, ErrorCodeResultInvalid) {
				t.Fatalf("%s err = %v, want lsp_result_invalid", tc.name, err)
			}
			if strings.Contains(err.Error(), "super-secret-canary") {
				t.Fatalf("error echoed secret: %v", err)
			}
		})
	}

	var sawCancel atomic.Bool
	for _, tc := range []struct {
		name     string
		behavior fakeLSPBehavior
		wantCode ErrorCode
	}{
		{name: "malformed jsonrpc", behavior: fakeLSPBehavior{malformedResponse: true}, wantCode: ErrorCodeProtocolInvalid},
		{name: "oversized frame", behavior: fakeLSPBehavior{oversizedFrame: true}, wantCode: ErrorCodeProtocolInvalid},
		{name: "duplicate content-length", behavior: fakeLSPBehavior{duplicateCL: true}, wantCode: ErrorCodeProtocolInvalid},
		{name: "signed content-length", behavior: fakeLSPBehavior{signedCL: true}, wantCode: ErrorCodeProtocolInvalid},
		{name: "non-utf8 payload", behavior: fakeLSPBehavior{nonUTF8: true}, wantCode: ErrorCodeProtocolInvalid},
		{name: "empty envelope", behavior: fakeLSPBehavior{emptyEnvelope: true}, wantCode: ErrorCodeProtocolInvalid},
		{name: "request timeout", behavior: fakeLSPBehavior{hangMethod: "textDocument/definition", sawCancel: &sawCancel}, wantCode: ErrorCodeRequestTimeout},
		{name: "server crash", behavior: fakeLSPBehavior{crashOnCall: true}, wantCode: ErrorCodeServerUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := NewManager(t.Context(), &ManagerOptions{
				Config:    cfg,
				Workspace: wsReal,
				Starter:   startFakeLSPServer(wsReal, tc.behavior, nil),
				Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
			})
			if err != nil {
				t.Fatalf("NewManager: %v", err)
			}
			defer func() { _ = m.Close() }()
			_, err = m.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDefinition, File: "main.go", Line: 1, Column: 1})
			if !fault.HasCode(err, tc.wantCode) {
				t.Fatalf("%s err = %v, want %s", tc.name, err, tc.wantCode)
			}
		})
	}
	if !sawCancel.Load() {
		t.Fatalf("expected $/cancelRequest notification on timeout")
	}

	var crashOnce atomic.Bool
	crashOnce.Store(true)
	var restartStarts atomic.Int32
	restartMgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Starter:   startFakeLSPServer(wsReal, fakeLSPBehavior{crashOnce: &crashOnce}, &restartStarts),
		Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager(restart): %v", err)
	}
	defer func() { _ = restartMgr.Close() }()
	if _, err := restartMgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDefinition, File: "main.go", Line: 1, Column: 1}); !fault.HasCode(err, ErrorCodeServerUnavailable) {
		t.Fatalf("first crash err = %v, want lsp_server_unavailable", err)
	}
	if _, err := restartMgr.Query(t.Context(), &QueryRequest{SessionID: "s1", Operation: OpDefinition, File: "main.go", Line: 1, Column: 1}); err != nil {
		t.Fatalf("recovery query after crash failed: %v", err)
	}
	if restartStarts.Load() != 2 {
		t.Fatalf("expected server restart (2 starts), got %d", restartStarts.Load())
	}
}

func TestLSPIdleReaperPoolCapAndConcurrentColdStart(t *testing.T) {
	wsReal, _ := setupLSPWorkspace(t)
	var mu sync.Mutex
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	cfg := Default()
	cfg.Enabled = true
	cfg.IdleTimeout = configkit.Duration(100 * time.Millisecond)

	var starts atomic.Int32
	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Now:       nowFn,
		Starter:   startFakeLSPServer(wsReal, fakeLSPBehavior{startDelay: 20 * time.Millisecond}, &starts),
		Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			_, qErr := mgr.Query(t.Context(), &QueryRequest{
				OwnerID:   "owner-race",
				SessionID: "sess-1",
				Operation: OpDefinition,
				File:      "main.go",
				Line:      1,
				Column:    1,
			})
			errs <- qErr
		})
	}
	wg.Wait()
	close(errs)
	for qErr := range errs {
		if qErr != nil {
			t.Fatalf("concurrent cold start query failed: %v", qErr)
		}
	}
	if got := starts.Load(); got != 1 {
		t.Fatalf("concurrent cold start should deduplicate to 1 server, got %d", got)
	}

	advance(2 * time.Second)
	mgr.reapIdleOnce(t.Context())
	mgr.mu.Lock()
	remaining := len(mgr.pool)
	mgr.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected idle reaper to evict server, %d remaining", remaining)
	}

	for i := range maxPooledServers + 2 {
		advance(time.Millisecond)
		if _, err := mgr.Query(t.Context(), &QueryRequest{
			OwnerID:   fmt.Sprintf("owner-%d", i),
			SessionID: "sess-1",
			Operation: OpDefinition,
			File:      "main.go",
			Line:      1,
			Column:    1,
		}); err != nil {
			t.Fatalf("pool cap query %d: %v", i, err)
		}
	}
	mgr.mu.Lock()
	poolSize := len(mgr.pool)
	mgr.mu.Unlock()
	if poolSize > maxPooledServers {
		t.Fatalf("pool exceeded cap %d: got %d", maxPooledServers, poolSize)
	}
}

func TestLSPToolBrokerExecuteAndErrorMapping(t *testing.T) {
	wsReal, _ := setupLSPWorkspace(t)
	cfg := Default()
	cfg.Enabled = true
	cfg.RequestTimeout = configkit.Duration(200 * time.Millisecond)

	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:    cfg,
		Workspace: wsReal,
		Starter:   startFakeLSPServer(wsReal, fakeLSPBehavior{}, nil),
		Resolver:  func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	prov := NewToolProvider(mgr)
	regs := prov.Tools()
	if len(regs) != 1 || regs[0].Definition.Name != LSPQueryToolName || !regs[0].Definition.UntrustedOutput {
		t.Fatalf("unexpected tool registration: %+v", regs)
	}
	if _, err := regs[0].Adapter(t.Context(), nil, approval.Constraints{}); err == nil {
		t.Fatalf("expected error on nil ToolRequest")
	}

	res, err := regs[0].Adapter(t.Context(), &toolbroker.ToolRequest{
		PrincipalID: "owner-1",
		SessionID:   "sess-1",
		Arguments:   json.RawMessage(`{"operation":"definition","file":"main.go","line":1,"column":1}`),
	}, approval.Constraints{})
	if err != nil {
		t.Fatalf("adapter execute: %v", err)
	}
	if res.Class != toolbroker.ResultOK || !res.Untrusted {
		t.Fatalf("expected ResultOK + Untrusted=true, got %+v", res)
	}

	if mapped := mapLSPError(errLSP(ErrorCodeRequestTimeout, "timed out")); !fault.HasCode(mapped, toolbroker.ResultDeadlineExceeded) {
		t.Fatalf("timeout error should map to ResultDeadlineExceeded, got %v", mapped)
	}
	if mapped := mapLSPError(errLSP(ErrorCodePolicyDenied, "denied")); !fault.HasCode(mapped, toolbroker.ResultPolicyDenied) {
		t.Fatalf("policy_denied error should map to ResultPolicyDenied, got %v", mapped)
	}
	if mapped := mapLSPError(errLSP(ErrorCodeCapabilityUnavailable, "missing")); !fault.HasCode(mapped, toolbroker.ResultCapabilityUnavailable) {
		t.Fatalf("capability_unavailable error should map to ResultCapabilityUnavailable, got %v", mapped)
	}
}

func TestLSPConfigProfilesAndSandboxSpec(t *testing.T) {
	cfg := Default()
	if cfg.Enabled {
		t.Fatalf("expected LSP disabled by default")
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config validate: %v", err)
	}

	bad := cfg
	bad.Profiles = map[string]ProfileConfig{
		"arbitrary-secret-cmd": {},
		"go":                   {BinarySHA256: "not-a-valid-sha256"},
	}
	bad.MaxResults = 9999
	valErr := bad.Validate()
	if valErr == nil {
		t.Fatalf("expected validation error")
	}
	if strings.Contains(valErr.Error(), "arbitrary-secret-cmd") || strings.Contains(valErr.Error(), "not-a-valid-sha256") {
		t.Fatalf("config error must not echo env-settable values: %v", valErr)
	}

	padded := cfg
	padded.Profiles = map[string]ProfileConfig{" go ": {}}
	if err := padded.Validate(); err == nil {
		t.Fatalf("expected padded profile key to fail validation")
	}
	empty := cfg
	empty.Profiles = nil
	if err := empty.Validate(); err == nil {
		t.Fatalf("expected empty profiles to fail validation")
	}

	tmp := filepath.Join(t.TempDir(), "fake-gopls")
	content := []byte("fake binary content")
	if err := os.WriteFile(tmp, content, 0o755); err != nil {
		t.Fatalf("write fake binary: %v", err)
	}
	sum := sha256.Sum256(content)
	if err := verifyFileSHA256(tmp, hex.EncodeToString(sum[:])); err != nil {
		t.Fatalf("verifyFileSHA256 valid: %v", err)
	}
	if err := verifyFileSHA256(tmp, strings.Repeat("0", 64)); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("verifyFileSHA256 mismatch err = %v, want capability_unavailable", err)
	}
	if err := verifyFileSHA256(tmp, "short"); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("verifyFileSHA256 invalid format err = %v, want invalid_argument", err)
	}

	goProf, ok := LookupProfileExact("go")
	if !ok {
		t.Fatalf("expected go profile")
	}
	scratch := "/tmp/aura-lsp-scratch"
	spec := buildSandboxSpec(&goProf, "/usr/local/bin/gopls", "/workspace", scratch, &cfg)
	if spec.Profile != sandbox.ProfileBase || spec.AllowNetwork {
		t.Fatalf("unexpected sandbox profile/network: %+v", spec)
	}
	if spec.WorkingDir != scratch {
		t.Fatalf("sandbox WorkingDir = %q, want scratch dir %q", spec.WorkingDir, scratch)
	}
	if !slices.Contains(spec.ReadOnlyPaths, "/workspace") {
		t.Fatalf("workspace root must be mounted read-only: %v", spec.ReadOnlyPaths)
	}
	if slices.Contains(spec.ReadOnlyPaths, "/lib64") || slices.Contains(spec.ReadOnlyPaths, "/etc") {
		t.Fatalf("sandbox ReadOnlyPaths must not hardcode /lib64 or /etc: %v", spec.ReadOnlyPaths)
	}
	if !slices.Contains(spec.AllowEnv, "GOPROXY=off") || !slices.Contains(spec.AllowEnv, "HOME="+scratch) {
		t.Fatalf("sandbox AllowEnv missing GOPROXY=off or scratch HOME: %v", spec.AllowEnv)
	}
	if spec.Limits.MemoryBytes < (1<<30) || spec.Limits.MaxOpenFiles < 512 || spec.Limits.MaxProcesses < 64 || !spec.Limits.NoProcessRlimit || spec.Limits.Timeout <= 0 {
		t.Fatalf("unexpected sandbox limits: %+v", spec.Limits)
	}
}

func TestLSPAbsoluteWorkspaceAndUnconfinedMode(t *testing.T) {
	wsReal, _ := setupLSPWorkspace(t)
	outsideDir := t.TempDir()
	outsideReal, err := filepath.EvalSymlinks(outsideDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(outside): %v", err)
	}
	if err := os.WriteFile(filepath.Join(outsideReal, "main.go"), []byte("package outside\n\nfunc run() {}\n"), 0o600); err != nil {
		t.Fatalf("write outside main.go: %v", err)
	}

	var confinedStarts, unconfinedStarts atomic.Int32
	cfg := Default()
	cfg.Enabled = true
	cfg.RequestTimeout = configkit.Duration(2 * time.Second)

	allowUnconfined := false
	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:            cfg,
		Workspace:         wsReal,
		Starter:           startFakeLSPServer(wsReal, fakeLSPBehavior{}, &confinedStarts),
		UnconfinedStarter: startFakeLSPServer(outsideReal, fakeLSPBehavior{}, &unconfinedStarts),
		Resolver:          func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
		Unconfined: func(_ context.Context, _ principal.Class, _ turn.Origin) bool {
			return allowUnconfined
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "s1",
		Operation: OpDefinition,
		Workspace: wsReal,
		File:      filepath.Join(wsReal, "main.go"),
		Line:      1,
		Column:    1,
	}); err != nil {
		t.Fatalf("absolute workspace equal to configured root should succeed: %v", err)
	}
	if confinedStarts.Load() != 1 || unconfinedStarts.Load() != 0 {
		t.Fatalf("expected confined starter=1 unconfined=0, got %d/%d", confinedStarts.Load(), unconfinedStarts.Load())
	}

	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:   "owner-1",
		SessionID: "s1",
		Operation: OpDefinition,
		Workspace: outsideReal,
		File:      "main.go",
		Line:      1,
		Column:    1,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("outside absolute workspace in confined mode err = %v, want policy_denied", err)
	}

	allowUnconfined = true
	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "member-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		Workspace:      outsideReal,
		File:           "main.go",
		Line:           1,
		Column:         1,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("non-owner principal must remain confined, err = %v", err)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginWebhook,
		Operation:      OpDefinition,
		Workspace:      outsideReal,
		File:           "main.go",
		Line:           1,
		Column:         1,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("webhook origin must remain confined, err = %v", err)
	}
	if _, confErr := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassTrusted,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		Workspace:      "/etc/.." + wsReal,
		File:           "main.go",
		Line:           1,
		Column:         1,
	}); !fault.HasCode(confErr, ErrorCodePolicyDenied) {
		t.Fatalf("absolute path with .. traversal in confined mode must fail with policy_denied, got %v", confErr)
	}
	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		Workspace:      outsideReal,
		File:           "main.go",
		Line:           1,
		Column:         1,
	}); err != nil {
		t.Fatalf("outside absolute workspace in owner unconfined mode should succeed: %v", err)
	}
	if unconfinedStarts.Load() != 1 {
		t.Fatalf("expected unconfined starter=1, got %d", unconfinedStarts.Load())
	}

	home, _ := os.UserHomeDir()
	tsProf, _ := LookupProfileExact("typescript")
	tsSpec := buildSandboxSpec(&tsProf, "/usr/local/bin/typescript-language-server", "/workspace", "/tmp/scratch", &cfg)
	if home != "" && slices.Contains(tsSpec.ReadOnlyPaths, filepath.Join(home, ".local")) {
		t.Fatalf("typescript sandbox must never mount ~/.local: %v", tsSpec.ReadOnlyPaths)
	}
	rustProf, _ := LookupProfileExact("rust")
	rustSpec := buildSandboxSpec(&rustProf, "/usr/local/bin/rust-analyzer", "/workspace", "/tmp/scratch", &cfg)
	if home != "" && slices.Contains(rustSpec.ReadOnlyPaths, filepath.Join(home, ".cargo")) {
		t.Fatalf("rust sandbox must never mount entire ~/.cargo: %v", rustSpec.ReadOnlyPaths)
	}

	t.Setenv("AURA_SECRET_CANARY", "top-secret-value")
	env := buildUnconfinedLSPEnv("/home/ubuntu/go/bin/gopls")
	if strings.Contains(strings.Join(env, "\n"), "AURA_SECRET_CANARY") {
		t.Fatalf("unconfined LSP env leaked AURA secret: %v", env)
	}
}

func TestLSPUnconfinedInfersProjectRootForAbsoluteFileWithoutWorkspace(t *testing.T) {
	wsReal, _ := setupLSPWorkspace(t)

	projectDir := t.TempDir()
	projectReal, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(project): %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectReal, "go.mod"), []byte("module example.com/proj\n\ngo 1.26\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(projectReal, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatalf("write project main.go: %v", err)
	}
	nestedDir := filepath.Join(projectReal, "pkg", "sub")
	if err := os.MkdirAll(nestedDir, 0o700); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	nestedFile := filepath.Join(nestedDir, "handler.go")
	if err := os.WriteFile(nestedFile, []byte("package sub\n\nfunc Handle() {}\n"), 0o600); err != nil {
		t.Fatalf("write handler.go: %v", err)
	}

	plainDir := t.TempDir()
	plainReal, err := filepath.EvalSymlinks(plainDir)
	if err != nil {
		t.Fatalf("EvalSymlinks(plain): %v", err)
	}
	plainFile := filepath.Join(plainReal, "main.go")
	if err := os.WriteFile(plainFile, []byte("package plain\n\nfunc Run() {}\n"), 0o600); err != nil {
		t.Fatalf("write main.go: %v", err)
	}

	var observedWorkspaces []string
	var wsMu sync.Mutex
	var unconfinedStarts atomic.Int32
	unconfinedStarter := func(ctx context.Context, p *Profile, executable, wsRoot string, c *Config) (StdioTransport, error) {
		wsMu.Lock()
		observedWorkspaces = append(observedWorkspaces, wsRoot)
		wsMu.Unlock()
		return startFakeLSPServer(wsRoot, fakeLSPBehavior{}, &unconfinedStarts)(ctx, p, executable, wsRoot, c)
	}

	cfg := Default()
	cfg.Enabled = true
	cfg.RequestTimeout = configkit.Duration(2 * time.Second)
	allowUnconfined := true
	mgr, err := NewManager(t.Context(), &ManagerOptions{
		Config:            cfg,
		Workspace:         wsReal,
		Starter:           startFakeLSPServer(wsReal, fakeLSPBehavior{}, nil),
		UnconfinedStarter: unconfinedStarter,
		Resolver:          func(_ *Profile) (string, error) { return "/usr/bin/gopls", nil },
		Unconfined: func(_ context.Context, _ principal.Class, _ turn.Origin) bool {
			return allowUnconfined
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	res, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		File:           nestedFile,
		Line:           1,
		Column:         1,
	})
	if err != nil {
		t.Fatalf("unconfined absolute file without workspace failed: %v", err)
	}
	if res.Language != "go" || len(res.Locations) == 0 {
		t.Fatalf("unexpected query result: %+v", res)
	}

	plainRes, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		File:           plainFile,
		Line:           1,
		Column:         1,
	})
	if err != nil {
		t.Fatalf("unconfined absolute file without marker failed: %v", err)
	}
	if plainRes.Language != "go" || len(plainRes.Locations) == 0 {
		t.Fatalf("unexpected plain query result: %+v", plainRes)
	}

	wsMu.Lock()
	gotWS := slices.Clone(observedWorkspaces)
	wsMu.Unlock()
	if len(gotWS) != 2 || gotWS[0] != projectReal || gotWS[1] != plainReal {
		t.Fatalf("observed workspaces = %v, want [%s %s]", gotWS, projectReal, plainReal)
	}

	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		File:           projectReal + "/pkg/../pkg/sub/handler.go",
		Line:           1,
		Column:         1,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("parent traversal in absolute file err = %v, want policy_denied", err)
	}

	allowUnconfined = false
	if _, err := mgr.Query(t.Context(), &QueryRequest{
		OwnerID:        "owner-1",
		SessionID:      "s1",
		PrincipalClass: principal.ClassOwner,
		Origin:         turn.OriginTerminal,
		Operation:      OpDefinition,
		File:           nestedFile,
		Line:           1,
		Column:         1,
	}); !fault.HasCode(err, ErrorCodePolicyDenied) {
		t.Fatalf("confined caller with outside absolute file err = %v, want policy_denied", err)
	}
}

func FuzzReadJSONRPCFrame(f *testing.F) {
	f.Add([]byte("Content-Length: 2\r\n\r\n{}"))
	f.Add([]byte("Content-Length: 99999999\r\n\r\n{}"))
	f.Add([]byte("Content-Length: -1\r\n\r\n{}"))
	f.Add([]byte("Content-Length: 2\r\nContent-Length: 2\r\n\r\n{}"))
	f.Add([]byte("Content-Length: +2\r\n\r\n{}"))
	f.Add([]byte("BadHeader\r\n\r\n"))
	f.Fuzz(func(_ *testing.T, data []byte) {
		r := bufio.NewReader(bytes.NewReader(data))
		_, _ = readJSONRPCFrame(r, 4096)
	})
}
