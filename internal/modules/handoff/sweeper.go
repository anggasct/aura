package handoff

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	DefaultSweepInterval  = 30 * time.Second
	DefaultTimeout        = 24 * time.Hour
	DefaultTimeoutMessage = "The owner hasn't answered yet. I'm here again"
	ActionTimeoutRelease  = "handoff_timeout_release"
)

type SweeperDeps struct {
	Store          Store
	Replies        ReplyStore
	LeaderGate     durable.LeaderGate
	Interval       time.Duration
	Timeout        time.Duration
	Deliver        func(ctx context.Context, handoff *Handoff, text string) error
	TimeoutMessage func(agentID string) string
	RecordAction   func(ctx context.Context, action string, handoff *Handoff, eventID string, at time.Time) error
	OnTimedOut     func(ctx context.Context, handoff *Handoff)
	Now            func() time.Time
	Logger         *slog.Logger
}

type Sweeper struct {
	store          Store
	replies        ReplyStore
	leaderGate     durable.LeaderGate
	interval       time.Duration
	timeout        time.Duration
	deliver        func(ctx context.Context, handoff *Handoff, text string) error
	timeoutMessage func(agentID string) string
	recordAction   func(ctx context.Context, action string, handoff *Handoff, eventID string, at time.Time) error
	onTimedOut     func(ctx context.Context, handoff *Handoff)
	now            func() time.Time
	logger         *slog.Logger
}

func NewSweeper(deps *SweeperDeps) (*Sweeper, error) {
	if deps == nil || deps.Store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff sweeper requires a store")
	}
	interval := deps.Interval
	if interval <= 0 {
		interval = DefaultSweepInterval
	}
	timeout := deps.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Sweeper{
		store:          deps.Store,
		replies:        deps.Replies,
		leaderGate:     deps.LeaderGate,
		interval:       interval,
		timeout:        timeout,
		deliver:        deps.Deliver,
		timeoutMessage: deps.TimeoutMessage,
		recordAction:   deps.RecordAction,
		onTimedOut:     deps.OnTimedOut,
		now:            now,
		logger:         logger,
	}, nil
}

func (s *Sweeper) Run(ctx context.Context) error {
	if s == nil {
		return fault.New(ErrorCodeUnavailable, "handoff sweeper is unavailable")
	}
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if _, err := s.SweepOnce(ctx); err != nil && ctx.Err() == nil {
				s.logger.WarnContext(ctx, "handoff timeout sweep failed", "component", "handoff", "error", err)
			}
		}
	}
}

func (s *Sweeper) SweepOnce(ctx context.Context) (int, error) {
	if s == nil || s.store == nil {
		return 0, fault.New(ErrorCodeUnavailable, "handoff sweeper is unavailable")
	}
	if s.leaderGate != nil {
		_, active, err := s.leaderGate.LeaderFencingEpoch(ctx)
		if err != nil {
			return 0, err
		}
		if !active {
			return 0, nil
		}
	}
	open, err := s.store.ListOpen(ctx)
	if err != nil {
		return 0, err
	}
	now := s.now().UTC()
	releasedCount := 0
	for i := range open {
		h := &open[i]
		if now.Before(h.OpenedAt.Add(s.timeout)) {
			continue
		}
		if s.replies != nil {
			replied, rErr := hasOwnerReplySince(ctx, s.replies, h.SessionID, h.OpenedAt)
			if rErr != nil {
				s.logger.WarnContext(ctx, "handoff reply check failed during sweep", "component", "handoff", "session_id", h.SessionID, "error", rErr)
				continue
			}
			if replied {
				continue
			}
		}
		released, ok, rErr := s.store.ReleaseTimeout(ctx, h.SessionID, now)
		if rErr != nil {
			s.logger.WarnContext(ctx, "handoff timeout release failed", "component", "handoff", "session_id", h.SessionID, "error", rErr)
			continue
		}
		if !ok {
			continue
		}
		releasedCount++
		notice := DefaultTimeoutMessage
		if s.timeoutMessage != nil {
			if resolved := strings.TrimSpace(s.timeoutMessage(released.AgentID)); resolved != "" {
				notice = resolved
			}
		}
		if s.deliver != nil {
			if dErr := s.deliver(ctx, &released, notice); dErr != nil {
				s.logger.WarnContext(ctx, "handoff timeout notice delivery failed", "component", "handoff", "session_id", released.SessionID, "error", dErr)
			}
		}
		if s.recordAction != nil {
			eventID := "timeout-" + released.SessionID + "-" + now.Format(time.RFC3339Nano)
			if aErr := s.recordAction(ctx, ActionTimeoutRelease, &released, eventID, now); aErr != nil {
				s.logger.WarnContext(ctx, "handoff timeout action audit failed", "component", "handoff", "session_id", released.SessionID, "error", aErr)
			}
		}
		if s.onTimedOut != nil {
			s.onTimedOut(ctx, &released)
		}
	}
	return releasedCount, nil
}

func hasOwnerReplySince(ctx context.Context, replies ReplyStore, sessionID string, since time.Time) (bool, error) {
	var after uint64
	for {
		batch, err := replies.List(ctx, sessionID, after, 100)
		if err != nil {
			return false, err
		}
		for i := range batch {
			if !batch[i].CreatedAt.Before(since) {
				return true, nil
			}
			after = batch[i].Sequence
		}
		if len(batch) < 100 {
			return false, nil
		}
	}
}
