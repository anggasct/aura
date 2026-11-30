package skills

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/registry"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	shortDigestLen          = 12
	defaultTaintSourceLabel = "content from outside your control"
)

type OperationDeps struct {
	Engine       *Engine
	DefaultRoot  string
	SecretSource secret.Source
	Registry     *registry.Client
}

type Operations struct {
	engine       *Engine
	defaultRoot  string
	secretSource secret.Source
	registry     *registry.Client
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Engine == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "skills operation deps need an engine")
	}
	return &Operations{
		engine:       deps.Engine,
		defaultRoot:  deps.DefaultRoot,
		secretSource: deps.SecretSource,
		registry:     deps.Registry,
	}, nil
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
		{ID: operationInstall, Handle: o.install},
		{ID: operationList, Handle: o.list},
		{ID: operationReject, Handle: o.reject},
		{ID: operationReview, Handle: o.review},
		{ID: operationSearch, Handle: o.search},
		{ID: operationShow, Handle: o.show},
		{ID: operationValidate, Handle: o.validate},
	}
}

func moduleFailure(err error) error {
	if _, ok := fault.CodeOf[registry.ErrorCode](err); ok {
		return operation.ModuleFailure[registry.ErrorCode](err)
	}
	if _, ok := fault.CodeOf[egress.ErrorCode](err); ok {
		return operation.ModuleFailure[egress.ErrorCode](err)
	}
	return operation.ModuleFailure[ErrorCode](err)
}

func notPerformedFailure(err error) error {
	if code, ok := fault.CodeOf[operation.ErrorCode](err); ok {
		return operation.NotPerformed(code, err)
	}
	if code, ok := fault.CodeOf[registry.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[registry.ErrorCode](err))
	}
	if code, ok := fault.CodeOf[egress.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[egress.ErrorCode](err))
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
		"id":                    bundle.ID,
		"name":                  bundle.Name,
		"state":                 bundle.State,
		"origin":                bundle.Origin,
		"digest":                bundle.Digest,
		"digest_changed":        bundle.DigestChanged,
		"description":           bundle.Description,
		"compatibility":         bundle.Compatibility,
		"requested":             nonNilSlice(bundle.Requested),
		"allowed_tools":         nonNilSlice(bundle.AllowedTools),
		"granted":               nonNilSlice(bundle.Granted),
		"scripts":               nonNilSlice(bundle.Scripts),
		"script_details":        nonNilScriptDetails(bundle.ScriptDetails),
		"files":                 nonNilSlice(bundle.Files),
		"links":                 nonNilSlice(bundle.Links),
		"findings":              nonNilSlice(bundle.Findings),
		"authored_taint_source": bundle.AuthoredTaintSource,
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

type rawDraftFile struct {
	Path    *string `json:"path"`
	Content *string `json:"content"`
}

func decodeDraftFiles(raw json.RawMessage, field string) ([]DraftFile, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, Errorf(ErrorCodeInvalidArgument, "%s must be a JSON array", field)
	}
	var items []json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&items); err != nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "%s must be a JSON array", field)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, Errorf(ErrorCodeInvalidArgument, "%s contains trailing tokens", field)
	}
	if len(items) > maxDraftFileCount {
		return nil, Errorf(ErrorCodeInvalidArgument, "%s exceeds maximum file count", field)
	}
	out := make([]DraftFile, 0, len(items))
	for i := range items {
		elem := bytes.TrimSpace(items[i])
		if len(elem) == 0 || bytes.Equal(elem, []byte("null")) || elem[0] != '{' {
			return nil, Errorf(ErrorCodeInvalidArgument, "%s item must be a JSON object", field)
		}
		var item rawDraftFile
		itemDec := json.NewDecoder(bytes.NewReader(elem))
		itemDec.DisallowUnknownFields()
		if err := itemDec.Decode(&item); err != nil {
			return nil, Errorf(ErrorCodeInvalidArgument, "%s item is not valid", field)
		}
		if err := itemDec.Decode(&struct{}{}); err != io.EOF {
			return nil, Errorf(ErrorCodeInvalidArgument, "%s item contains trailing tokens", field)
		}
		if item.Path == nil || item.Content == nil || *item.Path == "" || *item.Content == "" {
			return nil, Errorf(ErrorCodeInvalidArgument, "%s item requires non-empty path and content", field)
		}
		if len(*item.Path) > maxDraftFilePathBytes || len(*item.Content) > maxDraftFileBytes {
			return nil, Errorf(ErrorCodeInvalidArgument, "%s item exceeds size limit", field)
		}
		out = append(out, DraftFile{Path: *item.Path, Content: *item.Content})
	}
	return out, nil
}

func effectiveAcceptTaint(surface operation.Surface, callerTaint, authoredTaint string) string {
	if callerTaint != "" {
		return callerTaint
	}
	if surface == operation.SurfaceAgent && authoredTaint != "" {
		return authoredTaint
	}
	return ""
}

func (o *Operations) create(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		Name                  string          `json:"name"`
		Description           string          `json:"description"`
		Instructions          string          `json:"instructions"`
		RequestedCapabilities []string        `json:"requested_capabilities"`
		Compatibility         string          `json:"compatibility"`
		License               string          `json:"license"`
		Scripts               json.RawMessage `json:"scripts"`
		References            json.RawMessage `json:"references"`
		Root                  string          `json:"root"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	scripts, err := decodeDraftFiles(in.Scripts, "scripts")
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	references, err := decodeDraftFiles(in.References, "references")
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	targetRoot := in.Root
	if targetRoot == "" {
		targetRoot = o.defaultRoot
	}
	if targetRoot == "" {
		return operation.Result{}, notPerformedFailure(Errorf(ErrorCodeInvalidArgument, "skills roots are not configured"))
	}
	var secretScreen secret.Screen
	if o.secretSource != nil {
		secretScreen, err = o.secretSource.Snapshot(ctx)
		if err != nil {
			return operation.Result{}, notPerformedFailure(codedError(ErrorCodeSkillUnavailable, "secret screening is unavailable", err))
		}
	}
	authoredTaint := callerTaintSource(&call.Caller)
	spec := &DraftSpec{
		Name:                  in.Name,
		Description:           in.Description,
		Instructions:          in.Instructions,
		License:               in.License,
		Compatibility:         in.Compatibility,
		RequestedCapabilities: in.RequestedCapabilities,
		Scripts:               scripts,
		References:            references,
		AuthoredTaintSource:   authoredTaint,
	}
	summary, err := o.engine.StageDraftPackage(ctx, spec, targetRoot, secretScreen)
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	bundle, err := o.engine.Review(ctx, summary.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":                    summary.ID,
		"name":                  in.Name,
		"state":                 bundle.State,
		"digest":                summary.Digest,
		"files":                 nonNilSlice(bundle.Files),
		"scripts":               nonNilSlice(bundle.Scripts),
		"requested":             nonNilSlice(bundle.Requested),
		"authored_taint_source": bundle.AuthoredTaintSource,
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
	callerTaint := callerTaintSource(&call.Caller)
	allowClearTaint := call.Caller.Surface != operation.SurfaceAgent && callerTaint == ""
	record, granted, _, clearingTaint, err := o.engine.prepareAccept(ctx, in.ID, in.Digest, in.Grant, allowClearTaint)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	origin, err := parseLocalOrigin(record.Origin)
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
	if len(bundle.Findings) > 0 {
		return operation.Preview{}, moduleFailure(Errorf(ErrorCodeSkillInvalid, "skill package has validation findings"))
	}
	effectiveTaint := effectiveAcceptTaint(call.Caller.Surface, callerTaint, origin.AuthoredTaintSource)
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
	for _, sd := range bundle.ScriptDetails {
		lines = append(lines, fmt.Sprintf("script: %s (sha256:%s, %s)", sd.Path, shortDigest(sd.SHA256), sd.Interpreter))
	}
	if origin.AuthoredTaintSource != "" {
		lines = append(lines, "authored under taint: "+origin.AuthoredTaintSource)
	}
	clearingSource := ""
	if clearingTaint {
		clearingSource = record.AcceptedTaintSource
		lines = append(lines, "previous taint source: "+clearingSource)
	} else if effectiveTaint != "" {
		lines = append(lines, "taint label: future turns activating this skill will carry taint from "+effectiveTaint)
	}
	return operation.Preview{
		Lines:  lines,
		Digest: acceptPreviewDigest(bundle.ID, bundle.Digest, granted, effectiveTaint, clearingSource),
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
	callerTaint := callerTaintSource(&call.Caller)
	allowClearTaint := call.Caller.Surface != operation.SurfaceAgent && callerTaint == ""
	var (
		applied       bool
		supersededIDs []string
	)
	committed, err := call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
		record, granted, encoded, clearingTaint, err := o.engine.prepareAccept(ctx, in.ID, in.Digest, in.Grant, allowClearTaint)
		if err != nil {
			return operation.Result{}, err
		}
		origin, err := parseLocalOrigin(record.Origin)
		if err != nil {
			return operation.Result{}, err
		}
		effectiveTaint := effectiveAcceptTaint(call.Caller.Surface, callerTaint, origin.AuthoredTaintSource)
		clearingSource := ""
		if clearingTaint {
			clearingSource = record.AcceptedTaintSource
		}
		if call.PreviewDigest != "" {
			if acceptPreviewDigest(in.ID, in.Digest, granted, effectiveTaint, clearingSource) != call.PreviewDigest {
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
		if len(bundle.Findings) > 0 {
			return operation.Result{}, Errorf(ErrorCodeSkillInvalid, "skill package has validation findings")
		}
		recordedTaint := effectiveTaint
		if clearingTaint {
			recordedTaint = ""
			if err := o.engine.commitClearTaint(ctx, in.ID, in.Digest, encoded); err != nil {
				return operation.Result{}, err
			}
		} else {
			var commitErr error
			supersededIDs, commitErr = o.engine.commitAccept(ctx, in.ID, in.Digest, encoded, effectiveTaint)
			if commitErr != nil {
				return operation.Result{}, commitErr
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
	o.engine.finishAccept(ctx, in.ID, in.Digest, supersededIDs)
	return committed, nil
}

func (o *Operations) search(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.registry == nil {
		return operation.Result{}, moduleFailure(fault.New(registry.ErrorCodeRegistryDisabled, "curated registry is disabled"))
	}
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	idx, err := o.registry.LoadIndex(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	query := strings.ToLower(strings.TrimSpace(in.Query))
	rows := make([]map[string]any, 0, min(len(idx.Skills), in.Limit))
	for i := range idx.Skills {
		entry := &idx.Skills[i]
		if query != "" && !skillEntryMatches(entry, query) {
			continue
		}
		latest := latestSkillVersion(entry)
		if latest == "" {
			continue
		}
		rows = append(rows, map[string]any{
			"id":             entry.ID,
			"name":           entry.Name,
			"latest_version": latest,
			"trust_tier":     entry.TrustTier,
			"requested":      formatGrantList(entry.RequestedCapabilities),
			"has_scripts":    entry.HasScripts,
			"description":    entry.Description,
		})
		if len(rows) >= in.Limit {
			break
		}
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func skillEntryMatches(entry *registry.SkillEntry, query string) bool {
	return strings.Contains(strings.ToLower(entry.ID), query) ||
		strings.Contains(strings.ToLower(entry.Name), query) ||
		strings.Contains(strings.ToLower(entry.Description), query)
}

func latestSkillVersion(entry *registry.SkillEntry) string {
	var best string
	for i := range entry.Versions {
		v := &entry.Versions[i]
		if v.Yanked {
			continue
		}
		if best == "" {
			best = v.Version
			continue
		}
		if cmp, err := registry.CompareSemVer(v.Version, best); err == nil && cmp > 0 {
			best = v.Version
		}
	}
	return best
}

func (o *Operations) install(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireEngine(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		Ref  string `json:"ref"`
		Root string `json:"root"`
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
	var (
		res *InstallResult
		err error
	)
	if strings.TrimSpace(in.Ref) != "" {
		if o.registry == nil {
			return operation.Result{}, notPerformedFailure(fault.New(registry.ErrorCodeRegistryDisabled, "curated registry is disabled"))
		}
		if _, _, parseErr := registry.ParseRef(in.Ref, registry.KindSkill); parseErr != nil {
			return operation.Result{}, notPerformedFailure(parseErr)
		}
		idx, loadErr := o.registry.LoadIndex(ctx)
		if loadErr != nil {
			return operation.Result{}, notPerformedFailure(loadErr)
		}
		resolved, resolveErr := registry.ResolveSkill(idx, in.Ref, runtime.GOOS, runtime.GOARCH)
		if resolveErr != nil {
			return operation.Result{}, notPerformedFailure(resolveErr)
		}
		res, err = o.engine.InstallFromRegistry(ctx, resolved, o.registry, targetRoot)
	} else {
		dir, dirErr := call.Dir(ctx, "path")
		if dirErr != nil {
			return operation.Result{}, notPerformedFailure(dirErr)
		}
		res, err = o.engine.InstallLocalDir(ctx, dir.Root(), dir.Name(), targetRoot)
	}
	if err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	next := fmt.Sprintf("review with: aura skills review %s; accept with: aura skills accept %s --digest %s", res.ID, res.ID, res.Digest)
	if res.Unchanged {
		next = "already installed; no change"
	}
	return operation.JSONResult(map[string]any{
		"id":        res.ID,
		"name":      res.Name,
		"version":   res.Version,
		"digest":    res.Digest,
		"state":     res.State,
		"source":    res.Source,
		"unchanged": res.Unchanged,
		"requested": nonNilSlice(res.Requested),
		"scripts":   nonNilSlice(res.Scripts),
		"files":     nonNilSlice(res.Files),
		"next":      next,
	})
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

func nonNilScriptDetails(values []ScriptInfo) []ScriptInfo {
	if values == nil {
		return []ScriptInfo{}
	}
	return values
}

func shortDigest(digest string) string {
	if len(digest) > shortDigestLen {
		return digest[:shortDigestLen]
	}
	return digest
}
