package usage

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

type Status struct {
	Day                 string
	Month               string
	DailyCapMicros      int64
	MonthlyCapMicros    int64
	DayReservedMicros   int64
	DaySettledMicros    int64
	MonthReservedMicros int64
	MonthSettledMicros  int64
	ActiveReservations  int
}

func (s *Status) DayUsedMicros() int64 { return s.DayReservedMicros + s.DaySettledMicros }

func (s *Status) MonthUsedMicros() int64 { return s.MonthReservedMicros + s.MonthSettledMicros }

func (s *Status) DayRemainingMicros() *int64 {
	if s == nil || s.DailyCapMicros <= 0 {
		return nil
	}
	rem := s.DailyCapMicros - s.DayUsedMicros()
	return &rem
}

func (s *Status) MonthRemainingMicros() *int64 {
	if s == nil || s.MonthlyCapMicros <= 0 {
		return nil
	}
	rem := s.MonthlyCapMicros - s.MonthUsedMicros()
	return &rem
}

func (l *Ledger) Status(ctx context.Context) (*Status, error) {
	bounds := l.WindowBounds(l.now())
	day, month := bounds.Day, bounds.Month
	caps := l.capSnapshot()
	st := &Status{
		Day:              day,
		Month:            month,
		DailyCapMicros:   caps.dailyCap,
		MonthlyCapMicros: caps.monthlyCap,
	}

	if err := l.windowBreakdown(ctx, `r.window_day = ? AND r.window_month = ?`,
		[]any{day, month}, &st.DayReservedMicros, &st.DaySettledMicros); err != nil {
		return nil, err
	}
	if err := l.windowBreakdown(ctx, `r.window_month = ?`,
		[]any{month}, &st.MonthReservedMicros, &st.MonthSettledMicros); err != nil {
		return nil, err
	}

	if err := sqlite.Conn(ctx, l.db).QueryRowContext(ctx, `
		SELECT COUNT(*) FROM usage_reservation WHERE state = ?`, stateActive).
		Scan(&st.ActiveReservations); err != nil {
		return nil, fmt.Errorf("usage: count active reservations: %w", err)
	}
	return st, nil
}

func (l *Ledger) PoolStatus(ctx context.Context, pool string) (*Status, error) {
	if l == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	normalized, err := normalizePool(pool)
	if err != nil {
		return nil, err
	}
	bounds := l.WindowBounds(l.now())
	day, month := bounds.Day, bounds.Month
	conn := sqlite.Conn(ctx, l.db)
	dailyCap, monthlyCap, err := l.poolCaps(ctx, conn, normalized)
	if err != nil {
		return nil, err
	}
	st := &Status{
		Day:              day,
		Month:            month,
		DailyCapMicros:   dailyCap,
		MonthlyCapMicros: monthlyCap,
	}
	if err := l.windowBreakdown(ctx, `r.budget_pool = ? AND r.window_day = ? AND r.window_month = ?`,
		[]any{normalized, day, month}, &st.DayReservedMicros, &st.DaySettledMicros); err != nil {
		return nil, err
	}
	if err := l.windowBreakdown(ctx, `r.budget_pool = ? AND r.window_month = ?`,
		[]any{normalized, month}, &st.MonthReservedMicros, &st.MonthSettledMicros); err != nil {
		return nil, err
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM usage_reservation WHERE budget_pool = ? AND state = ?`, normalized, stateActive).
		Scan(&st.ActiveReservations); err != nil {
		return nil, fmt.Errorf("usage: count active pool reservations: %w", err)
	}
	return st, nil
}

func (l *Ledger) SetPoolCap(ctx context.Context, pool string, dailyMicros, monthlyMicros int64) error {
	if l == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	if !isCappedPool(pool) {
		return codedError(ErrorCodeInvalidArgument, fmt.Sprintf("usage: pool %q does not support custom caps", pool), nil)
	}
	if dailyMicros < 0 || monthlyMicros < 0 {
		return codedError(ErrorCodeInvalidArgument, "usage: pool budget caps must not be negative", nil)
	}
	now := fmtTime(l.now())
	_, err := sqlite.Conn(ctx, l.db).ExecContext(ctx, `
		INSERT INTO usage_pool_cap (pool, daily_cap_micros, monthly_cap_micros, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(pool) DO UPDATE SET
			daily_cap_micros = excluded.daily_cap_micros,
			monthly_cap_micros = excluded.monthly_cap_micros,
			updated_at = excluded.updated_at`,
		pool, dailyMicros, monthlyMicros, now)
	if err != nil {
		return fmt.Errorf("usage: save pool cap: %w", err)
	}
	return nil
}

type ScopeStatus struct {
	ScopeKey           string
	CapMicros          int64
	ReservedMicros     int64
	SettledMicros      int64
	Enabled            bool
	HasCap             bool
	ActiveReservations int
}

func (s *ScopeStatus) UsedMicros() int64 {
	if s == nil {
		return 0
	}
	return s.ReservedMicros + s.SettledMicros
}

func (s *ScopeStatus) RemainingMicros() *int64 {
	if s == nil || !s.HasCap {
		return nil
	}
	if !s.Enabled {
		var zero int64
		return &zero
	}
	rem := max(s.CapMicros-s.UsedMicros(), int64(0))
	return &rem
}

func (l *Ledger) SetScopeCap(ctx context.Context, scopeKey string, capMicros int64) error {
	if l == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(scopeKey)
	if trimmed == "" {
		return codedError(ErrorCodeInvalidArgument, "usage: scope key must not be empty", nil)
	}
	if capMicros <= 0 {
		return codedError(ErrorCodeInvalidArgument, "usage: scope cap must be positive", nil)
	}
	now := fmtTime(l.now())
	_, err := sqlite.Conn(ctx, l.db).ExecContext(ctx, `
		INSERT INTO usage_scope_cap (scope_key, cap_micros, enabled, updated_at)
		VALUES (?, ?, 1, ?)
		ON CONFLICT(scope_key) DO UPDATE SET
			cap_micros = excluded.cap_micros,
			enabled = 1,
			updated_at = excluded.updated_at`,
		trimmed, capMicros, now)
	if err != nil {
		return fmt.Errorf("usage: save scope cap: %w", err)
	}
	return nil
}

func (l *Ledger) DisableScopeCap(ctx context.Context, scopeKey string) error {
	if l == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(scopeKey)
	if trimmed == "" {
		return codedError(ErrorCodeInvalidArgument, "usage: scope key must not be empty", nil)
	}
	now := fmtTime(l.now())
	_, err := sqlite.Conn(ctx, l.db).ExecContext(ctx, `
		UPDATE usage_scope_cap SET enabled = 0, updated_at = ? WHERE scope_key = ?`,
		now, trimmed)
	if err != nil {
		return fmt.Errorf("usage: disable scope cap: %w", err)
	}
	return nil
}

func (l *Ledger) ScopeStatus(ctx context.Context, scopeKey string) (*ScopeStatus, error) {
	if l == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(scopeKey)
	if trimmed == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: scope key must not be empty", nil)
	}
	conn := sqlite.Conn(ctx, l.db)
	capMicros, found, enabled, err := l.scopeCap(ctx, conn, trimmed)
	if err != nil {
		return nil, err
	}
	st := &ScopeStatus{
		ScopeKey:  trimmed,
		CapMicros: capMicros,
		Enabled:   enabled,
		HasCap:    found,
	}
	if err := l.windowBreakdown(ctx, `r.scope_key = ?`, []any{trimmed}, &st.ReservedMicros, &st.SettledMicros); err != nil {
		return nil, err
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM usage_reservation WHERE scope_key = ? AND state = ?`, trimmed, stateActive).
		Scan(&st.ActiveReservations); err != nil {
		return nil, fmt.Errorf("usage: count active scope reservations: %w", err)
	}
	return st, nil
}

type GroupStatus struct {
	GroupKey           string
	CapMicros          int64
	ReservedMicros     int64
	SettledMicros      int64
	HasCap             bool
	ActiveReservations int
}

func (g *GroupStatus) UsedMicros() int64 {
	if g == nil {
		return 0
	}
	return g.ReservedMicros + g.SettledMicros
}

func (l *Ledger) SetGroupCap(ctx context.Context, groupKey string, capMicros int64) error {
	if l == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(groupKey)
	if trimmed == "" {
		return codedError(ErrorCodeInvalidArgument, "usage: group key must not be empty", nil)
	}
	if capMicros <= 0 {
		return codedError(ErrorCodeInvalidArgument, "usage: group cap must be positive", nil)
	}
	now := fmtTime(l.now())
	_, err := sqlite.Conn(ctx, l.db).ExecContext(ctx, `
		INSERT INTO usage_group_cap (group_key, cap_micros, updated_at)
		VALUES (?, ?, ?)
		ON CONFLICT(group_key) DO UPDATE SET
			cap_micros = excluded.cap_micros,
			updated_at = excluded.updated_at`,
		trimmed, capMicros, now)
	if err != nil {
		return fmt.Errorf("usage: save group cap: %w", err)
	}
	return nil
}

func (l *Ledger) GroupStatus(ctx context.Context, groupKey string) (*GroupStatus, error) {
	if l == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(groupKey)
	if trimmed == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: group key must not be empty", nil)
	}
	conn := sqlite.Conn(ctx, l.db)
	capMicros, found, err := l.groupCap(ctx, conn, trimmed)
	if err != nil {
		return nil, err
	}
	st := &GroupStatus{
		GroupKey:  trimmed,
		CapMicros: capMicros,
		HasCap:    found,
	}
	if err := l.windowBreakdown(ctx, `r.group_key = ?`, []any{trimmed}, &st.ReservedMicros, &st.SettledMicros); err != nil {
		return nil, err
	}
	if err := conn.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM usage_reservation WHERE group_key = ? AND state = ?`, trimmed, stateActive).
		Scan(&st.ActiveReservations); err != nil {
		return nil, fmt.Errorf("usage: count active group reservations: %w", err)
	}
	return st, nil
}

func (l *Ledger) ScopeReservationCount(ctx context.Context, scopeKey string) (int64, error) {
	if l == nil {
		return 0, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(scopeKey)
	if trimmed == "" {
		return 0, codedError(ErrorCodeInvalidArgument, "usage: scope key must not be empty", nil)
	}
	return l.scopeReservationCount(ctx, sqlite.Conn(ctx, l.db), trimmed)
}

func (l *Ledger) ModelHasPrice(modelDefinitionID string) bool {
	if l == nil || l.prices == nil {
		return false
	}
	id := strings.TrimSpace(modelDefinitionID)
	if id == "" {
		return false
	}
	caps := l.capSnapshot()
	p, err := l.prices.At(id, caps.currency, l.now())
	return err == nil && p != nil
}

func (l *Ledger) GroupCostKnown(ctx context.Context, groupKey string) (bool, error) {
	if l == nil {
		return false, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	trimmed := strings.TrimSpace(groupKey)
	if trimmed == "" {
		return false, codedError(ErrorCodeInvalidArgument, "usage: group key must not be empty", nil)
	}
	rows, err := sqlite.Conn(ctx, l.db).QueryContext(ctx, `
		SELECT r.model_definition_id, e.id IS NOT NULL, COALESCE(e.price_version, '')
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE r.group_key = ? AND r.state IN (?, ?, ?)`,
		trimmed, stateActive, stateExpired, stateSettled,
	)
	if err != nil {
		return false, fmt.Errorf("usage: check group cost known: %w", err)
	}
	defer func() { _ = rows.Close() }()
	caps := l.capSnapshot()
	now := l.now()
	known := true
	for rows.Next() {
		var modelID string
		var hasEntry bool
		var priceVer string
		if scanErr := rows.Scan(&modelID, &hasEntry, &priceVer); scanErr != nil {
			return false, fmt.Errorf("usage: scan group cost row: %w", scanErr)
		}
		if hasEntry {
			if strings.TrimSpace(priceVer) == "" {
				known = false
			}
			continue
		}
		if l.prices == nil {
			known = false
			continue
		}
		p, pErr := l.prices.At(modelID, caps.currency, now)
		if pErr != nil || p == nil {
			known = false
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("usage: iterate group cost rows: %w", err)
	}
	return known, nil
}

func (l *Ledger) ListGroupCapKeys(ctx context.Context, prefix string) ([]string, error) {
	if l == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	var rows *sql.Rows
	var err error
	conn := sqlite.Conn(ctx, l.db)
	if strings.TrimSpace(prefix) != "" {
		rows, err = conn.QueryContext(ctx,
			`SELECT group_key FROM usage_group_cap WHERE group_key LIKE ? ORDER BY group_key ASC`,
			prefix+"%")
	} else {
		rows, err = conn.QueryContext(ctx,
			`SELECT group_key FROM usage_group_cap ORDER BY group_key ASC`)
	}
	if err != nil {
		return nil, fmt.Errorf("usage: list group cap keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keys []string
	for rows.Next() {
		var key string
		if scanErr := rows.Scan(&key); scanErr != nil {
			return nil, fmt.Errorf("usage: scan group cap key: %w", scanErr)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate group cap keys: %w", err)
	}
	return keys, nil
}

func (l *Ledger) DeleteGroupCaps(ctx context.Context, groupKeys []string) (int64, error) {
	if l == nil {
		return 0, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	if len(groupKeys) == 0 {
		return 0, nil
	}
	conn := sqlite.Conn(ctx, l.db)
	var deleted int64
	for _, key := range groupKeys {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		res, err := conn.ExecContext(ctx, `DELETE FROM usage_group_cap WHERE group_key = ?`, trimmed)
		if err != nil {
			return deleted, fmt.Errorf("usage: delete group cap: %w", err)
		}
		if n, rErr := res.RowsAffected(); rErr == nil {
			deleted += n
		}
	}
	return deleted, nil
}

func (l *Ledger) windowBreakdown(ctx context.Context, where string, args []any, reserved, settled *int64) error {
	query := `
		SELECT
			COALESCE(SUM(CASE WHEN r.state IN (?, ?) THEN r.reserved_cost_micros ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN r.state IN (?, ?) AND e.id IS NOT NULL THEN e.cost_micros ELSE 0 END), 0)
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE ` + where + ` AND r.state IN (?, ?, ?, ?)`
	full := append(append([]any{stateActive, stateExpired, stateSettled, stateReconciled}, args...), stateActive, stateExpired, stateSettled, stateReconciled)
	if err := sqlite.Conn(ctx, l.db).QueryRowContext(ctx, query, full...).Scan(reserved, settled); err != nil {
		return fmt.Errorf("usage: read window breakdown: %w", err)
	}
	return nil
}

type AgentSpend struct {
	AgentID             string
	DayReservedMicros   int64
	DaySettledMicros    int64
	MonthReservedMicros int64
	MonthSettledMicros  int64
}

func (a *AgentSpend) DayUsedMicros() int64 { return a.DayReservedMicros + a.DaySettledMicros }

func (a *AgentSpend) MonthUsedMicros() int64 { return a.MonthReservedMicros + a.MonthSettledMicros }

func (l *Ledger) StatusByAgent(ctx context.Context) ([]AgentSpend, error) {
	bounds := l.WindowBounds(l.now())
	day, month := bounds.Day, bounds.Month
	rows, err := l.db.QueryContext(ctx, `
		SELECT
			COALESCE(r.agent_id, ''),
			COALESCE(SUM(CASE WHEN r.window_day = ? AND r.state IN (?, ?) THEN r.reserved_cost_micros ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN r.window_day = ? AND e.id IS NOT NULL THEN e.cost_micros ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN r.state IN (?, ?) THEN r.reserved_cost_micros ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN e.id IS NOT NULL THEN e.cost_micros ELSE 0 END), 0)
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE r.window_month = ? AND r.state IN (?, ?, ?)
		GROUP BY COALESCE(r.agent_id, '')
		ORDER BY COALESCE(r.agent_id, '')`,
		day, stateActive, stateExpired, day, stateActive, stateExpired, month, stateActive, stateExpired, stateSettled)
	if err != nil {
		return nil, fmt.Errorf("usage: read spend by agent: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var spends []AgentSpend
	for rows.Next() {
		var spend AgentSpend
		if err := rows.Scan(&spend.AgentID, &spend.DayReservedMicros, &spend.DaySettledMicros, &spend.MonthReservedMicros, &spend.MonthSettledMicros); err != nil {
			return nil, fmt.Errorf("usage: scan spend by agent: %w", err)
		}
		spends = append(spends, spend)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: read spend by agent: %w", err)
	}
	return spends, nil
}

type Entry struct {
	ID                string
	ReservationID     string
	ModelDefinitionID string
	InputTokens       int64
	OutputTokens      int64
	CostMicros        int64
	Accounting        string
	PriceVersion      string
	RecordedAt        time.Time
}

func (l *Ledger) Entries(ctx context.Context, limit int) ([]Entry, error) {
	if limit < 0 {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: entries limit must not be negative", nil)
	}
	if limit == 0 {
		limit = 50
	}
	rows, err := l.db.QueryContext(ctx, `
		SELECT e.id, e.reservation_id, r.model_definition_id, e.input_tokens, e.output_tokens,
			e.cost_micros, e.accounting, e.price_version, e.recorded_at
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		ORDER BY e.recorded_at DESC, e.id DESC
		LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("usage: query entries: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var entries []Entry
	for rows.Next() {
		var en Entry
		var recordedAt string
		if err := rows.Scan(&en.ID, &en.ReservationID, &en.ModelDefinitionID, &en.InputTokens,
			&en.OutputTokens, &en.CostMicros, &en.Accounting, &en.PriceVersion, &recordedAt); err != nil {
			return nil, fmt.Errorf("usage: scan entry: %w", err)
		}
		en.RecordedAt, err = time.Parse(time.RFC3339Nano, recordedAt)
		if err != nil {
			return nil, fmt.Errorf("usage: parse entry recorded_at: %w", err)
		}
		entries = append(entries, en)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate entries: %w", err)
	}
	return entries, nil
}

func (l *Ledger) SessionPrefixCostMicros(ctx context.Context, sessionPrefix string) (int64, error) {
	if l == nil {
		return 0, codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	prefix := strings.TrimSpace(sessionPrefix)
	if prefix == "" {
		return 0, nil
	}
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	var total int64
	if err := sqlite.Conn(ctx, l.db).QueryRowContext(ctx, `
		SELECT COALESCE(SUM(e.cost_micros), 0)
		FROM usage_entry e
		JOIN usage_reservation r ON r.id = e.reservation_id
		WHERE r.state = ?
		  AND (r.session_id = ? OR r.session_id LIKE ? ESCAPE '\')`,
		stateSettled, prefix, escaped+"-%",
	).Scan(&total); err != nil {
		return 0, fmt.Errorf("usage: sum session cost: %w", err)
	}
	return total, nil
}
