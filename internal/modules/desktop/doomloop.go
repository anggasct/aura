package desktop

import (
	"sync"
	"time"
)

type doomRecord struct {
	actionSig string
	preHash   string
	postHash  string
}

type SlidingDoomLoopDetector struct {
	window      int
	repeatLimit int

	mu      sync.Mutex
	history map[string][]doomRecord
}

func NewDoomLoopDetector(window, repeatLimit int) *SlidingDoomLoopDetector {
	if window < MinDoomLoopWindow {
		window = 5
	}
	if repeatLimit < MinDoomLoopRepeat {
		repeatLimit = 3
	}
	if repeatLimit > window {
		repeatLimit = window
	}
	return &SlidingDoomLoopDetector{
		window:      window,
		repeatLimit: repeatLimit,
		history:     make(map[string][]doomRecord),
	}
}

func (d *SlidingDoomLoopDetector) RecordAndCheck(sessionID, actionSig, preHash, postHash string) (tripped bool, reason string) {
	if d == nil {
		return true, "doom loop detector is not initialized"
	}
	if sessionID == "" {
		return true, "doom loop detector requires session id"
	}
	rec := doomRecord{
		actionSig: actionSig,
		preHash:   preHash,
		postHash:  postHash,
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	entries := d.history[sessionID]
	entries = append(entries, rec)
	if len(entries) > d.window {
		entries = entries[len(entries)-d.window:]
	}
	d.history[sessionID] = entries

	sameCount := 0
	noDeltaCount := 0
	for _, e := range entries {
		if e.actionSig == rec.actionSig && e.preHash == rec.preHash && e.postHash == rec.postHash {
			sameCount++
		}
		if e.actionSig == rec.actionSig && e.preHash != "" && e.preHash == e.postHash {
			noDeltaCount++
		}
	}
	if sameCount >= d.repeatLimit {
		return true, "repeated identical action with unchanged screen state"
	}
	if noDeltaCount >= d.repeatLimit {
		return true, "repeated action produced no visual state change"
	}
	return false, ""
}

func (d *SlidingDoomLoopDetector) Reset(sessionID string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	delete(d.history, sessionID)
	d.mu.Unlock()
}

type actionRateLimiter struct {
	maxPerMinute int
	now          func() time.Time

	mu     sync.Mutex
	stamps map[string][]time.Time
}

func newActionRateLimiter(maxPerMinute int, now func() time.Time) *actionRateLimiter {
	if maxPerMinute < MinActionsPerMinute {
		maxPerMinute = 20
	}
	if now == nil {
		now = time.Now
	}
	return &actionRateLimiter{
		maxPerMinute: maxPerMinute,
		now:          now,
		stamps:       make(map[string][]time.Time),
	}
}

func (r *actionRateLimiter) Allow(sessionID string) bool {
	return r.Reserve(sessionID, 1, 0)
}

func (r *actionRateLimiter) Reserve(sessionID string, count, effectiveCap int) bool {
	if r == nil || sessionID == "" || count <= 0 {
		return false
	}
	limit := r.maxPerMinute
	if effectiveCap > 0 && effectiveCap < limit {
		limit = effectiveCap
	}
	now := r.now().UTC()
	cutoff := now.Add(-time.Minute)

	r.mu.Lock()
	defer r.mu.Unlock()

	existing := r.stamps[sessionID]
	kept := existing[:0]
	for _, ts := range existing {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept)+count > limit {
		r.stamps[sessionID] = kept
		return false
	}
	for range count {
		kept = append(kept, now)
	}
	r.stamps[sessionID] = kept
	return true
}

func (r *actionRateLimiter) Reset(sessionID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.stamps, sessionID)
	r.mu.Unlock()
}
