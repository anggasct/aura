package plugin

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"

	"github.com/anggasct/aura/internal/modules/plugin/auth"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/registry"
)

const (
	AuditActionApprove = "plugin_approve"
	AuditActionDisable = "plugin_disable"
	AuditActionRemove  = "plugin_remove"
	AuditActionLogin   = "plugin_login"
	AuditActionLogout  = "plugin_logout"

	restartNotice      = "applies automatically on a running server"
	nextStartNotice    = "takes effect at the next server start"
	cliReloadNotice    = "running server reconciles automatically within poll_interval (or send SIGHUP)"
	inProcessReloadErr = "saved; live reload reported an error (check health)"
)

var (
	errNoLiveReconciler  = errors.New("no live plugin reconciler")
	errHotReloadDisabled = errors.New("plugin hot reload is disabled")
)

type AuditRecorder interface {
	Record(ctx context.Context, action, pluginID, version string) error
}

type OperationDeps struct {
	Service           *Service
	Audit             AuditRecorder
	Registry          *registry.Client
	HotReloadDisabled bool
	OnMutate          func(ctx context.Context, pluginID string) error
	OnReload          func(ctx context.Context) (ReconcileSummary, error)
}

type Operations struct {
	service           *Service
	audit             AuditRecorder
	registry          *registry.Client
	hotReloadDisabled bool
	onMutate          func(ctx context.Context, pluginID string) error
	onReload          func(ctx context.Context) (ReconcileSummary, error)
}

func NewOperations(deps *OperationDeps) (*Operations, error) {
	if deps == nil || deps.Service == nil {
		return nil, Errorf(ErrInvalidArgument, "plugin operation deps need a service")
	}
	return &Operations{
		service:           deps.Service,
		audit:             deps.Audit,
		registry:          deps.Registry,
		hotReloadDisabled: deps.HotReloadDisabled,
		onMutate:          deps.OnMutate,
		onReload:          deps.OnReload,
	}, nil
}

func UnavailableOperations() *Operations {
	return &Operations{}
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationApprove, Handle: o.approve, Preview: o.previewApprove},
		{ID: operationDisable, Handle: o.disable},
		{ID: operationInstall, Handle: o.install},
		{ID: operationList, Handle: o.list},
		{ID: operationLogin, Handle: o.login},
		{ID: operationLogout, Handle: o.logout},
		{ID: operationReload, Handle: o.reload},
		{ID: operationRemove, Handle: o.remove, Preview: o.previewRemove},
		{ID: operationReview, Handle: o.review},
		{ID: operationSearch, Handle: o.search},
	}
}

func (o *Operations) notifyMutated(ctx context.Context, pluginID string) string {
	if o != nil && o.hotReloadDisabled {
		return nextStartNotice
	}
	if o == nil || o.onMutate == nil {
		return restartNotice
	}
	if err := o.onMutate(ctx, pluginID); err != nil {
		if errors.Is(err, errHotReloadDisabled) {
			return nextStartNotice
		}
		return inProcessReloadErr
	}
	return restartNotice
}

func withNotice(res operation.Result, notice string) operation.Result {
	var body map[string]any
	if err := json.Unmarshal(res.Data, &body); err != nil || body == nil {
		return res
	}
	body["notice"] = notice
	updated, err := operation.JSONResult(body)
	if err != nil {
		return res
	}
	return updated
}

func moduleFailure(err error) error {
	if _, ok := fault.CodeOf[auth.ErrorCode](err); ok {
		return operation.ModuleFailure[auth.ErrorCode](err)
	}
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
	if code, ok := fault.CodeOf[auth.ErrorCode](err); ok {
		return operation.NotPerformed(code, operation.RenderedOnce[auth.ErrorCode](err))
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
	return operation.NotPerformed(ErrInvalidArgument, operation.RenderedOnce[ErrorCode](err))
}

func (o *Operations) requireService() error {
	if o == nil || o.service == nil {
		return Errorf(ErrStorage, "plugins are not available")
	}
	return nil
}

func recordAudit(ctx context.Context, audit AuditRecorder, action, pluginID, version string) error {
	if audit == nil {
		return nil
	}
	return audit.Record(ctx, action, pluginID, version)
}

func dashIfEmpty(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

func diffLines(diff *Diff) []string {
	var lines []string
	add := func(label string, changes []Change) {
		for i := range changes {
			line := fmt.Sprintf("  %s %s %s: %s", label, changes[i].Surface, changes[i].Value, changes[i].Kind)
			if changes[i].Detail != "" {
				line += " (" + changes[i].Detail + ")"
			}
			lines = append(lines, line)
		}
	}
	add("restart", diff.Restart)
	add("widened", diff.Widened)
	add("removed", diff.Removed)
	return lines
}

func toolPolicyFlags(tool *ReviewTool) []string {
	var flags []string
	if tool.ExactDisplay {
		flags = append(flags, "exact_display")
	}
	if tool.NoStandingGrant {
		flags = append(flags, "no_standing_grant")
	}
	return flags
}

func FormatReview(review *Review) []string {
	return reviewLines(review)
}

func reviewLines(review *Review) []string {
	lines := []string{
		fmt.Sprintf("Plugin: %s (%s)", review.ID, review.Name),
		"State: " + review.State,
		fmt.Sprintf("Version: %s (approved: %s)", review.Version, dashIfEmpty(review.ApprovedVersion)),
		"Digest: " + review.Digest,
		"Description: " + review.Description,
		fmt.Sprintf("Backend: %s %s", review.Backend.Kind, backendTarget(&review.Backend)),
		"Auth: " + authSummary(&review.Auth),
		"Capabilities: " + dashIfEmpty(strings.Join(review.Capabilities, ", ")),
		"Egress: " + dashIfEmpty(strings.Join(review.Egress, ", ")),
	}
	if len(review.Secrets) == 0 {
		lines = append(lines, "Secrets: -")
	} else {
		lines = append(lines, "Secrets:")
		for i := range review.Secrets {
			lines = append(lines, fmt.Sprintf("  %s -> %s", review.Secrets[i].Name, review.Secrets[i].Ref))
		}
	}
	if len(review.Tools) == 0 {
		lines = append(lines, "Tools: -")
	} else {
		lines = append(lines, "Tools:")
		for i := range review.Tools {
			tool := &review.Tools[i]
			lines = append(lines, fmt.Sprintf("  %s [%s]: %s", tool.ID, tool.Tier, tool.Description))
			if len(tool.Display) > 0 {
				lines = append(lines, "    approval shows, in order: "+strings.Join(tool.Display, ", "))
			}
			if flags := toolPolicyFlags(tool); len(flags) > 0 {
				lines = append(lines, "    approval policy: "+strings.Join(flags, ", "))
			}
		}
	}
	if review.Diff != nil {
		if review.Diff.Empty() {
			lines = append(lines, "Changes since approval: none")
		} else {
			lines = append(lines, "Changes since approval:")
			lines = append(lines, diffLines(review.Diff)...)
		}
	}
	return lines
}

func backendTarget(backend *BackendSummary) string {
	if backend.URL != "" {
		return backend.URL
	}
	return strings.TrimSpace(backend.Command + " " + strings.Join(backend.Args, " "))
}

func authSummary(spec *Auth) string {
	switch spec.Kind {
	case "", AuthNone:
		return "none"
	case AuthOAuth2:
		return fmt.Sprintf("oauth2 (authorize %s, token %s, scopes %s, redirect %s, client id secret %s, client secret secret %s%s%s)",
			spec.AuthorizeURL, spec.TokenURL, strings.Join(sortedStrings(spec.Scopes), " "), spec.RedirectURI,
			spec.ClientIDSecret, dashIfEmpty(spec.ClientSecretSecret), oauthExtrasSummary(spec), authHostsSummary(spec.Hosts))
	case AuthBasic:
		return fmt.Sprintf("basic (username %s, password %s%s)", spec.UsernameSecret, spec.PasswordSecret, authHostsSummary(spec.Hosts))
	case AuthBrowserSession:
		loginPart := ""
		if spec.LoginURL != "" {
			loginPart = ", login url " + spec.LoginURL
		}
		return fmt.Sprintf("browser_session (hosts %s%s)", strings.Join(sortedStrings(spec.Hosts), ", "), loginPart)
	default:
		return fmt.Sprintf("%s (secret %s%s)", spec.Kind, spec.Secret, authHostsSummary(spec.Hosts))
	}
}

func oauthExtrasSummary(spec *Auth) string {
	var extras string
	if len(spec.AuthorizeParams) > 0 {
		keys := slices.Sorted(maps.Keys(spec.AuthorizeParams))
		pairs := make([]string, 0, len(keys))
		for _, key := range keys {
			pairs = append(pairs, key+"="+spec.AuthorizeParams[key])
		}
		extras += ", authorize params " + strings.Join(pairs, " ")
	}
	if spec.Issuer != "" {
		extras += ", issuer " + spec.Issuer
	}
	if spec.AccessOnly {
		extras += ", access only (no refresh token required)"
	}
	return extras
}

func authHostsSummary(hosts []string) string {
	if len(hosts) == 0 {
		return ""
	}
	return ", credential sent to " + strings.Join(sortedStrings(hosts), ", ")
}

func sortedStrings(values []string) []string {
	out := slices.Clone(values)
	slices.Sort(out)
	return out
}

func approvePreviewDigest(id, version, digest string) string {
	h := sha256.New()
	for _, part := range []string{id, version, digest} {
		_, _ = fmt.Fprintf(h, "%d:%s\x00", len(part), part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (o *Operations) list(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	summaries, err := o.service.List(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	rows := make([]map[string]any, 0, len(summaries))
	for i := range summaries {
		rows = append(rows, map[string]any{
			"id":               summaries[i].ID,
			"name":             summaries[i].Name,
			"state":            summaries[i].State,
			"version":          summaries[i].Version,
			"approved_version": summaries[i].ApprovedVersion,
			"digest_prefix":    summaries[i].DigestPrefix,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func pluginExtractLimits() registry.ExtractLimits {
	return registry.ExtractLimits{
		MaxCompressedBytes: MaxBundleFileBytes,
		MaxExpandedBytes:   MaxBundleBytes,
		MaxFileBytes:       MaxBundleFileBytes,
		MaxEntries:         MaxBundleEntries,
		MaxDepth:           16,
		MaxPathBytes:       512,
	}
}

func (o *Operations) search(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.registry == nil {
		return operation.Result{}, moduleFailure(fault.New(registry.ErrorCodeRegistryDisabled, "curated registry is disabled"))
	}
	var in struct {
		Query string `json:"query"`
		Kind  string `json:"kind"`
		Limit int    `json:"limit"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	if in.Kind == "" {
		in.Kind = "all"
	}
	if in.Limit <= 0 {
		in.Limit = 20
	}
	idx, err := o.registry.LoadIndex(ctx)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	query := strings.ToLower(strings.TrimSpace(in.Query))
	rows := make([]map[string]any, 0, min(len(idx.Plugins), in.Limit))
	for i := range idx.Plugins {
		entry := &idx.Plugins[i]
		if in.Kind != "all" && entry.BackendKind != in.Kind {
			continue
		}
		if query != "" && !pluginEntryMatches(entry, query) {
			continue
		}
		resolved, err := registry.ResolvePlugin(idx, entry.ID, runtime.GOOS, runtime.GOARCH)
		if err != nil {
			continue
		}
		latest := resolved.Version.Version
		toolNames := make([]string, 0, len(entry.Tools))
		for j := range entry.Tools {
			toolNames = append(toolNames, entry.Tools[j].Name)
		}
		rows = append(rows, map[string]any{
			"id":             entry.ID,
			"name":           entry.Name,
			"latest_version": latest,
			"trust_tier":     entry.TrustTier,
			"backend":        entry.BackendKind,
			"auth":           dashIfEmpty(entry.AuthKind),
			"egress":         dashIfEmpty(strings.Join(entry.Egress, ", ")),
			"tools":          dashIfEmpty(strings.Join(toolNames, ", ")),
			"description":    entry.Description,
		})
		if len(rows) >= in.Limit {
			break
		}
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func pluginEntryMatches(entry *registry.PluginEntry, query string) bool {
	if strings.Contains(strings.ToLower(entry.ID), query) ||
		strings.Contains(strings.ToLower(entry.Name), query) ||
		strings.Contains(strings.ToLower(entry.Description), query) {
		return true
	}
	for i := range entry.Tools {
		if strings.Contains(strings.ToLower(entry.Tools[i].Name), query) {
			return true
		}
	}
	return false
}

func (o *Operations) install(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		Ref string `json:"ref"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var (
		result    *InstallResult
		performed bool
		err       error
		source    = "local"
	)
	if strings.TrimSpace(in.Ref) != "" {
		cleanRef := strings.TrimSpace(in.Ref)
		if o.service.HasBuiltIn(cleanRef) && (o.registry == nil || !o.registry.Enabled()) {
			source = "builtin"
			result, err = o.service.InstallBuiltIn(ctx, cleanRef, nil)
			performed = err == nil
		} else {
			source = "registry"
			result, performed, err = o.installFromRegistry(ctx, cleanRef)
		}
	} else {
		dir, dirErr := call.Dir(ctx, "path")
		if dirErr != nil {
			return operation.Result{}, notPerformedFailure(dirErr)
		}
		result, performed, err = o.service.installRootWithOutcome(ctx, dir.Root())
	}
	if err != nil {
		if !performed {
			return operation.Result{}, notPerformedFailure(err)
		}
		return operation.Result{}, moduleFailure(err)
	}
	changes := make([]string, 0, len(result.Diff.Restart)+len(result.Diff.Widened)+len(result.Diff.Removed))
	for _, line := range diffLines(&result.Diff) {
		changes = append(changes, strings.TrimSpace(line))
	}
	shortDigest := result.Digest
	if len(shortDigest) > MinDigestPrefix {
		shortDigest = shortDigest[:MinDigestPrefix]
	}
	next := fmt.Sprintf("review with: aura plugin review %s; approve with: aura plugin approve %s --digest %s", result.ID, result.ID, shortDigest)
	if result.AuthKind == auth.KindOAuth2 || result.AuthKind == auth.KindBrowserSession {
		next += "; then authorize with: aura plugin login " + result.ID
	}
	if result.Unchanged {
		next = "already installed; no change"
	} else if result.Accepted {
		notice := o.notifyMutated(ctx, result.ID)
		next = "the update only removed surface and was accepted; " + notice
	}
	return operation.JSONResult(map[string]any{
		"id":           result.ID,
		"version":      result.Version,
		"digest":       result.Digest,
		"state":        result.State,
		"source":       source,
		"unchanged":    result.Unchanged,
		"accepted":     result.Accepted,
		"egress":       nonNilStrings(result.Egress),
		"auth_kind":    result.AuthKind,
		"capabilities": nonNilStrings(result.Capabilities),
		"tools":        nonNilStrings(result.Tools),
		"changes":      changes,
		"next":         next,
	})
}

func (o *Operations) installFromRegistry(ctx context.Context, rawRef string) (*InstallResult, bool, error) {
	if o.registry == nil {
		return nil, false, fault.New(registry.ErrorCodeRegistryDisabled, "curated registry is disabled")
	}
	if _, _, err := registry.ParseRef(rawRef, registry.KindPlugin); err != nil {
		return nil, false, err
	}
	idx, err := o.registry.LoadIndex(ctx)
	if err != nil {
		return nil, false, err
	}
	resolved, err := registry.ResolvePlugin(idx, rawRef, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return nil, false, err
	}
	stageRoot, cleanup, err := o.service.openRegistryStaging()
	if err != nil {
		return nil, false, err
	}
	defer cleanup()
	if err := o.registry.FetchAndExtract(ctx, resolved.Artifact, stageRoot, pluginExtractLimits()); err != nil {
		return nil, false, err
	}
	return o.service.installFromRegistryWithOutcome(ctx, stageRoot, resolved.Entry.ID, resolved.Version.Version, resolved.ExpectedContentDigest())
}

func (o *Operations) review(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	rev, err := o.service.Review(ctx, in.ID)
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	secrets := make([]string, 0, len(rev.Secrets))
	for i := range rev.Secrets {
		secrets = append(secrets, fmt.Sprintf("%s -> %s", rev.Secrets[i].Name, rev.Secrets[i].Ref))
	}
	toolSummaries := make([]string, 0, len(rev.Tools))
	for i := range rev.Tools {
		tool := &rev.Tools[i]
		entry := fmt.Sprintf("%s [%s]: %s", tool.ID, tool.Tier, tool.Description)
		parts := make([]string, 0, 3)
		if len(tool.Display) > 0 {
			parts = append(parts, "approval shows: "+strings.Join(tool.Display, ", "))
		}
		parts = append(parts, toolPolicyFlags(tool)...)
		if len(parts) > 0 {
			entry += " (" + strings.Join(parts, "; ") + ")"
		}
		toolSummaries = append(toolSummaries, entry)
	}
	changes := []string{}
	if rev.Diff != nil {
		for _, line := range diffLines(rev.Diff) {
			changes = append(changes, strings.TrimSpace(line))
		}
	}
	return operation.JSONResult(map[string]any{
		"id":               rev.ID,
		"name":             rev.Name,
		"state":            rev.State,
		"version":          rev.Version,
		"approved_version": rev.ApprovedVersion,
		"digest":           rev.Digest,
		"description":      rev.Description,
		"backend":          strings.TrimSpace(rev.Backend.Kind + " " + backendTarget(&rev.Backend)),
		"auth":             authSummary(&rev.Auth),
		"capabilities":     nonNilStrings(rev.Capabilities),
		"egress":           nonNilStrings(rev.Egress),
		"secrets":          secrets,
		"tools":            toolSummaries,
		"changes":          changes,
	})
}

func (o *Operations) previewApprove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireService(); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	var in struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	if !validDigestPrefix(in.Digest) {
		return operation.Preview{}, moduleFailure(Errorf(ErrInvalidArgument, "the digest must be at least %d lowercase hex characters", MinDigestPrefix))
	}
	rev, err := o.service.Review(ctx, in.ID)
	if err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	if !strings.HasPrefix(rev.Digest, in.Digest) {
		return operation.Preview{}, moduleFailure(Errorf(ErrDigestMismatch, "the digest does not match the installed version"))
	}
	secretList := make([]string, 0, len(rev.Secrets))
	for i := range rev.Secrets {
		secretList = append(secretList, rev.Secrets[i].Name+" -> "+rev.Secrets[i].Ref)
	}
	toolList := make([]string, 0, len(rev.Tools))
	for i := range rev.Tools {
		tool := &rev.Tools[i]
		tags := append([]string{tool.Tier}, toolPolicyFlags(tool)...)
		toolList = append(toolList, tool.ID+" ["+strings.Join(tags, ", ")+"]")
	}
	lines := []string{
		fmt.Sprintf("approve plugin: %s %s (%s)", rev.ID, rev.Version, rev.Name),
		"digest: " + rev.Digest,
		fmt.Sprintf("backend: %s %s", rev.Backend.Kind, backendTarget(&rev.Backend)),
		"auth: " + authSummary(&rev.Auth),
		"network egress: " + dashIfEmpty(strings.Join(rev.Egress, ", ")),
		"capabilities: " + dashIfEmpty(strings.Join(rev.Capabilities, ", ")),
		"secrets: " + dashIfEmpty(strings.Join(secretList, ", ")),
		"tools: " + dashIfEmpty(strings.Join(toolList, ", ")),
	}
	return operation.Preview{
		Lines:  lines,
		Digest: approvePreviewDigest(rev.ID, rev.Version, rev.Digest),
	}, nil
}

func (o *Operations) approve(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := func() (operation.Result, error) {
		unlock, lockErr := o.service.acquireLock(ctx)
		if lockErr != nil {
			return operation.Result{}, lockErr
		}
		defer unlock()
		return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			prepared, err := o.service.prepareApprove(ctx, in.ID, in.Digest)
			if err != nil {
				return operation.Result{}, err
			}
			if call.PreviewDigest != "" {
				current := approvePreviewDigest(prepared.result.ID, prepared.result.Version, prepared.result.Digest)
				if current != call.PreviewDigest {
					return operation.Result{}, operation.NotPerformed(
						operation.ErrorCodePreviewStale,
						operation.NewError(operation.ErrorCodePreviewStale, "the plugin changed since the preview"),
					)
				}
			}
			if err := o.service.commitApprove(ctx, &prepared.approval); err != nil {
				return operation.Result{}, err
			}
			if err := recordAudit(ctx, o.audit, AuditActionApprove, prepared.result.ID, prepared.result.Version); err != nil {
				return operation.Result{}, err
			}
			return operation.JSONResult(map[string]any{
				"id":      prepared.result.ID,
				"version": prepared.result.Version,
				"digest":  prepared.result.Digest,
				"state":   StateActive,
				"tools":   nonNilStrings(prepared.result.Tools),
				"notice":  restartNotice,
			})
		})
	}()
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return withNotice(committed, o.notifyMutated(ctx, in.ID)), nil
}

func (o *Operations) disable(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	committed, err := func() (operation.Result, error) {
		unlock, lockErr := o.service.acquireLock(ctx)
		if lockErr != nil {
			return operation.Result{}, lockErr
		}
		defer unlock()
		return call.Commit(ctx, func(ctx context.Context) (operation.Result, error) {
			if err := o.service.commitDisable(ctx, in.ID); err != nil {
				return operation.Result{}, err
			}
			if err := recordAudit(ctx, o.audit, AuditActionDisable, in.ID, ""); err != nil {
				return operation.Result{}, err
			}
			return operation.JSONResult(map[string]any{
				"id":     in.ID,
				"state":  StateDisabled,
				"notice": restartNotice,
			})
		})
	}()
	if err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return withNotice(committed, o.notifyMutated(ctx, in.ID)), nil
}

func (o *Operations) previewRemove(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	if err := o.requireService(); err != nil {
		return operation.Preview{}, moduleFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	plan, err := o.service.PreviewRemove(ctx, in.ID)
	if err != nil {
		if isNotFound(err) && call.Caller.Surface == operation.SurfaceAgent {
			return operation.Preview{
				Empty: true,
				Lines: []string{"nothing to remove: plugin " + in.ID + " is not installed"},
			}, nil
		}
		return operation.Preview{}, moduleFailure(err)
	}
	digest := RemovePreviewDigest(plan.ID, plan.State, plan.Version, plan.Digest, plan.InstalledAt)
	lines := []string{
		fmt.Sprintf("remove plugin: %s (state %s, version %s)", plan.ID, plan.State, plan.Version),
		"approved version: " + dashIfEmpty(plan.ApprovedVersion),
		"digest: " + dashIfEmpty(plan.Digest),
		"deletes the plugin registry rows, its bundle directory, and its stored secrets",
		"cannot be undone",
	}
	return operation.Preview{
		Lines:  lines,
		Digest: digest,
	}, nil
}

func (o *Operations) remove(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	opts := RemoveOptions{
		Apply:         true,
		PreviewDigest: call.PreviewDigest,
	}
	if operation.IsResumed(ctx) {
		opts.Resume = &ApprovedRemoval{
			ID:            in.ID,
			PreviewDigest: call.PreviewDigest,
		}
	}
	plan, performed, err := o.service.removeWithOutcome(ctx, in.ID, opts)
	if err != nil {
		if !performed {
			return operation.Result{}, notPerformedFailure(err)
		}
		return operation.Result{}, moduleFailure(err)
	}
	if err := recordAudit(ctx, o.audit, AuditActionRemove, plan.ID, plan.Version); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":      plan.ID,
		"version": plan.Version,
		"state":   plan.State,
		"removed": true,
		"notice":  o.notifyMutated(ctx, plan.ID),
	})
}

func (o *Operations) login(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	var in struct {
		ID    string  `json:"id"`
		Paste bool    `json:"paste"`
		Code  *string `json:"code"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	opts := &auth.LoginOptions{Paste: in.Paste}
	if in.Code != nil {
		opts.Paste = true
		opts.Input = strings.NewReader(*in.Code)
	} else if call.Terminal != nil {
		opts.Input = call.Terminal.In
	}
	if call.Terminal != nil && call.Terminal.Out != nil {
		out := call.Terminal.Out
		opts.Prompt = func(target string) {
			if review, reviewErr := o.service.Review(ctx, in.ID); reviewErr == nil && review.Auth.Kind == AuthBrowserSession {
				_, _ = fmt.Fprintf(out, "Sign in at %s, then paste the JSON cookie snapshot and end input (Ctrl-D):\n", target)
				return
			}
			if opts.Paste {
				_, _ = fmt.Fprintf(out, "Open this URL, approve access, then paste the URL your browser is redirected to:\n%s\n", target)
				return
			}
			_, _ = fmt.Fprintf(out, "Open this URL to approve access; this command waits up to %s for the callback:\n%s\n", auth.LoginTimeout, target)
		}
	}
	if err := o.service.Login(ctx, in.ID, opts); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if err := recordAudit(ctx, o.audit, AuditActionLogin, in.ID, ""); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":     in.ID,
		"status": "logged_in",
		"notice": o.notifyMutated(ctx, in.ID),
	})
}

func (o *Operations) logout(ctx context.Context, call *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	var in struct {
		ID string `json:"id"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, notPerformedFailure(err)
	}
	performed, err := o.service.logoutWithOutcome(ctx, in.ID)
	if err != nil {
		if !performed {
			return operation.Result{}, notPerformedFailure(err)
		}
		return operation.Result{}, moduleFailure(err)
	}
	if err := recordAudit(ctx, o.audit, AuditActionLogout, in.ID, ""); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	return operation.JSONResult(map[string]any{
		"id":     in.ID,
		"status": "logged_out",
		"notice": o.notifyMutated(ctx, in.ID),
	})
}

func (o *Operations) reload(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if err := o.requireService(); err != nil {
		return operation.Result{}, moduleFailure(err)
	}
	if o.hotReloadDisabled {
		return operation.JSONResult(map[string]any{
			"reloaded": []string{},
			"active":   []string{},
			"held":     []string{},
			"notice":   nextStartNotice,
		})
	}
	if o.onReload == nil {
		return operation.JSONResult(map[string]any{
			"reloaded": []string{},
			"active":   []string{},
			"held":     []string{},
			"notice":   cliReloadNotice,
		})
	}
	summary, err := o.onReload(ctx)
	if errors.Is(err, errNoLiveReconciler) {
		return operation.JSONResult(map[string]any{
			"reloaded": []string{},
			"active":   []string{},
			"held":     []string{},
			"notice":   cliReloadNotice,
		})
	}
	if errors.Is(err, errHotReloadDisabled) {
		return operation.JSONResult(map[string]any{
			"reloaded": []string{},
			"active":   []string{},
			"held":     []string{},
			"notice":   nextStartNotice,
		})
	}
	heldIDs := make([]string, 0, len(summary.Held))
	for i := range summary.Held {
		heldIDs = append(heldIDs, summary.Held[i].ID+":"+string(summary.Held[i].Code))
	}
	notice := "reconciled"
	if err != nil {
		notice = inProcessReloadErr
	}
	return operation.JSONResult(map[string]any{
		"reloaded": nonNilStrings(summary.Reloaded),
		"active":   nonNilStrings(summary.Active),
		"held":     heldIDs,
		"notice":   notice,
	})
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}
