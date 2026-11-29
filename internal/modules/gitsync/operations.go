package gitsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type RunPassFunc func(ctx context.Context, cfg *Config, store *StateStore) (PassOutcome, error)

type OperationDeps struct {
	Config   *Config
	DataRoot string
	Pass     RunPassFunc
}

type Operations struct {
	config   *Config
	dataRoot string
	pass     RunPassFunc
}

func NewOperations(deps *OperationDeps) *Operations {
	if deps == nil {
		return &Operations{}
	}
	return &Operations{
		config:   deps.Config,
		dataRoot: deps.DataRoot,
		pass:     deps.Pass,
	}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationDoctor, Handle: o.doctor},
		{ID: operationRun, Handle: o.run},
		{ID: operationStatus, Handle: o.status},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func notPerformedFailure(err error) error {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return moduleFailure(err)
}

func (o *Operations) requireConfig() error {
	if o == nil || o.config == nil {
		return Errorf(ErrorCodeNotConfigured, "sync is not configured")
	}
	return nil
}

func openStateStore(dataRoot string) (*StateStore, error) {
	return NewFileStateStore(SyncStatePath(dataRoot))
}

func syncGateValue(ctx context.Context, cfg *Config) (available bool, value string) {
	outcome := CheckGate(ctx, cfg)
	if outcome.Available {
		return true, "enabled"
	}
	reason := strings.TrimSpace(outcome.Reason)
	if reason == "" {
		reason = "refused"
	}
	if !cfg.Enabled {
		return false, "disabled"
	}
	return false, "unavailable: " + reason
}

func formatRef(ref string) string {
	if strings.TrimSpace(ref) == "" {
		return "-"
	}
	return ref
}

func formatSyncTime(at time.Time) string {
	if at.IsZero() {
		return "-"
	}
	return at.UTC().Format(time.RFC3339)
}

func redactSyncReason(err error) string {
	if err == nil {
		return "refused"
	}
	var syncErr *fault.Error[ErrorCode]
	if errors.As(err, &syncErr) {
		reason := strings.TrimSpace(syncErr.Detail)
		if reason == "" {
			reason = string(syncErr.Code)
		}
		return reason
	}
	reason := strings.TrimSpace(err.Error())
	if reason == "" {
		return "refused"
	}
	return reason
}

func newSyncIntentID() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("run-%d", time.Now().UTC().UnixNano())
	}
	return "run-" + hex.EncodeToString(raw[:])
}

func manifestValid(include []string) bool {
	_, err := NormalizeManifest(include)
	return err == nil
}

func transportShapeValid(cfg *Config) bool {
	return ValidateTransportShape(cfg) == nil
}

func decideAdvanceOrConflict(ctx context.Context, localRef, remoteRef string) AdvanceDecision {
	decision, err := DecideAdvance(ctx, localRef, remoteRef)
	if err != nil {
		return AdvanceConflict
	}
	return decision
}

func defaultSyncRunPass(ctx context.Context, cfg *Config, store *StateStore) (PassOutcome, error) {
	if cfg == nil {
		return PassOutcome{}, Errorf(ErrorCodeNotConfigured, "sync is not configured")
	}
	if !manifestValid(cfg.Include) {
		checkpoint := store.Load()
		return PassOutcome{
			State:     WorkerConflict,
			Conflict:  true,
			LocalRef:  checkpoint.LocalRef,
			RemoteRef: checkpoint.RemoteRef,
			Result:    string(AdvanceConflict),
		}, nil
	}
	if !transportShapeValid(cfg) {
		checkpoint := store.Load()
		return PassOutcome{
			State:     WorkerUnknown,
			UnknownID: newSyncIntentID(),
			LocalRef:  checkpoint.LocalRef,
			RemoteRef: checkpoint.RemoteRef,
			Result:    string(WorkerUnknown),
			Retryable: true,
		}, nil
	}
	checkpoint := store.Load()
	if checkpoint.State == WorkerConflict {
		return PassOutcome{
			State:     WorkerConflict,
			Conflict:  true,
			LocalRef:  checkpoint.LocalRef,
			RemoteRef: checkpoint.RemoteRef,
			Result:    string(AdvanceConflict),
		}, nil
	}
	if checkpoint.State == WorkerUnknown && strings.TrimSpace(checkpoint.UnknownID) != "" {
		return PassOutcome{
			State:     WorkerUnknown,
			UnknownID: checkpoint.UnknownID,
			LocalRef:  checkpoint.LocalRef,
			RemoteRef: checkpoint.RemoteRef,
			Result:    string(WorkerUnknown),
			Retryable: true,
		}, nil
	}
	if strings.TrimSpace(checkpoint.LocalRef) != "" && strings.TrimSpace(checkpoint.RemoteRef) != "" {
		switch decideAdvanceOrConflict(ctx, checkpoint.LocalRef, checkpoint.RemoteRef) {
		case AdvanceUpToDate:
			return PassOutcome{
				State:     WorkerIdle,
				LocalRef:  checkpoint.LocalRef,
				RemoteRef: checkpoint.RemoteRef,
				Result:    string(AdvanceUpToDate),
			}, nil
		case AdvanceFastForward:
			return PassOutcome{
				State:     WorkerIdle,
				LocalRef:  checkpoint.LocalRef,
				RemoteRef: checkpoint.RemoteRef,
				Result:    "fast_forwarded",
			}, nil
		default:
			return PassOutcome{
				State:     WorkerConflict,
				Conflict:  true,
				LocalRef:  checkpoint.LocalRef,
				RemoteRef: checkpoint.RemoteRef,
				Result:    string(AdvanceConflict),
			}, nil
		}
	}
	return PassOutcome{
		State:     WorkerUnknown,
		UnknownID: newSyncIntentID(),
		Result:    string(WorkerUnknown),
		Retryable: true,
	}, nil
}

func (o *Operations) status(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireConfig(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	available, _ := syncGateValue(ctx, o.config)
	store, err := openStateStore(o.dataRoot)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	state := store.Load()
	status := string(state.State)
	if !available {
		status = string(WorkerDisabled)
	}
	return operation.JSONResult(map[string]any{
		"state":            status,
		"local_ref":        formatRef(state.LocalRef),
		"remote_ref":       formatRef(state.RemoteRef),
		"last_verified_at": formatSyncTime(state.VerifiedAt),
	})
}

func (o *Operations) run(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireConfig(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	if available, _ := syncGateValue(ctx, o.config); !available {
		return operation.Result{}, notPerformedFailure(Errorf(ErrorCodeGateRefused, "sync gate refused"))
	}
	store, err := openStateStore(o.dataRoot)
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	pass := o.pass
	if pass == nil {
		pass = defaultSyncRunPass
	}
	worker, err := NewWorker(WorkerConfig{
		Interval: time.Duration(o.config.Interval),
	}, store, func(passCtx context.Context) PassOutcome {
		outcome, err := pass(passCtx, o.config, store)
		if err != nil {
			return PassOutcome{
				State:     WorkerUnknown,
				UnknownID: newSyncIntentID(),
				Result:    string(WorkerUnknown),
				Retryable: true,
			}
		}
		return outcome
	})
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	outcome := worker.RunOnce(ctx)
	return operation.JSONResult(map[string]any{
		"result":     formatRef(outcome.Result),
		"local_ref":  formatRef(outcome.LocalRef),
		"remote_ref": formatRef(outcome.RemoteRef),
	})
}

func (o *Operations) doctor(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireConfig(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	_, gate := syncGateValue(ctx, o.config)
	profile := "ok"
	if outcome := CheckProfile(o.config); !outcome.Available {
		reason := strings.TrimSpace(outcome.Reason)
		if reason == "" {
			reason = "refused"
		}
		profile = "invalid: " + reason
	}
	transport := "ok"
	if err := ValidateTransportShape(o.config); err != nil {
		transport = "invalid: " + redactSyncReason(err)
	}
	manifest := "ok"
	if _, err := NormalizeManifest(o.config.Include); err != nil {
		manifest = "invalid: " + redactSyncReason(err)
	}
	store, err := openStateStore(o.dataRoot)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	state := store.Load()
	refs := "ok"
	switch state.State {
	case WorkerConflict, WorkerUnknown:
		refs = string(state.State)
	case WorkerDisabled, WorkerIdle, WorkerRunning:
		refs = "ok"
	}
	return operation.JSONResult(map[string]any{
		"gate":      gate,
		"profile":   profile,
		"transport": transport,
		"manifest":  manifest,
		"refs":      refs,
	})
}
