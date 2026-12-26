package halt

import (
	"context"
	"sync"
	"time"
)

const DefaultStopTimeout = 5 * time.Second

type Gate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type CompositeGate struct {
	ownerStore *Store
	mu         sync.RWMutex
	secondary  Gate
}

func NewCompositeGate(ownerStore *Store, secondary Gate) *CompositeGate {
	return &CompositeGate{
		ownerStore: ownerStore,
		secondary:  secondary,
	}
}

func (g *CompositeGate) AttachSecondary(secondary Gate) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.secondary = secondary
	g.mu.Unlock()
}

func (g *CompositeGate) IsHalted(ctx context.Context, ownerID string) (bool, error) {
	if g == nil {
		return true, Errorf(ErrorCodeUnavailable, "halt gate is not initialized")
	}
	if g.ownerStore != nil {
		halted, err := g.ownerStore.IsHalted(ctx, ownerID)
		if err != nil {
			return true, err
		}
		if halted {
			return true, nil
		}
	}
	g.mu.RLock()
	sec := g.secondary
	g.mu.RUnlock()
	if sec != nil {
		return sec.IsHalted(ctx, ownerID)
	}
	return false, nil
}

func Check(ctx context.Context, gate Gate, ownerID string) error {
	if gate == nil {
		return nil
	}
	halted, err := gate.IsHalted(ctx, ownerID)
	if err != nil || halted {
		return Errorf(ErrorCodeAuraStopped, "%s", OwnerStoppedReply)
	}
	return nil
}

type Canceller interface {
	CancelAll(ctx context.Context, ownerID, reason string) StopResult
}

type WaitingLister interface {
	ListWaiting(ctx context.Context, ownerID string) []WaitingItem
}

type ConstitutionBridge interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
	Halt(ctx context.Context, ownerID, reason string) error
	Resume(ctx context.Context, ownerID string) (stillHalted bool, err error)
}

type Status struct {
	Halted                  bool       `json:"halted"`
	OwnerHalted             bool       `json:"owner_halted"`
	ConstitutionHalted      bool       `json:"constitution_halted"`
	HaltedAt                string     `json:"at,omitempty"`
	HaltedOn                string     `json:"on,omitempty"`
	Reason                  string     `json:"reason,omitempty"`
	Ended                   []StopItem `json:"ended"`
}

type ServiceOptions struct {
	Store        *Store
	Gate         *CompositeGate
	Canceller    Canceller
	Waiting      WaitingLister
	Constitution ConstitutionBridge
	StopTimeout  time.Duration
	OnChange     func(ctx context.Context, ownerID string)
}

type Service struct {
	store       *Store
	gate        *CompositeGate
	canceller   Canceller
	waiting     WaitingLister
	stopTimeout time.Duration
	onChange    func(ctx context.Context, ownerID string)

	mu           sync.RWMutex
	constitution ConstitutionBridge
}

func NewService(opts ServiceOptions) (*Service, error) {
	if opts.Store == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "halt service requires a store")
	}
	gate := opts.Gate
	if gate == nil {
		gate = NewCompositeGate(opts.Store, opts.Constitution)
	}
	timeout := opts.StopTimeout
	if timeout <= 0 {
		timeout = DefaultStopTimeout
	}
	return &Service{
		store:        opts.Store,
		gate:         gate,
		canceller:    opts.Canceller,
		waiting:      opts.Waiting,
		constitution: opts.Constitution,
		stopTimeout:  timeout,
		onChange:     opts.OnChange,
	}, nil
}

func (s *Service) Gate() *CompositeGate {
	if s == nil {
		return nil
	}
	return s.gate
}

func (s *Service) AttachConstitution(bridge ConstitutionBridge) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.constitution = bridge
	s.mu.Unlock()
	if s.gate != nil {
		s.gate.AttachSecondary(bridge)
	}
}

func (s *Service) IsHalted(ctx context.Context, ownerID string) (bool, error) {
	if s == nil || s.gate == nil {
		return true, Errorf(ErrorCodeUnavailable, "halt service is not initialized")
	}
	return s.gate.IsHalted(ctx, ownerID)
}

func (s *Service) Stop(ctx context.Context, ownerID, haltedOn, reason string) (StopResult, error) {
	if s == nil || s.store == nil {
		return StopResult{}, Errorf(ErrorCodeUnavailable, "halt service is not initialized")
	}
	owner := normalizeOwnerID(ownerID)
	if _, err := s.store.SetHalted(ctx, owner, haltedOn, reason); err != nil {
		return StopResult{}, err
	}

	var result StopResult
	result.Ended = []StopItem{}
	result.Failed = []StopFailure{}

	s.mu.RLock()
	constBridge := s.constitution
	s.mu.RUnlock()
	if constBridge != nil {
		if err := constBridge.Halt(ctx, owner, reason); err != nil {
			result.Failed = append(result.Failed, StopFailure{
				Kind:   "constitution",
				Label:  "Signed constitution stop",
				Reason: err.Error(),
			})
		}
	}

	if s.canceller != nil {
		cancelCtx, cancel := context.WithTimeout(ctx, s.stopTimeout)
		defer cancel()
		cRes := s.canceller.CancelAll(cancelCtx, owner, reason)
		result.Ended = append(result.Ended, cRes.Ended...)
		result.Failed = append(result.Failed, cRes.Failed...)
	}

	if err := s.store.UpdateResult(ctx, owner, result); err != nil {
		return result, err
	}
	if s.onChange != nil {
		s.onChange(ctx, owner)
	}
	return result, nil
}

func (s *Service) Resume(ctx context.Context, ownerID string) (ResumeResult, error) {
	if s == nil || s.store == nil {
		return ResumeResult{}, Errorf(ErrorCodeUnavailable, "halt service is not initialized")
	}
	owner := normalizeOwnerID(ownerID)
	if _, err := s.store.SetResumed(ctx, owner); err != nil {
		return ResumeResult{}, err
	}

	out := ResumeResult{
		Waiting: []WaitingItem{},
	}

	s.mu.RLock()
	constBridge := s.constitution
	s.mu.RUnlock()
	if constBridge != nil {
		constHalted, cErr := constBridge.IsHalted(ctx, owner)
		if cErr != nil {
			out.ConstitutionStillHalted = true
		} else if constHalted {
			stillHalted, rErr := constBridge.Resume(ctx, owner)
			if rErr != nil || stillHalted {
				out.ConstitutionStillHalted = true
			}
		}
	}

	if s.waiting != nil {
		if items := s.waiting.ListWaiting(ctx, owner); len(items) > 0 {
			out.Waiting = items
		}
	}
	if s.onChange != nil {
		s.onChange(ctx, owner)
	}
	return out, nil
}

func (s *Service) Status(ctx context.Context, ownerID string) (Status, error) {
	if s == nil || s.store == nil {
		return Status{}, Errorf(ErrorCodeUnavailable, "halt service is not initialized")
	}
	owner := normalizeOwnerID(ownerID)
	rec, found, err := s.store.Load(ctx, owner)
	if err != nil {
		return Status{}, err
	}
	st := Status{
		Ended: []StopItem{},
	}
	if found && rec.Active() {
		st.OwnerHalted = true
		st.Halted = true
		st.HaltedAt = rec.HaltedAt.UTC().Format(time.RFC3339Nano)
		st.HaltedOn = rec.HaltedOn
		st.Reason = rec.Reason
		if len(rec.Result.Ended) > 0 {
			st.Ended = rec.Result.Ended
		}
	}
	s.mu.RLock()
	constBridge := s.constitution
	s.mu.RUnlock()
	if constBridge != nil {
		if cHalted, cErr := constBridge.IsHalted(ctx, owner); cErr != nil || cHalted {
			st.ConstitutionHalted = true
			st.Halted = true
		}
	}
	return st, nil
}
