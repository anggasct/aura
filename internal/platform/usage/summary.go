package usage

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	CostGroupChats       = "chats"
	CostGroupAutomations = "automations"
	CostGroupTeamWork    = "team_work"
	CostGroupUpkeep      = "upkeep"
	CostGroupBots        = "bots"
	CostGroupCalls       = "calls"
)

var costGroupOrder = []string{
	CostGroupChats,
	CostGroupAutomations,
	CostGroupTeamWork,
	CostGroupUpkeep,
	CostGroupBots,
	CostGroupCalls,
}

var costGroupLabels = map[string]string{
	CostGroupChats:       "Your chats",
	CostGroupAutomations: "Automations",
	CostGroupTeamWork:    "Personas and long work",
	CostGroupUpkeep:      "Aura's own upkeep",
	CostGroupBots:        "Bots",
	CostGroupCalls:       "Calls and Talk",
}

var monthKeyPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[012])$`)

const costGroupCaseSQL = `CASE
  WHEN r.budget_pool IN ('telephony', 'talk') THEN 'calls'
  WHEN r.budget_pool IN ('consolidation', 'self_improvement', 'reviewer')
       OR r.scope_key LIKE 'title:%'
       OR r.scope_key LIKE 'summary:%' THEN 'upkeep'
  WHEN r.scope_key LIKE 'bot:%'
       OR COALESCE(r.principal_class, '') IN ('trusted', 'public') THEN 'bots'
  WHEN r.budget_pool = 'proactive'
       OR r.scope_key LIKE 'cron:%'
       OR r.scope_key LIKE 'goal:%'
       OR r.scope_key LIKE 'wf:%' THEN 'automations'
  WHEN r.group_key <> ''
       OR (COALESCE(r.agent_id, '') <> ''
           AND r.agent_id NOT IN ('aura', 'default', 'primary')
           AND COALESCE(r.principal_class, 'owner') = 'owner') THEN 'team_work'
  ELSE 'chats'
END`

type CostGroupTotal struct {
	Group         string `json:"group"`
	Label         string `json:"label"`
	SettledMicros int64  `json:"settled_micros"`
	CallCount     int64  `json:"call_count"`
}

type PoolCapSummary struct {
	DailyCapMicros   int64 `json:"daily_cap_micros"`
	MonthlyCapMicros int64 `json:"monthly_cap_micros"`
}

type CostSummary struct {
	Day                      string                    `json:"day"`
	Month                    string                    `json:"month"`
	Currency                 string                    `json:"currency"`
	DaySettledMicros         int64                     `json:"day_settled_micros"`
	DayReservedMicros        int64                     `json:"day_reserved_micros"`
	MonthSettledMicros       int64                     `json:"month_settled_micros"`
	MonthReservedMicros      int64                     `json:"month_reserved_micros"`
	DailyBudgetMicros        int64                     `json:"daily_budget_micros"`
	MonthlyBudgetMicros      int64                     `json:"monthly_budget_micros"`
	PoolCaps                 map[string]PoolCapSummary `json:"pool_caps"`
	HasUnpricedExternalCalls bool                      `json:"has_unpriced_external_calls"`
	UnpricedExternalModels   []string                  `json:"unpriced_external_models,omitempty"`
	Groups                   []CostGroupTotal          `json:"groups"`
}

type CostTopItem struct {
	Key           string `json:"key"`
	Group         string `json:"group"`
	Label         string `json:"label,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	ScopeKey      string `json:"scope_key,omitempty"`
	GroupKey      string `json:"group_key,omitempty"`
	AgentID       string `json:"agent_id,omitempty"`
	SettledMicros int64  `json:"settled_micros"`
	CallCount     int64  `json:"call_count"`
	HasUnpriced   bool   `json:"has_unpriced,omitempty"`
}

func ValidCostGroup(group string) bool {
	return slices.Contains(costGroupOrder, group)
}

func CostGroupLabel(group string) string {
	return costGroupLabels[group]
}

func (l *Ledger) resolveSummaryMonth(month string) (day, resolvedMonth string, err error) {
	bounds := l.WindowBounds(l.now())
	trimmed := strings.TrimSpace(month)
	if trimmed == "" {
		return bounds.Day, bounds.Month, nil
	}
	if !monthKeyPattern.MatchString(trimmed) {
		return "", "", codedError(ErrorCodeInvalidArgument, fmt.Sprintf("usage: invalid month %q (expected YYYY-MM)", trimmed), nil)
	}
	return bounds.Day, trimmed, nil
}

func (l *Ledger) Summary(ctx context.Context, month string, isLocalModel func(modelDefID string) bool) (*CostSummary, error) {
	if l == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	day, targetMonth, err := l.resolveSummaryMonth(month)
	if err != nil {
		return nil, err
	}
	caps := l.capSnapshot()
	conn := sqlite.Conn(ctx, l.db)

	summary := &CostSummary{
		Day:                 day,
		Month:               targetMonth,
		Currency:            caps.currency,
		DailyBudgetMicros:   caps.dailyCap,
		MonthlyBudgetMicros: caps.monthlyCap,
		PoolCaps:            make(map[string]PoolCapSummary, 7),
	}

	if err := l.windowBreakdown(ctx, `r.window_day = ? AND r.window_month = ?`,
		[]any{day, targetMonth}, &summary.DayReservedMicros, &summary.DaySettledMicros); err != nil {
		return nil, err
	}
	if err := l.windowBreakdown(ctx, `r.window_month = ?`,
		[]any{targetMonth}, &summary.MonthReservedMicros, &summary.MonthSettledMicros); err != nil {
		return nil, err
	}

	for _, pool := range []string{PoolProactive, PoolSelfImprovement, PoolReviewer, PoolConsolidation, PoolTelephony, PoolImageGen, PoolTalk} {
		dailyCap, monthlyCap, pErr := l.poolCaps(ctx, conn, pool)
		if pErr != nil {
			return nil, pErr
		}
		summary.PoolCaps[pool] = PoolCapSummary{
			DailyCapMicros:   dailyCap,
			MonthlyCapMicros: monthlyCap,
		}
	}

	totals := make(map[string]CostGroupTotal, len(costGroupOrder))
	for _, g := range costGroupOrder {
		totals[g] = CostGroupTotal{
			Group: g,
			Label: costGroupLabels[g],
		}
	}

	rows, err := conn.QueryContext(ctx, `
		SELECT `+costGroupCaseSQL+` AS cost_group,
		       COALESCE(SUM(e.cost_micros), 0),
		       COUNT(*)
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		WHERE r.window_month = ? AND r.state IN (?, ?)
		GROUP BY cost_group`,
		targetMonth, stateSettled, stateReconciled,
	)
	if err != nil {
		return nil, fmt.Errorf("usage: query cost summary groups: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var groupSum int64
	for rows.Next() {
		var grp string
		var micros, calls int64
		if scanErr := rows.Scan(&grp, &micros, &calls); scanErr != nil {
			return nil, fmt.Errorf("usage: scan cost summary group: %w", scanErr)
		}
		entry := totals[grp]
		entry.Group = grp
		if entry.Label == "" {
			entry.Label = costGroupLabels[grp]
		}
		entry.SettledMicros = micros
		entry.CallCount = calls
		totals[grp] = entry
		groupSum += micros
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate cost summary groups: %w", err)
	}
	summary.MonthSettledMicros = groupSum

	summary.Groups = make([]CostGroupTotal, 0, len(costGroupOrder))
	for _, g := range costGroupOrder {
		summary.Groups = append(summary.Groups, totals[g])
	}

	unpricedRows, err := conn.QueryContext(ctx, `
		SELECT DISTINCT r.model_definition_id
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		WHERE r.window_month = ? AND r.state IN (?, ?) AND TRIM(COALESCE(e.price_version, '')) = ''
		ORDER BY r.model_definition_id ASC`,
		targetMonth, stateSettled, stateReconciled,
	)
	if err != nil {
		return nil, fmt.Errorf("usage: query unpriced models: %w", err)
	}
	defer func() { _ = unpricedRows.Close() }()

	var unpricedExternal []string
	for unpricedRows.Next() {
		var modelID string
		if scanErr := unpricedRows.Scan(&modelID); scanErr != nil {
			return nil, fmt.Errorf("usage: scan unpriced model: %w", scanErr)
		}
		if isLocalModel != nil && isLocalModel(modelID) {
			continue
		}
		unpricedExternal = append(unpricedExternal, modelID)
	}
	if err := unpricedRows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate unpriced models: %w", err)
	}
	summary.HasUnpricedExternalCalls = len(unpricedExternal) > 0
	summary.UnpricedExternalModels = unpricedExternal

	return summary, nil
}

func (l *Ledger) SummaryTop(ctx context.Context, group, month string, limit int, isLocalModel func(modelDefID string) bool) ([]CostTopItem, error) {
	if l == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	normalizedGroup := strings.TrimSpace(group)
	if !ValidCostGroup(normalizedGroup) {
		return nil, codedError(ErrorCodeInvalidArgument, fmt.Sprintf("usage: unknown cost group %q", group), nil)
	}
	_, targetMonth, err := l.resolveSummaryMonth(month)
	if err != nil {
		return nil, err
	}
	if limit < 0 {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: top limit must not be negative", nil)
	}
	if limit == 0 {
		limit = 10
	} else if limit > 50 {
		limit = 50
	}

	var keyExpr string
	switch normalizedGroup {
	case CostGroupChats:
		keyExpr = `CASE WHEN r.session_id <> '' THEN r.session_id WHEN r.scope_key <> '' THEN r.scope_key ELSE r.model_definition_id END`
	case CostGroupAutomations:
		keyExpr = `CASE WHEN r.scope_key <> '' THEN r.scope_key ELSE r.budget_pool END`
	case CostGroupTeamWork:
		keyExpr = `CASE WHEN r.group_key <> '' THEN r.group_key WHEN COALESCE(r.agent_id, '') <> '' THEN r.agent_id WHEN r.session_id <> '' THEN r.session_id ELSE r.model_definition_id END`
	case CostGroupUpkeep:
		keyExpr = `CASE WHEN r.scope_key <> '' THEN r.scope_key ELSE r.budget_pool END`
	case CostGroupBots:
		keyExpr = `CASE WHEN r.scope_key LIKE 'bot:%' THEN r.scope_key WHEN COALESCE(r.agent_id, '') <> '' THEN r.agent_id WHEN COALESCE(r.principal_id, '') <> '' THEN r.principal_id ELSE 'bot' END`
	case CostGroupCalls:
		keyExpr = `CASE WHEN r.scope_key <> '' THEN r.scope_key WHEN r.session_id <> '' THEN r.session_id ELSE r.budget_pool END`
	}

	conn := sqlite.Conn(ctx, l.db)
	query := `
		SELECT ` + keyExpr + ` AS item_key,
		       MAX(r.session_id),
		       MAX(r.scope_key),
		       MAX(r.group_key),
		       MAX(COALESCE(r.agent_id, '')),
		       COALESCE(SUM(e.cost_micros), 0) AS total_micros,
		       COUNT(*)
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		WHERE r.window_month = ? AND r.state IN (?, ?) AND (` + costGroupCaseSQL + `) = ?
		GROUP BY item_key
		ORDER BY total_micros DESC, item_key ASC
		LIMIT ?`

	rows, err := conn.QueryContext(ctx, query,
		targetMonth, stateSettled, stateReconciled, normalizedGroup, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("usage: query top items for %s: %w", normalizedGroup, err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]CostTopItem, 0, limit)
	itemIdx := make(map[string]int, limit)
	for rows.Next() {
		var item CostTopItem
		if scanErr := rows.Scan(
			&item.Key, &item.SessionID, &item.ScopeKey, &item.GroupKey, &item.AgentID,
			&item.SettledMicros, &item.CallCount,
		); scanErr != nil {
			return nil, fmt.Errorf("usage: scan top item: %w", scanErr)
		}
		item.Group = normalizedGroup
		itemIdx[item.Key] = len(items)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate top items: %w", err)
	}
	if len(items) == 0 {
		return items, nil
	}

	unpricedQuery := `
		SELECT DISTINCT ` + keyExpr + ` AS item_key, r.model_definition_id
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		WHERE r.window_month = ? AND r.state IN (?, ?) AND (` + costGroupCaseSQL + `) = ? AND TRIM(COALESCE(e.price_version, '')) = ''`
	uRows, err := conn.QueryContext(ctx, unpricedQuery,
		targetMonth, stateSettled, stateReconciled, normalizedGroup,
	)
	if err != nil {
		return nil, fmt.Errorf("usage: query unpriced top items for %s: %w", normalizedGroup, err)
	}
	defer func() { _ = uRows.Close() }()
	for uRows.Next() {
		var key, modelID string
		if scanErr := uRows.Scan(&key, &modelID); scanErr != nil {
			return nil, fmt.Errorf("usage: scan unpriced top item: %w", scanErr)
		}
		idx, ok := itemIdx[key]
		if !ok {
			continue
		}
		if isLocalModel != nil && isLocalModel(modelID) {
			continue
		}
		items[idx].HasUnpriced = true
	}
	if err := uRows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate unpriced top items: %w", err)
	}
	return items, nil
}
