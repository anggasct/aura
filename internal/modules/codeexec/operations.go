package codeexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"strings"

	"github.com/anggasct/aura/internal/modules/codeexec/interpreter"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

type ListRow struct {
	Runtime string `json:"runtime"`
	Version string `json:"version"`
	State   string `json:"state"`
	Reason  string `json:"reason,omitempty"`
	Archive string `json:"archive"`
	SHA256  string `json:"sha256"`
}

type OperationDeps struct {
	Store       *interpreter.Store
	Logger      *slog.Logger
	Unavailable error
}

type Operations struct {
	store       *interpreter.Store
	logger      *slog.Logger
	unavailable error
}

func NewOperations(deps *OperationDeps) *Operations {
	if deps == nil {
		return UnavailableOperations(nil)
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Operations{
		store:       deps.Store,
		logger:      logger,
		unavailable: deps.Unavailable,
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
		{ID: operationInstall, Handle: o.install},
		{ID: operationList, Handle: o.list},
		{ID: operationRemove, Handle: o.remove, Preview: o.previewRemove},
	}
}

func moduleFailure(err error) error {
	if fault.HasCode(err, capability.ErrorCodeCapabilityUnavailable) {
		return operation.ModuleFailure[capability.ErrorCode](err)
	}
	if _, ok := fault.CodeOf[interpreter.ErrorCode](err); ok {
		return operation.ModuleFailure[interpreter.ErrorCode](err)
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
		return Errorf(ErrorCodeInvalidArgument, "interpreter store must not be nil")
	}
	return nil
}

func (o *Operations) install(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		Runtime string `json:"runtime"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	file, err := call.File(ctx, "archive")
	if err != nil {
		return operation.Result{}, err
	}
	archivePath := file.Reference()
	_ = file.Close()
	result, err := o.store.Install(ctx, in.Runtime, archivePath)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	o.logger.InfoContext(ctx, "interpreter runtime installed",
		"component", ComponentInterpreter, "runtime", result.Runtime, "version", result.Version)
	return operation.JSONResult(map[string]any{
		"runtime": result.Runtime,
		"version": result.Version,
		"note":    "restart a running server so it verifies the new runtime",
	})
}

func (o *Operations) list(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	verifications, err := o.store.List(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(verifications))
	for _, verification := range verifications {
		pinned, _ := o.store.Manifest().Lookup(verification.Runtime)
		rows = append(rows, map[string]any{
			"runtime": verification.Runtime,
			"version": verification.Version,
			"state":   string(verification.State),
			"reason":  string(verification.Reason),
			"archive": pinned.Archive,
			"sha256":  pinned.SHA256,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func removeDigest(removal interpreter.Removal) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("interpreter.remove:%s:%s:%d", removal.Runtime, strings.Join(removal.Versions, ","), removal.Temporary)))
	return hex.EncodeToString(sum[:])
}

func (o *Operations) previewRemove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireStore(); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	var in struct {
		Runtime string `json:"runtime"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	removal, err := o.store.Remove(ctx, in.Runtime, false)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if len(removal.Versions) == 0 && removal.Temporary == 0 {
		return operation.Preview{
			Empty: true,
			Lines: []string{fmt.Sprintf("nothing to remove: %s is not installed", removal.Runtime)},
		}, nil
	}
	description := fmt.Sprintf("%s versions=%v interrupted_installs=%d", removal.Runtime, removal.Versions, removal.Temporary)
	return operation.Preview{
		Lines:  []string{"remove " + description, "this cannot be undone"},
		Digest: removeDigest(removal),
	}, nil
}

func (o *Operations) remove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireStore(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		Runtime string `json:"runtime"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	preview, err := o.store.Remove(ctx, in.Runtime, false)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if call.PreviewDigest != "" && removeDigest(preview) != call.PreviewDigest {
		return operation.Result{}, operation.NewError(operation.ErrorCodePreviewStale, "installed runtime versions changed after the preview")
	}
	removal, err := o.store.Remove(ctx, in.Runtime, true)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	o.logger.InfoContext(ctx, "interpreter runtime removed",
		"component", ComponentInterpreter, "runtime", removal.Runtime, "versions", len(removal.Versions))
	return operation.JSONResult(map[string]any{
		"runtime":              removal.Runtime,
		"versions":             removal.Versions,
		"interrupted_installs": removal.Temporary,
	})
}
