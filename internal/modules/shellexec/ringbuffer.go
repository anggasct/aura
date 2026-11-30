package shellexec

import (
	"strings"
	"sync"
	"unicode/utf8"
)

type tailRingBuffer struct {
	mu         sync.Mutex
	buf        []byte
	cap        int
	writePos   int
	size       int
	totalBytes int64
	truncated  bool
}

func newTailRingBuffer(capacity int) *tailRingBuffer {
	if capacity <= 0 {
		capacity = 65536
	}
	return &tailRingBuffer{
		buf: make([]byte, capacity),
		cap: capacity,
	}
}

func (r *tailRingBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	n := len(p)
	r.totalBytes += int64(n)
	if r.totalBytes > int64(r.cap) {
		r.truncated = true
	}

	if n >= r.cap {
		copy(r.buf, p[n-r.cap:])
		r.writePos = 0
		r.size = r.cap
		return n, nil
	}

	first := min(n, r.cap-r.writePos)
	copy(r.buf[r.writePos:], p[:first])
	if rem := n - first; rem > 0 {
		copy(r.buf[0:], p[first:])
	}
	r.writePos = (r.writePos + n) % r.cap
	if r.size+n >= r.cap {
		r.size = r.cap
	} else {
		r.size += n
	}
	return n, nil
}

func (r *tailRingBuffer) Snapshot() (text string, totalBytes int64, truncated bool) {
	r.mu.Lock()
	raw := make([]byte, r.size)
	if r.size > 0 {
		if r.size < r.cap {
			copy(raw, r.buf[:r.size])
		} else {
			first := r.cap - r.writePos
			copy(raw, r.buf[r.writePos:])
			copy(raw[first:], r.buf[:r.writePos])
		}
	}
	totalBytes = r.totalBytes
	truncated = r.truncated
	r.mu.Unlock()

	if len(raw) == 0 {
		return "", totalBytes, truncated
	}
	if truncated {
		skip := 0
		for skip < len(raw) && skip < 3 && !utf8.RuneStart(raw[skip]) {
			skip++
		}
		raw = raw[skip:]
	}
	raw = trimTrailingIncompleteUTF8(raw)
	return strings.ToValidUTF8(string(raw), ""), totalBytes, truncated
}

func trimTrailingIncompleteUTF8(b []byte) []byte {
	n := len(b)
	for i := 1; i <= 3 && i <= n; i++ {
		if utf8.RuneStart(b[n-i]) {
			if !utf8.FullRune(b[n-i:]) {
				return b[:n-i]
			}
			return b
		}
	}
	return b
}
