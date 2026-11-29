package skills

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	shortDigestLen          = 12
	defaultTaintSourceLabel = "content from outside your control"
)

type OperationDeps struct {
	Engine      *Engine
	DefaultRoot string
}

type Operations struct {
	engine      *Engine
	defaultRoot string
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Engine == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "skills operation deps need an engine")
	}
	return &Operations{engine: deps.Engine, defaultRoot: deps.DefaultRoot}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationAccept, Handle: o.accept, Preview: o.previewAccept},
		{ID: operationCreate, Handle: o.create},
		{ID: operationDisable, Handle: o.disable},
		{ID: operationDoctor, Handle: o.doctor},
		{ID: operationList, Handle: o.list},
		{ID: operationReject, Handle: o.reject},
		{ID: operationReview, Handle: o.review},
		{ID: operationShow, Handle: o.show},
		{ID: operationValidate, Handle: o.validate},
	}
}

func moduleFailure(err error) error {
	return operation.ModuleFailure[ErrorCode](err)
}

func notPerformedFailure(err error) error {
	if code, ok := fault.CodeOf[operation.ErrorCode](err); ok {
		return operation.NotPerformed(code, err)
	}
	if code, ok := fault.CodeOf[ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[ErrorCode](err))
	}
	return operation.NotPerformed(ErrorCodeInvalidArgument, operation.RenderedOnce[ErrorCode](err))
}

func (o *Operations) requireEngine() error {
	if o == nil || o.engine == nil {
		return Errorf(ErrorCodeSkillUnavailable, "skills are not available")
	}
	return nil
}

func originScope(raw string) string {
	var origin struct {
		Scope string `json:"scope"`
	}
	if err := json.Unmarshal([]byte(raw), &origin); err != nil || origin.Scope == "" {
		return "unknown"
	}
	return origin.Scope
}

func formatGrantList(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func acceptPreviewDigest(id, digest string, grants []string, taintSource, clearingSource string) string {
	h := sha256.New()
	for _, part := range []string{id, digest, taintSource, clearingSource} {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(part), part)
	}
	_, _ = fmt.Fprintf(h, "%d\x00", len(grants))
	for _, grant := range grants {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(grant), grant)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func callerTaintSource(caller *operation.Caller) string {
	if caller == nil || !caller.Tainted {
		return ""
	}
	if source := strings.TrimSpace(caller.TaintSource); source != "" {
		return source
	}
	return defaultTaintSourceLabel
}

func (o *Operations) list(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		State string `json:"state"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	report, err := o.engine.Doctor(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(report.Rows))
	for _, row := range report.Rows {
		if in.State != "" && row.State != in.State {
			continue
		}
		digest := row.Digest
		if len(digest) > shortDigestLen {
			digest = digest[:shortDigestLen]
		}
		rows = append(rows, map[string]any{
			"id":     row.ID,
			"name":   row.Name,
			"state":  row.State,
			"digest": digest,
			"origin": originScope(row.Origin),
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (o *Operations) doctor(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	report, err := o.engine.Doctor(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(report.Rows))
	for _, row := range report.Rows {
		findings := strings.Join(row.Findings, ",")
		rows = append(rows, map[string]any{
			"id":       row.ID,
			"name":     row.Name,
			"state":    row.State,
			"digest":   row.Digest,
			"origin":   row.Origin,
			"findings": findings,
		})
	}
	conflicts := make([]map[string]any, 0, len(report.Conflicts))
	for _, group := range report.Conflicts {
		conflicts = append(conflicts, map[string]any{
			"name": group.Name,
			"ids":  group.IDs,
		})
	}
	return operation.JSONResult(map[string]any{
		"total":           len(rows),
		"conflicts":       len(report.Conflicts),
		"conflict_groups": conflicts,
		"rows":            rows,
	})
}

func (o *Operations) show(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	bundle, err := o.engine.Review(ctx, in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":                    bundle.ID,
		"name":                  bundle.Name,
		"state":                 bundle.State,
		"digest":                bundle.Digest,
		"origin":                bundle.Origin,
		"description":           bundle.Description,
		"compatibility":         bundle.Compatibility,
		"requested":             nonNilSlice(bundle.Requested),
		"granted":               nonNilSlice(bundle.Granted),
		"reviewed_at":           bundle.ReviewedAt,
		"accepted_taint_source": bundle.AcceptedTaintSource,
		"findings":              nonNilSlice(bundle.Findings),
	})
}

func (o *Operations) review(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	bundle, err := o.engine.Review(ctx, in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if bundle.State != StateQuarantined {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeSkillInvalid, "skill is not quarantined for review"))
	}
	return operation.JSONResult(map[string]any{
		"id":             bundle.ID,
		"name":           bundle.Name,
		"state":          bundle.State,
		"origin":         bundle.Origin,
		"digest":         bundle.Digest,
		"digest_changed": bundle.DigestChanged,
		"description":    bundle.Description,
		"compatibility":  bundle.Compatibility,
		"requested":      nonNilSlice(bundle.Requested),
		"allowed_tools":  nonNilSlice(bundle.AllowedTools),
		"granted":        nonNilSlice(bundle.Granted),
		"scripts":        nonNilSlice(bundle.Scripts),
		"files":          nonNilSlice(bundle.Files),
		"links":          nonNilSlice(bundle.Links),
		"findings":       nonNilSlice(bundle.Findings),
	})
}

func (o *Operations) validate(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	dir, err := call.Dir(ctx, "path")
	if err != nil {
		return operation.Result{}, err
	}
	digest, findings, err := o.engine.ValidateRoot(ctx, dir.Root(), dir.Name())
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if len(findings) > 0 {
		return operation.Result{}, moduleFailure(Errorf(ErrorCodeSkillInvalid, "skill package failed validation: %s", strings.Join(findings, ", ")))
	}
	return operation.JSONResult(map[string]any{
		"valid":    true,
		"digest":   digest,
		"findings": []string{},
	})
}

func (o *Operations) create(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Root        string `json:"root"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	targetRoot := in.Root
	if targetRoot == "" {
		targetRoot = o.defaultRoot
	}
	if targetRoot == "" {
		return operation.Result{}, notPerformedFailure(Errorf(ErrorCodeInvalidArgument, "skills roots are not configured"))
	}
	if _, err := o.engine.checkStageDraft(ctx, in.Name, in.Description, targetRoot); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	summary, err := o.engine.StageDraft(ctx, in.Name, in.Description, targetRoot)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":     summary.ID,
		"name":   in.Name,
		"state":  StateQuarantined,
		"digest": summary.Digest,
	})
}

func (o *Operations) previewAccept(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	var in struct {
		ID     string   `json:"id"`
		Digest string   `json:"digest"`
		Grant  []string `json:"grant"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	taintSource := callerTaintSource(&call.Caller)
	allowClearTaint := call.Caller.Surface != operation.SurfaceAgent && taintSource == ""
	record, granted, _, clearingTaint, err := o.engine.prepareAccept(ctx, in.ID, in.Digest, in.Grant, allowClearTaint)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	bundle, err := o.engine.Review(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if bundle.DigestChanged || bundle.Digest != in.Digest {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeSkillDigestChanged, "skill content changed since review"))
	}
	header := "accept skill: " + bundle.ID + " (" + bundle.Name + ")"
	if clearingTaint {
		header = "re-accept skill (clears taint): " + bundle.ID + " (" + bundle.Name + ")"
	}
	lines := []string{
		header,
		"digest: " + bundle.Digest,
		"origin: " + bundle.Origin,
		"requested capabilities: " + formatGrantList(bundle.Requested),
		"grants: " + formatGrantList(granted),
		"allowed tools: " + formatGrantList(bundle.AllowedTools),
		"scripts: " + formatGrantList(bundle.Scripts),
	}
	if len(bundle.Findings) > 0 {
		lines = append(lines, "findings: "+strings.Join(bundle.Findings, ", "))
	}
	clearingSource := ""
	if clearingTaint {
		clearingSource = record.AcceptedTaintSource
		lines = append(lines, "previous taint source: "+clearingSource)
	} else if taintSource != "" {
		lines = append(lines, "taint label: future turns activating this skill will carry taint from "+taintSource)
	}
	return operation.Preview{
		Lines:  lines,
		Digest: acceptPreviewDigest(bundle.ID, bundle.Digest, granted, taintSource, clearingSource),
	}, nil
}

func (o *Operations) accept(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID     string   `json:"id"`
		Digest string   `json:"digest"`
		Grant  []string `json:"grant"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	taintSource := callerTaintSource(&call.Caller)
	allowClearTaint := call.Caller.Surface != operation.SurfaceAgent && taintSource == ""
	var applied bool
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		record, granted, encoded, clearingTaint, err := o.engine.prepareAccept(ctx, in.ID, in.Digest, in.Grant, allowClearTaint)
		if err != nil {
			return operation.Result{}, err
		}
		clearingSource := ""
		if clearingTaint {
			clearingSource = record.AcceptedTaintSource
		}
		if call.PreviewDigest != "" {
			if acceptPreviewDigest(in.ID, in.Digest, granted, taintSource, clearingSource) != call.PreviewDigest {
				return operation.Result{}, operation.NotPerformed(
					operation.ErrorCodePreviewStale,
					operation.NewError(operation.ErrorCodePreviewStale, "the skill changed since the preview"),
				)
			}
		}
		bundle, err := o.engine.Review(ctx, in.ID)
		if err != nil {
			return operation.Result{}, err
		}
		if bundle.DigestChanged || bundle.Digest != in.Digest {
			return operation.Result{}, operation.NotPerformed(
				operation.ErrorCodePreviewStale,
				operation.NewError(operation.ErrorCodePreviewStale, "skill files on disk changed since the preview"),
			)
		}
		recordedTaint := taintSource
		if clearingTaint {
			recordedTaint = ""
			if err := o.engine.commitClearTaint(ctx, in.ID, in.Digest, encoded); err != nil {
				return operation.Result{}, err
			}
		} else {
			if err := o.engine.commitAccept(ctx, in.ID, in.Digest, encoded, taintSource); err != nil {
				return operation.Result{}, err
			}
		}
		applied = true
		return operation.JSONResult(map[string]any{
			"id":                    in.ID,
			"name":                  record.Name,
			"state":                 StateActive,
			"digest":                in.Digest,
			"granted":               nonNilSlice(granted),
			"accepted_taint_source": recordedTaint,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !applied {
		return committed, nil
	}
	o.engine.finishAccept(ctx, in.ID, in.Digest)
	return committed, nil
}

func (o *Operations) reject(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var applied bool
	var digest string
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		record, err := o.engine.prepareReject(ctx, in.ID, in.Reason)
		if err != nil {
			return operation.Result{}, err
		}
		if err := o.engine.commitReject(ctx, in.ID); err != nil {
			return operation.Result{}, err
		}
		digest = record.Digest
		applied = true
		return operation.JSONResult(map[string]any{
			"id":     in.ID,
			"state":  StateRejected,
			"reason": in.Reason,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !applied {
		return committed, nil
	}
	o.engine.finishReject(ctx, in.ID, digest, in.Reason)
	return committed, nil
}

func (o *Operations) disable(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	var applied bool
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		if err := o.engine.prepareDisable(ctx, in.ID); err != nil {
			return operation.Result{}, err
		}
		if err := o.engine.commitDisable(ctx, in.ID); err != nil {
			return operation.Result{}, err
		}
		applied = true
		return operation.JSONResult(map[string]any{
			"id":    in.ID,
			"state": StateDisabled,
		})
	})
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if !applied {
		return committed, nil
	}
	o.engine.finishDisable(ctx, in.ID)
	return committed, nil
}

func nonNilSlice(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
