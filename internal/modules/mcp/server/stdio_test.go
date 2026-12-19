package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	mcpserver "github.com/anggasct/aura/internal/modules/mcp/server"
	"github.com/anggasct/aura/internal/platform/operation"
)

type stubExecutor struct {
	calls atomic.Int64
}

func (e *stubExecutor) Execute(_ context.Context, opID string, call *operation.Call) (operation.Result, error) {
	e.calls.Add(1)
	return operation.JSONResult(map[string]any{
		"op":    opID,
		"input": json.RawMessage(call.Input),
	})
}

type stubResources struct{}

func (stubResources) ReadResource(_ context.Context, uri string, _ *operation.Caller) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"uri": uri, "items": []string{"ok"}})
}

func testDescriptors() []operation.Descriptor {
	return []operation.Descriptor{
		{
			ID:       "memory.search",
			Summary:  "Search memory",
			Exposure: operation.ExposureAgent,
			Risk:     operation.RiskRead,
			Commit:   operation.CommitNone,
			Params:   []operation.Param{{Name: "query", Kind: operation.KindString, Required: true}},
		},
		{
			ID:       "goals.list",
			Summary:  "List goals",
			Exposure: operation.ExposureAgent,
			Risk:     operation.RiskRead,
			Commit:   operation.CommitNone,
		},
		{
			ID:       "kb.list",
			Summary:  "List KB",
			Exposure: operation.ExposureAgent,
			Risk:     operation.RiskRead,
			Commit:   operation.CommitNone,
		},
		{
			ID:       "kb.show",
			Summary:  "Show KB",
			Exposure: operation.ExposureAgent,
			Risk:     operation.RiskRead,
			Commit:   operation.CommitNone,
		},
		{
			ID:       "goals.add",
			Summary:  "Add goal",
			Exposure: operation.ExposureOwner,
			Risk:     operation.RiskChange,
			Commit:   operation.CommitTransactional,
		},
		{
			ID:       "mcp.serve",
			Summary:  "Serve MCP",
			Exposure: operation.ExposureHost,
			Risk:     operation.RiskRead,
			Commit:   operation.CommitNone,
		},
	}
}

func TestMCPServerStdioAllowlistAndDaemonProxy(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	t.Run("read ops execute locally and un-allowlisted ops fail closed", func(t *testing.T) {
		t.Parallel()
		exec := &stubExecutor{}
		cfg := mcpserver.Default()
		cfg.Enabled = true
		srv, err := mcpserver.New(&mcpserver.Options{
			Config:      cfg,
			Descriptors: testDescriptors(),
			Executor:    exec,
			Resources:   stubResources{},
		})
		if err != nil {
			t.Fatalf("new server: %v", err)
		}

		input := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory.search","arguments":{"query":"rust"}}}`,
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"goals.add","arguments":{}}}`,
			`{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"aura://goals"}}`,
			`{"jsonrpc":"2.0","id":6,"method":"resources/read","params":{"uri":"aura://secret"}}`,
		}, "\n") + "\n"

		var out bytes.Buffer
		if err := srv.ServeStdio(ctx, strings.NewReader(input), &out); err != nil {
			t.Fatalf("serve stdio: %v", err)
		}

		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 6 {
			t.Fatalf("expected 6 responses, got %d: %s", len(lines), out.String())
		}

		var initResp mcpserver.RPCResponse
		if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil || initResp.Error != nil {
			t.Fatalf("init failed: %v %+v", err, initResp.Error)
		}

		var listResp struct {
			Result struct {
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
			t.Fatalf("decode tools/list: %v", err)
		}
		if len(listResp.Result.Tools) != 4 {
			t.Fatalf("expected 4 default allowlisted tools, got %d", len(listResp.Result.Tools))
		}

		var searchResp struct {
			Result struct {
				StructuredContent map[string]any `json:"structuredContent"`
			} `json:"result"`
			Error *mcpserver.RPCError `json:"error"`
		}
		if err := json.Unmarshal([]byte(lines[2]), &searchResp); err != nil || searchResp.Error != nil {
			t.Fatalf("memory.search failed: %v %+v", err, searchResp.Error)
		}
		if searchResp.Result.StructuredContent["op"] != "memory.search" {
			t.Fatalf("unexpected structured content: %+v", searchResp.Result.StructuredContent)
		}
		if exec.calls.Load() != 1 {
			t.Fatalf("expected 1 local execution, got %d", exec.calls.Load())
		}

		var deniedResp mcpserver.RPCResponse
		if err := json.Unmarshal([]byte(lines[3]), &deniedResp); err != nil || deniedResp.Error == nil {
			t.Fatalf("expected error for un-allowlisted op, got %v %+v", err, deniedResp)
		}
		dataMap, _ := deniedResp.Error.Data.(map[string]any)
		if dataMap["code"] != string(mcpserver.ErrorCodeOperationForbidden) {
			t.Fatalf("expected %s, got %+v", mcpserver.ErrorCodeOperationForbidden, deniedResp.Error)
		}

		var resOK mcpserver.RPCResponse
		if err := json.Unmarshal([]byte(lines[4]), &resOK); err != nil || resOK.Error != nil {
			t.Fatalf("expected aura://goals resource to succeed, got %v %+v", err, resOK.Error)
		}

		var resDenied mcpserver.RPCResponse
		if err := json.Unmarshal([]byte(lines[5]), &resDenied); err != nil || resDenied.Error == nil {
			t.Fatalf("expected unknown resource uri to fail closed")
		}
	})

	t.Run("mutating stdio op proxies to loopback daemon and fails closed when stopped", func(t *testing.T) {
		t.Parallel()
		var proxiedCalls atomic.Int64
		daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxiedCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"result": map[string]any{
					"structuredContent": map[string]any{"proxied": true, "idem": r.Header.Get(mcpserver.HeaderIdempotencyKey)},
				},
			})
		}))
		defer daemon.Close()

		cfg := mcpserver.Default()
		cfg.Enabled = true
		cfg.AllowOperations = append(cfg.AllowOperations, "goals.add")
		cfg.AllowApprovalGated = true
		cfg.DaemonURL = daemon.URL

		exec := &stubExecutor{}
		srv, err := mcpserver.New(&mcpserver.Options{
			Config:      cfg,
			Descriptors: testDescriptors(),
			Executor:    exec,
			DaemonProxy: &mcpserver.HTTPDaemonProxy{URL: daemon.URL},
		})
		if err != nil {
			t.Fatalf("new server: %v", err)
		}

		reqLine := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"goals.add","arguments":{"title":"ship"},"_meta":{"idempotency_key":"idem-1"}}}` + "\n"
		var out bytes.Buffer
		if err := srv.ServeStdio(ctx, strings.NewReader(reqLine+reqLine), &out); err != nil {
			t.Fatalf("serve stdio: %v", err)
		}
		if exec.calls.Load() != 0 {
			t.Fatalf("mutating stdio op must not execute locally, got %d calls", exec.calls.Load())
		}
		if proxiedCalls.Load() != 1 {
			t.Fatalf("expected 1 proxied daemon call (second deduped by idempotency key), got %d", proxiedCalls.Load())
		}

		daemon.Close()
		var stoppedOut bytes.Buffer
		stoppedLine := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"goals.add","arguments":{"title":"ship2"},"_meta":{"idempotency_key":"idem-2"}}}` + "\n"
		if err := srv.ServeStdio(ctx, strings.NewReader(stoppedLine), &stoppedOut); err != nil {
			t.Fatalf("serve stdio stopped: %v", err)
		}
		var stoppedResp mcpserver.RPCResponse
		if err := json.Unmarshal(bytes.TrimSpace(stoppedOut.Bytes()), &stoppedResp); err != nil || stoppedResp.Error == nil {
			t.Fatalf("expected daemon_unavailable error when daemon stopped, got %v %+v", err, stoppedResp)
		}
		dataMap, _ := stoppedResp.Error.Data.(map[string]any)
		if dataMap["code"] != string(mcpserver.ErrorCodeDaemonUnavailable) {
			t.Fatalf("expected %s, got %+v", mcpserver.ErrorCodeDaemonUnavailable, stoppedResp.Error)
		}
	})
}
