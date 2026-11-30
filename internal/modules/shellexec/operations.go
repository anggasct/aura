package shellexec

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	store *AllowStore
	now   func() time.Time
}

func NewOperations(db *sql.DB, now func() time.Time) *Operations {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	var store *AllowStore
	if db != nil {
		store = NewAllowStore(db)
	}
	return &Operations{store: store, now: now}
}

func UnavailableOperations() *Operations {
	return &Operations{now: func() time.Time { return time.Now().UTC() }}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{
			ID:     operationExecAllowList,
			Handle: o.allowList,
		},
		{
			ID:      operationExecAllowAdd,
			Preview: o.allowAddPreview,
			Handle:  o.allowAdd,
		},
		{
			ID:     operationExecAllowRevoke,
			Handle: o.allowRevoke,
		},
	}
}

func (o *Operations) allowList(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	if o == nil || o.store == nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available"))
	}
	active, err := o.store.ListActive(ctx)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	builtins := BuiltinSafePatterns()
	rows := make([]map[string]any, 0, len(active)+len(builtins))
	for i := range active {
		r := &active[i]
		rows = append(rows, map[string]any{
			"id":         r.ID,
			"pattern":    r.Label,
			"source":     "owner",
			"created_at": r.CreatedAt.UTC().Format(time.RFC3339),
		})
	}
	for _, pat := range builtins {
		rows = append(rows, map[string]any{
			"id":         "-",
			"pattern":    pat + " *",
			"source":     "builtin_readonly",
			"created_at": "",
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func notPerformed(err error) error {
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return operation.NotPerformed(ErrorCodeAllowStorageFailed, operation.RenderedOnce[ErrorCode](err))
}

func (o *Operations) allowAddPreview(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if call == nil {
		return operation.Preview{}, notPerformed(fault.New(ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.store == nil {
		return operation.Preview{}, notPerformed(fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available"))
	}
	var in struct {
		Pattern string `json:"pattern"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	canonical, label, err := ValidatePattern(in.Pattern)
	if err != nil {
		return operation.Preview{}, notPerformed(err)
	}
	exists, err := o.store.HasActive(ctx, canonical)
	if err != nil {
		return operation.Preview{}, notPerformed(err)
	}
	if exists {
		return operation.Preview{
			Lines:  []string{fmt.Sprintf("exec prefix %q is already auto-approved", label)},
			Digest: previewDigest(canonical),
			Empty:  true,
		}, nil
	}
	activeCount, err := o.store.CountActive(ctx)
	if err != nil {
		return operation.Preview{}, notPerformed(err)
	}
	if activeCount >= maxActiveAllowRules {
		return operation.Preview{}, notPerformed(fault.New(ErrorCodeAllowLimitExceeded, fmt.Sprintf("active exec allowlist limit (%d) reached", maxActiveAllowRules)))
	}
	return operation.Preview{
		Lines: []string{
			"Allow exec command prefix: " + label,
			"Applies to clean owner turns only (tainted turns still require approval).",
		},
		Digest: previewDigest(canonical),
	}, nil
}

func (o *Operations) allowAdd(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil {
		return operation.Result{}, notPerformed(fault.New(ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.store == nil {
		return operation.Result{}, notPerformed(fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available"))
	}
	var in struct {
		Pattern string `json:"pattern"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	canonical, _, err := ValidatePattern(in.Pattern)
	if err != nil {
		return operation.Result{}, notPerformed(err)
	}
	actor := call.Caller.PrincipalID
	if actor == "" {
		actor = principal.OwnerID
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		rule, created, err := o.store.Add(ctx, canonical, actor, o.now().UTC())
		if err != nil {
			return operation.Result{}, err
		}
		return operation.JSONResult(map[string]any{
			"id":      rule.ID,
			"pattern": rule.Pattern,
			"label":   rule.Label,
			"created": created,
		})
	})
	if err != nil {
		if fault.HasCode(err, ErrorCodeAllowInvalidPattern) || fault.HasCode(err, ErrorCodeAllowLimitExceeded) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return committed, nil
}

func (o *Operations) allowRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if call == nil {
		return operation.Result{}, notPerformed(fault.New(ErrorCodeInvalidArgument, "operation call must not be nil"))
	}
	if o == nil || o.store == nil {
		return operation.Result{}, notPerformed(fault.New(ErrorCodeAllowStorageFailed, "exec allow store is not available"))
	}
	var in struct {
		Target string `json:"target"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		rule, revoked, err := o.store.Revoke(ctx, in.Target, o.now().UTC())
		if err != nil {
			return operation.Result{}, err
		}
		if !revoked {
			return operation.Result{}, fault.New(ErrorCodeAllowNotFound, "no active exec allow rule matches this id or pattern")
		}
		return operation.JSONResult(map[string]any{
			"id":      rule.ID,
			"pattern": rule.Pattern,
			"revoked": true,
		})
	})
	if err != nil {
		if fault.HasCode(err, ErrorCodeAllowNotFound) || fault.HasCode(err, ErrorCodeAllowInvalidPattern) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	return committed, nil
}

func previewDigest(canonical string) string {
	sum := sha256.Sum256([]byte("exec.allow-add:" + canonical))
	return hex.EncodeToString(sum[:])
}
