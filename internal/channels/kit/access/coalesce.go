package access

import (
	"strings"
	"sync"
	"time"
)

const (
	maxCoalescedKeys   = 1024
	maxCoalescedItems  = 20
	maxCoalescedBytes  = 16384
	defaultFlushWindow = 10 * time.Second
)

type coalescedEntry[T any] struct {
	payload T
	texts   []string
	bytes   int
	timer   *time.Timer
	seq     uint64
}

type Coalescer[T any] struct {
	mu      sync.Mutex
	stopped bool
	seq     uint64
	entries map[string]*coalescedEntry[T]
	onFlush func(key string, payload T, combinedText string)
}

func NewCoalescer[T any](onFlush func(key string, payload T, combinedText string)) *Coalescer[T] {
	return &Coalescer[T]{
		entries: make(map[string]*coalescedEntry[T]),
		onFlush: onFlush,
	}
}

func (c *Coalescer[T]) Add(key string, payload T, text string, delay time.Duration) {
	if c == nil || key == "" {
		return
	}
	if delay <= 0 {
		delay = defaultFlushWindow
	}
	trimmed := strings.TrimSpace(text)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	entry, ok := c.entries[key]
	if !ok {
		if len(c.entries) >= maxCoalescedKeys {
			for k, old := range c.entries {
				if old.timer != nil {
					old.timer.Stop()
				}
				delete(c.entries, k)
				break
			}
		}
		c.seq++
		seq := c.seq
		entry = &coalescedEntry[T]{
			payload: payload,
			seq:     seq,
		}
		entry.timer = time.AfterFunc(delay, func() {
			c.flush(key, seq)
		})
		c.entries[key] = entry
	} else {
		entry.payload = payload
	}
	if trimmed != "" && len(entry.texts) < maxCoalescedItems && entry.bytes+len(trimmed) <= maxCoalescedBytes {
		entry.texts = append(entry.texts, trimmed)
		entry.bytes += len(trimmed)
	}
}

func (c *Coalescer[T]) Cancel(key string) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.entries[key]; ok {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(c.entries, key)
	}
}

func (c *Coalescer[T]) Stop() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.stopped = true
	for k, entry := range c.entries {
		if entry.timer != nil {
			entry.timer.Stop()
		}
		delete(c.entries, k)
	}
	c.mu.Unlock()
}

func (c *Coalescer[T]) flush(key string, seq uint64) {
	c.mu.Lock()
	if c.stopped {
		c.mu.Unlock()
		return
	}
	entry, ok := c.entries[key]
	if !ok || entry.seq != seq {
		c.mu.Unlock()
		return
	}
	delete(c.entries, key)
	payload := entry.payload
	combined := strings.Join(entry.texts, "\n")
	onFlush := c.onFlush
	c.mu.Unlock()
	if onFlush != nil && combined != "" {
		onFlush(key, payload, combined)
	}
}
