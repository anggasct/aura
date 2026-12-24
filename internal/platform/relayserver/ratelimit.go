package relayserver

import (
	"context"
	"sync"
	"time"
)

const (
	maxBandwidthWait   = 2 * time.Second
	maxAdaptiveIPSlots = 8192
)

type byteTokenBucket struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	tokens  float64
	updated time.Time
}

func newByteTokenBucket(rateBytesPerSec, burstBytes int64) *byteTokenBucket {
	now := time.Now()
	return &byteTokenBucket{
		rate:    float64(rateBytesPerSec),
		burst:   float64(burstBytes),
		tokens:  float64(burstBytes),
		updated: now,
	}
}

func (b *byteTokenBucket) Consume(ctx context.Context, n int) bool {
	if n <= 0 {
		return true
	}
	need := float64(n)
	if need > b.burst {
		return false
	}
	for {
		b.mu.Lock()
		now := time.Now()
		elapsed := now.Sub(b.updated).Seconds()
		if elapsed > 0 {
			b.tokens = min(b.burst, b.tokens+elapsed*b.rate)
			b.updated = now
		}
		if b.tokens >= need {
			b.tokens -= need
			b.mu.Unlock()
			return true
		}
		deficit := need - b.tokens
		wait := time.Duration((deficit / b.rate) * float64(time.Second))
		b.mu.Unlock()

		if wait > maxBandwidthWait {
			return false
		}
		timer := time.NewTimer(max(wait, time.Millisecond))
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return false
		}
	}
}

type ipAttemptWindow struct {
	start time.Time
	count int
}

type adaptivePoW struct {
	mu            sync.Mutex
	forcedBits    int
	baseBits      int
	autoThreshold int
	perIPBurst    int
	ipWindows     map[string]ipAttemptWindow
}

func newAdaptivePoW(forcedBits, baseBits, autoThreshold, perIPBurst int) *adaptivePoW {
	return &adaptivePoW{
		forcedBits:    forcedBits,
		baseBits:      baseBits,
		autoThreshold: autoThreshold,
		perIPBurst:    perIPBurst,
		ipWindows:     make(map[string]ipAttemptWindow),
	}
}

func (p *adaptivePoW) Difficulty(ip string, globalDaemons int) int {
	if p.forcedBits > 0 {
		return p.forcedBits
	}
	globalBits := 0
	if globalDaemons >= p.autoThreshold {
		globalBits = p.baseBits
		if globalDaemons >= p.autoThreshold*4 {
			globalBits = DefaultPoWBitsMax
		} else if globalDaemons >= p.autoThreshold*2 {
			globalBits = min(DefaultPoWBitsMax, p.baseBits+2)
		}
	}

	now := time.Now()
	p.mu.Lock()
	w, exists := p.ipWindows[ip]
	if !exists && len(p.ipWindows) >= maxAdaptiveIPSlots {
		for k, entry := range p.ipWindows {
			if now.Sub(entry.start) >= time.Minute {
				delete(p.ipWindows, k)
			}
		}
		if len(p.ipWindows) >= maxAdaptiveIPSlots {
			p.mu.Unlock()
			return max(p.baseBits, globalBits)
		}
	}
	if !exists || now.Sub(w.start) >= time.Minute {
		w = ipAttemptWindow{start: now, count: 1}
	} else {
		w.count++
	}
	p.ipWindows[ip] = w
	ipCount := w.count
	p.mu.Unlock()

	bits := globalBits
	if ipCount > p.perIPBurst {
		ipBits := p.baseBits
		if ipCount > p.perIPBurst*2 {
			ipBits = min(DefaultPoWBitsMax, p.baseBits+2)
		}
		bits = max(bits, ipBits)
	}
	return bits
}
