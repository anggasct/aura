package effect

import (
	"context"
	"sync"
)

type ReconcilerResolver interface {
	Resolve(provider, operation string) (Provider, Reconciler, bool)
}

type nonIdempotentProvider struct{}

func (nonIdempotentProvider) SupportsIdempotency() bool { return false }

func (nonIdempotentProvider) Invoke(context.Context, *Invocation) (Outcome, error) {
	return Outcome{}, codedError(ErrorCodeReconciliationUnsupported, "effect: reconciler provider does not support invocation", nil)
}

type reconcilerKey struct {
	provider  string
	operation string
}

type reconcilerEntry struct {
	provider   Provider
	reconciler Reconciler
}

type ReconcilerRegistry struct {
	mu         sync.RWMutex
	exact      map[reconcilerKey]reconcilerEntry
	byProvider map[string]reconcilerEntry
}

func NewReconcilerRegistry() *ReconcilerRegistry {
	return &ReconcilerRegistry{
		exact:      map[reconcilerKey]reconcilerEntry{},
		byProvider: map[string]reconcilerEntry{},
	}
}

func (r *ReconcilerRegistry) Register(provider, operation string, p Provider, rec Reconciler) error {
	if r == nil {
		return codedError(ErrorCodeInvalidArgument, "effect: reconciler registry must not be nil", nil)
	}
	if provider == "" {
		return codedError(ErrorCodeInvalidArgument, "effect: reconciler provider must not be empty", nil)
	}
	if rec == nil {
		return codedError(ErrorCodeInvalidArgument, "effect: reconciler must not be nil", nil)
	}
	if p == nil {
		p = nonIdempotentProvider{}
	}
	entry := reconcilerEntry{provider: p, reconciler: rec}
	r.mu.Lock()
	defer r.mu.Unlock()
	if operation == "" {
		r.byProvider[provider] = entry
		return nil
	}
	r.exact[reconcilerKey{provider: provider, operation: operation}] = entry
	return nil
}

func (r *ReconcilerRegistry) Resolve(provider, operation string) (Provider, Reconciler, bool) {
	if r == nil || provider == "" {
		return nil, nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if entry, ok := r.exact[reconcilerKey{provider: provider, operation: operation}]; ok {
		return entry.provider, entry.reconciler, true
	}
	if entry, ok := r.byProvider[provider]; ok {
		return entry.provider, entry.reconciler, true
	}
	return nil, nil, false
}
