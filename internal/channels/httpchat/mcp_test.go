package httpchat_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/httpchat"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type memKeyStore struct {
	keys map[string]httpchat.Key
}

func (m *memKeyStore) GetByID(_ context.Context, id string) (httpchat.Key, bool, error) {
	k, ok := m.keys[id]
	return k, ok, nil
}

type testMCPBackend struct {
	calls          atomic.Int64
	blockFirstCall bool
	firstStarted   chan struct{}
	firstOnce      sync.Once
}

func (b *testMCPBackend) AllowedOperations() []httpchat.MCPOperationInfo {
	return []httpchat.MCPOperationInfo{
		{ID: "memory.search", Summary: "Search memory", Risk: operation.RiskRead},
		{ID: "goals.list", Summary: "List goals", Risk: operation.RiskRead},
		{ID: "kb.list", Summary: "List KB", Risk: operation.RiskRead},
		{ID: "kb.show", Summary: "Show KB", Risk: operation.RiskRead},
		{ID: "goals.add", Summary: "Add goal", Risk: operation.RiskChange},
	}
}

func (b *testMCPBackend) Execute(ctx context.Context, opID string, _ *httpchat.Principal, arguments json.RawMessage, _ string) (json.RawMessage, error) {
	if b.blockFirstCall && b.calls.Load() == 0 {
		b.firstOnce.Do(func() {
			if b.firstStarted != nil {
				close(b.firstStarted)
			}
		})
		<-ctx.Done()
		return nil, ctx.Err()
	}
	b.calls.Add(1)
	return json.Marshal(map[string]any{"op": opID, "args": json.RawMessage(arguments)})
}

func (b *testMCPBackend) ReadResource(_ context.Context, uri string, _ *httpchat.Principal) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"uri": uri})
}

func issueTestKey(t *testing.T, class principal.Class, persona string, scopes []string) (string, httpchat.Key) {
	t.Helper()
	issued, err := principal.NewKey()
	if err != nil {
		t.Fatalf("new key: %v", err)
	}
	return issued.Plaintext, httpchat.Key{
		ID:        issued.ID,
		Digest:    issued.Digest,
		PersonaID: persona,
		Class:     class,
		Scopes:    scopes,
		CreatedAt: time.Now().UTC(),
	}
}

func TestMCPServerHTTPStreamableAuthScopesOriginAndSSE(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	if _, err := httpchat.NewMCPTransport(&httpchat.MCPTransportOptions{
		Backend:          &testMCPBackend{},
		ListenAddress:    "0.0.0.0:8284",
		AllowNonLoopback: false,
	}); err == nil {
		t.Fatal("expected non-loopback listen address without allow_non_loopback to fail closed")
	}

	readToken, readKey := issueTestKey(t, principal.ClassTrusted, "main", []string{httpchat.MCPScopeRead})
	noScopeToken, noScopeKey := issueTestKey(t, principal.ClassTrusted, "main", nil)
	opToken, opKey := issueTestKey(t, principal.ClassTrusted, "main", []string{httpchat.MCPScopeOpPrefix + "goals.add"})

	keys := &memKeyStore{keys: map[string]httpchat.Key{
		readKey.ID:    readKey,
		noScopeKey.ID: noScopeKey,
		opKey.ID:      opKey,
	}}

	backend := &testMCPBackend{}
	transport, err := httpchat.NewMCPTransport(&httpchat.MCPTransportOptions{
		Backend:              backend,
		ListenAddress:        "127.0.0.1:8284",
		AllowNonLoopback:     false,
		AllowApprovalGated:   true,
		MaxRequestsPerMinute: 120,
	})
	if err != nil {
		t.Fatalf("new mcp transport: %v", err)
	}

	handler, err := httpchat.NewHandler(&httpchat.Options{
		Keys:                keys,
		MCP:                 transport,
		MaxBodyBytes:        httpchat.DefaultMaxBodyBytes,
		RequestsPerMinute:   120,
		MaxConcurrentPerKey: 4,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("new handler: %v", err)
	}

	srv := httptest.NewServer(handler)
	defer srv.Close()
	client := srv.Client()

	postMCP := func(token, origin, idem, body string) *http.Response {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/mcp", bytes.NewBufferString(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if idem != "" {
			req.Header.Set(httpchat.MCPHeaderIdempotencyKey, idem)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("do request: %v", err)
		}
		return resp
	}

	t.Run("unauthenticated returns 401", func(t *testing.T) {
		resp := postMCP("", "", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", resp.StatusCode)
		}
	})

	t.Run("unscoped key returns 403 scope_denied", func(t *testing.T) {
		resp := postMCP(noScopeToken, "", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", resp.StatusCode)
		}
	})

	t.Run("bad Origin fails closed with 403", func(t *testing.T) {
		resp := postMCP(readToken, "https://evil.example.com", "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for bad origin, got %d", resp.StatusCode)
		}
	})

	t.Run("allowlisted read ops return structured json and un-allowlisted op is rejected", func(t *testing.T) {
		for _, op := range []string{"memory.search", "goals.list", "kb.list", "kb.show"} {
			resp := postMCP(readToken, "http://127.0.0.1:3000", "", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+op+`","arguments":{}}}`)
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("op %s: expected 200, got %d: %s", op, resp.StatusCode, string(body))
			}
			var decoded struct {
				Result struct {
					StructuredContent map[string]any `json:"structuredContent"`
				} `json:"result"`
			}
			if err := json.Unmarshal(body, &decoded); err != nil {
				t.Fatalf("decode %s: %v", op, err)
			}
			if decoded.Result.StructuredContent["op"] != op {
				t.Fatalf("op %s: unexpected structured content %+v", op, decoded.Result.StructuredContent)
			}
		}

		denied := postMCP(readToken, "", "", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"apikey.create","arguments":{}}}`)
		_ = denied.Body.Close()
		if denied.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for un-allowlisted op, got %d", denied.StatusCode)
		}
	})

	t.Run("idempotency key dedupes and disconnect cancels without auto-approving", func(t *testing.T) {
		dcBackend := &testMCPBackend{blockFirstCall: true, firstStarted: make(chan struct{})}
		dcTransport, err := httpchat.NewMCPTransport(&httpchat.MCPTransportOptions{
			Backend:              dcBackend,
			ListenAddress:        "127.0.0.1:8284",
			AllowApprovalGated:   true,
			MaxRequestsPerMinute: 120,
		})
		if err != nil {
			t.Fatalf("new transport: %v", err)
		}
		dcHandler, err := httpchat.NewHandler(&httpchat.Options{
			Keys:                keys,
			MCP:                 dcTransport,
			MaxBodyBytes:        httpchat.DefaultMaxBodyBytes,
			RequestsPerMinute:   120,
			MaxConcurrentPerKey: 4,
			Logger:              slog.New(slog.DiscardHandler),
		})
		if err != nil {
			t.Fatalf("new handler: %v", err)
		}
		dcSrv := httptest.NewServer(dcHandler)
		defer dcSrv.Close()

		reqCtx, cancel := context.WithCancel(ctx)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, dcSrv.URL+"/v1/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"goals.add","arguments":{"title":"v1"}}}`))
		if err != nil {
			t.Fatalf("new req: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+opToken)
		req.Header.Set(httpchat.MCPHeaderIdempotencyKey, "idem-disconnect-1")

		errCh := make(chan error, 1)
		go func() {
			resp, doErr := dcSrv.Client().Do(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			errCh <- doErr
		}()
		<-dcBackend.firstStarted
		cancel()
		if doErr := <-errCh; doErr == nil {
			t.Fatal("expected canceled error on client disconnect")
		}
		if dcBackend.calls.Load() != 0 {
			t.Fatalf("expected 0 completed executions after disconnect, got %d", dcBackend.calls.Load())
		}

		dcBackend.blockFirstCall = false
		for range 2 {
			retryReq, err := http.NewRequestWithContext(ctx, http.MethodPost, dcSrv.URL+"/v1/mcp", bytes.NewBufferString(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"goals.add","arguments":{"title":"v1"}}}`))
			if err != nil {
				t.Fatalf("retry req: %v", err)
			}
			retryReq.Header.Set("Content-Type", "application/json")
			retryReq.Header.Set("Authorization", "Bearer "+opToken)
			retryReq.Header.Set(httpchat.MCPHeaderIdempotencyKey, "idem-disconnect-1")
			resp, err := dcSrv.Client().Do(retryReq)
			if err != nil {
				t.Fatalf("retry do: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 on retry, got %d", resp.StatusCode)
			}
		}
		if dcBackend.calls.Load() != 1 {
			t.Fatalf("expected exactly 1 execution across idempotent retries, got %d", dcBackend.calls.Load())
		}
	})

	t.Run("initialize issues session id, GET opens SSE up to 4 streams, DELETE tears down", func(t *testing.T) {
		initResp := postMCP(readToken, "", "", `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
		_ = initResp.Body.Close()
		if initResp.StatusCode != http.StatusOK {
			t.Fatalf("initialize status = %d", initResp.StatusCode)
		}
		sid := initResp.Header.Get(httpchat.MCPHeaderSessionID)
		if sid == "" {
			t.Fatal("expected Mcp-Session-Id header on initialize")
		}

		var openResps []*http.Response
		var cancels []context.CancelFunc
		defer func() {
			for _, c := range cancels {
				c()
			}
			for _, r := range openResps {
				_ = r.Body.Close()
			}
		}()
		for i := range 4 {
			sCtx, sCancel := context.WithCancel(ctx)
			cancels = append(cancels, sCancel)
			req, err := http.NewRequestWithContext(sCtx, http.MethodGet, srv.URL+"/v1/mcp", http.NoBody)
			if err != nil {
				t.Fatalf("sse req %d: %v", i, err)
			}
			req.Header.Set("Authorization", "Bearer "+readToken)
			req.Header.Set(httpchat.MCPHeaderSessionID, sid)
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("sse do %d: %v", i, err)
			}
			if resp.StatusCode != http.StatusOK {
				_ = resp.Body.Close()
				t.Fatalf("sse %d: expected 200, got %d", i, resp.StatusCode)
			}
			openResps = append(openResps, resp)
		}

		fifthReq, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/v1/mcp", http.NoBody)
		if err != nil {
			t.Fatalf("5th sse req: %v", err)
		}
		fifthReq.Header.Set("Authorization", "Bearer "+readToken)
		fifthReq.Header.Set(httpchat.MCPHeaderSessionID, sid)
		fifthResp, err := client.Do(fifthReq)
		if err != nil {
			t.Fatalf("5th sse do: %v", err)
		}
		_ = fifthResp.Body.Close()
		if fifthResp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("expected 429 on 5th SSE stream, got %d", fifthResp.StatusCode)
		}

		delReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, srv.URL+"/v1/mcp", http.NoBody)
		if err != nil {
			t.Fatalf("delete req: %v", err)
		}
		delReq.Header.Set("Authorization", "Bearer "+readToken)
		delReq.Header.Set(httpchat.MCPHeaderSessionID, sid)
		delResp, err := client.Do(delReq)
		if err != nil {
			t.Fatalf("delete do: %v", err)
		}
		_ = delResp.Body.Close()
		if delResp.StatusCode != http.StatusNoContent {
			t.Fatalf("expected 204 on DELETE, got %d", delResp.StatusCode)
		}

		afterDelReq, err := http.NewRequestWithContext(ctx, http.MethodDelete, srv.URL+"/v1/mcp", http.NoBody)
		if err != nil {
			t.Fatalf("2nd delete req: %v", err)
		}
		afterDelReq.Header.Set("Authorization", "Bearer "+readToken)
		afterDelReq.Header.Set(httpchat.MCPHeaderSessionID, sid)
		afterDelResp, err := client.Do(afterDelReq)
		if err != nil {
			t.Fatalf("2nd delete do: %v", err)
		}
		_ = afterDelResp.Body.Close()
		if afterDelResp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 404 after session teardown, got %d", afterDelResp.StatusCode)
		}
	})
}
