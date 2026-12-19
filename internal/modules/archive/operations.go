package archive

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "archive service must not be nil")
	}
	return &Operations{service: service}, nil
}

func NewOfflineVerifyOperations(cfg *Config, dataRoot string, logger *slog.Logger) (*Operations, error) {
	effective := Default()
	if cfg != nil {
		effective = *cfg
	}
	if effective.DefaultSigAlg == "" {
		effective.DefaultSigAlg = DefaultSigAlg
	}
	if effective.DefaultEncAlg == "" {
		effective.DefaultEncAlg = DefaultEncAlg
	}
	if effective.ChunkSize <= 0 {
		effective.ChunkSize = DefaultConfigChunkSize
	}
	if effective.RebuildBatchSize <= 0 {
		effective.RebuildBatchSize = DefaultRebuildBatchSize
	}
	keyPath := strings.TrimSpace(effective.KeyPath)
	if keyPath == "" && strings.TrimSpace(dataRoot) != "" {
		keyPath = filepath.Join(dataRoot, "archive-keys")
	}
	cryptoReg := NewDefaultCryptoRegistry()
	var keys *KeyStore
	if keyPath != "" {
		var err error
		keys, err = NewKeyStore(keyPath, cryptoReg, nil)
		if err != nil {
			return nil, err
		}
	}
	svc, err := NewService(&ServiceDeps{
		Config: effective,
		Keys:   keys,
		Crypto: cryptoReg,
		Logger: logger,
	})
	if err != nil {
		return nil, err
	}
	return NewOperations(svc)
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationExport, Handle: o.export},
		{ID: operationVerify, Handle: o.verify},
		{ID: operationImport, Handle: o.importBundle, Preview: o.previewImport},
		{ID: operationRewrap, Handle: o.rewrap, Preview: o.previewRewrap},
		{ID: operationForget, Handle: o.forget, Preview: o.previewForget},
		{ID: operationRebuildIndices, Handle: o.rebuildIndices},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func callerOwnerID(call *operation.Call) (string, error) {
	if call == nil {
		return "", errorf(ErrorCodeForbidden, "archive caller is required")
	}
	if call.Caller.Surface != operation.SurfaceCLI && call.Caller.Class != principal.ClassOwner {
		return "", errorf(ErrorCodeForbidden, "archive operations are owner-only")
	}
	return cmp.Or(strings.TrimSpace(call.Caller.PrincipalID), principal.OwnerID), nil
}

func (o *Operations) ready(call *operation.Call, into any) (string, error) {
	if o == nil || o.service == nil {
		return "", moduleFailure(errorf(ErrorCodeUnavailable, "archive module is unavailable"))
	}
	ownerID, err := callerOwnerID(call)
	if err != nil {
		return "", moduleFailure(err)
	}
	if into != nil {
		if err := call.Decode(into); err != nil {
			return "", err
		}
	}
	return ownerID, nil
}

func (o *Operations) export(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ExportRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.Export(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) verify(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in VerifyRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.Verify(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) previewImport(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in ImportRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	res, err := o.service.PreviewImport(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("would import archive %s (%d records, %d artifacts, %d tombstones)", res.ArchiveID, res.RecordCount, res.ArtifactCount, res.TombstoneCount)},
		Digest: res.ManifestSHA256,
	}, nil
}

func (o *Operations) importBundle(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ImportRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.Import(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, moduleFailure(err)
	}
	return res, nil
}

func (o *Operations) previewRewrap(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in RewrapRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	res, err := o.service.PreviewRewrap(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	return operation.Preview{
		Lines:  []string{fmt.Sprintf("would rewrap archive %s (outer signer %s, inner signer %s [%s], suite %s/%s)", res.ArchiveID, res.OuterSignerKeyID, res.InnerSignerKeyID, res.InnerKeyStatus, res.SigAlg, res.EncAlg)},
		Digest: res.ManifestSHA256,
	}, nil
}

func (o *Operations) rewrap(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in RewrapRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := o.service.Rewrap(ctx, ownerID, &in)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(res)
}

func (o *Operations) previewForget(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in ForgetRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Preview{}, err
	}
	res, err := o.service.PreviewForget(ctx, ownerID, &in)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	lines := []string{fmt.Sprintf("would append signed forgetting tombstone and purge %s %q", res.TargetKind, res.TargetID)}
	if len(res.AffectedChildForkIDs) > 0 {
		lines = append(lines, "affected child session forks: "+strings.Join(res.AffectedChildForkIDs, ", "))
	}
	return operation.Preview{
		Lines:  lines,
		Digest: sha256Hex([]byte(res.TargetKind + ":" + res.TargetID)),
	}, nil
}

func (o *Operations) forget(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in ForgetRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.Forget(txCtx, ownerID, &in)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, moduleFailure(err)
	}
	return res, nil
}

func (o *Operations) rebuildIndices(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in RebuildIndicesRequest
	ownerID, err := o.ready(call, &in)
	if err != nil {
		return operation.Result{}, err
	}
	_, replayed, err := call.CheckReceipt(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var memEmbedded, profEmbedded int
	if !replayed {
		memEmbedded, profEmbedded, err = o.service.RebuildEmbeddings(ctx, &in)
		if err != nil {
			return operation.Result{}, moduleFailure(err)
		}
	}
	res, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		out, txErr := o.service.RebuildLocalIndicesTx(txCtx, ownerID, memEmbedded, profEmbedded)
		if txErr != nil {
			return operation.Result{}, txErr
		}
		return operation.JSONResult(out)
	})
	if err != nil {
		return res, moduleFailure(err)
	}
	return res, nil
}
