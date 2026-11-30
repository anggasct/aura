package resilience

import (
	"crypto/rand"
	"encoding/binary"
	"math"
	"time"
)

type BackoffConfig struct {
	Initial    time.Duration
	Max        time.Duration
	Multiplier float64
	Jitter     float64
}

func (b BackoffConfig) Delay(attempt int, randFloat64 func() float64) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	initial := b.Initial
	if initial <= 0 {
		initial = defaultInitialBackoff
	}
	maxDelay := b.Max
	if maxDelay < initial {
		maxDelay = initial
	}
	mult := b.Multiplier
	if mult < 1.0 || math.IsNaN(mult) || math.IsInf(mult, 0) {
		mult = 1.0
	}
	jitter := b.Jitter
	if math.IsNaN(jitter) || math.IsInf(jitter, 0) || jitter < 0 {
		jitter = 0
	}
	if jitter > maxJitter {
		jitter = maxJitter
	}

	rawFloat := float64(initial) * math.Pow(mult, float64(attempt-1))
	maxFloat := float64(maxDelay)
	if math.IsNaN(rawFloat) || math.IsInf(rawFloat, 0) || rawFloat > maxFloat {
		rawFloat = maxFloat
	}

	if jitter > 0 {
		var u float64
		if randFloat64 != nil {
			u = randFloat64()
		} else {
			u = cryptoRandFloat64()
		}
		if math.IsNaN(u) || u < 0 {
			u = 0
		} else if u > 1 {
			u = 1
		}
		rawFloat *= 1 + (2*u-1)*jitter
	}

	if rawFloat <= 0 {
		return 0
	}
	if rawFloat >= maxFloat {
		return maxDelay
	}
	return time.Duration(rawFloat)
}

func cryptoRandFloat64() float64 {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0.5
	}
	v := binary.BigEndian.Uint64(buf[:]) >> 11
	return float64(v) / (1 << 53)
}
