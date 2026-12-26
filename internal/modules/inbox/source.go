package inbox

import (
	"context"
	"sync"
	"time"
)

type InboxSource interface {
	Name() string
	Open(ctx context.Context, ownerID string) ([]Item, error)
	Count(ctx context.Context, ownerID string) (int, error)
	Subscribe(fn func(ownerID string)) func()
}

type DoneSource interface {
	Name() string
	SettledSince(ctx context.Context, ownerID string, since time.Time) ([]Item, error)
}

type StandingRulesReader interface {
	ListStandingRules(ctx context.Context, ownerID string, now time.Time) ([]StandingRule, error)
}

type ReviewerStatsReader interface {
	CountApprovedSince(ctx context.Context, ownerID string, since time.Time) (int, error)
}

type SessionMeta struct {
	ID          string
	Title       string
	ProjectID   string
	ProjectName string
	Exists      bool
}

type SessionLookup interface {
	LookupSessions(ctx context.Context, ownerID string, sessionIDs []string) (map[string]SessionMeta, error)
}

type RewindLookup interface {
	LookupRewind(ctx context.Context, sessionID, turnID string) (*RewindInfo, error)
}

type AutomationAboutRecord struct {
	ID             string
	Name           string
	Schedule       string
	Prompt         string
	State          string
	LastError      string
	LastOccurredAt *time.Time
	Tainted        bool
}

type AutomationAboutLookup interface {
	LookupAutomation(ctx context.Context, ownerID, jobID string) (AutomationAboutRecord, bool, error)
}

type Deps struct {
	Sources       []InboxSource
	DoneSources   []DoneSource
	UpdateSources []InboxSource
	Hooks         *SourceHooks
	Updates       *UpdateStore
	Automations   AutomationAboutLookup
	StandingRules StandingRulesReader
	ReviewerStats ReviewerStatsReader
	Sessions      SessionLookup
	Rewinds       RewindLookup
	Clock         func() time.Time
}

type SourceHooks struct {
	mu     sync.RWMutex
	nextID uint64
	subs   map[uint64]func(ownerID string)
}

func NewSourceHooks() *SourceHooks {
	return &SourceHooks{
		subs: make(map[uint64]func(ownerID string)),
	}
}

func (h *SourceHooks) Subscribe(fn func(ownerID string)) func() {
	if h == nil || fn == nil {
		return func() {}
	}
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	if h.subs == nil {
		h.subs = make(map[uint64]func(ownerID string))
	}
	h.subs[id] = fn
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.subs, id)
		h.mu.Unlock()
	}
}

func (h *SourceHooks) Emit(ownerID string) {
	if h == nil {
		return
	}
	h.mu.RLock()
	fns := make([]func(string), 0, len(h.subs))
	for _, fn := range h.subs {
		fns = append(fns, fn)
	}
	h.mu.RUnlock()
	for _, fn := range fns {
		fn(ownerID)
	}
}

type FuncSource struct {
	SourceName string
	OpenFn     func(ctx context.Context, ownerID string) ([]Item, error)
	CountFn    func(ctx context.Context, ownerID string) (int, error)
	Hooks      *SourceHooks
}

func (f *FuncSource) Name() string {
	if f == nil {
		return ""
	}
	return f.SourceName
}

func (f *FuncSource) Open(ctx context.Context, ownerID string) ([]Item, error) {
	if f == nil {
		return nil, errorf(ErrorCodeUnavailable, "inbox source is unavailable")
	}
	if f.OpenFn == nil {
		return nil, nil
	}
	return f.OpenFn(ctx, ownerID)
}

func (f *FuncSource) Count(ctx context.Context, ownerID string) (int, error) {
	if f == nil {
		return 0, errorf(ErrorCodeUnavailable, "inbox source is unavailable")
	}
	if f.CountFn != nil {
		return f.CountFn(ctx, ownerID)
	}
	if f.OpenFn == nil {
		return 0, nil
	}
	items, err := f.OpenFn(ctx, ownerID)
	if err != nil {
		return 0, err
	}
	return len(items), nil
}

func (f *FuncSource) Subscribe(fn func(ownerID string)) func() {
	if f == nil || f.Hooks == nil {
		return func() {}
	}
	return f.Hooks.Subscribe(fn)
}

type FuncDoneSource struct {
	SourceName string
	SettledFn  func(ctx context.Context, ownerID string, since time.Time) ([]Item, error)
}

func (f *FuncDoneSource) Name() string {
	if f == nil {
		return ""
	}
	return f.SourceName
}

func (f *FuncDoneSource) SettledSince(ctx context.Context, ownerID string, since time.Time) ([]Item, error) {
	if f == nil {
		return nil, errorf(ErrorCodeUnavailable, "inbox done source is unavailable")
	}
	if f.SettledFn == nil {
		return nil, nil
	}
	return f.SettledFn(ctx, ownerID, since)
}
