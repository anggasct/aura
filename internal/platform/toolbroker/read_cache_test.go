package toolbroker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/capability/capabilitytest"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

func readCacheFixtureDefinitions() []tools.Definition {
	defs := fixtureDefinitions()
	for i := range defs {
		switch defs[i].Name {
		case "read_file", "list_dir":
			defs[i].ReadCache = &tools.ReadCachePolicy{Cacheable: true, Domain: "workspace", DefaultTTL: 15 * time.Second}
		case "web_fetch":
			defs[i].UntrustedOutput = true
			defs[i].ReadCache = &tools.ReadCachePolicy{Cacheable: true, Domain: "web", DefaultTTL: 45 * time.Second}
		case "write_file", "exec", "code_execute":
			defs[i].InvalidatesCacheDomains = []string{"workspace"}
		}
	}
	defs = append(defs,
		tools.Definition{
			Name:    "kb_read",
			Version: tools.Version,
			Schema:  []byte(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}`),
			ReadCache: &tools.ReadCachePolicy{
				Cacheable:  true,
				Domain:     "kb",
				DefaultTTL: 30 * time.Second,
			},
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				v, err := tools.DecodeObject(raw)
				if err != nil {
					return nil, err
				}
				return json.Marshal(v)
			},
		},
		tools.Definition{
			Name:    "mcp_docs_search",
			Version: tools.Version,
			Server:  "docs",
			Schema:  []byte(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				v, err := tools.DecodeObject(raw)
				if err != nil {
					return nil, err
				}
				return json.Marshal(v)
			},
		},
		tools.Definition{
			Name:          "mcp_docs_write",
			Version:       tools.Version,
			Server:        "docs",
			StateChanging: true,
			Effectful:     true,
			Schema:        []byte(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				v, err := tools.DecodeObject(raw)
				if err != nil {
					return nil, err
				}
				return json.Marshal(v)
			},
		},
		tools.Definition{
			Name:                    "skill_run_script",
			Version:                 tools.Version,
			Effectful:               true,
			ExternalSink:            true,
			UntrustedOutput:         true,
			InvalidatesCacheDomains: []string{"workspace"},
			Schema:                  []byte(`{"type":"object","properties":{"skill_id":{"type":"string"},"script":{"type":"string"}},"required":["skill_id","script"]}`),
			Validator: func(raw json.RawMessage) (json.RawMessage, error) {
				v, err := tools.DecodeObject(raw)
				if err != nil {
					return nil, err
				}
				return json.Marshal(v)
			},
		},
	)
	return defs
}

func newReadCacheBroker(t *testing.T, opts *Options, customDefs ...tools.Definition) *Broker {
	t.Helper()
	defs := customDefs
	if len(defs) == 0 {
		defs = readCacheFixtureDefinitions()
	}
	var cfg Options
	if opts != nil {
		cfg = *opts
	}
	if cfg.HostCapabilities == nil {
		cfg.HostCapabilities = capabilitytest.Host(t)
	}
	if cfg.Policy.Version == "" {
		rules := make(map[string]approval.Rule, len(defs))
		for i := range defs {
			rule := DefaultRule(&defs[i])
			if defs[i].Name == "mcp_docs_search" || defs[i].Name == "mcp_docs_write" {
				rule.RequiresApproval = false
			}
			rules[defs[i].Name] = rule
		}
		cfg.Policy = approval.Policy{Version: "test-read-cache-v1", Rules: rules}
	}
	broker, err := New(&cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := range defs {
		def := cloneDefinition(&defs[i])
		broker.definitions[def.Key()] = &def
	}
	return broker
}

func TestReadCacheConfigValidate(t *testing.T) {
	t.Run("nil and disabled skip bounds", func(t *testing.T) {
		var nilCfg *ReadCacheConfig
		if err := nilCfg.Validate(); err != nil {
			t.Fatalf("nil Validate: %v", err)
		}
		disabled := &ReadCacheConfig{
			Enabled:    false,
			DefaultTTL: configkit.Duration(-5 * time.Second),
			MaxEntries: -10,
		}
		if err := disabled.Validate(); err != nil {
			t.Fatalf("disabled Validate: %v", err)
		}
	})

	t.Run("enabled defaults valid", func(t *testing.T) {
		cfg := &ReadCacheConfig{Enabled: true}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("enabled default Validate: %v", err)
		}
	})

	t.Run("enabled rejects invalid bounds", func(t *testing.T) {
		cases := []struct {
			name string
			cfg  ReadCacheConfig
			want string
		}{
			{
				name: "default ttl below min",
				cfg:  ReadCacheConfig{Enabled: true, DefaultTTL: configkit.Duration(500 * time.Millisecond)},
				want: "default_ttl",
			},
			{
				name: "default ttl above max",
				cfg:  ReadCacheConfig{Enabled: true, DefaultTTL: configkit.Duration(6 * time.Minute), MaxTTL: configkit.Duration(10 * time.Minute)},
				want: "default_ttl",
			},
			{
				name: "max ttl below default",
				cfg:  ReadCacheConfig{Enabled: true, DefaultTTL: configkit.Duration(30 * time.Second), MaxTTL: configkit.Duration(10 * time.Second)},
				want: "max_ttl",
			},
			{
				name: "max entries too small",
				cfg:  ReadCacheConfig{Enabled: true, MaxEntries: 4},
				want: "max_entries",
			},
			{
				name: "max bytes too small",
				cfg:  ReadCacheConfig{Enabled: true, MaxBytes: 1024},
				want: "max_bytes",
			},
			{
				name: "max entry bytes exceeds max bytes",
				cfg:  ReadCacheConfig{Enabled: true, MaxBytes: 64 * 1024, MaxEntryBytes: 128 * 1024},
				want: "max_entry_bytes",
			},
			{
				name: "blank per_tool_ttl key",
				cfg:  ReadCacheConfig{Enabled: true, PerToolTTL: map[string]configkit.Duration{" ": configkit.Duration(5 * time.Second)}},
				want: "per_tool_ttl",
			},
			{
				name: "negative per_tool_ttl",
				cfg:  ReadCacheConfig{Enabled: true, PerToolTTL: map[string]configkit.Duration{"read_file": configkit.Duration(-1 * time.Second)}},
				want: "per_tool_ttl.read_file",
			},
			{
				name: "blank allow_external_tools entry",
				cfg:  ReadCacheConfig{Enabled: true, AllowExternalTools: []string{"  "}},
				want: "allow_external_tools",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				err := tc.cfg.Validate()
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("Validate() = %v, want substring %q", err, tc.want)
				}
			})
		}
	})
}

func TestBrokerReadCacheHitMissAndExecutorClass(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var calls int
	var observations []Observation
	var cacheEvents []string

	broker := newReadCacheBroker(t, &Options{
		Clock:     clock,
		ReadCache: &ReadCacheConfig{Enabled: true},
		Observer: func(_ context.Context, obs Observation) {
			observations = append(observations, obs)
		},
		ObserveReadCache: func(_ context.Context, outcome, domain string) {
			cacheEvents = append(cacheEvents, outcome+":"+domain)
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				calls++
				return ToolResult{Output: json.RawMessage(`{"content":"hello"}`)}, nil
			},
		},
	})

	req1 := brokerRequest("read_file", `{"path":"/tmp/a.txt"}`, "workspace-read")
	res1, err := broker.Execute(context.Background(), req1)
	if err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls after miss = %d, want 1", calls)
	}

	req2 := brokerRequest("read_file", `{"path":"/tmp/a.txt"}`, "workspace-read")
	req2.RequestID = "request-2"
	req2.IdempotencyKey = "idempotency-2"
	res2, err := broker.Execute(context.Background(), req2)
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls after hit = %d, want 1", calls)
	}
	if string(res1.Output) != string(res2.Output) {
		t.Fatalf("cached output = %s, want %s", res2.Output, res1.Output)
	}
	if len(observations) != 2 {
		t.Fatalf("observations = %d, want 2", len(observations))
	}
	if observations[0].Executor != ExecutorDirect {
		t.Fatalf("first Executor = %q, want %q", observations[0].Executor, ExecutorDirect)
	}
	if observations[1].Executor != ExecutorCache {
		t.Fatalf("second Executor = %q, want %q", observations[1].Executor, ExecutorCache)
	}
	if got := strings.Join(cacheEvents, ","); got != "miss:workspace,hit:workspace" {
		t.Fatalf("cacheEvents = %q, want miss:workspace,hit:workspace", got)
	}
}

func TestBrokerReadCacheKeyIsolation(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var calls int
	broker := newReadCacheBroker(t, &Options{
		Clock:     clock,
		ReadCache: &ReadCacheConfig{Enabled: true},
		Adapters: map[string]Adapter{
			"read_file@v1": func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				calls++
				out, _ := json.Marshal(map[string]any{"call": calls, "principal": req.PrincipalID, "agent": req.AgentID})
				return ToolResult{Output: out}, nil
			},
		},
	})

	base := func() *ToolRequest {
		r := brokerRequest("read_file", `{"path":"/tmp/doc.md"}`, "workspace-read")
		r.PrincipalID = "owner-1"
		r.PrincipalClass = principal.ClassOwner
		r.AgentID = "agent-a"
		r.Knowledge = []string{"kb-b", "kb-a"}
		return r
	}

	if _, err := broker.Execute(context.Background(), base()); err != nil {
		t.Fatalf("base: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}

	sameReordered := base()
	sameReordered.Knowledge = []string{"kb-a", "kb-b"}
	if _, err := broker.Execute(context.Background(), sameReordered); err != nil {
		t.Fatalf("sameReordered: %v", err)
	}
	if calls != 1 {
		t.Fatalf("reordered knowledge should hit cache; calls = %d, want 1", calls)
	}

	variants := []struct {
		name   string
		mutate func(*ToolRequest)
	}{
		{name: "different principal", mutate: func(r *ToolRequest) { r.PrincipalID = "guest-2" }},
		{name: "different persona agent", mutate: func(r *ToolRequest) { r.AgentID = "agent-b" }},
		{name: "different knowledge scope", mutate: func(r *ToolRequest) { r.Knowledge = []string{"kb-a"} }},
		{name: "different capabilities", mutate: func(r *ToolRequest) { r.Capabilities = []string{"workspace-read", "public-web"} }},
		{name: "different web_only_relief", mutate: func(r *ToolRequest) { r.WebOnlyRelief = true }},
		{name: "different arguments", mutate: func(r *ToolRequest) { r.Arguments = json.RawMessage(`{"path":"/tmp/other.md"}`) }},
	}

	wantCalls := 1
	for _, tc := range variants {
		t.Run(tc.name, func(t *testing.T) {
			req := base()
			tc.mutate(req)
			if _, err := broker.Execute(context.Background(), req); err != nil {
				t.Fatalf("Execute(%s): %v", tc.name, err)
			}
			wantCalls++
			if calls != wantCalls {
				t.Fatalf("cross-hit detected for %s: calls = %d, want %d", tc.name, calls, wantCalls)
			}
		})
	}

	t.Run("different principal class", func(t *testing.T) {
		var kbCalls int
		kbBroker := newReadCacheBroker(t, &Options{
			Clock:     clock,
			ReadCache: &ReadCacheConfig{Enabled: true},
			Access: &fakeAccess{
				ceilings: map[principal.Class][]string{
					principal.ClassTrusted: {"kb_read"},
				},
			},
			Adapters: map[string]Adapter{
				"kb_read@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
					kbCalls++
					return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
				},
			},
		})
		rOwner := brokerRequest("kb_read", `{"id":"n1"}`)
		rOwner.PrincipalID = "shared-id"
		rOwner.AgentID = "team"
		rOwner.PrincipalClass = principal.ClassOwner
		if _, err := kbBroker.Execute(context.Background(), rOwner); err != nil {
			t.Fatalf("owner kb_read: %v", err)
		}
		rTrusted := brokerRequest("kb_read", `{"id":"n1"}`)
		rTrusted.PrincipalID = "shared-id"
		rTrusted.AgentID = "team"
		rTrusted.PrincipalClass = principal.ClassTrusted
		if _, err := kbBroker.Execute(context.Background(), rTrusted); err != nil {
			t.Fatalf("trusted kb_read: %v", err)
		}
		if kbCalls != 2 {
			t.Fatalf("cross-hit across principal classes: kbCalls = %d, want 2", kbCalls)
		}
	})
}

func TestBrokerReadCacheFailClosedBypasses(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var readCalls, mcpCalls, mcpWriteCalls int

	broker := newReadCacheBroker(t, &Options{
		Clock:   clock,
		Effects: newBrokerEffectExecutor(t),
		ReadCache: &ReadCacheConfig{
			Enabled:            true,
			AllowExternalTools: []string{"mcp_docs_write"},
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				readCalls++
				return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
			},
			"mcp_docs_search@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				mcpCalls++
				return ToolResult{Output: json.RawMessage(`{"hits":1}`)}, nil
			},
			"mcp_docs_write@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				mcpWriteCalls++
				return ToolResult{Output: json.RawMessage(`{"written":true}`)}, nil
			},
		},
	})

	t.Run("blank principal bypasses cache", func(t *testing.T) {
		for range 2 {
			req := brokerRequest("read_file", `{"path":"/tmp/a"}`, "workspace-read")
			req.PrincipalID = ""
			if _, err := broker.Execute(context.Background(), req); err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if readCalls != 2 {
			t.Fatalf("readCalls = %d, want 2", readCalls)
		}
	})

	t.Run("session record bypasses cache", func(t *testing.T) {
		start := readCalls
		for range 2 {
			req := brokerRequest("read_file", `{"path":"/tmp/b"}`, "workspace-read")
			req.SessionRecord = json.RawMessage(`{"kind":"turn","target":"s1"}`)
			if _, err := broker.Execute(context.Background(), req); err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if readCalls-start != 2 {
			t.Fatalf("session record calls = %d, want 2", readCalls-start)
		}
	})

	t.Run("un-allowlisted external tool bypasses cache", func(t *testing.T) {
		for range 2 {
			req := brokerRequest("mcp_docs_search", `{"q":"auth"}`)
			if _, err := broker.Execute(context.Background(), req); err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if mcpCalls != 2 {
			t.Fatalf("mcpCalls = %d, want 2", mcpCalls)
		}
	})

	t.Run("state-changing external tool never caches even when allowlisted", func(t *testing.T) {
		for i := range 2 {
			req := brokerRequest("mcp_docs_write", `{"q":"auth"}`)
			req.IdempotencyKey = "mcp-write-" + string(rune('a'+i))
			req.EventSequence = uint64(i + 1)
			if _, err := broker.Execute(context.Background(), req); err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if mcpWriteCalls != 2 {
			t.Fatalf("mcpWriteCalls = %d, want 2", mcpWriteCalls)
		}
	})

	t.Run("allowlisted read-only external tool caches", func(t *testing.T) {
		var allowCalls int
		extBroker := newReadCacheBroker(t, &Options{
			Clock: clock,
			ReadCache: &ReadCacheConfig{
				Enabled:            true,
				AllowExternalTools: []string{"mcp_docs_search"},
			},
			Adapters: map[string]Adapter{
				"mcp_docs_search@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
					allowCalls++
					return ToolResult{Output: json.RawMessage(`{"hits":2}`)}, nil
				},
			},
		})
		for range 2 {
			req := brokerRequest("mcp_docs_search", `{"q":"auth"}`)
			if _, err := extBroker.Execute(context.Background(), req); err != nil {
				t.Fatalf("Execute: %v", err)
			}
		}
		if allowCalls != 1 {
			t.Fatalf("allowlisted external calls = %d, want 1", allowCalls)
		}
	})
}

func TestBrokerReadCacheZeroTaintLaundering(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var fetchCalls, readCalls int

	defs := readCacheFixtureDefinitions()
	for i := range defs {
		if defs[i].Name == "read_file" {
			defs[i].OutputTaint = func(json.RawMessage) bool { return true }
		}
	}

	broker := newReadCacheBroker(t, &Options{
		Clock:     clock,
		ReadCache: &ReadCacheConfig{Enabled: true},
		Adapters: map[string]Adapter{
			"web_fetch@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				fetchCalls++
				return ToolResult{Output: json.RawMessage(`{"body":"external"}`), Untrusted: true}, nil
			},
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				readCalls++
				return ToolResult{Output: json.RawMessage(`{"content":"tainted"}`), WorkspaceTainted: true}, nil
			},
		},
	}, defs...)

	for i := range 2 {
		req := brokerRequest("web_fetch", `{"url":"https://example.com"}`, "public-web")
		res, err := broker.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("web_fetch[%d]: %v", i, err)
		}
		if !res.Untrusted {
			t.Fatalf("web_fetch[%d].Untrusted = false, want true", i)
		}
	}
	if fetchCalls != 1 {
		t.Fatalf("fetchCalls = %d, want 1", fetchCalls)
	}

	for i := range 2 {
		req := brokerRequest("read_file", `{"path":"/tmp/tainted.txt"}`, "workspace-read")
		res, err := broker.Execute(context.Background(), req)
		if err != nil {
			t.Fatalf("read_file[%d]: %v", i, err)
		}
		if !res.Untrusted || !res.WorkspaceTainted {
			t.Fatalf("read_file[%d] taint = (untrusted=%v, workspace=%v), want (true, true)", i, res.Untrusted, res.WorkspaceTainted)
		}
	}
	if readCalls != 1 {
		t.Fatalf("readCalls = %d, want 1", readCalls)
	}
}

func TestBrokerReadCacheRedactionAndNewlyRegisteredSecret(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	const secretA = "sk-first-secret-value-12345"
	const secretB = "sk-second-secret-value-67890"
	var calls int

	broker := newReadCacheBroker(t, &Options{
		Clock:     clock,
		ReadCache: &ReadCacheConfig{Enabled: true},
		Secrets:   []string{secretA},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				calls++
				return ToolResult{Output: json.RawMessage(`{"a":"` + secretA + `","b":"` + secretB + `"}`)}, nil
			},
		},
	})

	req := brokerRequest("read_file", `{"path":"/tmp/secrets.txt"}`, "workspace-read")
	res1, err := broker.Execute(context.Background(), req)
	if err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	if strings.Contains(string(res1.Output), secretA) {
		t.Fatalf("first output leaked secretA: %s", res1.Output)
	}

	broker.readCache.mu.Lock()
	for _, elem := range broker.readCache.entries {
		entry, ok := elem.Value.(*cachedEntry)
		if !ok {
			broker.readCache.mu.Unlock()
			t.Fatal("unexpected cache element type")
		}
		if strings.Contains(string(entry.output), secretA) {
			broker.readCache.mu.Unlock()
			t.Fatalf("RAM cache entry stored unredacted secretA: %s", entry.output)
		}
	}
	broker.readCache.mu.Unlock()

	broker.RegisterSecret(secretB)

	res2, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/secrets.txt"}`, "workspace-read"))
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if strings.Contains(string(res2.Output), secretB) {
		t.Fatalf("cache hit leaked newly registered secretB: %s", res2.Output)
	}
}

func TestBrokerReadCacheSkipsErrorsTruncatedAndOversized(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var errCalls, truncCalls, bigCalls int

	broker := newReadCacheBroker(t, &Options{
		Clock: clock,
		ReadCache: &ReadCacheConfig{
			Enabled:       true,
			MaxBytes:      64 * 1024,
			MaxEntryBytes: 1024,
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(_ context.Context, req *ToolRequest, _ approval.Constraints) (ToolResult, error) {
				switch {
				case strings.Contains(string(req.Arguments), "err"):
					errCalls++
					return ToolResult{}, errors.New("boom")
				case strings.Contains(string(req.Arguments), "trunc"):
					truncCalls++
					return ToolResult{Output: json.RawMessage(`{"part":"cut"}`), Truncated: true}, nil
				default:
					bigCalls++
					payload := `{"data":"` + strings.Repeat("x", 1500) + `"}`
					return ToolResult{Output: json.RawMessage(payload)}, nil
				}
			},
		},
	})

	for range 2 {
		if _, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/err"}`, "workspace-read")); err == nil {
			t.Fatal("expected error")
		}
	}
	if errCalls != 2 {
		t.Fatalf("errCalls = %d, want 2", errCalls)
	}

	for range 2 {
		res, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/trunc"}`, "workspace-read"))
		if err != nil {
			t.Fatalf("trunc Execute: %v", err)
		}
		if !res.Truncated {
			t.Fatal("expected Truncated=true")
		}
	}
	if truncCalls != 2 {
		t.Fatalf("truncCalls = %d, want 2", truncCalls)
	}

	for range 2 {
		if _, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/big"}`, "workspace-read")); err != nil {
			t.Fatalf("big Execute: %v", err)
		}
	}
	if bigCalls != 2 {
		t.Fatalf("bigCalls = %d, want 2", bigCalls)
	}
}

func TestBrokerReadCacheWriteInvalidation(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var readCalls, kbCalls, mcpCalls int
	writeShouldFail := false

	defs := readCacheFixtureDefinitions()
	rules := make(map[string]approval.Rule, len(defs))
	for i := range defs {
		rule := DefaultRule(&defs[i])
		if defs[i].Name == "write_file" || defs[i].Name == "mcp_docs_search" || defs[i].Name == "mcp_docs_write" || defs[i].Name == "skill_run_script" {
			rule.RequiresApproval = false
		}
		rules[defs[i].Name] = rule
	}

	var invEvents []string
	broker := newReadCacheBroker(t, &Options{
		Clock:   clock,
		Effects: newBrokerEffectExecutor(t),
		Policy:  approval.Policy{Version: "test-invalidation-v1", Rules: rules},
		ObserveReadCache: func(_ context.Context, outcome, domain string) {
			if outcome == "invalidate" {
				invEvents = append(invEvents, domain)
			}
		},
		ReadCache: &ReadCacheConfig{
			Enabled:            true,
			AllowExternalTools: []string{"mcp_docs_search"},
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				readCalls++
				return ToolResult{Output: json.RawMessage(`{"v":1}`)}, nil
			},
			"write_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				if writeShouldFail {
					return ToolResult{}, errors.New("disk full")
				}
				return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
			},
			"kb_read@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				kbCalls++
				return ToolResult{Output: json.RawMessage(`{"note":"keep"}`)}, nil
			},
			"mcp_docs_search@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				mcpCalls++
				return ToolResult{Output: json.RawMessage(`{"hits":1}`)}, nil
			},
			"mcp_docs_write@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
			},
			"skill_run_script@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				return ToolResult{Output: json.RawMessage(`{"exit_code":0}`)}, nil
			},
		},
	})

	reqA := brokerRequest("read_file", `{"path":"/tmp/f"}`, "workspace-read")
	reqA.PrincipalID = "principal-a"
	reqB := brokerRequest("read_file", `{"path":"/tmp/f"}`, "workspace-read")
	reqB.PrincipalID = "principal-b"
	kbReq := brokerRequest("kb_read", `{"id":"note-1"}`)
	kbReq.PrincipalID = "principal-a"

	if _, err := broker.Execute(context.Background(), reqA); err != nil {
		t.Fatalf("read A: %v", err)
	}
	if _, err := broker.Execute(context.Background(), reqB); err != nil {
		t.Fatalf("read B: %v", err)
	}
	if _, err := broker.Execute(context.Background(), kbReq); err != nil {
		t.Fatalf("kb read: %v", err)
	}
	if readCalls != 2 || kbCalls != 1 {
		t.Fatalf("warm calls: read=%d kb=%d", readCalls, kbCalls)
	}

	writeReq := brokerRequest("write_file", `{"path":"/tmp/f","content":"new"}`, "workspace-write")
	writeReq.PrincipalID = "principal-a"
	writeReq.IdempotencyKey = "write-ok-1"
	writeReq.EventSequence = 1
	if _, err := broker.Execute(context.Background(), writeReq); err != nil {
		t.Fatalf("write_file: %v", err)
	}

	if _, err := broker.Execute(context.Background(), reqA); err != nil {
		t.Fatalf("read A post-write: %v", err)
	}
	if _, err := broker.Execute(context.Background(), reqB); err != nil {
		t.Fatalf("read B post-write: %v", err)
	}
	if _, err := broker.Execute(context.Background(), kbReq); err != nil {
		t.Fatalf("kb read post-write: %v", err)
	}
	if readCalls != 4 {
		t.Fatalf("host-shared workspace invalidation failed: readCalls = %d, want 4", readCalls)
	}
	if kbCalls != 1 {
		t.Fatalf("unrelated kb domain was invalidated: kbCalls = %d, want 1", kbCalls)
	}

	writeShouldFail = true
	writeFailReq := brokerRequest("write_file", `{"path":"/tmp/f","content":"new"}`, "workspace-write")
	writeFailReq.PrincipalID = "principal-a"
	writeFailReq.IdempotencyKey = "write-fail-2"
	writeFailReq.EventSequence = 2
	if _, err := broker.Execute(context.Background(), writeFailReq); err == nil {
		t.Fatal("expected write_file error")
	}
	if _, err := broker.Execute(context.Background(), reqA); err != nil {
		t.Fatalf("read A post-failed-write: %v", err)
	}
	if readCalls != 5 {
		t.Fatalf("failed write must still invalidate: readCalls = %d, want 5", readCalls)
	}

	mcpReadA := brokerRequest("mcp_docs_search", `{"q":"x"}`)
	mcpReadA.PrincipalID = "principal-a"
	mcpReadB := brokerRequest("mcp_docs_search", `{"q":"x"}`)
	mcpReadB.PrincipalID = "principal-b"
	if _, err := broker.Execute(context.Background(), mcpReadA); err != nil {
		t.Fatalf("mcpReadA: %v", err)
	}
	if _, err := broker.Execute(context.Background(), mcpReadB); err != nil {
		t.Fatalf("mcpReadB: %v", err)
	}
	if mcpCalls != 2 {
		t.Fatalf("mcpCalls = %d, want 2", mcpCalls)
	}

	mcpWriteA := brokerRequest("mcp_docs_write", `{"q":"x"}`)
	mcpWriteA.PrincipalID = "principal-a"
	mcpWriteA.IdempotencyKey = "mcp-write-3"
	mcpWriteA.EventSequence = 3
	if _, err := broker.Execute(context.Background(), mcpWriteA); err != nil {
		t.Fatalf("mcpWriteA: %v", err)
	}

	if _, err := broker.Execute(context.Background(), mcpReadA); err != nil {
		t.Fatalf("mcpReadA post-write: %v", err)
	}
	if _, err := broker.Execute(context.Background(), mcpReadB); err != nil {
		t.Fatalf("mcpReadB post-write: %v", err)
	}
	if mcpCalls != 3 {
		t.Fatalf("principal-scoped invalidation failed: mcpCalls = %d, want 3", mcpCalls)
	}

	invEvents = nil
	skillReq := brokerRequest("skill_run_script", `{"skill_id":"ops","script":"scripts/run.sh"}`)
	skillReq.PrincipalID = "principal-a"
	skillReq.IdempotencyKey = "skill-script-4"
	skillReq.EventSequence = 4
	if _, err := broker.Execute(context.Background(), skillReq); err != nil {
		t.Fatalf("skill_run_script: %v", err)
	}
	if _, err := broker.Execute(context.Background(), reqA); err != nil {
		t.Fatalf("read A post-skill-script: %v", err)
	}
	if readCalls != 6 {
		t.Fatalf("skill_run_script workspace invalidation failed: readCalls = %d, want 6", readCalls)
	}
	if len(invEvents) != 1 || invEvents[0] != "workspace" {
		t.Fatalf("expected 1 per-entry workspace invalidation observation, got %v", invEvents)
	}

	invEvents = nil
	removed := broker.readCache.InvalidateDomains(context.Background(), "principal-a", "", []string{"workspace", "kb", "web"})
	if removed != 2 {
		t.Fatalf("multi-domain removed = %d, want 2 (1 workspace + 1 kb)", removed)
	}
	if got := strings.Join(invEvents, ","); got != "workspace,kb" {
		t.Fatalf("per-domain invalidation observations = %q, want workspace,kb (zero for uncached web)", got)
	}
}

func TestBrokerReadCacheTTLClampingPerToolAndLRU(t *testing.T) {
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var readCalls, listCalls int

	broker := newReadCacheBroker(t, &Options{
		Clock: clock,
		ReadCache: &ReadCacheConfig{
			Enabled:    true,
			DefaultTTL: configkit.Duration(10 * time.Second),
			MaxTTL:     configkit.Duration(20 * time.Second),
			MaxEntries: 16,
			PerToolTTL: map[string]configkit.Duration{
				"read_file": configkit.Duration(60 * time.Second),
				"list_dir":  0,
			},
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				readCalls++
				return ToolResult{Output: json.RawMessage(`{"ok":true}`)}, nil
			},
			"list_dir@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				listCalls++
				return ToolResult{Output: json.RawMessage(`{"entries":[]}`)}, nil
			},
		},
	})

	for range 2 {
		if _, err := broker.Execute(context.Background(), brokerRequest("list_dir", `{"path":"/tmp"}`, "workspace-read")); err != nil {
			t.Fatalf("list_dir: %v", err)
		}
	}
	if listCalls != 2 {
		t.Fatalf("per_tool_ttl=0s should disable caching: listCalls = %d, want 2", listCalls)
	}

	if _, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/ttl"}`, "workspace-read")); err != nil {
		t.Fatalf("read_file 1: %v", err)
	}
	clock.Advance(19 * time.Second)
	if _, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/ttl"}`, "workspace-read")); err != nil {
		t.Fatalf("read_file 2: %v", err)
	}
	if readCalls != 1 {
		t.Fatalf("expected hit before clamped 20s max_ttl: readCalls = %d, want 1", readCalls)
	}
	clock.Advance(2 * time.Second)
	if _, err := broker.Execute(context.Background(), brokerRequest("read_file", `{"path":"/tmp/ttl"}`, "workspace-read")); err != nil {
		t.Fatalf("read_file 3: %v", err)
	}
	if readCalls != 2 {
		t.Fatalf("expected expiry after clamped 20s max_ttl: readCalls = %d, want 2", readCalls)
	}

	cache, err := NewReadCache(&ReadCacheConfig{
		Enabled:       true,
		MaxEntries:    16,
		MaxBytes:      64 * 1024,
		MaxEntryBytes: 32 * 1024,
	}, clock, nil)
	if err != nil {
		t.Fatalf("NewReadCache: %v", err)
	}
	payload30K := json.RawMessage(`"` + strings.Repeat("a", 30*1024) + `"`)
	exp := clock.Now().Add(30 * time.Second)
	cache.Put("k1", &cachedEntry{output: payload30K, expiresAt: exp, domain: "workspace"})
	cache.Put("k2", &cachedEntry{output: payload30K, expiresAt: exp, domain: "workspace"})
	if _, ok := cache.Lookup(context.Background(), "k1", "workspace"); !ok {
		t.Fatal("expected k1 hit before eviction")
	}
	cache.Put("k3", &cachedEntry{output: payload30K, expiresAt: exp, domain: "workspace"})
	if _, ok := cache.Lookup(context.Background(), "k2", "workspace"); ok {
		t.Fatal("expected LRU k2 evicted when max_bytes exceeded")
	}
	if _, ok := cache.Lookup(context.Background(), "k1", "workspace"); !ok {
		t.Fatal("expected MRU k1 retained")
	}
	if _, ok := cache.Lookup(context.Background(), "k3", "workspace"); !ok {
		t.Fatal("expected newly inserted k3 retained")
	}
}

func TestBrokerReadCacheDurableReplayPriority(t *testing.T) {
	hosted := startHostedRuntime(t)
	clock := durabletest.NewManualClock(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))

	var adapterCalls atomic.Int32
	var mu sync.Mutex
	var execClasses []string
	var cacheLookups []string

	broker := newReadCacheBroker(t, &Options{
		Clock:     clock,
		ReadCache: &ReadCacheConfig{Enabled: true},
		Observer: func(_ context.Context, obs Observation) {
			mu.Lock()
			execClasses = append(execClasses, obs.Executor)
			mu.Unlock()
		},
		ObserveReadCache: func(_ context.Context, outcome, domain string) {
			mu.Lock()
			cacheLookups = append(cacheLookups, outcome+":"+domain)
			mu.Unlock()
		},
		Adapters: map[string]Adapter{
			"read_file@v1": func(context.Context, *ToolRequest, approval.Constraints) (ToolResult, error) {
				adapterCalls.Add(1)
				return ToolResult{Output: json.RawMessage(`{"from":"journal"}`)}, nil
			},
		},
	})

	enteredSecondStep := make(chan struct{})
	var attempt atomic.Int32

	key := hosted.start(t, func(ctx context.Context, inv durable.Invocation) error {
		n := attempt.Add(1)
		turnCtx := inTurn(ctx, inv)
		req := brokerRequest("read_file", `{"path":"/tmp/durable.txt"}`, "workspace-read")
		res, err := broker.Execute(turnCtx, req)
		if err != nil {
			return err
		}
		if string(res.Output) != `{"from":"journal"}` {
			t.Errorf("attempt %d output = %s", n, res.Output)
		}
		if n == 1 {
			close(enteredSecondStep)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	})

	<-enteredSecondStep
	broker.ClearReadCache()
	hosted.restartHost(t)
	hosted.awaitEnded(t, key, 2)

	if got := adapterCalls.Load(); got != 1 {
		t.Fatalf("adapterCalls = %d, want 1", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(execClasses) != 2 {
		t.Fatalf("execClasses = %v, want 2 observations", execClasses)
	}
	if execClasses[0] != ExecutorDirect || execClasses[1] != ExecutorDirect {
		t.Fatalf("durable replay must emit ExecutorDirect, got %v", execClasses)
	}
	if len(cacheLookups) != 1 || cacheLookups[0] != "miss:workspace" {
		t.Fatalf("durable replay must not consult RAM cache, got %v", cacheLookups)
	}
}
