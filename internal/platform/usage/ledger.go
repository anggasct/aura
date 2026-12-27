package usage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"strings"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/sqlite"
)

const (
	PoolChat            = "chat"
	PoolProactive       = "proactive"
	PoolSelfImprovement = "self_improvement"
	PoolReviewer        = "reviewer"
	PoolConsolidation   = "consolidation"
	PoolTelephony       = "telephony"
	PoolImageGen        = "image_gen"
	PoolTalk            = "talk"

	stateActive     = "active"
	stateSettled    = "settled"
	stateExpired    = "expired"
	stateReconciled = "reconciled"

	accountingReported   = "reported"
	accountingEstimated  = "estimated"
	accountingReconciled = "reconciled"
)

type capSnapshot struct {
	currency                  string
	dailyCap                  int64
	monthlyCap                int64
	proactiveDailyCap         int64
	proactiveMonthCap         int64
	selfImprovementDailyCap   int64
	selfImprovementMonthCap   int64
	reviewerDailyCap          int64
	reviewerMonthCap          int64
	consolidationDailyCap     int64
	consolidationMonthCap     int64
	telephonyDailyCap         int64
	telephonyMonthCap         int64
	imageGenDailyCap          int64
	imageGenMonthCap          int64
	imageGenDailyCount        int
	imageGenMaxMicrosPerImage int64
	imageGenMaxPerRequest     int
	talkDailyCap              int64
	talkMonthCap              int64
	reservationTTL            time.Duration
	principalCaps             map[string]int64
}

type Ledger struct {
	db     *sql.DB
	prices *PriceRegistry
	caps   atomic.Pointer[capSnapshot]
	loc    *time.Location
	now    func() time.Time
	logger *slog.Logger
}

type PoolCaps struct {
	ProactiveDailyMicros         int64
	ProactiveMonthlyMicros       int64
	SelfImprovementDailyMicros   int64
	SelfImprovementMonthlyMicros int64
	ReviewerDailyMicros          int64
	ReviewerMonthlyMicros        int64
	ConsolidationDailyMicros     int64
	ConsolidationMonthlyMicros   int64
	TelephonyDailyMicros         int64
	TelephonyMonthlyMicros       int64
	ImageGenDailyMicros          int64
	ImageGenMonthlyMicros        int64
	ImageGenDailyCount           int
	ImageGenMaxMicrosPerImage    int64
	ImageGenMaxPerRequest        int
	TalkDailyMicros              int64
	TalkMonthlyMicros            int64
}

type LedgerOptions struct {
	Prices           *PriceRegistry
	Currency         string
	DailyCapMicros   int64
	MonthlyCapMicros int64
	Pools            *PoolCaps
	ReservationTTL   time.Duration
	PrincipalCaps    map[string]int64
	Location         *time.Location
	Now              func() time.Time
	Logger           *slog.Logger
}

func buildCapSnapshot(opts *LedgerOptions) (*capSnapshot, error) {
	if opts == nil {
		opts = &LedgerOptions{}
	}
	var proactiveDaily, proactiveMonth, selfImprovementDaily, selfImprovementMonth, reviewerDaily, reviewerMonth, consolidationDaily, consolidationMonth, telephonyDaily, telephonyMonth, imageGenDaily, imageGenMonth, imageGenMaxPerImage, talkDaily, talkMonth int64
	var imageGenDailyCount, imageGenMaxPerRequest int
	if opts.Pools != nil {
		if opts.Pools.ProactiveDailyMicros < 0 || opts.Pools.ProactiveMonthlyMicros < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: proactive budget caps must not be negative", nil)
		}
		if opts.Pools.SelfImprovementDailyMicros < 0 || opts.Pools.SelfImprovementMonthlyMicros < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: self_improvement budget caps must not be negative", nil)
		}
		if opts.Pools.ReviewerDailyMicros < 0 || opts.Pools.ReviewerMonthlyMicros < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: reviewer budget caps must not be negative", nil)
		}
		if opts.Pools.ConsolidationDailyMicros < 0 || opts.Pools.ConsolidationMonthlyMicros < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: consolidation budget caps must not be negative", nil)
		}
		if opts.Pools.TelephonyDailyMicros < 0 || opts.Pools.TelephonyMonthlyMicros < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: telephony budget caps must not be negative", nil)
		}
		if opts.Pools.ImageGenDailyMicros < 0 || opts.Pools.ImageGenMonthlyMicros < 0 || opts.Pools.ImageGenMaxMicrosPerImage < 0 || opts.Pools.ImageGenDailyCount < 0 || opts.Pools.ImageGenMaxPerRequest < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: image_gen budget caps must not be negative", nil)
		}
		if opts.Pools.TalkDailyMicros < 0 || opts.Pools.TalkMonthlyMicros < 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: talk budget caps must not be negative", nil)
		}
		proactiveDaily = opts.Pools.ProactiveDailyMicros
		proactiveMonth = opts.Pools.ProactiveMonthlyMicros
		selfImprovementDaily = opts.Pools.SelfImprovementDailyMicros
		selfImprovementMonth = opts.Pools.SelfImprovementMonthlyMicros
		reviewerDaily = opts.Pools.ReviewerDailyMicros
		reviewerMonth = opts.Pools.ReviewerMonthlyMicros
		consolidationDaily = opts.Pools.ConsolidationDailyMicros
		consolidationMonth = opts.Pools.ConsolidationMonthlyMicros
		telephonyDaily = opts.Pools.TelephonyDailyMicros
		telephonyMonth = opts.Pools.TelephonyMonthlyMicros
		imageGenDaily = opts.Pools.ImageGenDailyMicros
		imageGenMonth = opts.Pools.ImageGenMonthlyMicros
		imageGenDailyCount = opts.Pools.ImageGenDailyCount
		imageGenMaxPerImage = opts.Pools.ImageGenMaxMicrosPerImage
		imageGenMaxPerRequest = opts.Pools.ImageGenMaxPerRequest
		talkDaily = opts.Pools.TalkDailyMicros
		talkMonth = opts.Pools.TalkMonthlyMicros
	}
	currency := opts.Currency
	if currency == "" {
		currency = "USD"
	}
	ttl := opts.ReservationTTL
	if ttl <= 0 {
		ttl = time.Hour
	}
	var principalCaps map[string]int64
	if len(opts.PrincipalCaps) > 0 {
		principalCaps = maps.Clone(opts.PrincipalCaps)
	}
	return &capSnapshot{
		currency:                  currency,
		dailyCap:                  opts.DailyCapMicros,
		monthlyCap:                opts.MonthlyCapMicros,
		proactiveDailyCap:         proactiveDaily,
		proactiveMonthCap:         proactiveMonth,
		selfImprovementDailyCap:   selfImprovementDaily,
		selfImprovementMonthCap:   selfImprovementMonth,
		reviewerDailyCap:          reviewerDaily,
		reviewerMonthCap:          reviewerMonth,
		consolidationDailyCap:     consolidationDaily,
		consolidationMonthCap:     consolidationMonth,
		telephonyDailyCap:         telephonyDaily,
		telephonyMonthCap:         telephonyMonth,
		imageGenDailyCap:          imageGenDaily,
		imageGenMonthCap:          imageGenMonth,
		imageGenDailyCount:        imageGenDailyCount,
		imageGenMaxMicrosPerImage: imageGenMaxPerImage,
		imageGenMaxPerRequest:     imageGenMaxPerRequest,
		talkDailyCap:              talkDaily,
		talkMonthCap:              talkMonth,
		reservationTTL:            ttl,
		principalCaps:             principalCaps,
	}, nil
}

func NewLedger(db *sql.DB, opts *LedgerOptions) (*Ledger, error) {
	if db == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: database handle must not be nil", nil)
	}
	if opts == nil {
		opts = &LedgerOptions{}
	}
	snap, err := buildCapSnapshot(opts)
	if err != nil {
		return nil, err
	}
	if opts.Prices == nil {
		opts.Prices = NewPriceRegistry()
	}
	if opts.Now == nil {
		opts.Now = func() time.Time { return time.Now().UTC() }
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	loc := opts.Location
	if loc == nil {
		loc = time.UTC
	}
	l := &Ledger{
		db:     db,
		prices: opts.Prices,
		loc:    loc,
		now:    opts.Now,
		logger: opts.Logger,
	}
	l.caps.Store(snap)
	return l, nil
}

func (l *Ledger) Location() *time.Location {
	if l == nil || l.loc == nil {
		return time.UTC
	}
	return l.loc
}

func (l *Ledger) WindowBounds(now time.Time) WindowBounds {
	return WindowFor(now, l.Location())
}

func (l *Ledger) ApplyCaps(opts *LedgerOptions) error {
	if l == nil {
		return codedError(ErrorCodeInvalidArgument, "usage: ledger must not be nil", nil)
	}
	snap, err := buildCapSnapshot(opts)
	if err != nil {
		return err
	}
	l.caps.Store(snap)
	return nil
}

func (l *Ledger) capSnapshot() *capSnapshot {
	if snap := l.caps.Load(); snap != nil {
		return snap
	}
	return &capSnapshot{currency: "USD", reservationTTL: time.Hour}
}

type ReserveRequest struct {
	InvocationID                string
	Attempt                     int
	ModelDefinitionID           string
	AgentID                     string
	PrincipalID                 string
	PrincipalClass              string
	BudgetPool                  string
	ScopeKey                    string
	ScopeCapMicros              int64
	ScopeUnpricedMaxRuns        int
	GroupKey                    string
	SessionID                   string
	KnownInputTokens            int64
	RequestedMaxOutputTokens    int64
	EstimatedAudioSeconds       int64
	EstimatedTTSChars           int64
	EstimatedVisionFrames       int64
	EstimatedTelephonySeconds   int64
	EstimatedImages             int
	ImageQuality                string
	ImageSize                   string
	CandidateModelDefinitionIDs []string
}

type Reservation struct {
	ID                 string
	InvocationID       string
	Attempt            int
	ModelDefinitionID  string
	AgentID            string
	BudgetPool         string
	ScopeKey           string
	GroupKey           string
	SessionID          string
	WindowDay          string
	WindowMonth        string
	ReservedCostMicros int64
	ReservedImages     int
	State              string
	ExpiresAt          time.Time
	CreatedAt          time.Time
}

func (l *Ledger) Reserve(ctx context.Context, req *ReserveRequest) (*Reservation, error) {
	if err := validateReserveRequest(req); err != nil {
		return nil, err
	}

	tx, err := beginTx(ctx, l.db, "reserve")
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if existing, ok, err := l.reservationByKey(ctx, tx, req.InvocationID, req.Attempt); err != nil {
		return nil, err
	} else if ok {
		return existing, nil
	}

	pool, err := normalizePool(req.BudgetPool)
	if err != nil {
		return nil, err
	}

	scopeKey := strings.TrimSpace(req.ScopeKey)
	isBotScope := IsBotScopeKey(scopeKey)
	scopeCapMicros, scopeCapFound, scopeEnabled, err := l.scopeCap(ctx, tx, scopeKey)
	if err != nil {
		return nil, err
	}
	if scopeCapFound && !scopeEnabled {
		return nil, refusalError(ErrorCodeScopeBudgetExceeded,
			fmt.Sprintf("usage: scope %q budget is disabled", scopeKey),
			BudgetRefusal{Reason: RefusalReasonScope, LimitMicros: scopeCapMicros})
	}
	if !scopeCapFound && scopeKey != "" && req.ScopeCapMicros > 0 {
		scopeCapMicros = req.ScopeCapMicros
		scopeCapFound = true
		scopeEnabled = true
	}
	scopeCapsActive := scopeCapFound && scopeEnabled && scopeCapMicros > 0

	groupKey := strings.TrimSpace(req.GroupKey)
	groupCapMicros, groupCapFound, err := l.groupCap(ctx, tx, groupKey)
	if err != nil {
		return nil, err
	}
	groupCapsActive := groupCapFound && groupCapMicros > 0

	caps := l.capSnapshot()
	now := l.now()
	bounds := l.WindowBounds(now)
	poolDailyCap, poolMonthlyCap, err := l.poolCaps(ctx, tx, pool)
	if err != nil {
		return nil, err
	}
	poolCapsActive := poolDailyCap > 0 || poolMonthlyCap > 0
	var price *Price
	if pool == PoolImageGen {
		if req.EstimatedImages <= 0 {
			return nil, codedError(ErrorCodeInvalidArgument, "usage: estimated_images must be positive for image_gen pool", nil)
		}
		if caps.imageGenMaxPerRequest > 0 && req.EstimatedImages > caps.imageGenMaxPerRequest {
			return nil, refusalError(ErrorCodePoolBudgetExceeded,
				fmt.Sprintf("usage: image_gen request count %d exceeds per-request cap %d", req.EstimatedImages, caps.imageGenMaxPerRequest),
				BudgetRefusal{Reason: RefusalReasonPool})
		}
		candidates := req.CandidateModelDefinitionIDs
		if len(candidates) == 0 {
			candidates = []string{req.ModelDefinitionID}
		}
		imageCapsActive := (caps.dailyCap > 0 || caps.monthlyCap > 0) || poolCapsActive || scopeCapsActive || caps.imageGenDailyCount > 0 || caps.imageGenMaxMicrosPerImage > 0 || caps.imageGenMaxPerRequest > 0
		for _, candID := range candidates {
			candPrice := l.prices.ResolveImagePrice(candID, req.ImageQuality, req.ImageSize, caps.currency, now)
			if candPrice == nil {
				if imageCapsActive {
					return nil, codedError(ErrorCodePriceNotFound,
						fmt.Sprintf("usage: no price for model definition %q in currency %q", candID, caps.currency), nil)
				}
				continue
			}
			if caps.imageGenMaxMicrosPerImage > 0 && candPrice.MicrosPerImage > caps.imageGenMaxMicrosPerImage {
				return nil, refusalError(ErrorCodePoolBudgetExceeded,
					fmt.Sprintf("usage: image_gen unit price %d exceeds per-image cap %d", candPrice.MicrosPerImage, caps.imageGenMaxMicrosPerImage),
					BudgetRefusal{Reason: RefusalReasonPool, LimitMicros: caps.imageGenMaxMicrosPerImage})
			}
			if price == nil || candPrice.MicrosPerImage > price.MicrosPerImage {
				price = candPrice
			}
		}
	} else {
		price, err = l.prices.At(req.ModelDefinitionID, caps.currency, now)
		if err != nil {
			return nil, err
		}
	}
	imageCapsActive := pool == PoolImageGen && (caps.imageGenDailyCount > 0 || caps.imageGenMaxMicrosPerImage > 0 || caps.imageGenMaxPerRequest > 0)
	unpriced := false
	if price == nil {
		if (caps.dailyCap > 0 || caps.monthlyCap > 0) || poolCapsActive || imageCapsActive || (scopeCapsActive && !isBotScope) {
			return nil, codedError(ErrorCodePriceNotFound,
				fmt.Sprintf("usage: no price for model definition %q in currency %q", req.ModelDefinitionID, caps.currency), nil)
		}
		unpriced = true
		price = &Price{Currency: caps.currency, MaxReservationRate: 100}
	}
	if pool == PoolImageGen && caps.imageGenMaxMicrosPerImage > 0 && price.MicrosPerImage > caps.imageGenMaxMicrosPerImage {
		return nil, refusalError(ErrorCodePoolBudgetExceeded,
			fmt.Sprintf("usage: image_gen unit price %d exceeds per-image cap %d", price.MicrosPerImage, caps.imageGenMaxMicrosPerImage),
			BudgetRefusal{Reason: RefusalReasonPool, LimitMicros: caps.imageGenMaxMicrosPerImage})
	}

	reserved := price.ReserveRequestCostMicros(req)
	reservedTokens := req.KnownInputTokens + req.RequestedMaxOutputTokens
	if req.EstimatedAudioSeconds > 0 || req.EstimatedTTSChars > 0 {
		reservedTokens += req.EstimatedAudioSeconds*100 + (req.EstimatedTTSChars+3)/4
	}
	day, month := bounds.Day, bounds.Month
	expiresAt := now.Add(caps.reservationTTL)

	if pool == PoolImageGen && caps.imageGenDailyCount > 0 {
		usedImages, err := l.imageGenDailyImages(ctx, tx, day)
		if err != nil {
			return nil, err
		}
		if usedImages+int64(req.EstimatedImages) > int64(caps.imageGenDailyCount) {
			return nil, refusalError(ErrorCodePoolBudgetExceeded,
				fmt.Sprintf("usage: image_gen daily image count %d exceeds cap %d", usedImages+int64(req.EstimatedImages), caps.imageGenDailyCount),
				BudgetRefusal{Reason: RefusalReasonPool, ResetsAt: bounds.DayReset})
		}
	}

	if !isBotScope {
		if limit := caps.principalCaps[req.PrincipalClass]; limit > 0 && req.PrincipalID != "" {
			used, err := l.principalTokens(ctx, tx, req.PrincipalID, day)
			if err != nil {
				return nil, err
			}
			if used+reservedTokens > limit {
				return nil, refusalError(ErrorCodeBudgetExceeded,
					fmt.Sprintf("usage: principal daily tokens %d exceed cap %d", used+reservedTokens, limit),
					BudgetRefusal{Reason: RefusalReasonPrincipal, ResetsAt: bounds.DayReset})
			}
		}
	}

	if poolCapsActive {
		poolDayUsed, poolMonthUsed, err := l.poolWindowUsed(ctx, tx, pool, day, month, reserved)
		if err != nil {
			return nil, err
		}
		if poolDailyCap > 0 && poolDayUsed > poolDailyCap {
			return nil, refusalError(ErrorCodePoolBudgetExceeded,
				fmt.Sprintf("usage: %s daily budget %d exceeds cap %d", pool, poolDayUsed, poolDailyCap),
				BudgetRefusal{Reason: RefusalReasonPool, LimitMicros: poolDailyCap, ResetsAt: bounds.DayReset})
		}
		if poolMonthlyCap > 0 && poolMonthUsed > poolMonthlyCap {
			return nil, refusalError(ErrorCodePoolBudgetExceeded,
				fmt.Sprintf("usage: %s monthly budget %d exceeds cap %d", pool, poolMonthUsed, poolMonthlyCap),
				BudgetRefusal{Reason: RefusalReasonPool, LimitMicros: poolMonthlyCap, ResetsAt: bounds.MonthReset})
		}
	}

	if scopeCapsActive || (isBotScope && req.ScopeUnpricedMaxRuns > 0) {
		if isBotScope && (unpriced || price.IsZeroRate()) {
			unpricedLimit := req.ScopeUnpricedMaxRuns
			if unpricedLimit <= 0 {
				unpricedLimit = DefaultBotUnpricedAnswers
			}
			usedRuns, err := l.scopeReservationCount(ctx, tx, scopeKey)
			if err != nil {
				return nil, err
			}
			if usedRuns+1 > int64(unpricedLimit) {
				return nil, refusalError(ErrorCodeScopeBudgetExceeded,
					fmt.Sprintf("usage: scope %q unpriced runs %d exceed cap %d", scopeKey, usedRuns+1, unpricedLimit),
					BudgetRefusal{Reason: RefusalReasonScope, ResetsAt: bounds.DayReset})
			}
		} else if scopeCapsActive {
			scopeBase, err := l.windowSum(ctx, tx, `r.scope_key = ?`, scopeKey)
			if err != nil {
				return nil, err
			}
			scopeUsed, err := addMicrosChecked(scopeBase, reserved)
			if err != nil {
				return nil, err
			}
			if scopeUsed > scopeCapMicros {
				refusal := BudgetRefusal{Reason: RefusalReasonScope, LimitMicros: scopeCapMicros}
				if isBotScope {
					refusal.ResetsAt = bounds.DayReset
				}
				return nil, refusalError(ErrorCodeScopeBudgetExceeded,
					fmt.Sprintf("usage: scope %q budget %d exceeds cap %d", scopeKey, scopeUsed, scopeCapMicros),
					refusal)
			}
		}
	}

	if groupCapsActive && !unpriced {
		groupBase, err := l.windowSum(ctx, tx, `r.group_key = ?`, groupKey)
		if err != nil {
			return nil, err
		}
		groupUsed, err := addMicrosChecked(groupBase, reserved)
		if err != nil {
			return nil, err
		}
		if groupUsed > groupCapMicros {
			return nil, refusalError(ErrorCodeGroupBudgetExceeded,
				fmt.Sprintf("usage: group %q budget %d exceeds cap %d", groupKey, groupUsed, groupCapMicros),
				BudgetRefusal{Reason: RefusalReasonGroup, LimitMicros: groupCapMicros})
		}
	}

	if caps.dailyCap > 0 || caps.monthlyCap > 0 {
		dayUsed, monthUsed, err := l.windowUsed(ctx, tx, day, month, reserved)
		if err != nil {
			return nil, err
		}
		if caps.dailyCap > 0 && dayUsed > caps.dailyCap {
			return nil, refusalError(ErrorCodeBudgetExceeded,
				fmt.Sprintf("usage: daily budget %d exceeds cap %d", dayUsed, caps.dailyCap),
				BudgetRefusal{Reason: RefusalReasonDaily, LimitMicros: caps.dailyCap, ResetsAt: bounds.DayReset})
		}
		if caps.monthlyCap > 0 && monthUsed > caps.monthlyCap {
			return nil, refusalError(ErrorCodeBudgetExceeded,
				fmt.Sprintf("usage: monthly budget %d exceeds cap %d", monthUsed, caps.monthlyCap),
				BudgetRefusal{Reason: RefusalReasonMonthly, LimitMicros: caps.monthlyCap, ResetsAt: bounds.MonthReset})
		}
	}

	id, err := randomID()
	if err != nil {
		return nil, err
	}
	invocationID := req.InvocationID
	attempt := req.Attempt
	sessionID := strings.TrimSpace(req.SessionID)
	_, err = tx.ExecContext(ctx, `
		INSERT INTO usage_reservation
			(id, invocation_id, attempt, model_definition_id, agent_id, principal_id, principal_class, budget_pool, scope_key, group_key, session_id, window_day, window_month,
			 reserved_cost_micros, reserved_tokens, reserved_images, state, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, invocationID, attempt, req.ModelDefinitionID, nullableAgent(req.AgentID), nullable(req.PrincipalID), nullable(req.PrincipalClass), pool, scopeKey, groupKey, sessionID, day, month,
		reserved, reservedTokens, req.EstimatedImages, stateActive, fmtTime(expiresAt), fmtTime(now), fmtTime(now),
	)
	if err != nil {
		if isUniqueViolation(err) {
			// A concurrent reservation for the same key won the insert; the
			// idempotent answer is that row, not a conflict. The in-tx
			// re-read can miss it under a deferred (read-committed)
			// snapshot, so fall back to the database outside the
			// transaction: the violation proves the winner committed, and a
			// fresh snapshot sees it. Note the read reuses the pool while
			// the transaction still holds a connection; a pool pinned to one
			// connection would deadlock, so a caller using MaxOpenConns(1)
			// must account for that.
			existing, rerr := reservationAfterConflict(
				func() (*Reservation, bool, error) { return l.reservationByKey(ctx, tx, invocationID, attempt) },
				func() (*Reservation, bool, error) { return l.reservationByKey(ctx, l.db, invocationID, attempt) },
			)
			if rerr != nil && !errors.Is(rerr, errReservationNotFound) {
				return nil, rerr
			}
			if existing != nil {
				return existing, nil
			}
			return nil, codedError(ErrorCodeReservationConflict,
				fmt.Sprintf("usage: reservation for invocation %q attempt %d already exists", invocationID, attempt), err)
		}
		return nil, fmt.Errorf("usage: insert reservation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("usage: commit reservation: %w", err)
	}
	return &Reservation{
		ID:                 id,
		InvocationID:       invocationID,
		Attempt:            attempt,
		ModelDefinitionID:  req.ModelDefinitionID,
		AgentID:            req.AgentID,
		BudgetPool:         pool,
		ScopeKey:           scopeKey,
		GroupKey:           groupKey,
		SessionID:          sessionID,
		WindowDay:          day,
		WindowMonth:        month,
		ReservedCostMicros: reserved,
		ReservedImages:     req.EstimatedImages,
		State:              stateActive,
		ExpiresAt:          expiresAt,
		CreatedAt:          now,
	}, nil
}

func reservationAfterConflict(lookupInTx, lookupOutside func() (*Reservation, bool, error)) (*Reservation, error) {
	if existing, ok, err := lookupInTx(); err != nil {
		return nil, err
	} else if ok {
		return existing, nil
	}
	if existing, ok, err := lookupOutside(); err != nil {
		return nil, err
	} else if ok {
		return existing, nil
	}
	return nil, errReservationNotFound
}

func settlementAfterConflict(lookupInTx, lookupOutside func() (*Settlement, error)) (*Settlement, error) {
	if winner, err := lookupInTx(); err == nil && winner != nil {
		return winner, nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if winner, err := lookupOutside(); err == nil && winner != nil {
		return winner, nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return nil, errSettlementNotFound
}

func nullableAgent(agentID string) any {
	if agentID == "" {
		return nil
	}
	return agentID
}

func (l *Ledger) reservationByKey(ctx context.Context, q queryer, invocationID string, attempt int) (r *Reservation, ok bool, err error) {
	var (
		row       Reservation
		expiresAt string
		createdAt string
	)
	err = q.QueryRowContext(ctx, `
		SELECT id, invocation_id, attempt, model_definition_id, COALESCE(agent_id, ''), budget_pool, scope_key, group_key, session_id, window_day, window_month,
			reserved_cost_micros, reserved_images, state, expires_at, created_at
		FROM usage_reservation WHERE invocation_id = ? AND attempt = ?`, invocationID, attempt).
		Scan(&row.ID, &row.InvocationID, &row.Attempt, &row.ModelDefinitionID, &row.AgentID, &row.BudgetPool, &row.ScopeKey, &row.GroupKey, &row.SessionID, &row.WindowDay, &row.WindowMonth,
			&row.ReservedCostMicros, &row.ReservedImages, &row.State, &expiresAt, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("usage: read reservation by key: %w", err)
	}
	if row.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresAt); err != nil {
		return nil, false, fmt.Errorf("usage: parse reservation expires_at: %w", err)
	}
	if row.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt); err != nil {
		return nil, false, fmt.Errorf("usage: parse reservation created_at: %w", err)
	}
	return &row, true, nil
}

func validateReserveRequest(req *ReserveRequest) error {
	if req.InvocationID == "" {
		return codedError(ErrorCodeInvalidArgument, "usage: invocation_id must not be empty", nil)
	}
	if req.Attempt < 0 {
		return codedError(ErrorCodeInvalidArgument, "usage: attempt must not be negative", nil)
	}
	if req.ModelDefinitionID == "" {
		return codedError(ErrorCodeInvalidArgument, "usage: model_definition_id must not be empty", nil)
	}
	if req.KnownInputTokens < 0 || req.RequestedMaxOutputTokens < 0 || req.EstimatedAudioSeconds < 0 || req.EstimatedTTSChars < 0 || req.EstimatedVisionFrames < 0 || req.EstimatedTelephonySeconds < 0 || req.EstimatedImages < 0 {
		return codedError(ErrorCodeInvalidArgument, "usage: token counts must not be negative", nil)
	}
	if req.ScopeCapMicros < 0 || req.ScopeUnpricedMaxRuns < 0 {
		return codedError(ErrorCodeInvalidArgument, "usage: scope cap must not be negative", nil)
	}
	if _, err := normalizePool(req.BudgetPool); err != nil {
		return err
	}
	return nil
}

type SettleRequest struct {
	ReservationID           string
	ProviderUsageID         string
	ActualModelDefinitionID string
	ImageQuality            string
	ImageSize               string
	Usage                   Usage
	UsageJSON               json.RawMessage
}

type Settlement struct {
	ID            string
	ReservationID string
	CostMicros    int64
	Accounting    string
	PriceVersion  string
}

func (l *Ledger) Settle(ctx context.Context, req *SettleRequest) (*Settlement, error) {
	if req == nil {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: settle request must not be nil", nil)
	}
	if req.ReservationID == "" {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: reservation_id must not be empty", nil)
	}
	if !req.Usage.valid() {
		return nil, codedError(ErrorCodeInvalidArgument, "usage: usage token counts must not be negative", nil)
	}
	now := l.now()

	tx, err := beginTx(ctx, l.db, "settle")
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var existing Settlement
	var existingProviderUsage sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT id, reservation_id, cost_micros, accounting, price_version, provider_usage_id
		FROM usage_entry WHERE reservation_id = ?`, req.ReservationID).
		Scan(&existing.ID, &existing.ReservationID, &existing.CostMicros, &existing.Accounting, &existing.PriceVersion, &existingProviderUsage)
	if err == nil {
		if req.ProviderUsageID != "" && existingProviderUsage.Valid && req.ProviderUsageID != existingProviderUsage.String {
			return nil, codedError(ErrorCodeUsageMismatch,
				fmt.Sprintf("usage: reservation %q settled with provider usage %q, got %q",
					req.ReservationID, existingProviderUsage.String, req.ProviderUsageID), nil)
		}
		return &existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("usage: read existing settlement: %w", err)
	}

	var (
		state             string
		modelDefinitionID string
		budgetPool        string
		reserved          int64
	)
	err = tx.QueryRowContext(ctx, `
		SELECT state, model_definition_id, budget_pool, reserved_cost_micros
		FROM usage_reservation WHERE id = ?`, req.ReservationID).
		Scan(&state, &modelDefinitionID, &budgetPool, &reserved)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, codedError(ErrorCodeReservationNotFound,
			fmt.Sprintf("usage: reservation %q not found", req.ReservationID), nil)
	}
	if err != nil {
		return nil, fmt.Errorf("usage: read reservation: %w", err)
	}
	if state == stateSettled || state == stateReconciled {
		return nil, codedError(ErrorCodeReservationConflict,
			fmt.Sprintf("usage: reservation %q is already %s", req.ReservationID, state), nil)
	}

	pricingModelID := modelDefinitionID
	if actual := strings.TrimSpace(req.ActualModelDefinitionID); actual != "" {
		pricingModelID = actual
	}
	var price *Price
	if budgetPool == PoolImageGen {
		price = l.prices.ResolveImagePrice(pricingModelID, req.ImageQuality, req.ImageSize, l.capSnapshot().currency, now)
	} else {
		price, err = l.prices.At(pricingModelID, l.capSnapshot().currency, now)
	}
	if err != nil {
		return nil, err
	}

	accounting := accountingReported
	var cost int64
	switch {
	case price == nil || price.Currency == "":
		accounting = accountingEstimated
		cost = reserved
	case price.IsZeroRate():
		cost = 0
	default:
		cost = price.CostMicros(&req.Usage)
		hasMediaUnits := req.Usage.AudioSeconds > 0 || req.Usage.TTSCharacters > 0 || req.Usage.VisionFrames > 0 || req.Usage.GeneratedImages > 0 || budgetPool == PoolImageGen
		if cost <= 0 && !hasMediaUnits {
			accounting = accountingEstimated
			cost = reserved
		}
	}

	entryID, err := randomID()
	if err != nil {
		return nil, err
	}
	usageJSON := req.UsageJSON
	if budgetPool == PoolImageGen {
		usageJSON = mergeGeneratedImagesUsageJSON(usageJSON, req.Usage.GeneratedImages)
	} else if len(usageJSON) == 0 {
		if req.Usage.AudioSeconds > 0 || req.Usage.TTSCharacters > 0 || req.Usage.VisionFrames > 0 || req.Usage.GeneratedImages > 0 {
			if encoded, mErr := json.Marshal(struct {
				AudioSeconds    int64 `json:"audio_seconds,omitempty"`
				TTSCharacters   int64 `json:"tts_characters,omitempty"`
				VisionFrames    int64 `json:"vision_frames,omitempty"`
				GeneratedImages int64 `json:"generated_images,omitempty"`
			}{
				AudioSeconds:    req.Usage.AudioSeconds,
				TTSCharacters:   req.Usage.TTSCharacters,
				VisionFrames:    req.Usage.VisionFrames,
				GeneratedImages: req.Usage.GeneratedImages,
			}); mErr == nil {
				usageJSON = encoded
			}
		}
		if len(usageJSON) == 0 {
			usageJSON = json.RawMessage("{}")
		}
	}
	providerUsageID := req.ProviderUsageID
	_, err = tx.ExecContext(ctx, `
		INSERT INTO usage_entry
			(id, reservation_id, provider_usage_id, input_tokens, output_tokens,
			 usage_json, cost_micros, accounting, price_version, recorded_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entryID, req.ReservationID, nullable(providerUsageID),
		req.Usage.InputTokens, req.Usage.OutputTokens,
		string(usageJSON), cost, accounting, priceVersion(price), fmtTime(now),
	)
	if err != nil {
		if isUniqueViolation(err) {
			winner, rerr := settlementAfterConflict(
				func() (*Settlement, error) {
					var w Settlement
					if err := tx.QueryRowContext(ctx, `
						SELECT id, reservation_id, cost_micros, accounting, price_version
						FROM usage_entry WHERE reservation_id = ?`, req.ReservationID).
						Scan(&w.ID, &w.ReservationID, &w.CostMicros, &w.Accounting, &w.PriceVersion); err != nil {
						return nil, err
					}
					return &w, nil
				},
				func() (*Settlement, error) {
					var w Settlement
					if err := l.db.QueryRowContext(ctx, `
						SELECT id, reservation_id, cost_micros, accounting, price_version
						FROM usage_entry WHERE reservation_id = ?`, req.ReservationID).
						Scan(&w.ID, &w.ReservationID, &w.CostMicros, &w.Accounting, &w.PriceVersion); err != nil {
						return nil, err
					}
					return &w, nil
				},
			)
			if rerr != nil && !errors.Is(rerr, errSettlementNotFound) {
				return nil, rerr
			}
			if winner != nil {
				return winner, nil
			}
			return nil, codedError(ErrorCodeReservationConflict,
				fmt.Sprintf("usage: reservation %q already settled", req.ReservationID), err)
		}
		return nil, fmt.Errorf("usage: insert settlement: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE usage_reservation SET state = ?, model_definition_id = ?, updated_at = ? WHERE id = ?`,
		stateSettled, pricingModelID, fmtTime(now), req.ReservationID); err != nil {
		return nil, fmt.Errorf("usage: settle reservation: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("usage: commit settlement: %w", err)
	}
	return &Settlement{
		ID:            entryID,
		ReservationID: req.ReservationID,
		CostMicros:    cost,
		Accounting:    accounting,
		PriceVersion:  priceVersion(price),
	}, nil
}

func (l *Ledger) Release(ctx context.Context, reservationID string) error {
	if strings.TrimSpace(reservationID) == "" {
		return nil
	}
	now := l.now().UTC()
	_, err := l.db.ExecContext(ctx,
		`UPDATE usage_reservation SET state = ?, updated_at = ? WHERE id = ? AND state = ?`,
		stateReconciled, fmtTime(now), reservationID, stateActive)
	if err != nil {
		return fmt.Errorf("usage: release reservation: %w", err)
	}
	return nil
}

func (l *Ledger) ExpireStale(ctx context.Context) (int, error) {
	res, err := sqlite.Conn(ctx, l.db).ExecContext(ctx, `
		UPDATE usage_reservation SET state = ?, updated_at = ?
		WHERE state = ? AND expires_at <= ?`,
		stateExpired, fmtTime(l.now()), stateActive, fmtTime(l.now()))
	if err != nil {
		return 0, fmt.Errorf("usage: expire stale reservations: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("usage: read expired count: %w", err)
	}
	return int(n), nil
}

func (l *Ledger) Reconcile(ctx context.Context) (int, error) {
	res, err := sqlite.Conn(ctx, l.db).ExecContext(ctx, `
		UPDATE usage_reservation SET state = ?, updated_at = ?
		WHERE state = ?`,
		stateReconciled, fmtTime(l.now()), stateExpired)
	if err != nil {
		return 0, fmt.Errorf("usage: reconcile reservations: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("usage: read reconciled count: %w", err)
	}
	return int(n), nil
}

type WindowUsage struct {
	Day        string
	Month      string
	UsedMicros int64
}

func (l *Ledger) WindowUsage(ctx context.Context, day, month string) (int64, error) {
	var used int64
	err := l.db.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN e.id IS NOT NULL THEN e.cost_micros ELSE r.reserved_cost_micros END), 0)
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE r.window_day = ? AND r.window_month = ? AND r.state IN (?, ?, ?)`,
		day, month, stateActive, stateExpired, stateSettled).Scan(&used)
	if err != nil {
		return 0, fmt.Errorf("usage: read window usage: %w", err)
	}
	return used, nil
}

func (l *Ledger) PrincipalTokensToday(ctx context.Context, principalID string) (int64, error) {
	bounds := l.WindowBounds(l.now())
	return l.principalTokens(ctx, l.db, principalID, bounds.Day)
}

func (l *Ledger) principalTokens(ctx context.Context, q queryer, principalID, day string) (int64, error) {
	var used int64
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(
			CASE
				WHEN e.id IS NOT NULL THEN
					CASE
						WHEN e.input_tokens + e.output_tokens > 0 THEN e.input_tokens + e.output_tokens
						ELSE COALESCE(CAST(json_extract(e.usage_json, '$.audio_seconds') AS INTEGER), 0) * 100
							+ (COALESCE(CAST(json_extract(e.usage_json, '$.tts_characters') AS INTEGER), 0) + 3) / 4
					END
				ELSE r.reserved_tokens
			END
		), 0)
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE r.principal_id = ? AND r.window_day = ? AND r.state IN (?, ?, ?)`,
		principalID, day, stateActive, stateExpired, stateSettled).Scan(&used)
	if err != nil {
		return 0, fmt.Errorf("usage: read principal tokens: %w", err)
	}
	return used, nil
}

func normalizePool(pool string) (string, error) {
	switch pool {
	case "", PoolChat:
		return PoolChat, nil
	case PoolProactive:
		return PoolProactive, nil
	case PoolSelfImprovement:
		return PoolSelfImprovement, nil
	case PoolReviewer:
		return PoolReviewer, nil
	case PoolConsolidation:
		return PoolConsolidation, nil
	case PoolTelephony:
		return PoolTelephony, nil
	case PoolImageGen:
		return PoolImageGen, nil
	case PoolTalk:
		return PoolTalk, nil
	default:
		return "", codedError(ErrorCodeInvalidArgument, fmt.Sprintf("usage: unknown budget pool %q", pool), nil)
	}
}

func isCappedPool(pool string) bool {
	return pool == PoolProactive || pool == PoolSelfImprovement || pool == PoolReviewer || pool == PoolConsolidation || pool == PoolTelephony || pool == PoolImageGen || pool == PoolTalk
}

func (l *Ledger) EstimateImageCostMicros(modelDefinitionID, quality, size string, count int) int64 {
	if l == nil || count <= 0 {
		return 0
	}
	price := l.prices.ResolveImagePrice(modelDefinitionID, quality, size, l.capSnapshot().currency, l.now())
	if price == nil {
		return 0
	}
	return price.CostMicros(&Usage{GeneratedImages: int64(count)})
}

func mergeGeneratedImagesUsageJSON(existing json.RawMessage, generatedImages int64) json.RawMessage {
	merged := map[string]any{}
	if len(existing) > 0 {
		if err := json.Unmarshal(existing, &merged); err != nil {
			merged = map[string]any{"provider_usage": string(existing)}
		}
	}
	merged["generated_images"] = generatedImages
	encoded, err := json.Marshal(merged)
	if err != nil {
		return json.RawMessage(fmt.Sprintf(`{"generated_images":%d}`, generatedImages))
	}
	return encoded
}

func (l *Ledger) imageGenDailyImages(ctx context.Context, q queryer, day string) (int64, error) {
	var used int64
	err := q.QueryRowContext(ctx, `
		SELECT COALESCE(SUM(
			CASE
				WHEN e.id IS NOT NULL THEN COALESCE(CAST(json_extract(e.usage_json, '$.generated_images') AS INTEGER), r.reserved_images)
				ELSE r.reserved_images
			END
		), 0)
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE r.budget_pool = ? AND r.window_day = ? AND r.state IN (?, ?, ?)`,
		PoolImageGen, day, stateActive, stateExpired, stateSettled).Scan(&used)
	if err != nil {
		return 0, fmt.Errorf("usage: read image_gen daily image count: %w", err)
	}
	return used, nil
}

func (l *Ledger) defaultPoolCaps(pool string) (dailyCap, monthlyCap int64) {
	caps := l.capSnapshot()
	switch pool {
	case PoolProactive:
		return caps.proactiveDailyCap, caps.proactiveMonthCap
	case PoolSelfImprovement:
		return caps.selfImprovementDailyCap, caps.selfImprovementMonthCap
	case PoolReviewer:
		return caps.reviewerDailyCap, caps.reviewerMonthCap
	case PoolConsolidation:
		return caps.consolidationDailyCap, caps.consolidationMonthCap
	case PoolTelephony:
		return caps.telephonyDailyCap, caps.telephonyMonthCap
	case PoolImageGen:
		return caps.imageGenDailyCap, caps.imageGenMonthCap
	case PoolTalk:
		return caps.talkDailyCap, caps.talkMonthCap
	default:
		return 0, 0
	}
}

func (l *Ledger) capsEnabled() bool {
	caps := l.capSnapshot()
	return caps.dailyCap > 0 || caps.monthlyCap > 0
}

func (l *Ledger) capsEnabledForPool(ctx context.Context, pool string) bool {
	if l.capsEnabled() {
		return true
	}
	normalized, err := normalizePool(pool)
	if err != nil || !isCappedPool(normalized) {
		return false
	}
	dailyCap, monthlyCap, err := l.poolCaps(ctx, sqlite.Conn(ctx, l.db), normalized)
	if err != nil {
		defDaily, defMonth := l.defaultPoolCaps(normalized)
		return defDaily > 0 || defMonth > 0
	}
	return dailyCap > 0 || monthlyCap > 0
}

func (l *Ledger) capsEnabledForScope(ctx context.Context, pool, scopeKey string, scopeCapMicros int64) bool {
	if l.capsEnabledForPool(ctx, pool) {
		return true
	}
	trimmed := strings.TrimSpace(scopeKey)
	if trimmed == "" {
		return false
	}
	if scopeCapMicros > 0 || IsBotScopeKey(trimmed) {
		return true
	}
	_, found, _, err := l.scopeCap(ctx, sqlite.Conn(ctx, l.db), trimmed)
	if err != nil {
		return true
	}
	return found
}

func (l *Ledger) scopeReservationCount(ctx context.Context, q queryer, scopeKey string) (int64, error) {
	var count int64
	if err := q.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM usage_reservation
		WHERE scope_key = ? AND state IN (?, ?, ?)`,
		scopeKey, stateActive, stateExpired, stateSettled).Scan(&count); err != nil {
		return 0, fmt.Errorf("usage: count scope reservations: %w", err)
	}
	return count, nil
}

func (l *Ledger) scopeCap(ctx context.Context, q queryer, scopeKey string) (capMicros int64, found, enabled bool, err error) {
	if scopeKey == "" {
		return 0, false, false, nil
	}
	var enabledInt int
	err = q.QueryRowContext(ctx, `
		SELECT cap_micros, enabled FROM usage_scope_cap WHERE scope_key = ?`, scopeKey).
		Scan(&capMicros, &enabledInt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, false, nil
	}
	if err != nil {
		return 0, false, false, fmt.Errorf("usage: read scope cap: %w", err)
	}
	return capMicros, true, enabledInt == 1, nil
}

func (l *Ledger) groupCap(ctx context.Context, q queryer, groupKey string) (capMicros int64, found bool, err error) {
	if groupKey == "" {
		return 0, false, nil
	}
	err = q.QueryRowContext(ctx, `
		SELECT cap_micros FROM usage_group_cap WHERE group_key = ?`, groupKey).
		Scan(&capMicros)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("usage: read group cap: %w", err)
	}
	return capMicros, true, nil
}

func (l *Ledger) poolCaps(ctx context.Context, q queryer, pool string) (dailyCap, monthlyCap int64, err error) {
	if !isCappedPool(pool) {
		return 0, 0, nil
	}
	err = q.QueryRowContext(ctx, `
		SELECT daily_cap_micros, monthly_cap_micros FROM usage_pool_cap WHERE pool = ?`, pool).
		Scan(&dailyCap, &monthlyCap)
	if errors.Is(err, sql.ErrNoRows) {
		defDaily, defMonth := l.defaultPoolCaps(pool)
		return defDaily, defMonth, nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("usage: read pool cap: %w", err)
	}
	return dailyCap, monthlyCap, nil
}

func addMicrosChecked(base, delta int64) (int64, error) {
	if base < 0 || delta < 0 || math.MaxInt64-base < delta {
		return 0, codedError(ErrorCodeInvalidArgument, "usage: budget calculation overflow", nil)
	}
	return base + delta, nil
}

func (l *Ledger) poolWindowUsed(ctx context.Context, q queryer, pool, day, month string, pending int64) (dayUsed, monthUsed int64, err error) {
	dayBase, err := l.windowSum(ctx, q, `r.budget_pool = ? AND r.window_day = ? AND r.window_month = ?`, pool, day, month)
	if err != nil {
		return 0, 0, err
	}
	monthBase, err := l.windowSum(ctx, q, `r.budget_pool = ? AND r.window_month = ?`, pool, month)
	if err != nil {
		return 0, 0, err
	}
	dayUsed, err = addMicrosChecked(dayBase, pending)
	if err != nil {
		return 0, 0, err
	}
	monthUsed, err = addMicrosChecked(monthBase, pending)
	if err != nil {
		return 0, 0, err
	}
	return dayUsed, monthUsed, nil
}

func (l *Ledger) windowUsed(ctx context.Context, q queryer, day, month string, pending int64) (dayUsed, monthUsed int64, err error) {
	dayBase, err := l.windowSum(ctx, q, `r.window_day = ? AND r.window_month = ?`, day, month)
	if err != nil {
		return 0, 0, err
	}
	monthBase, err := l.windowSum(ctx, q, `r.window_month = ?`, month)
	if err != nil {
		return 0, 0, err
	}
	dayUsed, err = addMicrosChecked(dayBase, pending)
	if err != nil {
		return 0, 0, err
	}
	monthUsed, err = addMicrosChecked(monthBase, pending)
	if err != nil {
		return 0, 0, err
	}
	return dayUsed, monthUsed, nil
}

func (l *Ledger) windowSum(ctx context.Context, q queryer, where string, args ...any) (int64, error) {
	var used int64
	query := `
		SELECT COALESCE(SUM(CASE WHEN e.id IS NOT NULL THEN e.cost_micros ELSE r.reserved_cost_micros END), 0)
		FROM usage_reservation r
		LEFT JOIN usage_entry e ON e.reservation_id = r.id
		WHERE ` + where + ` AND r.state IN (?, ?, ?)`
	args = append(args, stateActive, stateExpired, stateSettled)
	if err := q.QueryRowContext(ctx, query, args...).Scan(&used); err != nil {
		return 0, fmt.Errorf("usage: read window usage: %w", err)
	}
	return used, nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func fmtTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func priceVersion(p *Price) string {
	if p == nil {
		return ""
	}
	return p.EffectiveFrom.UTC().Format("2006-01-02")
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func randomID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("usage: generate id: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
