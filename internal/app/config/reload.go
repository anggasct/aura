package config

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
)

type Reloadable interface {
	Name() string
	ApplyConfig(ctx context.Context, cfg *Config) error
}

type SectionWatcher interface {
	WatchedSections() []string
}

type ReloadCoordinator struct {
	mu    sync.Mutex
	hooks []Reloadable
}

func NewReloadCoordinator(hooks ...Reloadable) *ReloadCoordinator {
	filtered := make([]Reloadable, 0, len(hooks))
	for _, h := range hooks {
		if h != nil {
			filtered = append(filtered, h)
		}
	}
	return &ReloadCoordinator{hooks: filtered}
}

func (c *ReloadCoordinator) HookNames() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.hooks))
	for _, h := range c.hooks {
		out = append(out, h.Name())
	}
	return out
}

func (c *ReloadCoordinator) HandledSections() []string {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[string]bool{}
	var out []string
	for _, h := range c.hooks {
		if sw, ok := h.(SectionWatcher); ok {
			for _, sec := range sw.WatchedSections() {
				if sec != "" && !seen[sec] {
					seen[sec] = true
					out = append(out, sec)
				}
			}
			continue
		}
		name := h.Name()
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

func ChangedSections(prev, next *Config) map[string]bool {
	if prev == nil || next == nil {
		return nil
	}
	changed := map[string]bool{}
	pv := reflect.ValueOf(*prev)
	nv := reflect.ValueOf(*next)
	t := pv.Type()
	for i := range t.NumField() {
		tag := t.Field(i).Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if name == "" || name == "-" {
			continue
		}
		if !reflect.DeepEqual(pv.Field(i).Interface(), nv.Field(i).Interface()) {
			changed[name] = true
		}
	}
	return changed
}

func hookShouldRun(h Reloadable, sections map[string]bool, strict bool) bool {
	if sections == nil {
		return true
	}
	if sw, ok := h.(SectionWatcher); ok {
		watched := sw.WatchedSections()
		if len(watched) == 0 {
			return true
		}
		for _, sec := range watched {
			if sections[sec] {
				return true
			}
		}
		return false
	}
	if !strict {
		return true
	}
	return sections[h.Name()]
}

func (c *ReloadCoordinator) Apply(ctx context.Context, prev, next *Config) ([]string, error) {
	if c == nil {
		return nil, errors.New("reload coordinator is not initialized")
	}
	var changed map[string]bool
	if prev != nil && next != nil {
		changed = ChangedSections(prev, next)
	}
	return c.applyFiltered(ctx, prev, next, changed, false)
}

func (c *ReloadCoordinator) ApplySections(ctx context.Context, prev, next *Config, sections []string) ([]string, error) {
	if c == nil {
		return nil, errors.New("reload coordinator is not initialized")
	}
	if len(sections) == 0 {
		return nil, nil
	}
	set := make(map[string]bool, len(sections))
	for _, sec := range sections {
		if trimmed := strings.TrimSpace(sec); trimmed != "" {
			set[trimmed] = true
		}
	}
	if len(set) == 0 {
		return nil, nil
	}
	return c.applyFiltered(ctx, prev, next, set, true)
}

func (c *ReloadCoordinator) applyFiltered(ctx context.Context, prev, next *Config, sections map[string]bool, strict bool) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	applied := make([]Reloadable, 0, len(c.hooks))
	names := make([]string, 0, len(c.hooks))
	for _, h := range c.hooks {
		if !hookShouldRun(h, sections, strict) {
			continue
		}
		if err := h.ApplyConfig(ctx, next); err != nil {
			if prev != nil {
				for i := len(applied) - 1; i >= 0; i-- {
					_ = applied[i].ApplyConfig(ctx, prev)
				}
			}
			return nil, fmt.Errorf("reload subsystem %s: %w", h.Name(), err)
		}
		applied = append(applied, h)
		names = append(names, h.Name())
	}
	return names, nil
}
