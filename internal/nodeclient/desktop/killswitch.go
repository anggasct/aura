package desktop

import (
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type PhysicalOverrideEvent struct {
	SessionID   string
	Reason      string
	TriggeredAt time.Time
	Latency     time.Duration
}

type PhysicalOverrideGuard struct {
	sessionID          string
	panicHotkey        string
	physicalOverridePx int
	onAbort            func(PhysicalOverrideEvent)

	aborted atomic.Bool
	mu      sync.Mutex
	reason  string
	lastX   int
	lastY   int
	hasPos  bool
}

func NewPhysicalOverrideGuard(sessionID, panicHotkey string, physicalOverridePx int, onAbort func(PhysicalOverrideEvent)) *PhysicalOverrideGuard {
	if physicalOverridePx <= 0 {
		physicalOverridePx = 16
	}
	if strings.TrimSpace(panicHotkey) == "" {
		panicHotkey = "Ctrl+Alt+Esc"
	}
	return &PhysicalOverrideGuard{
		sessionID:          sessionID,
		panicHotkey:        normalizeHotkey(panicHotkey),
		physicalOverridePx: physicalOverridePx,
		onAbort:            onAbort,
	}
}

func (g *PhysicalOverrideGuard) Aborted() bool {
	if g == nil {
		return true
	}
	return g.aborted.Load()
}

func (g *PhysicalOverrideGuard) CheckActive() error {
	if g == nil {
		return Errorf(ErrorCodePanicAborted, "physical override guard unavailable")
	}
	if g.aborted.Load() {
		g.mu.Lock()
		reason := g.reason
		g.mu.Unlock()
		return Errorf(ErrorCodePanicAborted, "session revoked by physical override (%s)", reason)
	}
	return nil
}

func (g *PhysicalOverrideGuard) OnPhysicalMouseMove(x, y int) bool {
	if g == nil || g.aborted.Load() {
		return true
	}
	start := time.Now()
	g.mu.Lock()
	if !g.hasPos {
		g.lastX = x
		g.lastY = y
		g.hasPos = true
		g.mu.Unlock()
		return false
	}
	dx := float64(x - g.lastX)
	dy := float64(y - g.lastY)
	dist := math.Hypot(dx, dy)
	g.mu.Unlock()

	if dist > float64(g.physicalOverridePx) {
		g.trigger("owner_physical_override", start)
		return true
	}
	return false
}

func (g *PhysicalOverrideGuard) OnPhysicalKeystroke(keyCombo string) bool {
	if g == nil || g.aborted.Load() {
		return true
	}
	start := time.Now()
	reason := "owner_physical_override"
	if normalizeHotkey(keyCombo) == g.panicHotkey {
		reason = "owner_panic_hotkey"
	}
	g.trigger(reason, start)
	return true
}

func (g *PhysicalOverrideGuard) TriggerRemoteAbort(reason string) {
	if g == nil {
		return
	}
	if strings.TrimSpace(reason) == "" {
		reason = "remote_panic_abort"
	}
	g.trigger(reason, time.Now())
}

func (g *PhysicalOverrideGuard) trigger(reason string, start time.Time) {
	if !g.aborted.CompareAndSwap(false, true) {
		return
	}
	g.mu.Lock()
	g.reason = reason
	g.mu.Unlock()
	if g.onAbort != nil {
		g.onAbort(PhysicalOverrideEvent{
			SessionID:   g.sessionID,
			Reason:      reason,
			TriggeredAt: time.Now().UTC(),
			Latency:     time.Since(start),
		})
	}
}

func normalizeHotkey(raw string) string {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(raw), " ", ""))
	norm = strings.ReplaceAll(norm, "cmd+", "ctrl+")
	norm = strings.ReplaceAll(norm, "option+", "alt+")
	return norm
}
