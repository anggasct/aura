package health

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const (
	CodeWALBloated                   = "sqlite_wal_bloated"
	CodeWALUnknown                   = "sqlite_wal_unknown"
	DefaultWALMaxBytes         int64 = 256 << 20
	DefaultWALConsecutiveLimit       = 2
)

type WALCheckerOptions struct {
	SizeBytes        func(ctx context.Context) (int64, error)
	MaxBytes         int64
	ConsecutiveLimit int
	Now              func() time.Time
}

type WALChecker struct {
	sizeBytes        func(ctx context.Context) (int64, error)
	maxBytes         int64
	consecutiveLimit int
	now              func() time.Time

	mu          sync.Mutex
	consecutive int
}

func NewWALChecker(opts WALCheckerOptions) *WALChecker {
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultWALMaxBytes
	}
	limit := opts.ConsecutiveLimit
	if limit <= 0 {
		limit = DefaultWALConsecutiveLimit
	}
	nowFunc := opts.Now
	if nowFunc == nil {
		nowFunc = func() time.Time { return time.Now().UTC() }
	}
	return &WALChecker{
		sizeBytes:        opts.SizeBytes,
		maxBytes:         maxBytes,
		consecutiveLimit: limit,
		now:              nowFunc,
	}
}

func (c *WALChecker) Check(ctx context.Context) []Finding {
	now := time.Now().UTC()
	if c == nil || c.sizeBytes == nil {
		return []Finding{{
			Component: ComponentWAL,
			Code:      CodeWALUnknown,
			Status:    StatusUnknown,
			Detail:    "sqlite wal size probe is unavailable",
			CheckedAt: now,
		}}
	}
	if c.now != nil {
		now = c.now()
	}

	size, err := c.sizeBytes(ctx)
	if err != nil {
		c.mu.Lock()
		c.consecutive = 0
		c.mu.Unlock()
		return []Finding{{
			Component: ComponentWAL,
			Code:      CodeWALUnknown,
			Status:    StatusUnknown,
			Detail:    "sqlite wal size could not be inspected",
			CheckedAt: now,
		}}
	}

	c.mu.Lock()
	if size > c.maxBytes {
		c.consecutive++
	} else {
		c.consecutive = 0
	}
	streak := c.consecutive
	c.mu.Unlock()

	if streak >= c.consecutiveLimit {
		return []Finding{{
			Component: ComponentWAL,
			Code:      CodeWALBloated,
			Status:    StatusDegraded,
			Detail:    fmt.Sprintf("sqlite wal size %d MiB exceeded %d MiB across %d consecutive checks", size>>20, c.maxBytes>>20, streak),
			CheckedAt: now,
		}}
	}

	return []Finding{{
		Component: ComponentWAL,
		Code:      "ok",
		Status:    StatusUp,
		Detail:    fmt.Sprintf("sqlite wal size %d MiB within %d MiB threshold", size>>20, c.maxBytes>>20),
		CheckedAt: now,
	}}
}
