package handoff

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

var ErrNoTarget = errors.New("handoff: no target")

type Target struct {
	Channel   string
	Account   string
	ChannelID string
	ThreadID  string
}

type Notifier interface {
	NotifyHandoff(ctx context.Context, sessionID, reason string) (Target, error)
}

type Service struct {
	handoffs  Store
	notifiers []Notifier
	now       func() time.Time
}

func NewService(handoffs Store, notifiers []Notifier, now func() time.Time) (*Service, error) {
	if handoffs == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff store must not be nil")
	}
	if now == nil {
		now = time.Now
	}
	return &Service{handoffs: handoffs, notifiers: slices.Clone(notifiers), now: now}, nil
}

func (s *Service) OpenHandoff(ctx context.Context, request *Request) error {
	if request == nil {
		return fault.New(ErrorCodeInvalidArgument, "handoff request must not be nil")
	}
	for _, notifier := range s.notifiers {
		target, err := notifier.NotifyHandoff(ctx, request.SessionID, request.Reason)
		if errors.Is(err, ErrNoTarget) {
			continue
		}
		if err != nil {
			return err
		}
		return s.handoffs.Open(ctx, &Handoff{
			SessionID:      request.SessionID,
			Reason:         request.Reason,
			PrincipalID:    request.PrincipalID,
			AgentID:        request.AgentID,
			Account:        target.Account,
			Channel:        target.Channel,
			ReplyChannelID: target.ChannelID,
			ReplyThreadID:  target.ThreadID,
			OpenedAt:       s.now().UTC(),
		})
	}
	return fault.New(ErrorCodeUnavailable, "handoff: no channel knows where this session's requester is")
}

func (s *Service) TakeOver(ctx context.Context, handoff *Handoff) error {
	if s == nil || s.handoffs == nil {
		return fault.New(ErrorCodeUnavailable, "handoff service is unavailable")
	}
	if handoff == nil {
		return fault.New(ErrorCodeInvalidArgument, "handoff must not be nil")
	}
	cp := *handoff
	if cp.Reason == "" {
		cp.Reason = "owner_takeover"
	}
	if cp.OpenedAt.IsZero() {
		cp.OpenedAt = s.now().UTC()
	}
	return s.handoffs.Open(ctx, &cp)
}

type Gate struct {
	handoffs   Store
	replies    ReplyStore
	timeout    time.Duration
	now        func() time.Time
	onTimedOut func(ctx context.Context, handoff *Handoff)
}

type GateOptions struct {
	Store      Store
	Replies    ReplyStore
	Timeout    time.Duration
	Now        func() time.Time
	OnTimedOut func(ctx context.Context, handoff *Handoff)
}

func NewGate(handoffs Store, timeout time.Duration, now func() time.Time) (*Gate, error) {
	return NewGateWithReplies(handoffs, nil, timeout, now)
}

func NewGateWithReplies(handoffs Store, replies ReplyStore, timeout time.Duration, now func() time.Time) (*Gate, error) {
	return NewGateWithOptions(&GateOptions{
		Store:   handoffs,
		Replies: replies,
		Timeout: timeout,
		Now:     now,
	})
}

func NewGateWithOptions(opts *GateOptions) (*Gate, error) {
	if opts == nil || opts.Store == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "handoff store must not be nil")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Gate{
		handoffs:   opts.Store,
		replies:    opts.Replies,
		timeout:    opts.Timeout,
		now:        now,
		onTimedOut: opts.OnTimedOut,
	}, nil
}

func (g *Gate) Check(ctx context.Context, sessionID string) (string, error) {
	now := g.now().UTC()
	handoff, found, err := g.handoffs.Get(ctx, sessionID)
	if err != nil || !found || !handoff.ReleasedAt.IsZero() {
		return StateNone, err
	}
	if now.Before(handoff.OpenedAt.Add(g.timeout)) {
		return StateOpen, nil
	}
	if g.replies != nil {
		replied, rErr := hasOwnerReplySince(ctx, g.replies, sessionID, handoff.OpenedAt)
		if rErr != nil {
			return StateOpen, rErr
		}
		if replied {
			return StateOpen, nil
		}
	}
	released, ok, err := g.handoffs.ReleaseTimeout(ctx, sessionID, now)
	if err != nil || !ok {
		return StateNone, err
	}
	if g.onTimedOut != nil {
		g.onTimedOut(ctx, &released)
	}
	return StateExpired, nil
}
