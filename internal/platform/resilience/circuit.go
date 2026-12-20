package resilience

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type CircuitState string

const (
	CircuitClosed   CircuitState = "closed"
	CircuitOpen     CircuitState = "open"
	CircuitHalfOpen CircuitState = "half_open"
)

type ErrorCode string

const (
	ErrCircuitOpen ErrorCode = "dependency_circuit_open"
	ErrQuarantined ErrorCode = "dependency_quarantined"
)

type ProbeOutcome int

const (
	ProbeNeutral ProbeOutcome = iota
	ProbeSuccess
	ProbeFailure
)

type DependencyKind string

const (
	DependencyMCP    DependencyKind = "mcp"
	DependencyPlugin DependencyKind = "plugin"
	DependencySearch DependencyKind = "search"
	DependencySpeech DependencyKind = "speech"
)

type Snapshot struct {
	Kind                DependencyKind
	ID                  string
	State               CircuitState
	Quarantined         bool
	QuarantineEpoch     uint64
	QuarantineReason    string
	ConsecutiveFailures int
	RestartsInWindow    int
	OpenUntil           time.Time
	NextRestartAt       time.Time
	UpdatedAt           time.Time
}

type TransitionEvent struct {
	Kind              DependencyKind
	ID                string
	FromState         CircuitState
	ToState           CircuitState
	Quarantined       bool
	QuarantineEntered bool
	QuarantineEpoch   uint64
	Reason            string
	OpenUntil         time.Time
	Timestamp         time.Time
}

type CallPermit struct {
	sup   *Supervisor
	probe bool
	once  sync.Once
}

func (p *CallPermit) Complete(outcome ProbeOutcome, reason string) {
	if p == nil || p.sup == nil {
		return
	}
	p.once.Do(func() {
		p.sup.completeCall(p.probe, outcome, reason)
	})
}

func (p *CallPermit) ReleaseNeutral() {
	p.Complete(ProbeNeutral, "")
}

type Supervisor struct {
	kind         DependencyKind
	id           string
	cfg          CircuitConfig
	now          func() time.Time
	onTransition func(TransitionEvent)

	mu                  sync.Mutex
	state               CircuitState
	quarantined         bool
	quarantineEpoch     uint64
	quarantineReason    string
	lastRestartReason   string
	consecutiveFailures int
	probeActive         bool
	currentOpenDuration time.Duration
	openUntil           time.Time
	restarts            []time.Time
	restartBackoffStep  int
	nextRestartAt       time.Time
	updatedAt           time.Time
}

func NewSupervisor(kind DependencyKind, id string, cfg CircuitConfig, now func() time.Time, onTransition func(TransitionEvent)) *Supervisor {
	if cfg.Validate() != nil {
		cfg = DefaultCircuitConfig()
	}
	if now == nil {
		now = time.Now
	}
	return &Supervisor{
		kind:         kind,
		id:           id,
		cfg:          cfg,
		now:          now,
		onTransition: onTransition,
		state:        CircuitClosed,
		updatedAt:    now().UTC(),
	}
}

func (s *Supervisor) AllowCall() (*CallPermit, error) {
	if s == nil {
		return nil, errors.New("resilience: supervisor must not be nil")
	}
	now := s.now().UTC()
	var event *TransitionEvent

	s.mu.Lock()
	switch s.state {
	case CircuitClosed:
		s.mu.Unlock()
		return &CallPermit{sup: s, probe: false}, nil
	case CircuitOpen:
		if now.Before(s.openUntil) {
			err := s.blockedErrorLocked()
			s.mu.Unlock()
			return nil, err
		}
		from := s.state
		s.state = CircuitHalfOpen
		s.probeActive = true
		if s.quarantined {
			s.restarts = nil
			s.restartBackoffStep = 0
			s.nextRestartAt = time.Time{}
		}
		s.updatedAt = now
		ev := s.transitionEventLocked(from, CircuitHalfOpen, "probe_admitted", now)
		event = &ev
		s.mu.Unlock()
		s.emit(event)
		return &CallPermit{sup: s, probe: true}, nil
	case CircuitHalfOpen:
		if s.probeActive {
			s.mu.Unlock()
			return nil, fault.New(ErrCircuitOpen, fmt.Sprintf("%s dependency %q half-open probe already in flight", s.kind, s.id))
		}
		if now.Before(s.openUntil) {
			err := s.blockedErrorLocked()
			s.mu.Unlock()
			return nil, err
		}
		s.probeActive = true
		s.updatedAt = now
		s.mu.Unlock()
		return &CallPermit{sup: s, probe: true}, nil
	default:
		s.mu.Unlock()
		return &CallPermit{sup: s, probe: false}, nil
	}
}

func (s *Supervisor) ReleaseProbe() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.probeActive {
		s.probeActive = false
		s.updatedAt = s.now().UTC()
	}
	s.mu.Unlock()
}

func (s *Supervisor) completeCall(probe bool, outcome ProbeOutcome, reason string) {
	if s == nil {
		return
	}
	switch outcome {
	case ProbeNeutral:
		if probe {
			s.ReleaseProbe()
		}
		return
	case ProbeSuccess:
		now := s.now().UTC()
		var event *TransitionEvent
		s.mu.Lock()
		if !probe {
			if s.state == CircuitClosed {
				s.consecutiveFailures = 0
				s.updatedAt = now
			}
			s.mu.Unlock()
			return
		}
		from := s.state
		wasQuarantined := s.quarantined
		s.state = CircuitClosed
		s.quarantined = false
		s.quarantineReason = ""
		s.consecutiveFailures = 0
		s.probeActive = false
		s.currentOpenDuration = 0
		s.openUntil = time.Time{}
		s.restarts = nil
		s.restartBackoffStep = 0
		s.nextRestartAt = time.Time{}
		s.updatedAt = now
		if from != CircuitClosed || wasQuarantined {
			ev := s.transitionEventLocked(from, CircuitClosed, reason, now)
			event = &ev
		}
		s.mu.Unlock()
		s.emit(event)
	case ProbeFailure:
		now := s.now().UTC()
		var event *TransitionEvent
		s.mu.Lock()
		if !probe {
			if s.state != CircuitClosed {
				s.mu.Unlock()
				return
			}
			s.consecutiveFailures++
			s.updatedAt = now
			if s.consecutiveFailures >= s.cfg.FailureThreshold {
				from := s.state
				s.state = CircuitOpen
				s.currentOpenDuration = time.Duration(s.cfg.OpenDuration)
				s.openUntil = now.Add(s.currentOpenDuration)
				ev := s.transitionEventLocked(from, CircuitOpen, reason, now)
				event = &ev
			}
			s.mu.Unlock()
			s.emit(event)
			return
		}
		from := s.state
		s.consecutiveFailures++
		s.probeActive = false
		s.state = CircuitOpen
		openDur := time.Duration(s.cfg.OpenDuration)
		capDur := time.Duration(s.cfg.MaxOpenDuration)
		if s.quarantined {
			if qDur := time.Duration(s.cfg.QuarantineCooldown); qDur > capDur {
				capDur = qDur
			}
		}
		if s.currentOpenDuration <= 0 {
			s.currentOpenDuration = openDur
		} else {
			doubled := s.currentOpenDuration * 2
			if doubled > capDur || doubled < s.currentOpenDuration {
				doubled = capDur
			}
			s.currentOpenDuration = doubled
		}
		s.openUntil = now.Add(s.currentOpenDuration)
		s.updatedAt = now
		ev := s.transitionEventLocked(from, CircuitOpen, reason, now)
		event = &ev
		s.mu.Unlock()
		s.emit(event)
	}
}

func (s *Supervisor) AllowRestart() (time.Duration, error) {
	if s == nil {
		return 0, errors.New("resilience: supervisor must not be nil")
	}
	now := s.now().UTC()
	var event *TransitionEvent

	s.mu.Lock()
	s.pruneRestartsLocked(now)
	if s.state == CircuitHalfOpen && s.probeActive {
		s.mu.Unlock()
		return 0, nil
	}
	if s.quarantined && now.Before(s.openUntil) {
		err := s.blockedErrorLocked()
		s.mu.Unlock()
		return 0, err
	}
	if len(s.restarts) >= s.cfg.MaxRestarts {
		from := s.state
		s.state = CircuitOpen
		s.quarantined = true
		s.quarantineEpoch++
		reason := s.lastRestartReason
		if reason == "" {
			reason = "crash_loop"
		}
		s.quarantineReason = reason
		s.probeActive = false
		s.currentOpenDuration = time.Duration(s.cfg.QuarantineCooldown)
		s.openUntil = now.Add(s.currentOpenDuration)
		s.updatedAt = now
		ev := s.transitionEventLocked(from, CircuitOpen, reason, now)
		ev.QuarantineEntered = true
		event = &ev
		err := s.blockedErrorLocked()
		s.mu.Unlock()
		s.emit(event)
		return 0, err
	}
	if !s.nextRestartAt.IsZero() && now.Before(s.nextRestartAt) {
		wait := s.nextRestartAt.Sub(now)
		s.mu.Unlock()
		return wait, nil
	}
	s.mu.Unlock()
	return 0, nil
}

func (s *Supervisor) RecordRestartAttempt(reason string) {
	if s == nil {
		return
	}
	now := s.now().UTC()
	s.mu.Lock()
	s.pruneRestartsLocked(now)
	s.restarts = append(s.restarts, now)
	s.restartBackoffStep++
	if reason != "" {
		s.lastRestartReason = reason
	}
	delay := BackoffConfig{
		Initial:    time.Duration(s.cfg.RestartInitial),
		Max:        time.Duration(s.cfg.RestartMax),
		Multiplier: 2.0,
		Jitter:     0,
	}.Delay(s.restartBackoffStep, nil)
	s.nextRestartAt = now.Add(delay)
	s.updatedAt = now
	s.mu.Unlock()
}

func (s *Supervisor) Reset() {
	if s == nil {
		return
	}
	now := s.now().UTC()
	var event *TransitionEvent
	s.mu.Lock()
	from := s.state
	wasQuarantined := s.quarantined
	s.state = CircuitClosed
	s.quarantined = false
	s.quarantineReason = ""
	s.lastRestartReason = ""
	s.consecutiveFailures = 0
	s.probeActive = false
	s.currentOpenDuration = 0
	s.openUntil = time.Time{}
	s.restarts = nil
	s.restartBackoffStep = 0
	s.nextRestartAt = time.Time{}
	s.updatedAt = now
	if from != CircuitClosed || wasQuarantined {
		ev := s.transitionEventLocked(from, CircuitClosed, "manual_reset", now)
		event = &ev
	}
	s.mu.Unlock()
	s.emit(event)
}

func (s *Supervisor) Snapshot() Snapshot {
	if s == nil {
		return Snapshot{}
	}
	now := s.now().UTC()
	s.mu.Lock()
	s.pruneRestartsLocked(now)
	snap := Snapshot{
		Kind:                s.kind,
		ID:                  s.id,
		State:               s.state,
		Quarantined:         s.quarantined,
		QuarantineEpoch:     s.quarantineEpoch,
		QuarantineReason:    s.quarantineReason,
		ConsecutiveFailures: s.consecutiveFailures,
		RestartsInWindow:    len(s.restarts),
		OpenUntil:           s.openUntil,
		NextRestartAt:       s.nextRestartAt,
		UpdatedAt:           s.updatedAt,
	}
	s.mu.Unlock()
	return snap
}

func (s *Supervisor) pruneRestartsLocked(now time.Time) {
	window := time.Duration(s.cfg.CrashWindow)
	if window <= 0 || len(s.restarts) == 0 {
		return
	}
	cutoff := now.Add(-window)
	keep := 0
	for _, ts := range s.restarts {
		if !ts.Before(cutoff) {
			s.restarts[keep] = ts
			keep++
		}
	}
	s.restarts = s.restarts[:keep]
}

func (s *Supervisor) blockedErrorLocked() error {
	if s.quarantined {
		return fault.New(ErrQuarantined, fmt.Sprintf("%s dependency %q is quarantined until %s", s.kind, s.id, s.openUntil.UTC().Format(time.RFC3339)))
	}
	return fault.New(ErrCircuitOpen, fmt.Sprintf("%s dependency %q circuit is open until %s", s.kind, s.id, s.openUntil.UTC().Format(time.RFC3339)))
}

func (s *Supervisor) transitionEventLocked(from, to CircuitState, reason string, now time.Time) TransitionEvent {
	return TransitionEvent{
		Kind:            s.kind,
		ID:              s.id,
		FromState:       from,
		ToState:         to,
		Quarantined:     s.quarantined,
		QuarantineEpoch: s.quarantineEpoch,
		Reason:          reason,
		OpenUntil:       s.openUntil,
		Timestamp:       now,
	}
}

func (s *Supervisor) emit(event *TransitionEvent) {
	if event == nil || s.onTransition == nil {
		return
	}
	s.onTransition(*event)
}
