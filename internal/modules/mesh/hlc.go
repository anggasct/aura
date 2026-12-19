package mesh

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

const hlcTimeLayout = "20060102T150405.000000000Z"

type HLC struct {
	Physical time.Time
	Counter  uint16
	NodeID   string
}

func (h HLC) String() string {
	return fmt.Sprintf("%s-%04x-%s", h.Physical.UTC().Format(hlcTimeLayout), h.Counter, h.NodeID)
}

func ParseHLC(raw string) (HLC, error) {
	if len(raw) < len(hlcTimeLayout)+7 {
		return HLC{}, errorf(ErrorCodeInvalidArgument, "invalid HLC timestamp %q", raw)
	}
	tsPart := raw[:len(hlcTimeLayout)]
	if raw[len(hlcTimeLayout)] != '-' {
		return HLC{}, errorf(ErrorCodeInvalidArgument, "invalid HLC separator in %q", raw)
	}
	rest := raw[len(hlcTimeLayout)+1:]
	if len(rest) < 6 || rest[4] != '-' {
		return HLC{}, errorf(ErrorCodeInvalidArgument, "invalid HLC counter segment in %q", raw)
	}
	physical, err := time.Parse(hlcTimeLayout, tsPart)
	if err != nil {
		return HLC{}, wrapError(ErrorCodeInvalidArgument, "invalid HLC physical timestamp", err)
	}
	counterHex := rest[:4]
	counterVal, err := strconv.ParseUint(counterHex, 16, 16)
	if err != nil {
		return HLC{}, wrapError(ErrorCodeInvalidArgument, "invalid HLC logical counter", err)
	}
	nodeID := rest[5:]
	if nodeID == "" || strings.TrimSpace(nodeID) != nodeID {
		return HLC{}, errorf(ErrorCodeInvalidArgument, "HLC origin node id must be non-empty without surrounding whitespace")
	}
	parsed := HLC{
		Physical: physical.UTC(),
		Counter:  uint16(counterVal),
		NodeID:   nodeID,
	}
	if parsed.String() != raw {
		return HLC{}, errorf(ErrorCodeInvalidArgument, "non-canonical HLC timestamp %q", raw)
	}
	return parsed, nil
}

func CompareHLC(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

type HLCClock struct {
	mu       sync.Mutex
	nodeID   string
	lastPhys time.Time
	counter  uint16
}

func NewHLCClock(nodeID string) *HLCClock {
	return &HLCClock{nodeID: strings.TrimSpace(nodeID)}
}

func (c *HLCClock) Hydrate(past HLC) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if past.Physical.After(c.lastPhys) {
		c.lastPhys = past.Physical
		c.counter = past.Counter
	} else if past.Physical.Equal(c.lastPhys) && past.Counter > c.counter {
		c.counter = past.Counter
	}
}

func (c *HLCClock) Next(now time.Time) HLC {
	c.mu.Lock()
	defer c.mu.Unlock()
	phys := now.UTC()
	if phys.After(c.lastPhys) {
		c.lastPhys = phys
		c.counter = 0
	} else {
		if c.counter == 0xffff {
			c.lastPhys = c.lastPhys.Add(time.Nanosecond)
			c.counter = 0
		} else {
			c.counter++
		}
	}
	return HLC{
		Physical: c.lastPhys,
		Counter:  c.counter,
		NodeID:   c.nodeID,
	}
}

func (c *HLCClock) CheckDrift(now time.Time, remote HLC, maxDrift time.Duration) error {
	if maxDrift > 0 && remote.Physical.Sub(now.UTC()) > maxDrift {
		return errorf(ErrorCodeHLCDriftExceeded, "remote HLC %s exceeds max drift %s", remote.String(), maxDrift)
	}
	return nil
}

func (c *HLCClock) Observe(now time.Time, remote HLC, maxDrift time.Duration) (HLC, error) {
	if err := c.CheckDrift(now, remote, maxDrift); err != nil {
		return HLC{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	phys := now.UTC()
	switch {
	case phys.After(c.lastPhys) && phys.After(remote.Physical):
		c.lastPhys = phys
		c.counter = 0
	case c.lastPhys.Equal(remote.Physical):
		maxCounter := max(c.counter, remote.Counter)
		if maxCounter == 0xffff {
			c.lastPhys = c.lastPhys.Add(time.Nanosecond)
			c.counter = 0
		} else {
			c.counter = maxCounter + 1
		}
	case remote.Physical.After(c.lastPhys):
		c.lastPhys = remote.Physical
		if remote.Counter == 0xffff {
			c.lastPhys = c.lastPhys.Add(time.Nanosecond)
			c.counter = 0
		} else {
			c.counter = remote.Counter + 1
		}
	default:
		if c.counter == 0xffff {
			c.lastPhys = c.lastPhys.Add(time.Nanosecond)
			c.counter = 0
		} else {
			c.counter++
		}
	}
	return HLC{
		Physical: c.lastPhys,
		Counter:  c.counter,
		NodeID:   c.nodeID,
	}, nil
}
