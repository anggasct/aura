//go:build linux

package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/plugin"
	"github.com/anggasct/aura/internal/modules/plugin/connector"
	"github.com/anggasct/aura/internal/modules/workflow"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/toolcall"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
)

const exactForgeConnectorManifest = `api_version: aura.plugin/v1
id: forge
version: 1.0.0
name: Forge
description: Repository operations.
capabilities: []
tools:
  - name: comment
    description: Comment on an issue.
    tier: effect
    display: [repo, number, body]
    exact_display: true
    no_standing_grant: true
  - name: inspect
    description: Inspect an issue.
    tier: read
    exact_display: true
    no_standing_grant: true
  - name: search
    description: Search issues.
    tier: read
egress: [API_HOST]
secrets: []
auth:
  kind: none
backend:
  kind: connector
  command: ./bin/connector
  startup_timeout: 30s
  request_timeout: 30s
`

type exactConnectorSession struct {
	apiURL  string
	invokes *atomic.Int64
}

func (s *exactConnectorSession) Request(_ context.Context, payload []byte) ([]byte, error) {
	var in map[string]any
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	switch in["type"] {
	case "describe":
		return json.Marshal(map[string]any{
			"v":    connector.Version,
			"type": "tools",
			"tools": []map[string]any{
				{
					"name":        "comment",
					"description": "comment",
					"input_schema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"repo":   map[string]any{"type": "string"},
							"number": map[string]any{"type": "integer"},
							"body":   map[string]any{"type": "string"},
						},
						"additionalProperties": false,
					},
				},
				{
					"name":        "inspect",
					"description": "inspect",
					"input_schema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{"type": "string"},
						},
						"additionalProperties": false,
					},
				},
				{
					"name":        "search",
					"description": "search",
					"input_schema": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"query": map[string]any{"type": "string"},
						},
						"additionalProperties": false,
					},
				},
			},
		})
	case "invoke":
		s.invokes.Add(1)
		callID, _ := in["call"].(string)
		method := http.MethodGet
		if in["tool"] == "comment" {
			method = http.MethodPost
		}
		return json.Marshal(map[string]any{
			"v":      connector.Version,
			"type":   "http",
			"call":   callID,
			"method": method,
			"url":    s.apiURL + "/v1/op",
		})
	case "http_result":
		callID, _ := in["call"].(string)
		return json.Marshal(map[string]any{
			"v":      connector.Version,
			"type":   "result",
			"call":   callID,
			"output": map[string]any{"ok": true},
		})
	default:
		return nil, errors.New("unexpected connector message")
	}
}

func (s *exactConnectorSession) Close(context.Context) error { return nil }

type exactConnectorStarter struct {
	apiURL  string
	invokes atomic.Int64
}

func (s *exactConnectorStarter) StartSession(context.Context, *connector.SessionRequest) (connector.Session, error) {
	return &exactConnectorSession{apiURL: s.apiURL, invokes: &s.invokes}, nil
}

func startExactForgeConnector(t *testing.T, cfg *appconfig.Config, db *sql.DB, broker *toolbroker.Broker) (*plugin.Module, *exactConnectorStarter) {
	t.Helper()
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(api.Close)
	host := strings.TrimPrefix(api.URL, "https://")
	manifest := strings.ReplaceAll(exactForgeConnectorManifest, "API_HOST", host)
	service, err := openPluginService(cfg, db, discardRedactor{})
	if err != nil {
		t.Fatalf("openPluginService: %v", err)
	}
	installed, err := service.Install(t.Context(), writeConnectorPluginBundle(t, manifest, []byte("#!/bin/sh\n")))
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if _, err := service.Approve(t.Context(), installed.ID, installed.Digest[:16]); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	dataRoot, err := resolveDataRoot(cfg)
	if err != nil {
		t.Fatalf("resolveDataRoot: %v", err)
	}
	starter := &exactConnectorStarter{apiURL: api.URL}
	mod, err := plugin.New(t.Context(), &plugin.ModuleDeps{
		Config:              cfg.Plugins,
		DB:                  db,
		DataRoot:            dataRoot,
		Redactor:            discardRedactor{},
		Broker:              broker,
		Validator:           mcp.MakeValidator,
		Starter:             starter,
		ConnectorHTTPClient: api.Client(),
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("plugin.New: %v", err)
	}
	t.Cleanup(func() { _ = mod.Close(context.WithoutCancel(t.Context())) })
	return mod, starter
}

func runDurableToolCall(t *testing.T, broker *toolbroker.Broker, req *toolbroker.ToolRequest, replay bool) (firstErr, secondErr error) {
	t.Helper()
	rt := durabletest.NewFake()
	t.Cleanup(rt.Close)
	done := make(chan struct{})
	rt.RegisterHandler("exact_turn", func(ctx context.Context, inv durable.Invocation) error {
		defer close(done)
		scope := durable.NewTurnScope(inv)
		batch := toolcall.NewBatch(1, 1)
		slot := batch.Slot(0)
		defer slot.Close()
		turnCtx := toolcall.With(durable.WithTurnScope(ctx, scope), slot)
		_, firstErr = broker.Execute(turnCtx, req)
		if replay {
			_, secondErr = broker.Execute(turnCtx, req)
		}
		return nil
	})
	if _, err := rt.Start(t.Context(), durable.StartRequest{Handler: "exact_turn", Key: "turn-" + req.RequestID}); err != nil {
		t.Fatalf("Start durable turn: %v", err)
	}
	<-done
	return firstErr, secondErr
}

func TestConnectorExactDisplayRefusesOversizedAndRedactedBodies(t *testing.T) {
	t.Parallel()
	h := newMCPHarness(t, nil)
	var prompts atomic.Int64
	wiring := &toolWiring{
		reachable: func(string) bool { return true },
		decider: func(context.Context, *toolbroker.ApprovalPrompt) (bool, error) {
			prompts.Add(1)
			return true, nil
		},
	}
	_, artifactRoot, _, err := storagePaths(&h.cfg)
	if err != nil {
		t.Fatalf("storagePaths: %v", err)
	}
	executor, err := newTestToolExecutor(&toolExecutorInput{
		result: loadResultWithAll(t, &h.cfg), db: h.db, artifactRoot: artifactRoot,
		logger: slog.New(slog.DiscardHandler), wiring: wiring,
		events: turn.NewEventBus(slog.New(slog.DiscardHandler)),
	})
	if err != nil {
		t.Fatalf("newTestToolExecutor: %v", err)
	}
	broker := executor.Broker()
	_, starter := startExactForgeConnector(t, &h.cfg, h.db, broker)
	broker.RegisterSecret("ghp-live-secret-token")

	longBody := strings.Repeat("x", 1300)
	var seq uint64
	makeReq := func(id, tool, args string, tainted bool) *toolbroker.ToolRequest {
		seq++
		return &toolbroker.ToolRequest{
			RequestID: id, TurnID: "turn-" + id, SessionID: "session-1",
			PrincipalID: principal.OwnerID, PrincipalClass: principal.ClassOwner,
			ToolName: tool, ToolVersion: "v1", Arguments: json.RawMessage(args),
			Trust: approval.TrustOwnerInput, IdempotencyKey: "key-" + id, EventSequence: seq,
			Tainted: tainted,
		}
	}

	oversizedArgs := `{"repo":"org/repo","number":7,"body":"` + longBody + `"}`
	if _, err := broker.Execute(t.Context(), makeReq("direct-big", "plugin_forge_comment", oversizedArgs, false)); !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("direct oversized err = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}

	secretArgs := `{"repo":"org/repo","number":7,"body":"leak ghp-live-secret-token"}`
	if _, err := broker.Execute(t.Context(), makeReq("direct-secret", "plugin_forge_comment", secretArgs, false)); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("direct secret err = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}

	if _, err := broker.Execute(t.Context(), makeReq("tainted-read-big", "plugin_forge_inspect", `{"query":"`+longBody+`"}`, true)); !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("tainted read oversized err = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}
	if _, err := broker.Execute(t.Context(), makeReq("tainted-read-secret", "plugin_forge_inspect", `{"query":"ghp-live-secret-token"}`, true)); !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("tainted read secret err = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}

	firstBig, replayBig := runDurableToolCall(t, broker, makeReq("durable-big", "plugin_forge_comment", oversizedArgs, false), true)
	if !fault.HasCode(firstBig, toolbroker.ResultApprovalDisplayTooLarge) || !fault.HasCode(replayBig, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("durable oversized = %v / %v, want %s", firstBig, replayBig, toolbroker.ResultApprovalDisplayTooLarge)
	}

	firstSecret, replaySecret := runDurableToolCall(t, broker, makeReq("durable-secret", "plugin_forge_comment", secretArgs, false), true)
	if !fault.HasCode(firstSecret, toolbroker.ResultPolicyDenied) || !fault.HasCode(replaySecret, toolbroker.ResultPolicyDenied) {
		t.Fatalf("durable secret = %v / %v, want %s", firstSecret, replaySecret, toolbroker.ResultPolicyDenied)
	}

	if prompts.Load() != 0 || starter.invokes.Load() != 0 || countEffectsIn(t, h.db, "succeeded") != 0 {
		t.Fatalf("refused calls leaked: prompts=%d invokes=%d effects=%d", prompts.Load(), starter.invokes.Load(), countEffectsIn(t, h.db, "succeeded"))
	}
}

type countingStandingPolicy struct {
	ceilings map[principal.Class][]string
	standing bool
	lookups  atomic.Int64
}

func (p *countingStandingPolicy) ToolCeiling(_ string, class principal.Class) ([]string, bool) {
	allowed, ok := p.ceilings[class]
	return allowed, ok
}

func (p *countingStandingPolicy) StandingGrant(context.Context, string, string, string, string) (bool, error) {
	p.lookups.Add(1)
	return p.standing, nil
}

func TestConnectorNoStandingGrantAlwaysPromptsOwner(t *testing.T) {
	t.Parallel()
	h := newMCPHarness(t, nil)
	access := &countingStandingPolicy{
		standing: true,
		ceilings: map[principal.Class][]string{
			principal.ClassTrusted: {"plugin_forge_search", "plugin_forge_inspect", "plugin_forge_comment"},
		},
	}
	var mu sync.Mutex
	var prompts []*toolbroker.ApprovalPrompt
	wiring := &toolWiring{
		access: access,
		decider: func(_ context.Context, prompt *toolbroker.ApprovalPrompt) (bool, error) {
			mu.Lock()
			prompts = append(prompts, prompt)
			mu.Unlock()
			return true, nil
		},
	}
	_, artifactRoot, _, err := storagePaths(&h.cfg)
	if err != nil {
		t.Fatalf("storagePaths: %v", err)
	}
	executor, err := newTestToolExecutor(&toolExecutorInput{
		result: loadResultWithAll(t, &h.cfg), db: h.db, artifactRoot: artifactRoot,
		logger: slog.New(slog.DiscardHandler), wiring: wiring,
		events: turn.NewEventBus(slog.New(slog.DiscardHandler)),
	})
	if err != nil {
		t.Fatalf("newTestToolExecutor: %v", err)
	}
	broker := executor.Broker()
	startExactForgeConnector(t, &h.cfg, h.db, broker)

	findDef := func(name string) tools.Definition {
		t.Helper()
		for _, def := range broker.Definitions() {
			if def.Name == name {
				return def
			}
		}
		t.Fatalf("missing definition %s", name)
		return tools.Definition{}
	}
	searchDef := findDef("plugin_forge_search")
	inspectDef := findDef("plugin_forge_inspect")
	if searchDef.NoStandingGrant || !inspectDef.NoStandingGrant || inspectDef.Effectful {
		t.Fatalf("defs search=%+v inspect=%+v", searchDef, inspectDef)
	}

	var seq uint64
	trustedReq := func(name, args, key string) *toolbroker.ToolRequest {
		seq++
		return &toolbroker.ToolRequest{
			RequestID: "req-" + key, TurnID: "turn-1", SessionID: "session-1",
			PrincipalID: trustedID, PrincipalClass: principal.ClassTrusted,
			ToolName: name, ToolVersion: "v1", Arguments: json.RawMessage(args),
			Trust: approval.TrustOwnerInput, IdempotencyKey: key, EventSequence: seq,
		}
	}
	openAllowed, err := broker.StandingApprovalAllowed(t.Context(), trustedReq("plugin_forge_search", `{"query":"a"}`, "open-1"))
	if err != nil || !openAllowed {
		t.Fatalf("StandingApprovalAllowed(search) = %t, %v; want true", openAllowed, err)
	}
	strictAllowed, err := broker.StandingApprovalAllowed(t.Context(), trustedReq("plugin_forge_inspect", `{"query":"a"}`, "strict-1"))
	if err != nil || strictAllowed {
		t.Fatalf("StandingApprovalAllowed(inspect) = %t, %v; want false", strictAllowed, err)
	}

	if _, err := broker.Execute(t.Context(), trustedReq("plugin_forge_comment", `{"repo":"org/repo","number":7,"body":"hi"}`, "comment-1")); err != nil {
		t.Fatalf("Execute(comment 1): %v", err)
	}
	if _, err := broker.Execute(t.Context(), trustedReq("plugin_forge_comment", `{"repo":"org/repo","number":7,"body":"hi again"}`, "comment-2")); err != nil {
		t.Fatalf("Execute(comment 2): %v", err)
	}

	inspectRule := approval.Rule{
		ToolName:         inspectDef.Name,
		ToolVersion:      inspectDef.Version,
		RequiresApproval: true,
		AllowedTrust:     []approval.TrustLabel{approval.TrustOwnerInput},
	}
	if err := broker.RegisterTool(&inspectDef, func(context.Context, *toolbroker.ToolRequest, approval.Constraints) (toolbroker.ToolResult, error) {
		return toolbroker.ToolResult{Class: toolbroker.ResultOK, Output: json.RawMessage(`{"ok":true}`)}, nil
	}, &inspectRule); err != nil {
		t.Fatalf("RegisterTool(inspect rule): %v", err)
	}
	if _, err := broker.Execute(t.Context(), trustedReq("plugin_forge_inspect", `{"query":"abc"}`, "inspect-1")); err != nil {
		t.Fatalf("Execute(inspect): %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if access.lookups.Load() != 0 || len(prompts) != 3 {
		t.Fatalf("lookups = %d prompts = %d, want 0 and 3", access.lookups.Load(), len(prompts))
	}
	for i, prompt := range prompts {
		if prompt.StandingGrantAllowed {
			t.Fatalf("prompt[%d].StandingGrantAllowed = true, want false", i)
		}
	}
}

func TestDurableWorkflowPluginConnectorExactDisplayAndNoStandingGrant(t *testing.T) {
	t.Parallel()
	var savedCfg appconfig.Config
	owner := &workflowOwnerCards{}
	rig := newSurfaceRig(t, &surfaceRigOptions{
		owner: owner,
		configure: func(cfg *appconfig.Config) {
			withProbePersona(cfg)
			cfg.Agents.Definitions = append(cfg.Agents.Definitions, auraagent.Persona{
				ID:             opsPersona,
				Description:    "d",
				Instructions:   "i",
				Audience:       auraagent.AudienceTrusted,
				Plugins:        []string{"forge"},
				Tools:          []string{"read_file", "write_file"},
				PrincipalTools: []string{"write_file", tools.PluginEntry("forge")},
			})
			savedCfg = *cfg
		},
	})
	_, starter := startExactForgeConnector(t, &savedCfg, rig.db, rig.executor.Broker())
	rig.executor.Broker().RegisterSecret("ghp-workflow-secret-999")

	now := time.Now().UTC()
	if _, err := rig.db.ExecContext(t.Context(),
		`INSERT INTO standing_grant (id, principal_id, agent_id, tool_name, granted_at, expires_at, granted_by) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		"sg-forge-comment", trustedID, opsPersona, "plugin_forge_comment", now.Format(time.RFC3339Nano), now.Add(time.Hour).Format(time.RFC3339Nano), principal.OwnerID,
	); err != nil {
		t.Fatalf("seed standing grant: %v", err)
	}

	fitArgs := json.RawMessage(`{"body":"looks good","number":7,"repo":"org/repo"}`)
	delegatedCall := surfaceCall("wf-forge-ok", trustedOrigin, workflow.ApprovalInstalled)
	if _, err := rig.runner.Invoke(stepContextFor(t, rig.db, delegatedCall), "plugin_forge_comment", fitArgs); err != nil {
		t.Fatalf("delegated fitting Invoke: %v", err)
	}
	cards := owner.asked()
	if len(cards) != 1 {
		t.Fatalf("cards = %d, want 1", len(cards))
	}
	wantText := "repo: org/repo\nnumber: 7\nbody: looks good"
	if cards[0].prompt.Arguments != wantText || cards[0].prompt.StandingGrantAllowed {
		t.Fatalf("card = %+v, want exact ordered text %q and StandingGrantAllowed=false", cards[0].prompt, wantText)
	}
	if starter.invokes.Load() != 1 || countEffectsIn(t, rig.db, "succeeded") != 1 {
		t.Fatalf("invokes=%d succeeded=%d, want 1 and 1", starter.invokes.Load(), countEffectsIn(t, rig.db, "succeeded"))
	}

	longBody := strings.Repeat("b", 1300)
	oversizedArgs := json.RawMessage(`{"repo":"org/repo","number":7,"body":"` + longBody + `"}`)
	delegatedBig := surfaceCall("wf-forge-big", trustedOrigin, workflow.ApprovalInstalled)
	_, err := rig.runner.Invoke(stepContextFor(t, rig.db, delegatedBig), "plugin_forge_comment", oversizedArgs)
	if !fault.HasCode(err, toolbroker.ResultApprovalDisplayTooLarge) {
		t.Fatalf("delegated oversized err = %v, want %s", err, toolbroker.ResultApprovalDisplayTooLarge)
	}

	secretArgs := json.RawMessage(`{"repo":"org/repo","number":7,"body":"token ghp-workflow-secret-999"}`)
	delegatedSecret := surfaceCall("wf-forge-secret", trustedOrigin, workflow.ApprovalInstalled)
	_, err = rig.runner.Invoke(stepContextFor(t, rig.db, delegatedSecret), "plugin_forge_comment", secretArgs)
	if !fault.HasCode(err, toolbroker.ResultPolicyDenied) {
		t.Fatalf("delegated secret err = %v, want %s", err, toolbroker.ResultPolicyDenied)
	}
	if len(owner.asked()) != 1 || starter.invokes.Load() != 1 {
		t.Fatalf("delegated refusals leaked: cards=%d invokes=%d", len(owner.asked()), starter.invokes.Load())
	}

	for name, badArgs := range map[string]json.RawMessage{
		"oversized": oversizedArgs,
		"secret":    secretArgs,
	} {
		t.Run("owner proposal refuses "+name, func(t *testing.T) {
			proposalCall := surfaceCall("wf-prop-"+name, ownerOrigin, workflow.ApprovalProposal)
			rig.seedProposal(t, proposalCall, proposalCall.RunID)
			_, err := rig.runner.Invoke(stepContextFor(t, rig.db, proposalCall), "plugin_forge_comment", badArgs)
			codeIs(t, err, workflow.ErrorCodePlanUnshowable)
		})
	}
	if len(owner.asked()) != 1 || starter.invokes.Load() != 1 {
		t.Fatalf("proposal refusals leaked: cards=%d invokes=%d", len(owner.asked()), starter.invokes.Load())
	}
}
