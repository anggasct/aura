package compaction

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

var _ turn.OutcomeHook = (*Module)(nil)

func (m *Module) AfterTurnOutcome(ctx context.Context, req *turn.TurnRequest, outcome turn.Outcome, _ []turn.Event) error {
	if m == nil {
		return fault.New(ErrorCodeInvalidArgument, "compaction module must not be nil")
	}
	if !m.cfg.Enabled || !m.cfg.AutoCompact.Enabled {
		return nil
	}
	if outcome.TerminalKind != turn.EventKindTurnCompleted {
		return nil
	}
	if req == nil {
		return nil
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" || turn.IsReservedSessionID(sessionID) {
		return nil
	}
	m.EnqueueAutoCompact(ctx, sessionID)
	return nil
}

func (m *Module) EnqueueAutoCompact(ctx context.Context, sessionID string) bool {
	if m == nil || !m.cfg.Enabled || !m.cfg.AutoCompact.Enabled {
		return false
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || turn.IsReservedSessionID(sessionID) {
		return false
	}
	now := m.clockNow()
	m.autoMu.Lock()
	if m.autoQueued == nil {
		m.autoQueued = map[string]struct{}{}
	}
	if m.autoCooldown == nil {
		m.autoCooldown = map[string]time.Time{}
	}
	if until, ok := m.autoCooldown[sessionID]; ok {
		if now.Before(until) {
			m.autoMu.Unlock()
			return false
		}
		delete(m.autoCooldown, sessionID)
	}
	if _, already := m.autoQueued[sessionID]; already {
		m.autoMu.Unlock()
		return false
	}
	capacity := max(m.cfg.AutoCompact.QueueCapacity, 1)
	if len(m.autoQueue) >= capacity {
		m.autoMu.Unlock()
		if m.logger != nil {
			m.logger.DebugContext(ctx, "auto-compaction queue full, dropping session", "component", "context", "session_id", sessionID)
		}
		return false
	}
	m.autoQueue = append(m.autoQueue, sessionID)
	m.autoQueued[sessionID] = struct{}{}
	notify := m.autoNotify
	m.autoMu.Unlock()
	if notify != nil {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
	return true
}

func (m *Module) Run(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	if m == nil || !m.cfg.Enabled || !m.cfg.AutoCompact.Enabled {
		<-ctx.Done()
		return nil
	}
	m.autoMu.Lock()
	if m.autoNotify == nil {
		m.autoNotify = make(chan struct{}, 1)
	}
	notify := m.autoNotify
	m.autoMu.Unlock()

	workers := max(m.cfg.AutoCompact.Workers, 1)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				sessionID, ok := m.popAutoQueue()
				if !ok {
					select {
					case <-ctx.Done():
						return
					case <-notify:
						continue
					}
				}
				if ctx.Err() != nil {
					return
				}
				res, err := m.CompactSessionIfDue(ctx, sessionID)
				if err != nil {
					if ctx.Err() != nil {
						return
					}
					if m.logger != nil {
						m.logger.WarnContext(ctx, "background auto-compaction failed", "component", "context", "session_id", sessionID, "error", err)
					}
					continue
				}
				if res != nil && res.SummariesWritten > 0 && m.logger != nil {
					m.logger.InfoContext(ctx, "background auto-compaction completed",
						"component", "context",
						"session_id", sessionID,
						"summaries_written", res.SummariesWritten,
						"before_tokens", res.BeforeTokens,
						"after_tokens", res.AfterTokens,
						"degraded", res.Degraded,
					)
				}
			}
		}()
	}
	<-ctx.Done()
	wg.Wait()
	return nil
}

func (m *Module) CompactSessionIfDue(ctx context.Context, sessionID string) (*ProactiveCompactResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	if m == nil || !m.cfg.Enabled || !m.cfg.AutoCompact.Enabled {
		return &ProactiveCompactResult{
			SessionID: sessionID,
			Compacted: false,
			Reason:    "compaction_disabled",
		}, nil
	}
	if m.service == nil {
		return &ProactiveCompactResult{
			SessionID: sessionID,
			Compacted: false,
			Reason:    "summarizer_unavailable",
		}, nil
	}
	if m.inAutoCooldown(sessionID) {
		return &ProactiveCompactResult{
			SessionID: sessionID,
			Compacted: false,
			Reason:    "cooldown",
		}, nil
	}
	minTokens := m.cfg.AutoCompact.MinUncompactedTokens
	if minTokens <= 0 {
		minTokens = m.cfg.Summary.MaxSourceTokens
	}
	res, err := m.CompactSession(ctx, ProactiveCompactRequest{
		SessionID:      sessionID,
		OnlyFullChunks: true,
		MinChunkTokens: minTokens,
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		m.recordAutoCooldown(sessionID)
		return nil, err
	}
	if res != nil && res.Degraded {
		m.recordAutoCooldown(sessionID)
	}
	return res, nil
}

func (m *Module) popAutoQueue() (string, bool) {
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	if len(m.autoQueue) == 0 {
		return "", false
	}
	sessionID := m.autoQueue[0]
	m.autoQueue = m.autoQueue[1:]
	delete(m.autoQueued, sessionID)
	if len(m.autoQueue) > 0 && m.autoNotify != nil {
		select {
		case m.autoNotify <- struct{}{}:
		default:
		}
	}
	return sessionID, true
}

func (m *Module) inAutoCooldown(sessionID string) bool {
	now := m.clockNow()
	m.autoMu.Lock()
	defer m.autoMu.Unlock()
	until, ok := m.autoCooldown[sessionID]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(m.autoCooldown, sessionID)
		return false
	}
	return true
}

func (m *Module) recordAutoCooldown(sessionID string) {
	cooldown := time.Duration(m.cfg.AutoCompact.FailureCooldown)
	if cooldown <= 0 {
		return
	}
	until := m.clockNow().Add(cooldown)
	m.autoMu.Lock()
	if m.autoCooldown == nil {
		m.autoCooldown = map[string]time.Time{}
	}
	m.autoCooldown[sessionID] = until
	m.autoMu.Unlock()
}

func (m *Module) clockNow() time.Time {
	if m != nil && m.now != nil {
		return m.now()
	}
	return time.Now()
}
