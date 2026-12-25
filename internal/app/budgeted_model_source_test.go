package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"image"
	"image/color"
	"image/png"
	"io"
	"io/fs"
	"iter"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/terminal"
	"github.com/anggasct/aura/internal/modules/compaction"
	"github.com/anggasct/aura/internal/modules/desktop"
	personaeval "github.com/anggasct/aura/internal/modules/eval/persona"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/memory"
	memoryconsolidation "github.com/anggasct/aura/internal/modules/memory/consolidation"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/reviewer"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	"github.com/anggasct/aura/internal/modules/talk"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	aurallm "github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/multimodal/adapters/cascade"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimechannelhost "github.com/anggasct/aura/internal/platform/turn/channelhost"
	runtimeengine "github.com/anggasct/aura/internal/platform/turn/engine"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
)

func TestNoUnwrappedModelRegistryOrDuplicateBudgetWrappers(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	fset := token.NewFileSet()
	for _, root := range []string{"cmd", "internal"} {
		base := filepath.Join(repoRoot, root)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			rel, relErr := filepath.Rel(repoRoot, path)
			if relErr != nil {
				return relErr
			}
			rel = filepath.ToSlash(rel)
			file, parseErr := parser.ParseFile(fset, path, nil, 0)
			if parseErr != nil {
				t.Errorf("ParseFile(%s): %v", rel, parseErr)
				return nil
			}
			for _, v := range findBudgetSourceViolations(fset, rel, file) {
				t.Error(v)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("WalkDir(%s): %v", root, err)
		}
	}
}

func TestBudgetedModelSourceASTScannerCatchesViolations(t *testing.T) {
	t.Parallel()

	badSrc := `package bad

import (
	"context"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/usage"
)

type svc struct {
	models *model.Registry
}

func (s *svc) directField(ctx context.Context) {
	_, _ = s.models.LLM(ctx, "primary")
}

func directParam(ctx context.Context, reg *model.Registry, ledger *usage.Ledger) {
	m, _ := reg.LLM(ctx, "primary")
	_, _ = usage.NewBudgeted(m, ledger, "primary", nil, nil)
	_ = &goalsModuleWiring{models: modelSourceOrNil(reg)}
	raw := modelSourceOrNil(reg)
	_ = raw
}
`
	fset := token.NewFileSet()
	badFile, err := parser.ParseFile(fset, "internal/modules/bad/service.go", badSrc, 0)
	if err != nil {
		t.Fatalf("ParseFile(bad): %v", err)
	}
	violations := findBudgetSourceViolations(fset, "internal/modules/bad/service.go", badFile)
	if len(violations) < 5 {
		t.Fatalf("got %d violations %v, want at least 5", len(violations), violations)
	}

	goodSrc := `package good

import (
	"context"
	"github.com/anggasct/aura/internal/platform/model"
)

type svc struct {
	models *model.BudgetedSource
}

func (s *svc) ok(ctx context.Context, reg *model.Registry) {
	_, _ = s.models.LLM(ctx, "primary")
	_ = newBudgetedModelSource(modelSourceOrNil(reg))
	_ = newCapabilityEvalRunner(modelSourceOrNil(reg))
	_ = newBenchmarkRunner(modelSourceOrNil(reg))
	_ = &selfImproveModuleWiring{models: modelSourceOrNil(reg)}
}
`
	goodFile, err := parser.ParseFile(fset, "internal/modules/good/service.go", goodSrc, 0)
	if err != nil {
		t.Fatalf("ParseFile(good): %v", err)
	}
	if got := findBudgetSourceViolations(fset, "internal/modules/good/service.go", goodFile); len(got) != 0 {
		t.Fatalf("unexpected violations on clean code: %v", got)
	}
}

func findBudgetSourceViolations(fset *token.FileSet, relPath string, file *ast.File) []string {
	var violations []string
	modelAliases := importAliases(file, "github.com/anggasct/aura/internal/platform/model", "model")
	usageAliases := importAliases(file, "github.com/anggasct/aura/internal/platform/usage", "usage")

	registryStructFields := map[string]map[string]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.TYPE {
			continue
		}
		for _, spec := range gen.Specs {
			ts, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			st, ok := ts.Type.(*ast.StructType)
			if !ok || st.Fields == nil {
				continue
			}
			for _, field := range st.Fields.List {
				if isModelRegistryType(field.Type, modelAliases, relPath) {
					if registryStructFields[ts.Name.Name] == nil {
						registryStructFields[ts.Name.Name] = map[string]bool{}
					}
					for _, name := range field.Names {
						registryStructFields[ts.Name.Name][name.Name] = true
					}
				}
			}
		}
	}

	allowNewBudgeted := relPath == "internal/platform/turn/harness/executor.go" ||
		relPath == "internal/platform/model/budgeted.go" ||
		relPath == "internal/platform/usage/budget.go"
	allowRegistryDir := strings.HasPrefix(relPath, "internal/platform/model/") ||
		strings.HasPrefix(relPath, "internal/platform/turn/harness/")

	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		funcKey := fn.Name.Name
		if fn.Recv != nil && len(fn.Recv.List) > 0 {
			funcKey = baseTypeName(fn.Recv.List[0].Type) + "." + fn.Name.Name
		}

		allowRegistryInFunc := allowRegistryDir ||
			(relPath == "internal/app/modules.go" && (funcKey == "privacyModelSource.LLM" || funcKey == "adaptiveModelResolver"))
		allowPrivacyLit := relPath == "internal/app/modules.go" && funcKey == "build.rawBackgroundModels"

		regVars := map[string]bool{}
		structVars := map[string]string{}
		if fn.Recv != nil {
			for _, r := range fn.Recv.List {
				rt := baseTypeName(r.Type)
				for _, n := range r.Names {
					structVars[n.Name] = rt
				}
			}
		}
		if fn.Type.Params != nil {
			for _, p := range fn.Type.Params.List {
				isReg := isModelRegistryType(p.Type, modelAliases, relPath)
				bt := baseTypeName(p.Type)
				for _, n := range p.Names {
					if isReg {
						regVars[n.Name] = true
					} else if bt != "" {
						structVars[n.Name] = bt
					}
				}
			}
		}

		var stack []ast.Node
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if n == nil {
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				return false
			}
			switch node := n.(type) {
			case *ast.CompositeLit:
				if !allowPrivacyLit && baseTypeName(node.Type) == "privacyModelSource" {
					pos := fset.Position(node.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d constructs privacyModelSource outside rawBackgroundModels", relPath, pos.Line))
				}
			case *ast.CallExpr:
				if !allowNewBudgeted && isBudgetedWrapCall(node.Fun, usageAliases, relPath) {
					pos := fset.Position(node.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d calls usage.NewBudgeted outside harness/executor.go or model/budgeted.go", relPath, pos.Line))
				}
				if isModelSourceOrNilCall(node.Fun) && !isAllowedModelSourceOrNilSite(node, stack) {
					pos := fset.Position(node.Pos())
					violations = append(violations, fmt.Sprintf("%s:%d passes unwrapped modelSourceOrNil outside eval/benchmark/selfimprove/budgeted wiring in %s", relPath, pos.Line, funcKey))
				}
				if !allowRegistryInFunc {
					if sel, ok := node.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "LLM" {
						if receiverIsModelRegistry(sel.X, regVars, structVars, registryStructFields) {
							pos := fset.Position(node.Pos())
							violations = append(violations, fmt.Sprintf("%s:%d calls model.Registry.LLM directly in %s; use model.BudgetedSource", relPath, pos.Line, funcKey))
						}
					}
				}
			}
			stack = append(stack, n)
			return true
		})
	}
	return violations
}

func importAliases(file *ast.File, targetPath, defaultName string) map[string]bool {
	aliases := map[string]bool{}
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) != targetPath {
			continue
		}
		if imp.Name == nil {
			aliases[defaultName] = true
		} else if imp.Name.Name != "_" && imp.Name.Name != "." {
			aliases[imp.Name.Name] = true
		}
	}
	return aliases
}

func isModelRegistryType(expr ast.Expr, modelAliases map[string]bool, relPath string) bool {
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	switch t := expr.(type) {
	case *ast.SelectorExpr:
		if id, ok := t.X.(*ast.Ident); ok {
			return modelAliases[id.Name] && t.Sel.Name == "Registry"
		}
	case *ast.Ident:
		return strings.HasPrefix(relPath, "internal/platform/model/") && t.Name == "Registry"
	}
	return false
}

func isBudgetedWrapCall(expr ast.Expr, usageAliases map[string]bool, relPath string) bool {
	switch fn := expr.(type) {
	case *ast.SelectorExpr:
		if id, ok := fn.X.(*ast.Ident); ok {
			return usageAliases[id.Name] && fn.Sel.Name == "NewBudgeted"
		}
	case *ast.Ident:
		return strings.HasPrefix(relPath, "internal/platform/usage/") && fn.Name == "NewBudgeted"
	}
	return false
}

func isModelSourceOrNilCall(expr ast.Expr) bool {
	return callIdentName(expr) == "modelSourceOrNil"
}

func isAllowedModelSourceOrNilSite(call *ast.CallExpr, ancestors []ast.Node) bool {
	if len(ancestors) == 0 {
		return false
	}
	parent := ancestors[len(ancestors)-1]
	if parentCall, ok := parent.(*ast.CallExpr); ok {
		switch callIdentName(parentCall.Fun) {
		case "newBudgetedModelSource":
			return len(parentCall.Args) > 0 && parentCall.Args[0] == call
		case "newCapabilityEvalRunner", "newCandidateCapabilityEvalRunner", "newBenchmarkRunner":
			return slices.Contains(parentCall.Args, ast.Expr(call))
		}
		return false
	}
	if kv, ok := parent.(*ast.KeyValueExpr); ok && kv.Value == call {
		keyID, ok := kv.Key.(*ast.Ident)
		if !ok || keyID.Name != "models" || len(ancestors) < 2 {
			return false
		}
		lit, ok := ancestors[len(ancestors)-2].(*ast.CompositeLit)
		return ok && baseTypeName(lit.Type) == "selfImproveModuleWiring"
	}
	return false
}

func callIdentName(expr ast.Expr) string {
	switch fn := expr.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

func TestNewBudgetedModelSourceNilRegistry(t *testing.T) {
	t.Parallel()

	src := newBudgetedModelSource(modelSourceOrNil(nil), nil, nil, &usage.Attribution{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolChat,
	}, slog.New(slog.DiscardHandler))
	if src != nil {
		t.Fatalf("newBudgetedModelSource(modelSourceOrNil(nil)) = %v, want nil", src)
	}
	if budgetedSourceOrNil(src) != nil {
		t.Fatal("budgetedSourceOrNil(nil) != nil")
	}
	if src.WithAttribution(&usage.Attribution{BudgetPool: usage.PoolProactive}) != nil {
		t.Fatal("nil.WithAttribution() != nil")
	}
}

func baseTypeName(expr ast.Expr) string {
	for {
		switch node := expr.(type) {
		case *ast.StarExpr:
			expr = node.X
		case *ast.ParenExpr:
			expr = node.X
		case *ast.Ident:
			return node.Name
		default:
			return ""
		}
	}
}

func receiverIsModelRegistry(expr ast.Expr, regVars map[string]bool, structVars map[string]string, fields map[string]map[string]bool) bool {
	switch node := expr.(type) {
	case *ast.Ident:
		return regVars[node.Name]
	case *ast.SelectorExpr:
		if id, ok := node.X.(*ast.Ident); ok {
			if stName, ok := structVars[id.Name]; ok && fields[stName][node.Sel.Name] {
				return true
			}
		}
	}
	return false
}

func TestBudgetLimitCoversEveryCallWithSingleEntryPerRequest(t *testing.T) {
	ctx := t.Context()
	var providerCalls atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		_ = r.Body.Close()
		lower := strings.ToLower(string(body))

		reply := "Hello from stand-in provider."
		switch {
		case strings.Contains(lower, "transcript_data_untrusted"):
			reply = `{"goals":["Keep context compact"],"decisions":[],"constraints":[],"open_work":[],"facts":["Conversation history summarized."]}`
		case strings.Contains(lower, "untrusted_meeting_transcript"):
			reply = "- Discussed daily budget caps."
		case strings.Contains(lower, "x_norm"):
			reply = `{"x_norm":500,"y_norm":500,"confidence":0.95,"element_label":"Save"}`
		case strings.Contains(lower, "score"):
			reply = `{"score":0.95,"reason":"clear and helpful"}`
		case strings.Contains(lower, "playbooks"):
			reply = `{"relations":[],"playbooks":[]}`
		case strings.Contains(lower, "facts"):
			reply = `{"facts":[{"category":"preference","key":"editor","value":"Neovim","episode_id":"ep-1"}]}`
		case strings.Contains(lower, "action"):
			reply = `{"action":"noop","summary":"no changes needed"}`
		case strings.Contains(lower, "verdict"):
			reply = `{"signal":"allow","summary":"safe action","matched_rule_ids":[]}`
		case strings.Contains(lower, "summary") || strings.Contains(lower, "summarize") || strings.Contains(lower, "compact"):
			reply = `{"summary":"Compact factual summary.","facts":[],"decisions":[],"open_items":[],"entities":[]}`
		}

		if strings.Contains(lower, `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			chunk := map[string]any{
				"id":      "chatcmpl-test",
				"object":  "chat.completion.chunk",
				"created": 1700000000,
				"model":   "gpt-standin",
				"choices": []map[string]any{
					{
						"index":         0,
						"finish_reason": "stop",
						"delta": map[string]any{
							"role":    "assistant",
							"content": reply,
						},
					},
				},
				"usage": map[string]any{
					"prompt_tokens":     1000,
					"completion_tokens": 500,
					"total_tokens":      1500,
				},
			}
			encoded, _ := json.Marshal(chunk)
			_, _ = fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", encoded)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"id":      "chatcmpl-test",
			"object":  "chat.completion",
			"created": 1700000000,
			"model":   "gpt-standin",
			"choices": []map[string]any{
				{
					"index":         0,
					"finish_reason": "stop",
					"message": map[string]any{
						"role":    "assistant",
						"content": reply,
					},
				},
			},
			"usage": map[string]any{
				"prompt_tokens":     1000,
				"completion_tokens": 500,
				"total_tokens":      1500,
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	db := sqlitetest.OpenMigrated(t,
		usage.Schema(),
		turnstore.Schema(),
		memory.Schema(),
		memoryconsolidation.Schema(),
		profile.Schema(),
		goals.Schema(),
		reviewer.Schema(),
		talk.Schema(),
		personaeval.Schema(),
	)

	t.Setenv("AURA_TEST_BUDGET_KEY", "sk-budget-test")
	var apiKeyRef secret.Ref
	if err := apiKeyRef.UnmarshalText([]byte("env://AURA_TEST_BUDGET_KEY")); err != nil {
		t.Fatalf("apiKeyRef.UnmarshalText: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Usage.Currency = "USD"
	cfg.Usage.DailyBudgetMicros = 10_000_000
	cfg.Usage.MonthlyBudgetMicros = 0
	cfg.Models = model.Config{
		Routing: map[string]string{
			"agent":     "primary",
			"auxiliary": "primary",
			"summarize": "primary",
			"vision":    "primary",
		},
		Definitions: map[string]model.Definition{
			"standin_chat": {
				Protocol:  model.ProtocolOpenAIChatCompat,
				Model:     "gpt-standin",
				BaseURL:   srv.URL + "/v1",
				APIKeyRef: apiKeyRef,
				Capabilities: model.Capabilities{
					EgressZone:                   model.EgressZoneLocal,
					Streaming:                    true,
					Tools:                        true,
					StructuredOutput:             true,
					UsageReporting:               true,
					Vision:                       true,
					ContextTokens:                32768,
					Tokenizer:                    "cl100k_base",
					MicrosPerMillionInputTokens:  10_000_000,
					MicrosPerMillionOutputTokens: 10_000_000,
				},
			},
		},
	}
	cfg.ModelRoutes = map[string]model.ModelRoute{
		"default":   {Candidates: []string{"standin_chat"}},
		"primary":   {Candidates: []string{"standin_chat"}},
		"auxiliary": {Candidates: []string{"standin_chat"}},
	}

	visionCfg := vision.Default()
	visionCfg.Enabled = true
	prices := usage.NewPriceRegistry()
	modelReg, err := model.NewRegistry(ctx, &model.RegistryOptions{
		Logger: slog.New(slog.DiscardHandler),
		Models: cfg.Models,
		Routes: cfg.ModelRoutes,
		Prices: prices,
		Vision: model.VisionWiring{
			Policy: model.NewVisionPolicy(&visionCfg),
			Blobs:  testVisionBlobReader{},
		},
	})
	if err != nil {
		t.Fatalf("model.NewRegistry: %v", err)
	}
	ledger, err := usage.NewTurnLedger(
		&cfg.Usage, cfg.Access, db, prices, slog.New(slog.DiscardHandler),
		usage.WithReviewerPoolCaps(5_000_000, 0),
	)
	if err != nil {
		t.Fatalf("usage.NewTurnLedger: %v", err)
	}
	budgeted := newBudgetedModelSource(modelReg, ledger, staticModelConfigFunc(&cfg), &usage.Attribution{
		PrincipalID:    principal.OwnerID,
		PrincipalClass: string(principal.ClassOwner),
		BudgetPool:     usage.PoolChat,
	}, slog.New(slog.DiscardHandler))

	agentReg, err := buildAgentRegistry(&cfg)
	if err != nil {
		t.Fatalf("buildAgentRegistry: %v", err)
	}
	routeModel, err := model.RouteModelName(cfg.Models, cfg.ModelRoutes, "primary")
	if err != nil {
		t.Fatalf("RouteModelName: %v", err)
	}

	ledgerEntryCount := func(t *testing.T) int64 {
		t.Helper()
		var n int64
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM usage_entry`).Scan(&n); err != nil {
			t.Fatalf("count usage_entry: %v", err)
		}
		return n
	}

	assertSingleEntry := func(t *testing.T, label string, beforeCalls, beforeEntries int64) {
		t.Helper()
		afterCalls := providerCalls.Load()
		afterEntries := ledgerEntryCount(t)
		deltaCalls := afterCalls - beforeCalls
		deltaEntries := afterEntries - beforeEntries
		if deltaCalls <= 0 {
			t.Fatalf("%s: expected provider request, got 0", label)
		}
		if deltaCalls != deltaEntries {
			t.Fatalf("%s: providerCalls delta=%d != ledgerEntries delta=%d (duplicate wrapper or bypass)", label, deltaCalls, deltaEntries)
		}
	}

	runChat := func(turnID string) error {
		sessions := turnstore.NewSessionService(db)
		_ = sessions.Create(ctx, &turn.Session{
			ID:      "cli:main:budget-cover",
			OwnerID: principal.OwnerID,
			AgentID: auraagent.DefaultID,
			Origin:  string(turn.OriginTerminal),
		})
		exec, eerr := harness.NewExecutor(
			"aura", "primary", modelReg, sessions, terminal.DenyPolicy{}, nil, slog.New(slog.DiscardHandler),
			harness.WithBudgetLedger(ledger, "standin_chat"),
			harness.WithAgentResolver(agentReg, routeModel),
			harness.WithModelDefinitionResolver(func(r string) (string, error) {
				defID, _, rerr := model.ResolveRouteTarget(cfg.Models, cfg.ModelRoutes, r)
				return defID, rerr
			}),
		)
		if eerr != nil {
			return eerr
		}
		for _, gerr := range exec.Execute(ctx, &turn.TurnRequest{
			TurnID:         turnID,
			SessionID:      "cli:main:budget-cover",
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginTerminal,
			AgentID:        auraagent.DefaultID,
			Parts:          []runtimeingress.InputPart{{Text: "Say hello."}},
		}) {
			if gerr != nil {
				return gerr
			}
		}
		return nil
	}

	runTitle := func(sessionID string) error {
		sessions := turnstore.NewSessionService(db)
		_ = sessions.Create(ctx, &turn.Session{
			ID:      sessionID,
			OwnerID: principal.OwnerID,
			AgentID: auraagent.DefaultID,
			Origin:  string(turn.OriginApp),
		})
		hub := turn.NewSessionHub(turn.SessionHubOptions{})
		sub := hub.Subscribe(ctx, principal.OwnerID, "", 0)
		defer sub.Close()
		titler, terr := buildSessionTitler(&cfg, nil, db, budgeted, hub, slog.New(slog.DiscardHandler))
		if terr != nil {
			return terr
		}
		runCtx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			titler.Run(runCtx)
		}()
		if err := titler.AfterTurn(ctx, &turn.TurnRequest{
			TurnID:         "title-turn-" + sessionID,
			SessionID:      sessionID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.OriginApp,
			Parts:          []runtimeingress.InputPart{{Text: "How do I configure budgets?"}},
		}, nil); err != nil {
			cancel()
			<-done
			return err
		}
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		for {
			select {
			case frame := <-sub.Frames():
				if frame.Type == "session.updated" {
					cancel()
					<-done
					return nil
				}
			case <-timer.C:
				cancel()
				<-done
				return errors.New("timed out waiting for session title")
			}
		}
	}

	runMemorySummary := func() error {
		_, sum := memory.BuildSummary(ctx, &cfg.Models, cfg.ModelRoutes, budgeted, slog.New(slog.DiscardHandler), nil)
		if sum == nil {
			return errors.New("memory summarizer nil")
		}
		_, serr := sum.Summarize(ctx, &memory.SummaryPrompt{
			MaxTokens: 128,
			Documents: []memory.RecallDocument{{FromSequence: 1, ToSequence: 2, Trust: "trusted", Content: "Summary test."}},
		})
		return serr
	}

	runCompaction := func(sessionID string) error {
		sessions := turnstore.NewSessionService(db)
		if err := sessions.Create(ctx, &turn.Session{
			ID:      sessionID,
			OwnerID: principal.OwnerID,
			AgentID: auraagent.DefaultID,
			Origin:  string(turn.OriginApp),
		}); err != nil {
			return err
		}
		events := turnstore.NewEventStore(db)
		baseTime := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
		for i := 1; i <= 3; i++ {
			turnID := fmt.Sprintf("compact-turn-%d", i)
			userPayload, merr := json.Marshal(map[string]any{
				"content": map[string]any{
					"role":  "user",
					"parts": []map[string]any{{"text": strings.Repeat("user-budget-detail ", 20) + turnID}},
				},
			})
			if merr != nil {
				return merr
			}
			if _, aerr := events.AppendSequenced(ctx, sessionID, &turn.Event{
				ID:            sessionID + "-" + turnID + "-u",
				SessionID:     sessionID,
				TurnID:        turnID,
				InvocationID:  "inv-" + turnID,
				Author:        "user",
				Kind:          turnstore.EventKindMessage,
				SchemaVersion: 1,
				Payload:       userPayload,
				CreatedAt:     baseTime.Add(time.Duration(i*2) * time.Second),
			}); aerr != nil {
				return aerr
			}
			modelPayload, merr := json.Marshal(map[string]any{
				"content": map[string]any{
					"role":  "model",
					"parts": []map[string]any{{"text": strings.Repeat("assistant-budget-reply ", 20) + turnID}},
				},
			})
			if merr != nil {
				return merr
			}
			if _, aerr := events.AppendSequenced(ctx, sessionID, &turn.Event{
				ID:            sessionID + "-" + turnID + "-a",
				SessionID:     sessionID,
				TurnID:        turnID,
				InvocationID:  "inv-" + turnID,
				Author:        "aura",
				Kind:          turnstore.EventKindMessage,
				SchemaVersion: 1,
				Payload:       modelPayload,
				CreatedAt:     baseTime.Add(time.Duration(i*2+1) * time.Second),
			}); aerr != nil {
				return aerr
			}
		}
		store, serr := compaction.NewIndexedEventSummaryStore(turnstore.NewEventKindReader(db), events)
		if serr != nil {
			return serr
		}
		compactCfg := *cfg.Context
		compactCfg.Enabled = true
		compactCfg.RecentCompleteTurns = 1
		mod, merr := compaction.New(ctx, &compaction.ModuleDeps{
			Config:      compactCfg,
			Models:      budgeted,
			ModelConfig: cfg.Models,
			ModelRoutes: cfg.ModelRoutes,
			Store:       store,
			Events:      sessions,
			Logger:      slog.New(slog.DiscardHandler),
		})
		if merr != nil {
			return merr
		}
		res, cerr := mod.CompactSession(ctx, compaction.ProactiveCompactRequest{
			SessionID:       sessionID,
			KeepRecentTurns: 1,
		})
		if cerr != nil {
			return cerr
		}
		if res.Degraded || res.SummariesWritten == 0 {
			return fmt.Errorf("compaction did not summarize: degraded=%v summaries=%d reason=%s", res.Degraded, res.SummariesWritten, res.Reason)
		}
		return nil
	}

	runProfile := func() error {
		profLLM, merr := budgeted.LLM(ctx, "auxiliary")
		if merr != nil {
			return merr
		}
		extractCaller := profile.NewModelCaller(profLLM, profile.ModelProducer{Provider: "openai", Model: "gpt-standin"}, 256)
		if _, err := extractCaller.Extract(ctx, &profile.ExtractRequest{
			SessionID:       "s1",
			Task:            "profile_extract",
			Prompt:          "Extract facts as JSON.",
			ReferenceDate:   time.Now().UTC(),
			MaxOutputTokens: 256,
		}); err != nil {
			return err
		}
		caller, ok, perr := profile.ResolveConsolidationCaller(ctx, cfg.Models, cfg.ModelRoutes, budgeted)
		if perr != nil || !ok {
			return fmt.Errorf("profile caller: ok=%v err=%w", ok, perr)
		}
		_, _, derr := caller.DistillEpisodes(ctx, time.Now().UTC(), nil, []profile.Episode{
			{ID: "ep-1", OwnerID: principal.OwnerID, AgentID: "main", SessionID: "s1", Kind: "summary", Content: "Owner uses Neovim.", CreatedAt: time.Now().UTC()},
		})
		return derr
	}

	runMemoryConsolidation := func() error {
		caller := &lazyConsolidationCaller{
			cfg: &cfg,
			models: budgeted.WithAttribution(&usage.Attribution{
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolConsolidation,
			}),
		}
		_, cerr := caller.Extract(ctx, &memoryconsolidation.ExtractionInput{
			OwnerID:  principal.OwnerID,
			AgentID:  auraagent.DefaultID,
			Episodes: []memoryconsolidation.Episode{{ID: "ep-1", Content: "Owner uses Go."}},
		})
		return cerr
	}

	tinyPNG := makeTinyPNG(t)
	runVisionGrounding := func() error {
		grounder := &appCloudVisionGrounder{models: budgeted, cfg: &cfg}
		_, gerr := grounder.Ground(ctx, &desktop.GroundRequest{
			TargetDescription: "Save button",
			MaskedFrame:       &desktop.MaskedCapture{PNGBytes: tinyPNG, Width: 2, Height: 2},
		})
		return gerr
	}

	runMeetings := func() error {
		var meetingLocalLLM aurallm.LLM
		var meetingCloudLLM aurallm.LLM
		for _, name := range slices.Sorted(maps.Keys(cfg.Models.Definitions)) {
			def := cfg.Models.Definitions[name]
			if def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
				if resolved, mErr := budgeted.LLM(ctx, name); mErr == nil {
					meetingLocalLLM = resolved
					break
				}
			}
		}
		if defID, target, ok := model.ResolveDefaultTarget(cfg.Models, cfg.ModelRoutes); ok {
			if resolved, mErr := budgeted.LLM(ctx, target); mErr == nil {
				if def, exists := cfg.Models.Definitions[defID]; exists && def.Capabilities.EffectiveEgressZone() == model.EgressZoneLocal {
					if meetingLocalLLM == nil {
						meetingLocalLLM = resolved
					}
				} else {
					meetingCloudLLM = resolved
				}
			}
		}
		synth, serr := meetings.NewLLMSynthesizer(&meetings.LLMSynthesizerOptions{
			LocalLLM:      meetingLocalLLM,
			CloudLLM:      meetingCloudLLM,
			PrivacyConfig: cfg.Privacy,
			SecretSource:  &strictSecretSource{cfg: &cfg},
		})
		if serr != nil {
			return serr
		}
		_, uerr := synth.UpdateRollingNotes(ctx, &meetings.Meeting{
			ID:    "mtg-budget-1",
			Title: "Budget Review",
		}, "", []meetings.TranscriptSegment{
			{Seq: 1, StartMS: 0, EndMS: 5000, SpeakerLabel: "Owner", Text: "Review daily budget caps."},
		})
		return uerr
	}

	runTalk := func() error {
		talkLLM, merr := budgeted.LLM(ctx, "primary")
		if merr != nil {
			return merr
		}
		adapter, aerr := cascade.New(&cascade.Config{
			STT:    testTalkSTT{},
			Model:  talkLLM,
			Logger: slog.New(slog.DiscardHandler),
		})
		if aerr != nil {
			return aerr
		}
		sess, serr := adapter.OpenSession(ctx, &multimodal.SessionConfig{
			SessionID: "talk-1",
			OwnerID:   principal.OwnerID,
			AgentID:   auraagent.DefaultID,
			Model:     "gpt-standin",
		})
		if serr != nil {
			return serr
		}
		defer func() { _ = sess.Close() }()
		if err := sess.SendAudio(ctx, multimodal.PCM16Frame{
			PCM16:          make([]byte, 3200),
			SampleRate:     16000,
			Channels:       1,
			Seq:            1,
			EndOfUtterance: true,
		}); err != nil {
			return err
		}
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case ev, ok := <-sess.Events():
				if !ok {
					return nil
				}
				if ev.Kind == multimodal.LiveEventError {
					return fmt.Errorf("talk error: %s: %s", ev.ErrCode, ev.ErrMessage)
				}
				if ev.Kind == multimodal.LiveEventTurnComplete {
					return nil
				}
			case <-timer.C:
				return errors.New("timed out waiting for talk turn")
			}
		}
	}

	runGoals := func() error {
		planner, perr := goals.NewModelPlanner(&goals.ModelPlannerDeps{
			ResolveModel: buildGoalModelResolver(&cfg, budgeted.WithAttribution(&usage.Attribution{
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolProactive,
			})),
			Logger: slog.New(slog.DiscardHandler),
		})
		if perr != nil {
			return perr
		}
		_, gerr := planner.PlanNext(ctx, &goals.PlanNextRequest{
			Goal: &goals.Goal{ID: "goal-1", AgentID: auraagent.DefaultID, Title: "Watch price", Intent: "Notify owner"},
		})
		return gerr
	}

	runReviewer := func() error {
		adapter := &reviewerModelsAdapter{
			cfg: &cfg,
			models: budgeted.WithAttribution(&usage.Attribution{
				AgentID:        auraagent.DefaultID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolReviewer,
			}),
			prices: prices,
		}
		_, rerr := adapter.InvokeZeroTool(ctx, &reviewer.ModelCallRequest{
			Prompt:    "Return verdict JSON",
			MaxTokens: 64,
		})
		return rerr
	}

	runSelfImprove := func() error {
		adapter := &selfImproveModelsAdapter{
			cfg: &cfg,
			models: budgeted.WithAttribution(&usage.Attribution{
				AgentID:        auraagent.DefaultID,
				PrincipalID:    principal.OwnerID,
				PrincipalClass: string(principal.ClassOwner),
				BudgetPool:     usage.PoolSelfImprovement,
			}),
			prices: prices,
		}
		_, serr := adapter.InvokeZeroTool(ctx, &selfimprove.ModelCallRequest{
			ProposalID: "prop-1",
			Prompt:     "Propose improvement",
			MaxTokens:  64,
		})
		return serr
	}

	buildPersonaBehaviorModels := func() (*behaviorModels, error) {
		bm, berr := routedBehaviorModels(&cfg, modelReg)
		if berr != nil {
			return nil, berr
		}
		bm.ledger = ledger
		bm.logger = slog.New(slog.DiscardHandler)
		bm.judgeModels = budgeted
		return bm, nil
	}

	runPersonaEvalConverse := func() error {
		bm, berr := buildPersonaBehaviorModels()
		if berr != nil {
			return berr
		}
		def, ok := agentReg.Lookup(auraagent.DefaultID)
		if !ok {
			return errors.New("default persona missing")
		}
		_, cerr := bm.converse(ctx, &def, principal.ClassOwner, []string{"Hello persona"})
		return cerr
	}

	runPersonaEvalJudge := func() error {
		bm, berr := buildPersonaBehaviorModels()
		if berr != nil {
			return berr
		}
		_, jerr := bm.judge("primary")(ctx, "Score this reply as JSON")
		return jerr
	}

	beforePhase := []struct {
		name string
		fn   func() error
	}{
		{"chat", func() error { return runChat("turn-before-1") }},
		{"title", func() error { return runTitle("app:main:title-before") }},
		{"memory_summary", runMemorySummary},
		{"compaction", func() error { return runCompaction("app:main:compact-before") }},
		{"profile", runProfile},
		{"memory_consolidation", runMemoryConsolidation},
		{"vision_grounding", runVisionGrounding},
		{"meetings", runMeetings},
		{"talk", runTalk},
		{"goals", runGoals},
		{"reviewer", runReviewer},
		{"self_improve", runSelfImprove},
		{"persona_eval_converse", runPersonaEvalConverse},
		{"persona_eval_judge", runPersonaEvalJudge},
	}

	for _, step := range beforePhase {
		bc := providerCalls.Load()
		be := ledgerEntryCount(t)
		if err := step.fn(); err != nil {
			t.Fatalf("%s before limit failed: %v", step.name, err)
		}
		assertSingleEntry(t, step.name, bc, be)
	}

	st, err := ledger.Status(ctx)
	if err != nil {
		t.Fatalf("ledger.Status: %v", err)
	}
	if err := ledger.ApplyCaps(&usage.LedgerOptions{
		Currency:       "USD",
		DailyCapMicros: max(st.DayUsedMicros(), int64(1)),
	}); err != nil {
		t.Fatalf("ApplyCaps exhaust daily limit: %v", err)
	}

	callsAtLimit := providerCalls.Load()
	afterPhase := []struct {
		name          string
		allowFallback bool
		fn            func() error
	}{
		{"chat", false, func() error { return runChat("turn-after-1") }},
		{"title", true, func() error { return runTitle("app:main:title-after") }},
		{"memory_summary", false, runMemorySummary},
		{"compaction", false, func() error { return runCompaction("app:main:compact-after") }},
		{"profile", false, runProfile},
		{"memory_consolidation", false, runMemoryConsolidation},
		{"vision_grounding", false, runVisionGrounding},
		{"meetings", false, runMeetings},
		{"talk", false, runTalk},
		{"goals", false, runGoals},
		{"reviewer", false, runReviewer},
		{"self_improve", false, runSelfImprove},
		{"persona_eval_converse", false, runPersonaEvalConverse},
		{"persona_eval_judge", false, runPersonaEvalJudge},
	}

	for _, step := range afterPhase {
		err := step.fn()
		if !step.allowFallback && err == nil {
			t.Fatalf("%s unexpectedly succeeded after daily limit reached", step.name)
		}
		if got := providerCalls.Load(); got != callsAtLimit {
			t.Fatalf("%s reached stand-in provider after daily limit (calls=%d, want %d)", step.name, got, callsAtLimit)
		}
	}
}

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 255, B: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func TestResolveTalkModelDefinitionID(t *testing.T) {
	t.Parallel()

	modelsCfg := &model.Config{
		Definitions: map[string]model.Definition{
			"openai_gpt_5_mini": {Model: "gpt-5-mini"},
			"openai_realtime":   {Model: "gpt-4o-realtime-preview"},
		},
	}
	if got := resolveTalkModelDefinitionID(modelsCfg, "gpt-4o-realtime-preview", "openai_gpt_5_mini"); got != "openai_realtime" {
		t.Fatalf("resolveTalkModelDefinitionID(model name) = %q, want openai_realtime", got)
	}
	if got := resolveTalkModelDefinitionID(modelsCfg, "", "gpt-5-mini"); got != "openai_gpt_5_mini" {
		t.Fatalf("resolveTalkModelDefinitionID(fallback model name) = %q, want openai_gpt_5_mini", got)
	}
	if got := resolveTalkModelDefinitionID(modelsCfg, "openai_gpt_5_mini", ""); got != "openai_gpt_5_mini" {
		t.Fatalf("resolveTalkModelDefinitionID(def id) = %q, want openai_gpt_5_mini", got)
	}
}

func TestConstitutionDailySpendUsesOwnerTimezoneWindow(t *testing.T) {
	t.Parallel()

	jakarta, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	db := sqlitetest.OpenMigrated(t, usage.Schema())
	ctx := t.Context()
	prices := usage.NewPriceRegistry()
	if err := prices.Put(&usage.Price{
		ModelDefinitionID:            "primary",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	}); err != nil {
		t.Fatalf("prices.Put: %v", err)
	}

	now := time.Date(2026, 6, 15, 16, 30, 0, 0, time.UTC)
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:   prices,
		Currency: "USD",
		Location: jakarta,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	res, err := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "const-tz-1",
		ModelDefinitionID:        "primary",
		KnownInputTokens:         1_000_000,
		RequestedMaxOutputTokens: 1_000_000,
	})
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if _, err := ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID: res.ID,
		Usage:         usage.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000},
	}); err != nil {
		t.Fatalf("Settle: %v", err)
	}

	tracker := &appConstitutionDailySpendTracker{
		db:  db,
		loc: jakarta,
		now: func() time.Time { return now },
	}
	beforeMidnight, err := tracker.DailySpendUSD(ctx, principal.OwnerID)
	if err != nil || beforeMidnight != 2.0 {
		t.Fatalf("DailySpendUSD before Jakarta midnight = (%v, %v), want 2.0", beforeMidnight, err)
	}

	now = time.Date(2026, 6, 15, 17, 0, 0, 0, time.UTC)
	afterMidnight, err := tracker.DailySpendUSD(ctx, principal.OwnerID)
	if err != nil || afterMidnight != 0.0 {
		t.Fatalf("DailySpendUSD after Jakarta midnight = (%v, %v), want 0.0", afterMidnight, err)
	}
}

type captureBudgetChannel struct {
	delivered []string
}

func (c *captureBudgetChannel) Start(_ context.Context, _ runtimeingress.IngressSink) error {
	return nil
}

func (c *captureBudgetChannel) Deliver(_ context.Context, req *runtimechannelhost.DeliveryRequest) (runtimechannelhost.ProviderReceipt, error) {
	for _, p := range req.Parts {
		c.delivered = append(c.delivered, p.Text)
	}
	return runtimechannelhost.ProviderReceipt{ProviderID: "test", ExternalID: "msg-1"}, nil
}

func (c *captureBudgetChannel) Health(_ context.Context) runtimechannelhost.ChannelHealth {
	return runtimechannelhost.ChannelHealth{Status: "up"}
}

func TestChannelDeliveryShowsPlainBudgetRefusalSentence(t *testing.T) {
	t.Parallel()

	db := sqlitetest.OpenMigrated(t, usage.Schema(), turnstore.Schema())
	ctx := t.Context()
	prices := usage.NewPriceRegistry()
	_ = prices.Put(&usage.Price{
		ModelDefinitionID:            "openai_gpt_5_mini",
		Currency:                     "USD",
		MicrosPerMillionInputTokens:  1_000_000,
		MicrosPerMillionOutputTokens: 1_000_000,
		EffectiveFrom:                time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		MaxReservationRate:           100,
	})
	ledger, err := usage.NewLedger(db, &usage.LedgerOptions{
		Prices:         prices,
		Currency:       "USD",
		DailyCapMicros: 10_000_000,
		Now:            func() time.Time { return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("NewLedger: %v", err)
	}
	_, refusalErr := ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:             "chan-refuse-1",
		ModelDefinitionID:        "openai_gpt_5_mini",
		KnownInputTokens:         6_000_000,
		RequestedMaxOutputTokens: 6_000_000,
	})

	cfg := appconfig.Default()
	cfg.Models = model.Config{
		Definitions: map[string]model.Definition{
			"openai_gpt_5_mini": {
				Provider: "openai",
				Protocol: model.ProtocolOpenAIResponses,
				Model:    "gpt-5-mini",
			},
		},
	}
	cfg.ModelRoutes = map[string]model.ModelRoute{
		"primary": {Candidates: []string{"openai_gpt_5_mini"}},
	}
	b := &build{cfg: &cfg}

	for _, channelName := range []string{"telegram", "discord"} {
		ch := &captureBudgetChannel{}
		eng, err := runtimeengine.New(&runtimeengine.Deps{
			Events:              turnstore.NewEventStore(db),
			Dedupe:              turnstore.NewDedupeStore(db),
			Executor:            staticErrorTurnExecutor{err: refusalErr},
			Logger:              slog.New(slog.DiscardHandler),
			Config:              cfg.Runtime,
			DefaultAgentID:      auraagent.DefaultID,
			ProviderDisplayName: b.providerDisplayName,
			Channels:            []runtimechannelhost.ChannelPort{ch},
		})
		if err != nil {
			t.Fatalf("runtimeengine.New(%s): %v", channelName, err)
		}
		sessID := channelName + ":main:chat1"
		_ = turnstore.NewSessionService(db).Create(ctx, &turn.Session{
			ID:      sessID,
			OwnerID: principal.OwnerID,
			AgentID: auraagent.DefaultID,
			Origin:  channelName + ":default",
		})
		for _, rerr := range eng.Run(ctx, &turn.TurnRequest{
			TurnID:         "turn-" + channelName,
			SessionID:      sessID,
			PrincipalID:    principal.OwnerID,
			PrincipalClass: principal.ClassOwner,
			Origin:         turn.Origin(channelName + ":default"),
			ReplyContext:   json.RawMessage(`{"channel_id":"chat1"}`),
		}) {
			if rerr != nil {
				t.Fatalf("eng.Run(%s): %v", channelName, rerr)
			}
		}
		want := "Today's $10 limit is reached. Nothing more goes to OpenAI until midnight unless you allow it."
		if len(ch.delivered) != 1 || ch.delivered[0] != want {
			t.Fatalf("%s delivered = %q, want [%q]", channelName, ch.delivered, want)
		}
	}
}

type testVisionBlobReader struct{}

func (testVisionBlobReader) ReadBlob(_ context.Context, _ string, _ int64) ([]byte, error) {
	return nil, nil
}

type testTalkSTT struct{}

func (testTalkSTT) Transcribe(_ context.Context, _ *speech.AudioSource, _ *speech.TranscribeOptions) (*speech.Transcript, error) {
	return &speech.Transcript{Text: "Hello Talk"}, nil
}

type staticErrorTurnExecutor struct {
	err error
}

func (e staticErrorTurnExecutor) Execute(_ context.Context, _ *turn.TurnRequest) iter.Seq2[turn.Event, error] {
	return func(yield func(turn.Event, error) bool) {
		yield(turn.Event{}, e.err)
	}
}
