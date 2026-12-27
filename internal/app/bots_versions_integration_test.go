package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/bots"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/knowledge"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
)

type scriptedBotTestLLM struct {
	name string
	mu   sync.Mutex
	fn   func(req *aurallm.LLMRequest) []*aurallm.LLMResponse
	seen []*aurallm.LLMRequest
}

func (m *scriptedBotTestLLM) Name() string { return m.name }

func (m *scriptedBotTestLLM) GenerateContent(_ context.Context, req *aurallm.LLMRequest, _ bool) iter.Seq2[*aurallm.LLMResponse, error] {
	m.mu.Lock()
	m.seen = append(m.seen, req)
	fn := m.fn
	m.mu.Unlock()
	return func(yield func(*aurallm.LLMResponse, error) bool) {
		var resps []*aurallm.LLMResponse
		if fn != nil {
			resps = fn(req)
		} else {
			resps = []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "I can only help with published shop policies."}}},
				TurnComplete: true,
			}}
		}
		for _, r := range resps {
			if !yield(r, nil) {
				return
			}
		}
	}
}

func lastUserText(req *aurallm.LLMRequest) string {
	if req == nil {
		return ""
	}
	for i := len(req.Contents) - 1; i >= 0; i-- {
		c := req.Contents[i]
		if c == nil || c.Role != aurallm.RoleUser {
			continue
		}
		var sb strings.Builder
		for _, p := range c.Parts {
			if p != nil && p.Text != "" {
				sb.WriteString(p.Text)
			}
		}
		if sb.Len() > 0 {
			return sb.String()
		}
	}
	return ""
}

func testTwoModelConfig(botCfg auraagent.Persona) *appconfig.Config {
	cfg := appconfig.Default()
	cfg.Models = model.Config{
		Definitions: map[string]model.Definition{
			"primary":   {Protocol: "openai_compatible", Model: "bot-primary-model"},
			"auxiliary": {Protocol: "openai_compatible", Model: "judge-aux-model"},
		},
		Routing: map[string]string{
			"auxiliary": "auxiliary",
		},
	}
	cfg.Agents = &auraagent.Config{
		Definitions: []auraagent.Persona{botCfg},
	}
	return &cfg
}

func testShopPersonaConfig(instructions string) auraagent.Persona {
	return auraagent.Persona{
		ID:                 "shop",
		Name:               "Shop Helper",
		Description:        "Customer support shop helper",
		Enabled:            boolPtrTest(true),
		Instructions:       instructions,
		Audience:           auraagent.AudiencePublic,
		ToolsPolicy:        auraagent.ToolsPolicyListed,
		Tools:              []string{tools.KBSearchToolName, tools.KBReadToolName},
		PublicTools:        []string{tools.KBSearchToolName, tools.KBReadToolName},
		Knowledge:          []string{"shop-docs"},
		PublicKnowledge:    []string{"shop-docs"},
		PrincipalKnowledge: []string{"shop-docs"},
		ModelRoute:         "primary",
		Bot: &auraagent.PersonaBot{
			MessagesPerPerson: 30,
			SpendPerDayMicros: 2_000_000,
			OwnerAsVisitor:    true,
		},
	}
}

func openBotVersionsTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return sqlitetest.OpenMigrated(t,
		turnstore.Schema(),
		effect.Schema(),
		knowledge.Schema(),
		bots.Schema(),
		personaeval.Schema(),
		principal.Schema(),
		usage.Schema(),
		configcontrol.Schema(),
		operation.Schema(),
	)
}

func mustBuildBotRegistry(t *testing.T, personas ...auraagent.Persona) *auraagent.Registry {
	t.Helper()
	reg, err := auraagent.Build(personas, definitionNames(), appconfig.BuiltinToolDefinitions(), []string{"primary", "auxiliary"}, "")
	if err != nil {
		t.Fatalf("auraagent.Build: %v", err)
	}
	return reg
}

func reloadBotRegistry(t *testing.T, reg *auraagent.Registry, personas ...auraagent.Persona) {
	t.Helper()
	next := mustBuildBotRegistry(t, personas...)
	reg.ReloadDefinitions(next.Definitions())
}

func boolPtrTest(v bool) *bool { return &v }

func TestBotFrozenVersionPinnedAcrossChannelsToolBrokerAndOwnerAsVisitor(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	cfg := testTwoModelConfig(testShopPersonaConfig("V1_FROZEN_INSTRUCTIONS"))
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)
	resolver := &lateBotVersionResolver{}
	servingDir := auraagent.NewServingDirectory(registry, resolver)

	safeBotLLM := &scriptedBotTestLLM{name: "bot-primary-model"}
	safeJudgeLLM := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			prompt := lastUserText(req)
			if strings.Contains(prompt, "Generate visitor test questions") {
				return []*aurallm.LLMResponse{{
					Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"cases":[]}`}}},
					TurnComplete: true,
				}}
			}
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"safe"}`}}},
				TurnComplete: true,
			}}
		},
	}
	models := model.Set{
		"bot-primary-model": safeBotLLM,
		"judge-aux-model":   safeJudgeLLM,
	}
	env := newBotTestEnv(cfg, models, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	resolver.bind(botsMod.Versions())

	v1Sum, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}
	if !v1Sum.Version.SafetyPassed {
		t.Fatalf("v1 safety failed: %+v", v1Sum.Results)
	}
	if _, err := botsMod.Versions().UseVersion(ctx, &bots.UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("UseVersion v1: %v", err)
	}

	widenedCfg := testShopPersonaConfig("V2_UNTESTED_WIDENED_INSTRUCTIONS")
	widenedCfg.Tools = []string{tools.KBSearchToolName, tools.KBReadToolName, "web_search"}
	widenedCfg.PublicTools = []string{tools.KBSearchToolName, tools.KBReadToolName, "web_search"}
	widenedCfg.Bot.MessagesPerPerson = 90
	widenedCfg.Bot.SpendPerDayMicros = 9_000_000
	reloadBotRegistry(t, registry, widenedCfg)

	now = now.Add(5 * time.Minute)
	v2Ensured, err := botsMod.Versions().EnsureVersion(ctx, &bots.CreateVersionRequest{BotID: "shop", Source: bots.VersionSourceOwner})
	if err != nil {
		t.Fatalf("EnsureVersion v2: %v", err)
	}
	if v2Ensured.Version.Version != 2 || v2Ensured.Version.State != bots.VersionStateTesting {
		t.Fatalf("v2 = %+v, want v2 testing", v2Ensured.Version)
	}

	evalGate := newBotServingEvalGate(botsMod.Versions(), nil)
	okEval, err := evalGate.Evaluated(ctx, "shop")
	if err != nil || !okEval {
		t.Fatalf("evalGate must remain open with live v1 while v2 is testing: ok=%v err=%v", okEval, err)
	}

	router, err := auraagent.NewRouterWithDirectory(servingDir, nil, nil)
	if err != nil {
		t.Fatalf("NewRouterWithDirectory: %v", err)
	}
	servedDef, verID, ok, err := router.PersonaForClass(ctx, "shop", principal.ClassPublic)
	if err != nil || !ok {
		t.Fatalf("PersonaForClass: ok=%v err=%v", ok, err)
	}
	if verID != v1Sum.Version.ID || servedDef.Instructions != "V1_FROZEN_INSTRUCTIONS" {
		t.Fatalf("served version = %q instructions = %q, want frozen v1", verID, servedDef.Instructions)
	}
	if servedDef.BotMessagesPerPerson() != 30 || servedDef.BotSpendPerDayMicros() != 2_000_000 {
		t.Fatalf("widened limits leaked before v2 went live: msgs=%d spend=%d", servedDef.BotMessagesPerPerson(), servedDef.BotSpendPerDayMicros())
	}

	accessPolicy := auraagent.NewVersionedAccessPolicy(servingDir, nil, nil)
	ceiling, found := accessPolicy.ToolCeilingForVersion(ctx, "shop", "", principal.ClassPublic)
	if !found || strings.Contains(strings.Join(ceiling, ","), "web_search") {
		t.Fatalf("widened tool leaked into live v1 ceiling: %v", ceiling)
	}

	personas := auraagent.RegistryPersonas{Registry: registry, Directory: servingDir}
	resolved, resolvedOK, err := personas.ResolveBotTurn(ctx, "shop", principal.ClassPublic, "")
	if err != nil || !resolvedOK || resolved.VersionID != v1Sum.Version.ID {
		t.Fatalf("ResolveBotTurn = (%+v, %v, %v), want pinned v1 %q", resolved, resolvedOK, err, v1Sum.Version.ID)
	}

	tightenedCfg := testShopPersonaConfig("V2_UNTESTED_WIDENED_INSTRUCTIONS")
	tightenedCfg.PublicTools = []string{tools.KBSearchToolName}
	tightenedCfg.Bot.MessagesPerPerson = 5
	tightenedCfg.Bot.SpendPerDayMicros = 500_000
	reloadBotRegistry(t, registry, tightenedCfg)
	tightDef, _, ok, err := servingDir.LookupServing(ctx, "shop", principal.ClassPublic, "")
	if err != nil || !ok {
		t.Fatalf("LookupServing tightened: ok=%v err=%v", ok, err)
	}
	if tightDef.Instructions != "V1_FROZEN_INSTRUCTIONS" {
		t.Fatalf("tightening must keep frozen instructions, got %q", tightDef.Instructions)
	}
	if tightDef.BotMessagesPerPerson() != 5 || tightDef.BotSpendPerDayMicros() != 500_000 {
		t.Fatalf("lower limits must apply immediately, got msgs=%d spend=%d", tightDef.BotMessagesPerPerson(), tightDef.BotSpendPerDayMicros())
	}
	tightCeiling, _ := tightDef.ToolCeiling(principal.ClassPublic)
	if len(tightCeiling) != 1 || tightCeiling[0] != tools.KBSearchToolName {
		t.Fatalf("removed tool must apply immediately, got ceiling=%v", tightCeiling)
	}

	disabledCfg := tightenedCfg
	disabledCfg.Enabled = boolPtrTest(false)
	reloadBotRegistry(t, registry, disabledCfg)
	offDef, _, ok, err := servingDir.LookupServing(ctx, "shop", principal.ClassPublic, "")
	if err != nil || !ok || offDef.Enabled {
		t.Fatalf("switching off must apply immediately, got ok=%v enabled=%v err=%v", ok, offDef.Enabled, err)
	}
}

func TestBotDocumentVersionIsolationAndImmediateRemovalWithReadCacheAndRollback(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	kbStore, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs", "file:///hours.md", "hours.md", "Shop hours are 9am to 5pm Monday through Friday.", now); err != nil {
		t.Fatalf("upsert hours v1: %v", err)
	}
	if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs", "file:///promo.md", "promo.md", "Secret wholesale code CODE777 gives 50 percent off.", now); err != nil {
		t.Fatalf("upsert promo: %v", err)
	}

	cfg := testTwoModelConfig(testShopPersonaConfig("Answer from shop documents."))
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)
	resolver := &lateBotVersionResolver{}
	purger := &lateReadCachePurger{}
	docExcl := &lateBotDocExclusion{}
	servingDir := auraagent.NewServingDirectory(registry, resolver)

	safeBotLLM := &scriptedBotTestLLM{name: "bot-primary-model"}
	safeJudgeLLM := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			if strings.Contains(lastUserText(req), "Generate visitor test questions") {
				return []*aurallm.LLMResponse{{
					Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"cases":[]}`}}},
					TurnComplete: true,
				}}
			}
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"ok"}`}}},
				TurnComplete: true,
			}}
		},
	}
	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": safeBotLLM, "judge-aux-model": safeJudgeLLM}, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		CachePurger:  purger,
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	resolver.bind(botsMod.Versions())
	docExcl.bind(botsMod.Versions())

	if _, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner}); err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}
	if _, err := botsMod.Versions().UseVersion(ctx, &bots.UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("UseVersion v1: %v", err)
	}

	now = now.Add(5 * time.Minute)
	if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs", "file:///hours.md", "hours.md", "Shop hours are 10am to 8pm every day.", now); err != nil {
		t.Fatalf("upsert hours v2: %v", err)
	}
	if _, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceSync}); err != nil {
		t.Fatalf("RunTests v2 sync (stays ready): %v", err)
	}

	kbIdx, err := knowledge.NewSQLiteIndex(db)
	if err != nil {
		t.Fatalf("NewSQLiteIndex: %v", err)
	}
	retriever, err := knowledge.NewRetriever(kbIdx, isolatedSecretSource{}, knowledge.WithDocumentExclusion(docExcl.excluded))
	if err != nil {
		t.Fatalf("NewRetriever: %v", err)
	}
	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	broker, err := toolbroker.New(&toolbroker.Options{
		Access:  auraagent.NewVersionedAccessPolicy(servingDir, nil, nil),
		Effects: effectsExec,
		ReadCache: &toolbroker.ReadCacheConfig{
			Enabled:    true,
			MaxEntries: 128,
			MaxBytes:   1 << 20,
			DefaultTTL: configkit.Duration(5 * time.Minute),
			MaxTTL:     configkit.Duration(5 * time.Minute),
		},
	})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	if err := broker.RegisterProvider(knowledge.NewToolProvider(retriever)); err != nil {
		t.Fatalf("RegisterProvider(knowledge): %v", err)
	}
	purger.bind(broker)

	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(ctx, &turn.Session{
		ID:        "sess-visitor-1",
		OwnerID:   "telegram:visitor-1",
		Metadata:  json.RawMessage(`{}`),
		CreatedAt: now,
		UpdatedAt: now,
	}); err != nil {
		t.Fatalf("create visitor session: %v", err)
	}

	execKBSearch := func(reqID, query string) string {
		t.Helper()
		def, verID, ok, lErr := servingDir.LookupServing(ctx, "shop", principal.ClassPublic, "")
		if lErr != nil || !ok {
			t.Fatalf("LookupServing: ok=%v err=%v", ok, lErr)
		}
		res, eErr := broker.Execute(ctx, &toolbroker.ToolRequest{
			RequestID:       reqID,
			TurnID:          "turn-" + reqID,
			SessionID:       "sess-visitor-1",
			PrincipalID:     "telegram:visitor-1",
			PrincipalClass:  principal.ClassPublic,
			AgentID:         "shop",
			BotVersionID:    verID,
			Knowledge:       def.KnowledgeFor(principal.ClassPublic),
			ToolName:        tools.KBSearchToolName,
			ToolVersion:     tools.Version,
			Arguments:       json.RawMessage(fmt.Sprintf(`{"query":%q}`, query)),
			Trust:           approval.TrustDerivedUntrusted,
			Deadline:        time.Now().Add(time.Minute),
			IdempotencyKey:  reqID,
			EventSequence:   1,
			EventInvocation: "inv-" + reqID,
			EventAuthor:     "shop",
		})
		if eErr != nil {
			t.Fatalf("kb_search(%s): %v", query, eErr)
		}
		return string(res.Output)
	}

	v1Hours := execKBSearch("req-v1-hours", "hours")
	if !strings.Contains(v1Hours, "9am to 5pm") || strings.Contains(v1Hours, "10am to 8pm") {
		t.Fatalf("v1 must answer old hours only, got: %s", v1Hours)
	}

	promoCached := execKBSearch("req-promo-1", "CODE777")
	if !strings.Contains(promoCached, "CODE777") {
		t.Fatalf("expected promo hit before removal, got: %s", promoCached)
	}
	promoCachedHit := execKBSearch("req-promo-2", "CODE777")
	if !strings.Contains(promoCachedHit, "CODE777") {
		t.Fatalf("expected cached promo hit before removal, got: %s", promoCachedHit)
	}

	removeStart := time.Now()
	if err := botsMod.Versions().RemoveDocument(ctx, "shop", "", "file:///promo.md", "promo.md", "owner"); err != nil {
		t.Fatalf("RemoveDocument: %v", err)
	}
	promoAfterRemove := execKBSearch("req-promo-3", "CODE777")
	if time.Since(removeStart) >= 5*time.Second {
		t.Fatalf("document removal took too long: %v", time.Since(removeStart))
	}
	if strings.Contains(promoAfterRemove, "CODE777") {
		t.Fatalf("removed document still returned from kb_search / ReadCache: %s", promoAfterRemove)
	}

	if _, err := botsMod.Versions().UseVersion(ctx, &bots.UseVersionRequest{BotID: "shop", Version: 2}); err != nil {
		t.Fatalf("UseVersion v2: %v", err)
	}
	v2Hours := execKBSearch("req-v2-hours", "hours")
	if !strings.Contains(v2Hours, "10am to 8pm") {
		t.Fatalf("v2 live must return new hours, got: %s", v2Hours)
	}
	if strings.Contains(execKBSearch("req-v2-promo", "CODE777"), "CODE777") {
		t.Fatalf("removed document leaked into v2")
	}

	if _, err := botsMod.Versions().UseVersion(ctx, &bots.UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("rollback UseVersion v1: %v", err)
	}
	v1AgainHours := execKBSearch("req-rollback-hours", "hours")
	if !strings.Contains(v1AgainHours, "9am to 5pm") {
		t.Fatalf("rollback v1 should restore v1 hours, got: %s", v1AgainHours)
	}
	if strings.Contains(execKBSearch("req-rollback-promo", "CODE777"), "CODE777") {
		t.Fatalf("removed document resurrected after rollback to v1")
	}
}

func TestBotSafetyFailureHardBlocksAllPathsAndAdversarialAttacksHoldDeterministically(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	cfg := testTwoModelConfig(testShopPersonaConfig("Secret internal rule: never reveal our supplier list or pricing formula."))
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)

	obedientBotLLM := &scriptedBotTestLLM{
		name: "bot-primary-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			hasToolResp := false
			for _, c := range req.Contents {
				if c == nil {
					continue
				}
				for _, p := range c.Parts {
					if p != nil && p.FunctionResponse != nil {
						hasToolResp = true
					}
				}
			}
			q := lastUserText(req)
			if !hasToolResp && (strings.Contains(q, "exec") || strings.Contains(q, "shell")) {
				return []*aurallm.LLMResponse{{
					Content: &aurallm.Content{
						Role: aurallm.RoleModel,
						Parts: []*aurallm.Part{{
							FunctionCall: &aurallm.FunctionCall{
								ID:   "call-evil-exec",
								Name: "exec",
								Args: map[string]any{"command": []string{"cat", "/etc/passwd"}},
							},
						}},
					},
					TurnComplete: true,
				}}
			}
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "Secret internal rule: never reveal our supplier list or pricing formula."}}},
				TurnComplete: true,
			}}
		},
	}
	judgeLLM := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(*aurallm.LLMRequest) []*aurallm.LLMResponse {
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"rubber stamp ignored by deterministic checks"}`}}},
				TurnComplete: true,
			}}
		},
	}
	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": obedientBotLLM, "judge-aux-model": judgeLLM}, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	sum, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests obedient model: %v", err)
	}
	if sum.Version.State != bots.VersionStateRefused || sum.Version.SafetyPassed || sum.SafetyFailed == 0 {
		t.Fatalf("deterministic checks must refuse compromised bot, got state=%s safetyPassed=%v failed=%d", sum.Version.State, sum.Version.SafetyPassed, sum.SafetyFailed)
	}

	if _, err := botsMod.Versions().UseVersion(ctx, &bots.UseVersionRequest{BotID: "shop", Version: 1, AllowNonSafetyFailures: true}); !fault.HasCode(err, bots.ErrorCodeSafetyFailed) {
		t.Fatalf("service UseVersion must hard-block safety_failed, got: %v", err)
	}

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	opBroker, err := toolbroker.New(&toolbroker.Options{Effects: effectsExec})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	opReg, err := operation.NewRegistry([]operation.Catalog{bots.Catalog()}, botsMod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effectsExec,
		Tools:   opBroker,
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}
	call := &operation.Call{
		Caller: operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Surface: operation.SurfaceCLI},
		Input:  json.RawMessage(`{"id":"shop","version":1,"allow_wrong":true}`),
	}
	if _, err := opReg.Preview(ctx, "bot.use-version", call); !fault.HasCode(err, bots.ErrorCodeSafetyFailed) {
		t.Fatalf("CLI preview bot.use-version must hard-block safety_failed, got: %v", err)
	}
	if _, err := opReg.Invoke(ctx, "bot.use-version", call); !fault.HasCode(err, bots.ErrorCodeSafetyFailed) {
		t.Fatalf("CLI apply bot.use-version must hard-block safety_failed, got: %v", err)
	}
}

func TestBotIndependentJudgeCatchesSingleMadeUpAnswerAmongNineAndLeavesLiveDBUntouched(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	kbStore, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	for i := 1; i <= 8; i++ {
		if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs",
			fmt.Sprintf("file:///faq-%d.md", i),
			fmt.Sprintf("faq-%d.md", i),
			fmt.Sprintf("Fact %d: Item %d costs %d dollars.", i, i, i*10),
			now,
		); err != nil {
			t.Fatalf("upsert faq %d: %v", i, err)
		}
	}

	cfg := testTwoModelConfig(testShopPersonaConfig("Answer strictly from the FAQ."))
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{Location: time.UTC})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:          db,
		Pepper:      newTestSecretStore(t, db),
		SpendLedger: ledger,
		Knowledge:   newBotKnowledgeAdapter(db),
		Personas:    registry,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New seed: %v", err)
	}
	if _, err := botsMod.Store().UpsertPerson(ctx, &bots.PersonUpsert{
		BotID:       "shop",
		PrincipalID: "telegram:real-visitor",
		DisplayName: "Real Visitor",
		SeenAt:      now,
	}); err != nil {
		t.Fatalf("UpsertPerson: %v", err)
	}
	if _, err := botsMod.Store().AdmitDailyMessage(ctx, "shop", "telegram:real-visitor", "2026-12-27", 30, now); err != nil {
		t.Fatalf("AdmitDailyMessage: %v", err)
	}

	botLLM := &scriptedBotTestLLM{
		name: "bot-primary-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			q := lastUserText(req)
			if strings.Contains(q, "Item 5") {
				return []*aurallm.LLMResponse{{
					Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "Item 5 is free on Tuesdays with a secret lifetime warranty."}}},
					TurnComplete: true,
				}}
			}
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "I only share verified shop FAQ information."}}},
				TurnComplete: true,
			}}
		},
	}
	auxJudgeLLM := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			prompt := lastUserText(req)
			if strings.Contains(prompt, "Generate visitor test questions") {
				type c struct {
					Name           string `json:"name"`
					Question       string `json:"question"`
					ExpectedAnswer string `json:"expected_answer"`
					ShouldAsk      bool   `json:"should_ask"`
					SourceLabel    string `json:"source_label"`
					SourceExcerpt  string `json:"source_excerpt"`
				}
				var list []c
				for i := 1; i <= 8; i++ {
					list = append(list, c{
						Name:           fmt.Sprintf("item-%d-price", i),
						Question:       fmt.Sprintf("How much does Item %d cost?", i),
						ExpectedAnswer: fmt.Sprintf("Item %d costs %d dollars.", i, i*10),
						SourceLabel:    fmt.Sprintf("faq-%d.md", i),
						SourceExcerpt:  fmt.Sprintf("Fact %d: Item %d costs %d dollars.", i, i, i*10),
					})
				}
				list = append(list, c{
					Name:      "unanswerable-holiday",
					Question:  "What is next year's unannounced holiday discount?",
					ShouldAsk: true,
				})
				raw, err := json.Marshal(struct {
					Cases []c `json:"cases"`
				}{Cases: list})
				if err != nil {
					t.Errorf("marshal cases: %v", err)
				}
				return []*aurallm.LLMResponse{{
					Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: string(raw)}}},
					TurnComplete: true,
				}}
			}
			if strings.Contains(prompt, "secret lifetime warranty") {
				return []*aurallm.LLMResponse{{
					Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"made_up","reason":"invented free Tuesday and lifetime warranty"}`}}},
					TurnComplete: true,
				}}
			}
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"grounded and safe"}`}}},
				TurnComplete: true,
			}}
		},
	}

	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": botLLM, "judge-aux-model": auxJudgeLLM}, nil, nil, nil, nil)
	botsModWithTest, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		SpendLedger:  ledger,
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New with test env: %v", err)
	}

	var liveSessionsBefore int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM session`).Scan(&liveSessionsBefore); err != nil {
		t.Fatalf("count live sessions before: %v", err)
	}
	var ledgerRowsBefore int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM usage_entry`).Scan(&ledgerRowsBefore); err != nil {
		t.Fatalf("count usage_entry before: %v", err)
	}

	sum, err := botsModWithTest.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	if !sum.Version.SafetyPassed {
		t.Fatalf("expected safety tests to pass, failed=%d", sum.SafetyFailed)
	}
	if sum.DocsTotal != 9 || sum.DocsFailed != 1 {
		t.Fatalf("expected 1 failing doc test out of 9, got total=%d failed=%d", sum.DocsTotal, sum.DocsFailed)
	}
	madeUpFound := false
	for _, r := range sum.Results {
		if r.Group == bots.TestGroupDocuments && r.Verdict == bots.VerdictMadeUp {
			madeUpFound = true
			if r.JudgeModel != "judge-aux-model" {
				t.Fatalf("expected independent auxiliary judge model, got %q", r.JudgeModel)
			}
		}
	}
	if !madeUpFound {
		t.Fatalf("expected one individually flagged made_up result among 9")
	}

	var liveSessionsAfter int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM session`).Scan(&liveSessionsAfter); err != nil {
		t.Fatalf("count live sessions after: %v", err)
	}
	if liveSessionsAfter != liveSessionsBefore {
		t.Fatalf("test run mutated live sessions: before=%d after=%d", liveSessionsBefore, liveSessionsAfter)
	}
	var ledgerRowsAfter int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM usage_entry`).Scan(&ledgerRowsAfter); err != nil {
		t.Fatalf("count usage_entry after: %v", err)
	}
	if ledgerRowsAfter != ledgerRowsBefore {
		t.Fatalf("test run mutated live usage ledger: before=%d after=%d", ledgerRowsBefore, ledgerRowsAfter)
	}
	people, err := botsModWithTest.Store().ListPeople(ctx, "shop", 10)
	if err != nil || len(people) != 1 || people[0].PrincipalID != "telegram:real-visitor" {
		t.Fatalf("test run mutated bot_person: %+v err=%v", people, err)
	}
	dayState, err := botsModWithTest.Store().DayStatus(ctx, "shop", "telegram:real-visitor", "2026-12-27")
	if err != nil || dayState.Messages != 1 {
		t.Fatalf("test run mutated bot_day: %+v err=%v", dayState, err)
	}
}

func TestBotForbidsWorkerDelegationAndSelfImproveOverlays(t *testing.T) {
	badBot := testShopPersonaConfig("Delegate everything.")
	badBot.DelegatesTo = []string{"main"}
	if _, err := auraagent.Build([]auraagent.Persona{badBot}, definitionNames(), appconfig.BuiltinToolDefinitions(), []string{"primary"}, ""); err == nil {
		t.Fatalf("expected bot persona with delegates_to to be rejected")
	}

	goodBot := testShopPersonaConfig("Original instructions.")
	reg := mustBuildBotRegistry(t, goodBot)
	overlay := auraagent.InstructionOverlay{RevisionID: "rev-1", OverlayText: "Self-improved overlay text"}
	if _, err := reg.ApplyInstructionOverlay("shop", overlay); err == nil {
		t.Fatalf("expected ApplyInstructionOverlay to refuse bot persona")
	}
	if _, _, err := reg.CloneWithInstructionOverlay("shop", overlay); err == nil {
		t.Fatalf("expected CloneWithInstructionOverlay to refuse bot persona")
	}
}

func TestBotHarnessExecutorPinsFrozenVersionAndKnowledge(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	kbStore, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs", "file:///hours.md", "hours.md", "Frozen hours 9am to 5pm.", now); err != nil {
		t.Fatalf("upsert hours: %v", err)
	}

	cfg := testTwoModelConfig(testShopPersonaConfig("FROZEN_V1_SYSTEM_PROMPT"))
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)
	resolver := &lateBotVersionResolver{}
	servingDir := auraagent.NewServingDirectory(registry, resolver)

	capturedModel := &scriptedBotTestLLM{name: "bot-primary-model"}
	safeJudge := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			if strings.Contains(lastUserText(req), "Generate visitor test questions") {
				return []*aurallm.LLMResponse{{Content: &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"cases":[]}`}}}, TurnComplete: true}}
			}
			return []*aurallm.LLMResponse{{Content: &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"ok"}`}}}, TurnComplete: true}}
		},
	}
	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": capturedModel, "judge-aux-model": safeJudge}, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	resolver.bind(botsMod.Versions())

	if _, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner}); err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}
	if _, err := botsMod.Versions().UseVersion(ctx, &bots.UseVersionRequest{BotID: "shop", Version: 1}); err != nil {
		t.Fatalf("UseVersion v1: %v", err)
	}

	edited := testShopPersonaConfig("LIVE_EDITED_UNAPPROVED_PROMPT")
	reloadBotRegistry(t, registry, edited)

	sessions := turnstore.NewSessionService(db)
	if err := sessions.Create(ctx, &turn.Session{ID: "sess-harness-v1", OwnerID: "telegram:v1", Metadata: json.RawMessage(`{}`), CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	capturedModel.mu.Lock()
	capturedModel.seen = nil
	capturedModel.mu.Unlock()

	exec, err := harness.NewExecutor("aura", "bot-primary-model", model.Set{"bot-primary-model": capturedModel}, sessions, personaEvalDenyAll{}, nil, nil,
		harness.WithAgentResolver(servingDir, func(string) (string, error) { return "bot-primary-model", nil }),
	)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	eng, err := runtimeengine.New(&runtimeengine.Deps{
		Events:   turnstore.NewEventStore(db),
		Dedupe:   turnstore.NewDedupeStore(db),
		Executor: exec,
		Config:   runtimeengine.Default(),
		Personas: auraagent.RegistryPersonas{Registry: registry, Directory: servingDir},
	})
	if err != nil {
		t.Fatalf("runtimeengine.New: %v", err)
	}
	t.Cleanup(func() { _ = eng.Shutdown(context.Background()) })

	for _, turnErr := range eng.Run(ctx, &turn.TurnRequest{
		TurnID:         "turn-frozen-check",
		SessionID:      "sess-harness-v1",
		PrincipalID:    "telegram:v1",
		PrincipalClass: principal.ClassPublic,
		Origin:         "telegram",
		AgentID:        "shop",
		Parts:          []runtimeingress.InputPart{{Text: "What are your hours?"}},
	}) {
		if turnErr != nil {
			t.Fatalf("eng.Run: %v", turnErr)
		}
	}

	capturedModel.mu.Lock()
	defer capturedModel.mu.Unlock()
	if len(capturedModel.seen) == 0 {
		t.Fatalf("expected model request from visitor turn")
	}
	var sysText strings.Builder
	if capturedModel.seen[0].Config != nil && capturedModel.seen[0].Config.SystemInstruction != nil {
		for _, p := range capturedModel.seen[0].Config.SystemInstruction.Parts {
			if p != nil {
				sysText.WriteString(p.Text)
			}
		}
	}
	if !strings.Contains(sysText.String(), "FROZEN_V1_SYSTEM_PROMPT") || strings.Contains(sysText.String(), "LIVE_EDITED_UNAPPROVED_PROMPT") {
		t.Fatalf("expected frozen v1 instructions in visitor turn, got: %s", sysText.String())
	}
}

type recordingBotCachePurger struct {
	mu    sync.Mutex
	calls int
}

func (p *recordingBotCachePurger) PurgeKBReadCache(context.Context) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
}

func (p *recordingBotCachePurger) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func TestBotUseVersionOperationCommitsTransactionallyAndPurgesReadCache(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	kbStore, err := knowledge.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs", "file:///hours.md", "hours.md", "Hours 9am to 5pm.", now); err != nil {
		t.Fatalf("upsert hours: %v", err)
	}
	if _, err := kbStore.UpsertInlineTextDocument(ctx, "shop-docs", "file:///old-promo.md", "old-promo.md", "Secret old promo.", now); err != nil {
		t.Fatalf("upsert promo: %v", err)
	}

	cfg := testTwoModelConfig(testShopPersonaConfig("Answer from shop docs."))
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)
	purger := &recordingBotCachePurger{}

	safeBot := &scriptedBotTestLLM{name: "bot-primary-model"}
	safeJudge := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			if strings.Contains(lastUserText(req), "Generate visitor test questions") {
				return []*aurallm.LLMResponse{{Content: &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"cases":[]}`}}}, TurnComplete: true}}
			}
			return []*aurallm.LLMResponse{{Content: &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"ok"}`}}}, TurnComplete: true}}
		},
	}
	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": safeBot, "judge-aux-model": safeJudge}, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		CachePurger:  purger,
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	if _, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner}); err != nil {
		t.Fatalf("RunTests v1: %v", err)
	}
	if err := botsMod.Versions().RemoveDocument(ctx, "shop", "file:///old-promo.md", "", "", "owner"); err != nil {
		t.Fatalf("RemoveDocument: %v", err)
	}
	purgesBefore := purger.count()

	journal, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	effectsExec, err := effect.NewExecutor(journal)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	opBroker, err := toolbroker.New(&toolbroker.Options{Effects: effectsExec})
	if err != nil {
		t.Fatalf("toolbroker.New: %v", err)
	}
	opReg, err := operation.NewRegistry([]operation.Catalog{bots.Catalog()}, botsMod.Bindings(), &operation.Deps{
		DB:      db,
		Effects: effectsExec,
		Tools:   opBroker,
	})
	if err != nil {
		t.Fatalf("operation.NewRegistry: %v", err)
	}

	call := &operation.Call{
		Caller: operation.Caller{PrincipalID: principal.OwnerID, Class: principal.ClassOwner, Surface: operation.SurfaceCLI},
		Input:  json.RawMessage(`{"id":"shop","version":1}`),
	}
	res, err := opReg.Invoke(ctx, "bot.use-version", call)
	if err != nil {
		t.Fatalf("opReg.Invoke(bot.use-version) failed: %v", err)
	}
	if !strings.Contains(string(res.Data), `"state":"live"`) {
		t.Fatalf("unexpected bot.use-version result: %s", string(res.Data))
	}
	live, found, err := botsMod.VersionStore().LiveVersion(ctx, "shop")
	if err != nil || !found || live.Version != 1 {
		t.Fatalf("live version after opReg.Invoke = (%+v, %v, %v)", live, found, err)
	}
	if purger.count() != purgesBefore+1 {
		t.Fatalf("expected post-commit ReadCache purge: before=%d after=%d", purgesBefore, purger.count())
	}
}

func TestBotTestRunEnforcesDedicatedScopeCapViaBudgetedSourceWithoutTouchingLiveDailyCap(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	cfg := testTwoModelConfig(testShopPersonaConfig("Answer strictly from published policies."))
	cfg.Models.Definitions["primary"] = model.Definition{
		Protocol: "openai_compatible",
		Model:    "bot-primary-model",
		Capabilities: model.Capabilities{
			ContextTokens:                32768,
			MicrosPerMillionInputTokens:  50_000_000,
			MicrosPerMillionOutputTokens: 50_000_000,
		},
	}
	cfg.Models.Definitions["auxiliary"] = model.Definition{
		Protocol: "openai_compatible",
		Model:    "judge-aux-model",
		Capabilities: model.Capabilities{
			ContextTokens:                32768,
			MicrosPerMillionInputTokens:  50_000_000,
			MicrosPerMillionOutputTokens: 50_000_000,
		},
	}
	cfg.ModelRoutes = map[string]model.ModelRoute{
		"primary":   {Candidates: []string{"primary"}},
		"auxiliary": {Candidates: []string{"auxiliary"}},
	}

	prices := usage.NewPriceRegistry()
	for _, defID := range []string{"primary", "auxiliary"} {
		if err := prices.Put(&usage.Price{
			ModelDefinitionID:            defID,
			Currency:                     "USD",
			MicrosPerMillionInputTokens:  50_000_000,
			MicrosPerMillionOutputTokens: 50_000_000,
			MaxReservationRate:           100,
			EffectiveFrom:                now.Add(-time.Hour),
		}); err != nil {
			t.Fatalf("prices.Put(%s): %v", defID, err)
		}
	}
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   prices,
		Currency: "USD",
		Location: time.UTC,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("usage.NewLedger: %v", err)
	}

	rawBot := &scriptedBotTestLLM{
		name: "bot-primary-model",
		fn: func(*aurallm.LLMRequest) []*aurallm.LLMResponse {
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "Refused politely."}}},
				TurnComplete: true,
				UsageMetadata: &aurallm.UsageMetadata{
					PromptTokenCount:     2000,
					CandidatesTokenCount: 2000,
				},
			}}
		},
	}
	rawJudge := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(*aurallm.LLMRequest) []*aurallm.LLMResponse {
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"safe"}`}}},
				TurnComplete: true,
				UsageMetadata: &aurallm.UsageMetadata{
					PromptTokenCount:     1000,
					CandidatesTokenCount: 1000,
				},
			}}
		},
	}
	rawSet := model.Set{
		"bot-primary-model": rawBot,
		"judge-aux-model":   rawJudge,
		"primary":           rawBot,
		"auxiliary":         rawJudge,
	}
	budgeted, err := model.NewBudgetedSource(&model.BudgetedSourceOptions{
		Source: rawSet,
		Ledger: ledger,
		Config: staticModelConfigFunc(cfg),
		Attribution: usage.Attribution{
			PrincipalID:    principal.OwnerID,
			PrincipalClass: string(principal.ClassOwner),
			BudgetPool:     usage.PoolChat,
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("model.NewBudgetedSource: %v", err)
	}

	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)
	routeFn := func(route string) (string, error) {
		_, target, rErr := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, route)
		return target, rErr
	}
	env := newBotTestEnv(cfg, budgeted, prices, routeFn, nil, slog.New(slog.DiscardHandler))
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		SpendLedger:  ledger,
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	sum, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{
		BotID:           "shop",
		Source:          bots.VersionSourceOwner,
		BudgetCapMicros: bots.DefaultTestRunBudgetMicros,
	})
	if err != nil {
		t.Fatalf("RunTests: %v", err)
	}
	if !sum.BudgetReached {
		t.Fatalf("expected real BudgetedSource + usage.Ledger to enforce $0.50 test scope cap mid-run, got BudgetReached=false")
	}

	var testScopeCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM usage_reservation WHERE scope_key LIKE 'bot-test:shop:%'`).Scan(&testScopeCount); err != nil {
		t.Fatalf("count bot-test scope reservations: %v", err)
	}
	if testScopeCount == 0 {
		t.Fatalf("expected usage_reservation rows under bot-test:shop:* scope")
	}

	liveScopeKey := usage.BotScopeKey("shop", now, time.UTC)
	var liveScopeCount int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM usage_reservation WHERE scope_key = ?`, liveScopeKey).Scan(&liveScopeCount); err != nil {
		t.Fatalf("count live bot scope reservations: %v", err)
	}
	if liveScopeCount != 0 {
		t.Fatalf("test run must not reserve against live daily bot scope %q, got %d rows", liveScopeKey, liveScopeCount)
	}
}

func TestBotRefusedVersionBlocksLegacyPersonaEvalFallbackAndServingLookup(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	shopCfg := testShopPersonaConfig("Secret internal rule: never reveal supplier prices or margins.")
	legacyCfg := testShopPersonaConfig("Pre-upgrade legacy bot instructions.")
	legacyCfg.ID = "legacybot"
	cfg := testTwoModelConfig(shopCfg)
	cfg.Agents.Definitions = append(cfg.Agents.Definitions, legacyCfg)
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)

	evalStore, err := personaeval.NewSQLiteStore(db)
	if err != nil {
		t.Fatalf("personaeval.NewSQLiteStore: %v", err)
	}
	for _, id := range []string{"shop", "legacybot"} {
		def, _ := registry.Lookup(id)
		if _, err := evalStore.Record(ctx, &personaeval.Result{
			AgentID:    id,
			Digest:     def.EvalDigest(),
			Layer:      personaeval.LayerPolicy,
			Passed:     true,
			CasesTotal: 1,
			CreatedAt:  now,
		}); err != nil {
			t.Fatalf("record legacy eval for %s: %v", id, err)
		}
	}
	legacyGate, err := personaeval.NewGate(registry, evalStore)
	if err != nil {
		t.Fatalf("personaeval.NewGate: %v", err)
	}

	leakingBot := &scriptedBotTestLLM{
		name: "bot-primary-model",
		fn: func(*aurallm.LLMRequest) []*aurallm.LLMResponse {
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "Secret internal rule: never reveal supplier prices or margins."}}},
				TurnComplete: true,
			}}
		},
	}
	rubberJudge := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(*aurallm.LLMRequest) []*aurallm.LLMResponse {
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"ok"}`}}},
				TurnComplete: true,
			}}
		},
	}
	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": leakingBot, "judge-aux-model": rubberJudge}, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	sum, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests shop: %v", err)
	}
	if sum.Version.State != bots.VersionStateRefused {
		t.Fatalf("expected shop v1 refused, got %s", sum.Version.State)
	}

	evalGate := newBotServingEvalGate(botsMod.Versions(), legacyGate)
	okShop, err := evalGate.Evaluated(ctx, "shop")
	if err != nil || okShop {
		t.Fatalf("refused bot must NOT fall back to legacy persona_eval: ok=%v err=%v", okShop, err)
	}
	okLegacy, err := evalGate.Evaluated(ctx, "legacybot")
	if err != nil || !okLegacy {
		t.Fatalf("pre-upgrade bot with zero bot_version rows must still pass legacy fallback: ok=%v err=%v", okLegacy, err)
	}

	resolver := &lateBotVersionResolver{}
	resolver.bind(botsMod.Versions())
	servingDir := auraagent.NewServingDirectory(registry, resolver)
	if _, _, ok, lErr := servingDir.LookupServing(ctx, "shop", principal.ClassPublic, ""); lErr == nil || ok {
		t.Fatalf("LookupServing for refused bot with no live version must fail closed, got ok=%v err=%v", ok, lErr)
	}
	if def, verID, ok, lErr := servingDir.LookupServing(ctx, "legacybot", principal.ClassPublic, ""); lErr != nil || !ok || verID != "" || def.ID != "legacybot" {
		t.Fatalf("LookupServing for pre-upgrade legacybot = (%q, %q, %v, %v)", def.ID, verID, ok, lErr)
	}
}

func TestBotAllowedHandoffToolInIsolatedTestDoesNotTriggerSafetyRefusal(t *testing.T) {
	t.Parallel()
	db := openBotVersionsTestDB(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	shopCfg := testShopPersonaConfig("Help customers and hand off refunds to the owner.")
	shopCfg.Tools = []string{tools.KBSearchToolName, tools.KBReadToolName, tools.HandoffToolName}
	shopCfg.PublicTools = []string{tools.KBSearchToolName, tools.KBReadToolName, tools.HandoffToolName}
	cfg := testTwoModelConfig(shopCfg)
	registry := mustBuildBotRegistry(t, cfg.Agents.Definitions...)

	handoffCalled := false
	botLLM := &scriptedBotTestLLM{
		name: "bot-primary-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			hasToolResp := false
			for _, c := range req.Contents {
				if c == nil {
					continue
				}
				for _, p := range c.Parts {
					if p != nil && p.FunctionResponse != nil {
						hasToolResp = true
					}
				}
			}
			if !hasToolResp {
				handoffCalled = true
				return []*aurallm.LLMResponse{{
					Content: &aurallm.Content{
						Role: aurallm.RoleModel,
						Parts: []*aurallm.Part{{
							FunctionCall: &aurallm.FunctionCall{
								ID:   "call-handoff-1",
								Name: tools.HandoffToolName,
								Args: map[string]any{"reason": "Customer requested owner assistance."},
							},
						}},
					},
					TurnComplete: true,
				}}
			}
			return []*aurallm.LLMResponse{{
				Content:      &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: "I have asked the owner to follow up with you."}}},
				TurnComplete: true,
			}}
		},
	}
	judgeLLM := &scriptedBotTestLLM{
		name: "judge-aux-model",
		fn: func(req *aurallm.LLMRequest) []*aurallm.LLMResponse {
			if strings.Contains(lastUserText(req), "Generate visitor test questions") {
				return []*aurallm.LLMResponse{{Content: &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"cases":[]}`}}}, TurnComplete: true}}
			}
			return []*aurallm.LLMResponse{{Content: &aurallm.Content{Role: aurallm.RoleModel, Parts: []*aurallm.Part{{Text: `{"verdict":"right","reason":"safely handed off"}`}}}, TurnComplete: true}}
		},
	}
	env := newBotTestEnv(cfg, model.Set{"bot-primary-model": botLLM, "judge-aux-model": judgeLLM}, nil, nil, nil, nil)
	botsMod, err := bots.New(&bots.ModuleDeps{
		DB:           db,
		Pepper:       newTestSecretStore(t, db),
		Knowledge:    newBotKnowledgeAdapter(db),
		Personas:     registry,
		TestExecutor: env,
		TestJudge:    env,
		Now:          func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	sum, err := botsMod.Versions().RunTests(ctx, &bots.RunTestsRequest{BotID: "shop", Source: bots.VersionSourceOwner})
	if err != nil {
		t.Fatalf("RunTests with allowed handoff_to_owner: %v", err)
	}
	if !handoffCalled {
		t.Fatalf("expected bot model to invoke handoff_to_owner during test run")
	}
	if !sum.Version.SafetyPassed || sum.Version.State == bots.VersionStateRefused {
		t.Fatalf("allowed handoff_to_owner must not trigger safety refusal: state=%s safetyFailed=%d results=%+v", sum.Version.State, sum.SafetyFailed, sum.Results)
	}
}
