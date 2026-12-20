package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/telemetry"
)

type MCPPluginRuntime interface {
	UpsertPlugin(ctx context.Context, active *Active, drainGrace time.Duration) error
	RemovePlugin(ctx context.Context, id string, drainGrace time.Duration) error
	PluginStatuses() []RuntimeStatus
}

type ReconcileSummary struct {
	Reloaded []string
	Active   []string
	Held     []Held
}

type pluginFingerprint struct {
	ID              string
	State           string
	Version         string
	ApprovedVersion string
	UpdatedAt       string
	GrantsHash      string
	AuthStat        string
}

type PluginReconciler struct {
	mod        *Module
	mcpRuntime MCPPluginRuntime
	cfg        HotReloadConfig
	recorder   *telemetry.PluginReloadRecorder
	logger     *slog.Logger
	clock      func() time.Time

	reconcileMu sync.Mutex
	applied     map[string]pluginFingerprint
	wakeCh      chan struct{}
}

func (m *Module) NewReconciler(mcpRuntime MCPPluginRuntime, recorder *telemetry.PluginReloadRecorder) *PluginReconciler {
	if m == nil {
		return nil
	}
	r := &PluginReconciler{
		mod:        m,
		mcpRuntime: mcpRuntime,
		cfg:        m.hotReload,
		recorder:   recorder,
		logger:     m.logger,
		clock:      time.Now,
		applied:    make(map[string]pluginFingerprint),
		wakeCh:     make(chan struct{}, 1),
	}
	m.mu.Lock()
	m.reconciler = r
	m.mu.Unlock()
	return r
}

func (r *PluginReconciler) SeedApplied(ctx context.Context) error {
	if r == nil || r.mod == nil {
		return Errorf(ErrInvalidArgument, "plugin reconciler is not initialized")
	}
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()
	fps, err := r.readFingerprints(ctx)
	if err != nil {
		return err
	}
	r.applied = fps
	return nil
}

func (r *PluginReconciler) TriggerWake() {
	if r == nil {
		return
	}
	select {
	case r.wakeCh <- struct{}{}:
	default:
	}
}

func (r *PluginReconciler) Run(ctx context.Context) {
	if r == nil || !r.cfg.Enabled {
		return
	}
	stopRelay := r.startSignalRelay(ctx)
	defer stopRelay()
	interval := time.Duration(r.cfg.PollInterval)
	if interval <= 0 {
		interval = DefaultHotReloadPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	defer func() {
		r.reconcileMu.Lock()
		defer r.reconcileMu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.wakeCh:
			if _, err := r.ReconcileAll(ctx); err != nil && ctx.Err() == nil {
				r.logger.WarnContext(ctx, "plugin reload wake reconcile failed", "component", "plugin_reconcile", "error", err)
			}
		case <-ticker.C:
			if _, err := r.Reconcile(ctx); err != nil && ctx.Err() == nil {
				r.logger.WarnContext(ctx, "plugin reload poll reconcile failed", "component", "plugin_reconcile", "error", err)
			}
		}
	}
}

func (r *PluginReconciler) Reconcile(ctx context.Context) (ReconcileSummary, error) {
	return r.reconcile(ctx, nil, false)
}

func (r *PluginReconciler) ReconcileAll(ctx context.Context) (ReconcileSummary, error) {
	return r.reconcile(ctx, nil, true)
}

func (r *PluginReconciler) ReconcilePlugin(ctx context.Context, id string) (ReconcileSummary, error) {
	if strings.TrimSpace(id) == "" {
		return ReconcileSummary{}, nil
	}
	return r.reconcile(ctx, []string{id}, true)
}

func (r *PluginReconciler) reconcile(ctx context.Context, onlyIDs []string, force bool) (ReconcileSummary, error) {
	if r == nil || r.mod == nil {
		return ReconcileSummary{}, Errorf(ErrInvalidArgument, "plugin reconciler is not initialized")
	}
	if ctx == nil {
		return ReconcileSummary{}, Errorf(ErrInvalidArgument, "a context is required")
	}
	r.reconcileMu.Lock()
	defer r.reconcileMu.Unlock()

	current, err := r.readFingerprints(ctx)
	if err != nil {
		return ReconcileSummary{}, err
	}

	dirty := make(map[string]struct{})
	if len(onlyIDs) > 0 {
		for _, id := range onlyIDs {
			dirty[id] = struct{}{}
		}
	} else {
		for id, fp := range current {
			prev, ok := r.applied[id]
			if force || !ok || prev != fp {
				dirty[id] = struct{}{}
			}
		}
		for id := range r.applied {
			if _, ok := current[id]; !ok {
				dirty[id] = struct{}{}
			}
		}
	}

	if len(dirty) == 0 {
		return r.currentSummary(nil), nil
	}

	ids := make([]string, 0, len(dirty))
	for id := range dirty {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	var errs []error
	var reloaded []string
	for _, id := range ids {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		fp, exists := current[id]
		changed, rErr := r.reconcileOne(ctx, id, exists, &fp)
		if changed {
			reloaded = append(reloaded, id)
		}
		switch {
		case rErr != nil:
			errs = append(errs, rErr)
		case exists:
			r.applied[id] = fp
		default:
			delete(r.applied, id)
		}
	}
	return r.currentSummary(reloaded), errors.Join(errs...)
}

func (r *PluginReconciler) reconcileOne(ctx context.Context, id string, exists bool, fp *pluginFingerprint) (bool, error) {
	start := r.clock()
	grace := time.Duration(r.cfg.DrainGrace)
	if grace <= 0 {
		grace = DefaultHotReloadDrainGrace
	}

	r.mod.mu.RLock()
	prevKind, wasRunning := r.mod.backends[id]
	_, wasHeld := r.mod.held[id]
	r.mod.mu.RUnlock()

	if !exists || fp == nil || fp.State != StateActive {
		if !wasRunning && !wasHeld {
			return false, nil
		}
		var stopErr error
		if wasRunning {
			drainStart := r.clock()
			stopErr = r.stopRuntime(ctx, id, prevKind, grace)
			r.recorder.RecordDrain(ctx, "deactivate", r.clock().Sub(drainStart))
		}
		r.mod.mu.Lock()
		delete(r.mod.active, id)
		delete(r.mod.backends, id)
		delete(r.mod.held, id)
		r.mod.mu.Unlock()
		outcome := "ok"
		if stopErr != nil {
			outcome = "failed"
		}
		r.recorder.RecordEvent(ctx, "deactivate", outcome)
		r.logger.InfoContext(ctx, "plugin deactivated", "component", "plugin_reconcile", "plugin_id", id, "action", "deactivate", "duration_ms", r.clock().Sub(start).Milliseconds())
		return true, stopErr
	}

	active, held, _, planErr := r.mod.service.PlanSingle(ctx, id)
	if planErr != nil {
		r.recorder.RecordEvent(ctx, "hold", "failed")
		return false, planErr
	}
	if held != nil {
		var stopErr error
		if wasRunning {
			drainStart := r.clock()
			stopErr = r.stopRuntime(ctx, id, prevKind, grace)
			r.recorder.RecordDrain(ctx, "hold", r.clock().Sub(drainStart))
		}
		r.mod.mu.Lock()
		delete(r.mod.active, id)
		delete(r.mod.backends, id)
		r.mod.held[id] = *held
		r.mod.mu.Unlock()
		r.recorder.RecordEvent(ctx, "hold", "held")
		r.logger.WarnContext(ctx, "plugin held on reload", "component", "plugin_reconcile", "plugin_id", id, "action", "hold", "code", string(held.Code), "duration_ms", r.clock().Sub(start).Milliseconds())
		return true, stopErr
	}
	if active == nil {
		return false, nil
	}

	action := "activate"
	if wasRunning {
		action = "upgrade"
	}
	var switchStopErr error
	if wasRunning && prevKind != active.Kind {
		drainStart := r.clock()
		switchStopErr = r.stopRuntime(ctx, id, prevKind, grace)
		r.recorder.RecordDrain(ctx, action, r.clock().Sub(drainStart))
		if switchStopErr != nil {
			r.logger.WarnContext(ctx, "plugin reload backend switch stop failed", "component", "plugin_reconcile", "plugin_id", id, "action", action, "error", switchStopErr)
		}
	}

	drainStart := r.clock()
	upsertErr := r.startRuntime(ctx, active, grace)
	if wasRunning && prevKind == active.Kind {
		r.recorder.RecordDrain(ctx, action, r.clock().Sub(drainStart))
	}
	if upsertErr != nil {
		_ = r.stopRuntime(ctx, id, active.Kind, grace)
		r.mod.mu.Lock()
		delete(r.mod.active, id)
		delete(r.mod.backends, id)
		r.mod.held[id] = Held{ID: id, Code: ErrBackendUnavailable, Detail: upsertErr.Error()}
		r.mod.mu.Unlock()
		r.recorder.RecordEvent(ctx, action, "failed")
		r.logger.WarnContext(ctx, "plugin reload activation failed", "component", "plugin_reconcile", "plugin_id", id, "action", action, "duration_ms", r.clock().Sub(start).Milliseconds())
		return true, errors.Join(switchStopErr, upsertErr)
	}

	r.mod.mu.Lock()
	r.mod.active[id] = *active
	r.mod.backends[id] = active.Kind
	delete(r.mod.held, id)
	r.mod.mu.Unlock()
	r.recorder.RecordEvent(ctx, action, "ok")
	r.logger.InfoContext(ctx, "plugin reloaded", "component", "plugin_reconcile", "plugin_id", id, "action", action, "duration_ms", r.clock().Sub(start).Milliseconds())
	return true, switchStopErr
}

func (r *PluginReconciler) startRuntime(ctx context.Context, active *Active, grace time.Duration) error {
	switch active.Kind {
	case BackendConnector, BackendBrowser:
		if r.mod.connectors == nil {
			return Errorf(ErrStorage, "connector manager is not configured")
		}
		cfg := connectorConfigFromActive(active)
		return r.mod.connectors.UpsertPlugin(ctx, &cfg, grace)
	case BackendMCP:
		if r.mcpRuntime == nil {
			return Errorf(ErrStorage, "mcp plugin runtime is not configured")
		}
		return r.mcpRuntime.UpsertPlugin(ctx, active, grace)
	default:
		return Errorf(ErrInvalidArgument, "unsupported plugin backend %q", active.Kind)
	}
}

func (r *PluginReconciler) stopRuntime(ctx context.Context, id, kind string, grace time.Duration) error {
	switch kind {
	case BackendConnector, BackendBrowser:
		if r.mod.connectors == nil {
			return nil
		}
		return r.mod.connectors.RemovePlugin(ctx, id, grace)
	case BackendMCP:
		if r.mcpRuntime == nil {
			return nil
		}
		return r.mcpRuntime.RemovePlugin(ctx, id, grace)
	default:
		return nil
	}
}

func (r *PluginReconciler) readFingerprints(ctx context.Context) (map[string]pluginFingerprint, error) {
	records, err := r.mod.registry.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]pluginFingerprint, len(records))
	for i := range records {
		rec := &records[i]
		grants, err := r.mod.registry.Grants(ctx, rec.ID)
		if err != nil {
			return nil, err
		}
		out[rec.ID] = pluginFingerprint{
			ID:              rec.ID,
			State:           rec.State,
			Version:         rec.Version,
			ApprovedVersion: rec.ApprovedVersion,
			UpdatedAt:       rec.UpdatedAt.UTC().Format(time.RFC3339Nano),
			GrantsHash:      hashGrants(grants),
			AuthStat:        tokenStat(r.mod.secretsDir, rec.ID),
		}
	}
	return out, nil
}

func hashGrants(grants []GrantRecord) string {
	sorted := slices.Clone(grants)
	slices.SortFunc(sorted, func(a, b GrantRecord) int {
		if a.Surface != b.Surface {
			return strings.Compare(a.Surface, b.Surface)
		}
		if a.Value != b.Value {
			return strings.Compare(a.Value, b.Value)
		}
		return strings.Compare(a.Fingerprint, b.Fingerprint)
	})
	h := sha256.New()
	for i := range sorted {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\n", sorted[i].Surface, sorted[i].Value, sorted[i].Fingerprint)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func tokenStat(secretsDir, id string) string {
	if secretsDir == "" {
		return "absent|absent"
	}
	statOne := func(name string) string {
		info, err := os.Stat(filepath.Join(secretsDir, id, name))
		if err != nil {
			return "absent"
		}
		return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	return statOne("token.json") + "|" + statOne(auth.BrowserSessionFileName)
}

func (r *PluginReconciler) currentSummary(reloaded []string) ReconcileSummary {
	r.mod.mu.RLock()
	defer r.mod.mu.RUnlock()
	active := make([]string, 0, len(r.mod.active))
	for id := range r.mod.active {
		active = append(active, id)
	}
	slices.Sort(active)
	held := make([]Held, 0, len(r.mod.held))
	for _, h := range r.mod.held {
		held = append(held, h)
	}
	slices.SortFunc(held, func(a, b Held) int { return strings.Compare(a.ID, b.ID) })
	return ReconcileSummary{
		Reloaded: reloaded,
		Active:   active,
		Held:     held,
	}
}
