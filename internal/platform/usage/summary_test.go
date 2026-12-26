package usage

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestUsageSummaryTenThousandRandomEntriesExactPartitionAndTopTen(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	l, db := newTestLedgerWithDB(t, 0, 0)
	now := time.Date(2026, 7, 15, 14, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	pools := []string{
		PoolChat,
		PoolProactive,
		PoolSelfImprovement,
		PoolReviewer,
		PoolConsolidation,
		PoolTelephony,
		PoolImageGen,
		PoolTalk,
	}
	scopePrefixes := []string{"", "title:", "summary:", "cron:", "goal:", "wf:", "bot:", "talk_session:"}
	agents := []string{"", "aura", "default", "primary", "researcher", "coder"}
	principals := []string{"owner", "trusted", "public"}
	groups := []string{"", "grp-alpha", "grp-beta", "grp-gamma"}
	states := []string{stateSettled, stateSettled, stateSettled, stateReconciled, stateActive, stateExpired}
	models := []string{"primary", "local-unpriced", "external-unpriced"}

	rng := rand.New(rand.NewPCG(20261227, 42))

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	stmtRes, err := tx.PrepareContext(ctx, `
		INSERT INTO usage_reservation (
			id, invocation_id, attempt, model_definition_id, window_day, window_month,
			reserved_cost_micros, state, expires_at, created_at, updated_at,
			agent_id, principal_id, principal_class, reserved_tokens,
			budget_pool, scope_key, reserved_images, group_key, session_id
		) VALUES (?, ?, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'owner', ?, 0, ?, ?, 0, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare usage_reservation: %v", err)
	}
	defer func() { _ = stmtRes.Close() }()
	stmtEntry, err := tx.PrepareContext(ctx, `
		INSERT INTO usage_entry (
			id, reservation_id, provider_usage_id, input_tokens, output_tokens,
			usage_json, cost_micros, accounting, price_version, recorded_at
		) VALUES (?, ?, '', 100, 50, '{}', ?, ?, ?, ?)`)
	if err != nil {
		t.Fatalf("prepare usage_entry: %v", err)
	}
	defer func() { _ = stmtEntry.Close() }()

	const totalEntries = 10000
	expectedByGroup := make(map[string]int64, 6)
	var expectedSettled int64
	var expectedReserved int64
	var hasExternalUnpriced bool

	createdStr := sqlite.FormatTime(now)
	expiresStr := sqlite.FormatTime(now.Add(time.Hour))

	for i := range totalEntries {
		pool := pools[rng.IntN(len(pools))]
		scopePrefix := scopePrefixes[rng.IntN(len(scopePrefixes))]
		scopeKey := ""
		if scopePrefix != "" {
			scopeKey = fmt.Sprintf("%sitem-%d", scopePrefix, rng.IntN(18))
		}
		agentID := agents[rng.IntN(len(agents))]
		principalClass := principals[rng.IntN(len(principals))]
		groupKey := groups[rng.IntN(len(groups))]
		sessionID := fmt.Sprintf("sess-%d", rng.IntN(25))
		state := states[rng.IntN(len(states))]
		modelID := models[rng.IntN(len(models))]

		costMicros := int64(rng.IntN(50000)) + 1
		priceVersion := "v1"
		if modelID == "local-unpriced" || modelID == "external-unpriced" {
			costMicros = 0
			priceVersion = ""
		}
		reservedMicros := int64(rng.IntN(40000)) + 500
		resID := fmt.Sprintf("res-%05d", i)
		invID := fmt.Sprintf("inv-%05d", i)

		if _, err := stmtRes.ExecContext(ctx,
			resID, invID, modelID, "2026-07-15", "2026-07",
			reservedMicros, state, expiresStr, createdStr, createdStr,
			agentID, principalClass, pool, scopeKey, groupKey, sessionID,
		); err != nil {
			t.Fatalf("insert reservation %d: %v", i, err)
		}

		if state == stateActive || state == stateExpired {
			expectedReserved += reservedMicros
			continue
		}
		if state != stateSettled && state != stateReconciled {
			continue
		}

		acc := accountingReported
		if state == stateReconciled {
			acc = accountingReconciled
		}
		if _, err := stmtEntry.ExecContext(ctx,
			fmt.Sprintf("ent-%05d", i), resID, costMicros, acc, priceVersion, createdStr,
		); err != nil {
			t.Fatalf("insert entry %d: %v", i, err)
		}

		expectedSettled += costMicros
		if modelID == "external-unpriced" {
			hasExternalUnpriced = true
		}
		grp := classifyReferenceCostGroup(pool, scopeKey, groupKey, agentID, principalClass)
		expectedByGroup[grp] += costMicros
	}

	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed tx: %v", err)
	}

	isLocal := func(modelDefID string) bool {
		return modelDefID == "local-unpriced"
	}
	summary, err := l.Summary(ctx, "2026-07", isLocal)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	status, err := l.Status(ctx)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}

	if summary.MonthSettledMicros != expectedSettled {
		t.Fatalf("MonthSettledMicros = %d, want %d", summary.MonthSettledMicros, expectedSettled)
	}
	if summary.MonthSettledMicros != status.MonthSettledMicros {
		t.Fatalf("Summary MonthSettledMicros %d != Status MonthSettledMicros %d", summary.MonthSettledMicros, status.MonthSettledMicros)
	}
	if summary.MonthReservedMicros != expectedReserved {
		t.Fatalf("MonthReservedMicros = %d, want %d", summary.MonthReservedMicros, expectedReserved)
	}
	if summary.MonthReservedMicros != status.MonthReservedMicros {
		t.Fatalf("Summary MonthReservedMicros %d != Status MonthReservedMicros %d", summary.MonthReservedMicros, status.MonthReservedMicros)
	}
	if summary.HasUnpricedExternalCalls != hasExternalUnpriced {
		t.Fatalf("HasUnpricedExternalCalls = %v, want %v", summary.HasUnpricedExternalCalls, hasExternalUnpriced)
	}
	if slices.Contains(summary.UnpricedExternalModels, "local-unpriced") {
		t.Fatalf("local-unpriced must not be listed in UnpricedExternalModels: %v", summary.UnpricedExternalModels)
	}
	if hasExternalUnpriced && !slices.Contains(summary.UnpricedExternalModels, "external-unpriced") {
		t.Fatalf("external-unpriced missing from UnpricedExternalModels: %v", summary.UnpricedExternalModels)
	}

	if len(summary.Groups) != 6 {
		t.Fatalf("len(summary.Groups) = %d, want 6", len(summary.Groups))
	}
	var sumGroups int64
	for _, g := range summary.Groups {
		sumGroups += g.SettledMicros
		if g.SettledMicros != expectedByGroup[g.Group] {
			t.Fatalf("group %s settled = %d, want %d", g.Group, g.SettledMicros, expectedByGroup[g.Group])
		}
		top, topErr := l.SummaryTop(ctx, g.Group, "2026-07", 10)
		if topErr != nil {
			t.Fatalf("SummaryTop(%s): %v", g.Group, topErr)
		}
		if len(top) > 10 {
			t.Fatalf("SummaryTop(%s) len = %d, want <= 10", g.Group, len(top))
		}
		var topSum int64
		for idx, item := range top {
			topSum += item.SettledMicros
			if idx > 0 {
				prev := top[idx-1]
				if item.SettledMicros > prev.SettledMicros {
					t.Fatalf("SummaryTop(%s) not sorted desc at %d: %d > %d", g.Group, idx, item.SettledMicros, prev.SettledMicros)
				}
				if item.SettledMicros == prev.SettledMicros && item.Key < prev.Key {
					t.Fatalf("SummaryTop(%s) tie-break not sorted asc at %d: %q < %q", g.Group, idx, item.Key, prev.Key)
				}
			}
		}
		if topSum > g.SettledMicros {
			t.Fatalf("SummaryTop(%s) sum %d > group total %d", g.Group, topSum, g.SettledMicros)
		}
	}
	if sumGroups != summary.MonthSettledMicros {
		t.Fatalf("SUM(groups) = %d != MonthSettledMicros = %d", sumGroups, summary.MonthSettledMicros)
	}
}

func classifyReferenceCostGroup(pool, scopeKey, groupKey, agentID, principalClass string) string {
	if pool == PoolTelephony || pool == PoolTalk {
		return CostGroupCalls
	}
	if pool == PoolConsolidation || pool == PoolSelfImprovement || pool == PoolReviewer ||
		hasPrefix(scopeKey, "title:") || hasPrefix(scopeKey, "summary:") {
		return CostGroupUpkeep
	}
	if hasPrefix(scopeKey, "bot:") || principalClass == "trusted" || principalClass == "public" {
		return CostGroupBots
	}
	if pool == PoolProactive || hasPrefix(scopeKey, "cron:") || hasPrefix(scopeKey, "goal:") || hasPrefix(scopeKey, "wf:") {
		return CostGroupAutomations
	}
	if groupKey != "" || (agentID != "" && agentID != "aura" && agentID != "default" && agentID != "primary" && (principalClass == "" || principalClass == "owner")) {
		return CostGroupTeamWork
	}
	return CostGroupChats
}

func hasPrefix(s, p string) bool {
	return len(s) >= len(p) && s[:len(p)] == p
}

func TestUsageSummaryIgnoresLocalUnpricedModelsAndValidatesInputs(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	l := newTestLedger(t, 0, 0)
	now := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	l.now = func() time.Time { return now }

	res, err := l.Reserve(ctx, &ReserveRequest{
		InvocationID:             "inv-local-talk",
		Attempt:                  0,
		AgentID:                  "aura",
		SessionID:                "sess-talk-1",
		ScopeKey:                 "talk_session:ts-1",
		PrincipalClass:           "owner",
		BudgetPool:               PoolTalk,
		ModelDefinitionID:        "ollama-local",
		KnownInputTokens:         50,
		RequestedMaxOutputTokens: 50,
	})
	if err != nil {
		t.Fatalf("Reserve PoolTalk: %v", err)
	}
	if _, err := l.Settle(ctx, &SettleRequest{
		ReservationID: res.ID,
		Usage:         Usage{InputTokens: 50, OutputTokens: 20},
	}); err != nil {
		t.Fatalf("Settle PoolTalk: %v", err)
	}

	sLocal, err := l.Summary(ctx, "2026-07", func(id string) bool { return id == "ollama-local" })
	if err != nil {
		t.Fatalf("Summary local: %v", err)
	}
	if sLocal.HasUnpricedExternalCalls {
		t.Fatalf("expected HasUnpricedExternalCalls=false for local model, got true (%v)", sLocal.UnpricedExternalModels)
	}

	sExt, err := l.Summary(ctx, "2026-07", func(string) bool { return false })
	if err != nil {
		t.Fatalf("Summary external: %v", err)
	}
	if !sExt.HasUnpricedExternalCalls {
		t.Fatal("expected HasUnpricedExternalCalls=true when model is external")
	}

	if _, err := l.Summary(ctx, "not-a-month", nil); err == nil {
		t.Fatal("expected invalid month error")
	}
	if _, err := l.SummaryTop(ctx, "unknown_group", "2026-07", 10); err == nil {
		t.Fatal("expected invalid group error")
	}
}
