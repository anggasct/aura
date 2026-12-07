package browser

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/dist"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type Operations struct {
	mod         *Module
	store       *dist.Store
	maxPinAge   time.Duration
	logger      *slog.Logger
	unavailable error
}

func NewOperations(mod *Module) *Operations {
	if mod == nil {
		return UnavailableOperations(nil)
	}
	return &Operations{
		mod:       mod,
		store:     mod.store,
		maxPinAge: time.Duration(mod.cfg.MaxPinAge),
		logger:    mod.logger,
	}
}

func UnavailableOperations(reason error) *Operations {
	if reason == nil {
		reason = fault.New(capability.ErrorCodeCapabilityUnavailable, CapabilityName+": capability is not available")
	}
	return &Operations{
		logger:      slog.New(slog.DiscardHandler),
		unavailable: reason,
	}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: o.status},
		{ID: operationInstall, Handle: o.install},
		{ID: operationRemove, Handle: o.remove, Preview: o.previewRemove},
		{ID: operationClose, Handle: o.closeSession},
	}
}

func moduleFailure(err error) error {
	if fault.HasCode(err, capability.ErrorCodeCapabilityUnavailable) {
		return operation.ModuleFailure[capability.ErrorCode](err)
	}
	if _, ok := fault.CodeOf[dist.ErrorCode](err); ok {
		return operation.ModuleFailure[dist.ErrorCode](err)
	}
	return operation.ModuleFailure[ErrorCode](err)
}

func (o *Operations) requireStore() error {
	if o == nil {
		return fault.New(capability.ErrorCodeCapabilityUnavailable, CapabilityName+": capability is not available")
	}
	if o.unavailable != nil {
		return o.unavailable
	}
	if o.store == nil {
		return Errorf(ErrorCodeInvalidArgument, "browser store must not be nil")
	}
	return nil
}

func (o *Operations) status(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	res, err := o.store.Verify(ctx, dist.DefaultRuntimeID, o.maxPinAge)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.mod != nil {
		o.mod.recordVerification(&res)
	}
	allowAny := call.Caller.Surface != operation.SurfaceAgent
	var snap StatusSnapshot
	if o.mod != nil && o.mod.sessions != nil {
		snap = o.mod.sessions.status(call.Caller.SessionID, allowAny)
	}
	return operation.JSONResult(map[string]any{
		"capability_active": o.mod != nil && o.mod.capabilityActive,
		"runtime_id":        res.ID,
		"installed_version": res.Version,
		"verified":          res.Verified,
		"pin_age_days":      res.PinAgeDays,
		"pin_stale":         res.PinStale,
		"active_session":    snap.ActiveSession,
		"queue_depth":       snap.QueueDepth,
	})
}

func (o *Operations) install(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		Archive string `json:"archive"`
		ID      string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = dist.DefaultRuntimeID
	}
	var (
		installed dist.InstalledRuntime
		err       error
	)
	if call.HasFile("archive") {
		file, fileErr := call.File(ctx, "archive")
		if fileErr != nil {
			return operation.Result{}, fileErr
		}
		installed, err = o.store.InstallFromReader(ctx, id, file)
		_ = file.Close()
	} else {
		installed, err = o.store.InstallFromUpstream(ctx, id)
	}
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.mod != nil {
		if verified, vErr := o.store.Verify(ctx, id, o.maxPinAge); vErr == nil {
			o.mod.recordVerification(&verified)
		}
	}
	o.logger.InfoContext(ctx, "browser runtime installed",
		"component", ComponentBrowser, "runtime_id", installed.ID, "version", installed.Version)
	return operation.JSONResult(map[string]any{
		"id":          installed.ID,
		"version":     installed.Version,
		"sha256":      installed.SHA256,
		"tree_sha256": installed.TreeSHA256,
		"verified":    true,
	})
}

func removePreviewDigest(res *dist.VerificationResult) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("browser.remove:%s:%s:%t:%s", res.ID, res.Version, res.Installed, res.TreeSHA256)))
	return hex.EncodeToString(sum[:])
}

func (o *Operations) previewRemove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireStore(); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = dist.DefaultRuntimeID
	}
	res, err := o.store.Verify(ctx, id, o.maxPinAge)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !res.Installed {
		return operation.Preview{
			Empty: true,
			Lines: []string{fmt.Sprintf("nothing to remove: %s is not installed", res.ID)},
		}, nil
	}
	return operation.Preview{
		Lines: []string{
			fmt.Sprintf("remove browser runtime %s version=%s", res.ID, res.Version),
			"this cannot be undone",
		},
		Digest: removePreviewDigest(&res),
	}, nil
}

func (o *Operations) remove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = dist.DefaultRuntimeID
	}
	current, err := o.store.Verify(ctx, id, o.maxPinAge)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if call.PreviewDigest != "" && removePreviewDigest(&current) != call.PreviewDigest {
		return operation.Result{}, operation.NewError(operation.ErrorCodePreviewStale, "installed browser runtime changed after preview")
	}
	if o.mod != nil && o.mod.sessions != nil {
		o.mod.sessions.closeSession(ctx, "", true)
	}
	removed, err := o.store.Remove(ctx, id)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.mod != nil {
		if updated, vErr := o.store.Verify(ctx, id, o.maxPinAge); vErr == nil {
			o.mod.recordVerification(&updated)
		}
	}
	o.logger.InfoContext(ctx, "browser runtime removed",
		"component", ComponentBrowser, "runtime_id", removed.ID, "version", removed.Version, "removed", removed.Removed)
	return operation.JSONResult(map[string]any{
		"id":      removed.ID,
		"version": removed.Version,
		"removed": removed.Removed,
	})
}

type closeOutput struct {
	Closed          bool   `json:"closed"`
	PreviousSession string `json:"previous_session,omitempty"`
}

func (o *Operations) closeSession(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.mod == nil || o.mod.sessions == nil {
		return operation.JSONResult(closeOutput{Closed: false})
	}
	allowAny := call.Caller.Surface != operation.SurfaceAgent
	closed, previous := o.mod.sessions.closeSession(ctx, call.Caller.SessionID, allowAny)
	return operation.JSONResult(closeOutput{
		Closed:          closed,
		PreviousSession: previous,
	})
}
