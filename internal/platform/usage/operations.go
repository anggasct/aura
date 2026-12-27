package usage

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/anggasct/aura/internal/platform/operation"
)

type OperationDeps struct {
	Logger       *slog.Logger
	Ledger       *Ledger
	Prices       *PriceRegistry
	IsLocalModel func(modelDefID string) bool
}

type Operations struct {
	logger       *slog.Logger
	ledger       *Ledger
	prices       *PriceRegistry
	isLocalModel func(modelDefID string) bool
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Ledger == nil || deps.Prices == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage operations require a ledger and price registry", nil)
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Operations{
		logger:       logger,
		ledger:       deps.Ledger,
		prices:       deps.Prices,
		isLocalModel: deps.IsLocalModel,
	}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationSummary, Handle: o.summary},
		{ID: operationEntries, Handle: o.entries},
		{ID: operationPrices, Handle: o.listPrices},
		{ID: operationReconcile, Handle: o.reconcile},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) status(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		By string `json:"by"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	st, err := o.ledger.Status(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := []map[string]any{}
	if in.By == usageGroupPersona {
		spends, err := o.ledger.StatusByAgent(ctx)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		rows = make([]map[string]any, 0, len(spends))
		for i := range spends {
			persona := spends[i].AgentID
			if persona == "" {
				persona = usageUnattributedID
			}
			rows = append(rows, map[string]any{
				"persona":           persona,
				"day_used_micros":   spends[i].DayUsedMicros(),
				"month_used_micros": spends[i].MonthUsedMicros(),
			})
		}
	}
	pools := make(map[string]any, 7)
	for _, pool := range []string{PoolProactive, PoolSelfImprovement, PoolReviewer, PoolConsolidation, PoolTelephony, PoolImageGen, PoolTalk} {
		pst, perr := o.ledger.PoolStatus(ctx, pool)
		if perr != nil {
			return operation.Result{}, moduleFailure(perr)
		}
		pools[pool] = map[string]any{
			"day_used_micros":        pst.DayUsedMicros(),
			"day_reserved_micros":    pst.DayReservedMicros,
			"day_settled_micros":     pst.DaySettledMicros,
			"daily_cap_micros":       pst.DailyCapMicros,
			"day_remaining_micros":   pst.DayRemainingMicros(),
			"month_used_micros":      pst.MonthUsedMicros(),
			"month_reserved_micros":  pst.MonthReservedMicros,
			"month_settled_micros":   pst.MonthSettledMicros,
			"monthly_cap_micros":     pst.MonthlyCapMicros,
			"month_remaining_micros": pst.MonthRemainingMicros(),
			"active_reservations":    pst.ActiveReservations,
		}
	}
	return operation.JSONResult(map[string]any{
		"day":                    st.Day,
		"month":                  st.Month,
		"day_used_micros":        st.DayUsedMicros(),
		"day_reserved_micros":    st.DayReservedMicros,
		"day_settled_micros":     st.DaySettledMicros,
		"daily_cap_micros":       st.DailyCapMicros,
		"day_remaining_micros":   st.DayRemainingMicros(),
		"month_used_micros":      st.MonthUsedMicros(),
		"month_reserved_micros":  st.MonthReservedMicros,
		"month_settled_micros":   st.MonthSettledMicros,
		"monthly_cap_micros":     st.MonthlyCapMicros,
		"month_remaining_micros": st.MonthRemainingMicros(),
		"active_reservations":    st.ActiveReservations,
		"pools":                  pools,
		"rows":                   rows,
	})
}

func (o *Operations) summary(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Month string `json:"month"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	sum, err := o.ledger.Summary(ctx, in.Month, o.isLocalModel)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(sum.Groups))
	for i := range sum.Groups {
		rows = append(rows, map[string]any{
			"group":          sum.Groups[i].Group,
			"label":          sum.Groups[i].Label,
			"settled_micros": sum.Groups[i].SettledMicros,
			"call_count":     sum.Groups[i].CallCount,
		})
	}
	return operation.JSONResult(map[string]any{
		"day":                         sum.Day,
		"month":                       sum.Month,
		"currency":                    sum.Currency,
		"day_settled_micros":          sum.DaySettledMicros,
		"day_reserved_micros":         sum.DayReservedMicros,
		"month_settled_micros":        sum.MonthSettledMicros,
		"month_reserved_micros":       sum.MonthReservedMicros,
		"daily_budget_micros":         sum.DailyBudgetMicros,
		"monthly_budget_micros":       sum.MonthlyBudgetMicros,
		"pool_caps":                   sum.PoolCaps,
		"has_unpriced_external_calls": sum.HasUnpricedExternalCalls,
		"unpriced_external_models":    sum.UnpricedExternalModels,
		"groups":                      sum.Groups,
		"rows":                        rows,
	})
}

func (o *Operations) entries(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	entries, err := o.ledger.Entries(ctx, in.Limit)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(entries))
	for i := range entries {
		en := &entries[i]
		rows = append(rows, map[string]any{
			"recorded_at":    en.RecordedAt.UTC().Format("2006-01-02T15:04:05Z"),
			"reservation_id": en.ReservationID,
			"model":          en.ModelDefinitionID,
			"input":          en.InputTokens,
			"output":         en.OutputTokens,
			"cost_micros":    en.CostMicros,
			"accounting":     en.Accounting,
			"price_version":  en.PriceVersion,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) listPrices(ctx context.Context, call *operation.Call) (operation.Result, error) {
	reg := o.prices
	if call.HasFile("prices") {
		file, err := call.File(ctx, "prices")
		if err != nil {
			return operation.Result{}, err
		}
		defer func() { _ = file.Close() }()
		custom := NewPriceRegistry()
		all := o.prices.All()
		for i := range all {
			if isDefinitionPriceSource(all[i].Source) {
				cp := all[i]
				_ = custom.Put(&cp)
			}
		}
		if err := LoadPricesReader(file, custom); err != nil {
			return operation.Result{}, moduleFailure(err)
		}
		reg = custom
	}
	prices := reg.All()
	rows := make([]map[string]any, 0, len(prices))
	for i := range prices {
		p := &prices[i]
		to := "open"
		if !p.EffectiveTo.IsZero() {
			to = p.EffectiveTo.UTC().Format("2006-01-02")
		}
		rows = append(rows, map[string]any{
			"model":          p.ModelDefinitionID,
			"currency":       p.Currency,
			"in":             p.MicrosPerMillionInputTokens,
			"out":            p.MicrosPerMillionOutputTokens,
			"cache":          p.MicrosPerMillionCacheTokens,
			"cache_write":    p.MicrosPerMillionCacheWriteTokens,
			"reasoning":      p.MicrosPerMillionReasoningTokens,
			"effective_from": p.EffectiveFrom.UTC().Format("2006-01-02"),
			"effective_to":   to,
			"rate":           fmt.Sprintf("%d%%", p.MaxReservationRate),
			"source":         p.Source,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) reconcile(ctx context.Context, call *operation.Call) (operation.Result, error) {
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		expired, err := o.ledger.ExpireStale(ctx)
		if err != nil {
			return operation.Result{}, err
		}
		reconciled, err := o.ledger.Reconcile(ctx)
		if err != nil {
			return operation.Result{}, err
		}
		o.logger.InfoContext(ctx, "usage reconcile complete",
			"component", "usage",
			"operation", "reconcile",
			"expired", expired,
			"reconciled", reconciled,
		)
		return operation.JSONResult(map[string]any{
			"expired":    expired,
			"reconciled": reconciled,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return committed, nil
}
