package config

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

type Reloadable interface {
	Name() string
	ApplyConfig(ctx context.Context, cfg *Config) error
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

func (c *ReloadCoordinator) Apply(ctx context.Context, prev, next *Config) ([]string, error) {
	if c == nil {
		return nil, errors.New("reload coordinator is not initialized")
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	applied := make([]Reloadable, 0, len(c.hooks))
	names := make([]string, 0, len(c.hooks))
	for _, h := range c.hooks {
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
