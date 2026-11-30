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
	store    *AllowStore
	jobStore *JobStore
	jobs     *JobManager
	now      func() time.Time
}

func NewOperations(db *sql.DB, now func() time.Time) *Operations {
	var jobStore *JobStore
	if db != nil {
		jobStore = NewJobStore(db, now)
	}
	return NewOperationsWithJobs(db, jobStore, nil, now)
}

func NewOperationsWithJobs(db *sql.DB, jobStore *JobStore, jobs *JobManager, now func() time.Time) *Operations {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	var store *AllowStore
	if db != nil {
		store = NewAllowStore(db)
	}
	return &Operations{
		store:    store,
		jobStore: jobStore,
		jobs:     jobs,
		now:      now,
	}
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
		{
			ID:     operationExecJobsList,
			Handle: o.jobsList,
		},
		{
			ID:     operationExecJobsStatus,
			Handle: o.jobsStatus,
		},
		{
			ID:     operationExecJobsStop,
			Handle: o.jobsStop,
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

func requireOwnerJobCaller(call *operation.Call) error {
	if call == nil {
		return operation.NewError(operation.ErrorCodeInputInvalid, "operation call must not be nil")
	}
	if (call.Caller.Surface == operation.SurfaceAgent || call.Caller.Surface == operation.SurfaceChat) &&
		call.Caller.Class != principal.ClassOwner {
		return operation.NewError(operation.ErrorCodePolicyDenied, "exec job operations are owner-only")
	}
	return nil
}

func (o *Operations) jobsList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	if err := requireOwnerJobCaller(call); err != nil {
		return operation.Result{}, err
	}
	if o == nil || o.jobStore == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "exec job store is not available")
	}
	var in struct {
		State string `json:"state"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	filter := &JobListFilter{
		State: in.State,
		Limit: in.Limit,
	}
	if call.Caller.Surface == operation.SurfaceAgent {
		if call.Caller.SessionID == "" {
			return operation.JSONResult(map[string]any{"rows": []map[string]any{}})
		}
		filter.SessionID = call.Caller.SessionID
	}
	jobs, err := o.jobStore.List(ctx, filter)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	rows := make([]map[string]any, 0, len(jobs))
	for i := range jobs {
		j := &jobs[i]
		row := map[string]any{
			"id":          j.ID,
			"state":       j.State,
			"command":     j.CommandSummary,
			"cwd":         j.Cwd,
			"started_at":  j.StartedAt,
			"finished_at": j.FinishedAt,
			"session_id":  j.SessionID,
		}
		if j.ExitCode != nil {
			row["exit_code"] = *j.ExitCode
		} else {
			row["exit_code"] = ""
		}
		rows = append(rows, row)
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) jobsStatus(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	if err := requireOwnerJobCaller(call); err != nil {
		return operation.Result{}, err
	}
	if o == nil || o.jobStore == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "exec job store is not available")
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var job *Job
	var err error
	if o.jobs != nil {
		job, err = o.jobs.Status(ctx, in.ID)
	} else {
		job, err = o.jobStore.Get(ctx, in.ID)
	}
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if call.Caller.Surface == operation.SurfaceAgent && job.SessionID != call.Caller.SessionID {
		return operation.Result{}, operation.ModuleFailure[ErrorCode](fault.New(ErrorCodeExecJobNotFound, "exec job not found"))
	}
	return operation.JSONResult(job)
}

func (o *Operations) jobsStop(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := ctx.Err(); err != nil {
		return operation.Result{}, err
	}
	if err := requireOwnerJobCaller(call); err != nil {
		return operation.Result{}, err
	}
	if o == nil || o.jobStore == nil {
		return operation.Result{}, operation.NewError(operation.ErrorCodeSourceUnavailable, "exec job store is not available")
	}
	if o.jobs == nil {
		return operation.Result{}, notPerformed(fault.New(ErrorCodeExecJobUnavailable, "background exec supervisor is not running"))
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	existing, err := o.jobs.Status(ctx, in.ID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeExecJobNotFound) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	if call.Caller.Surface == operation.SurfaceAgent && existing.SessionID != call.Caller.SessionID {
		return operation.Result{}, notPerformed(fault.New(ErrorCodeExecJobNotFound, "exec job not found"))
	}
	job, stopped, err := o.jobs.Stop(ctx, in.ID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeExecJobNotFound) || fault.HasCode(err, ErrorCodeExecJobUnavailable) {
			return operation.Result{}, notPerformed(err)
		}
		return operation.Result{}, operation.ModuleFailure[ErrorCode](err)
	}
	out := map[string]any{
		"id":          job.ID,
		"state":       job.State,
		"stopped":     stopped,
		"signal":      job.Signal,
		"signal_name": job.SignalName,
		"reason":      job.Reason,
	}
	if job.ExitCode != nil {
		out["exit_code"] = *job.ExitCode
	}
	return operation.JSONResult(out)
}
