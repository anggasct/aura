package config

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	testConnectionTimeout = 10 * time.Second
	budgetBaselineWindow  = 24 * time.Hour
	undoResultYes         = "yes"
	undoResultLaterChange = "later_change"
	undoResultNo          = "no"
)

type DomainOverridesProvider func(ctx context.Context) map[string]any

type SecretUsageProvider func(ctx context.Context) (map[string][]configcontrol.SecretUsage, error)

type RuntimeStatusProvider func(ctx context.Context, cfg *Config) []appchannel.SettingsRuntimeBadge

type ControlServiceOptions struct {
	BaseYAMLPath        string
	BaseYAMLBytes       []byte
	SafeMode            bool
	Store               *configcontrol.Store
	Secrets             *configcontrol.SecretStore
	Vault               *secret.Vault
	Reload              *ReloadCoordinator
	DomainOverrides     DomainOverridesProvider
	SecretUsage         SecretUsageProvider
	RuntimeStatus       RuntimeStatusProvider
	EgressResolver      egress.Resolver
	AICheckTLSRootCAs   *x509.CertPool
	AICheckClient       func(ep egress.AICheckEndpoint, allowPrivate bool) (*http.Client, error)
	OllamaLookPath      func(file string) (string, error)
	RestartFunc         func(ctx context.Context) error
	RunningCapabilities map[string]bool
	Clock               func() time.Time
	Logger              *slog.Logger
}

type ControlService struct {
	mu                sync.Mutex
	baseYAMLPath      string
	baseYAMLBytes     []byte
	safeMode          bool
	store             *configcontrol.Store
	secrets           *configcontrol.SecretStore
	vault             *secret.Vault
	reload            *ReloadCoordinator
	domainOverrides   DomainOverridesProvider
	secretUsage       SecretUsageProvider
	runtimeStatus     RuntimeStatusProvider
	egressResolver    egress.Resolver
	aiCheckTLSRootCAs *x509.CertPool
	aiCheckClient     func(ep egress.AICheckEndpoint, allowPrivate bool) (*http.Client, error)
	ollamaLookPath    func(file string) (string, error)
	restartFunc       func(ctx context.Context) error
	runningCaps       map[string]bool
	clock             func() time.Time
	logger            *slog.Logger
	aiCheck           *aiCheckCoordinator
}

func NewControlService(opts *ControlServiceOptions) (*ControlService, error) {
	if opts == nil || opts.Store == nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "config control store is required")
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	lookPath := opts.OllamaLookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &ControlService{
		baseYAMLPath:      opts.BaseYAMLPath,
		baseYAMLBytes:     opts.BaseYAMLBytes,
		safeMode:          opts.SafeMode,
		store:             opts.Store,
		secrets:           opts.Secrets,
		vault:             opts.Vault,
		reload:            opts.Reload,
		domainOverrides:   opts.DomainOverrides,
		secretUsage:       opts.SecretUsage,
		runtimeStatus:     opts.RuntimeStatus,
		egressResolver:    opts.EgressResolver,
		aiCheckTLSRootCAs: opts.AICheckTLSRootCAs,
		aiCheckClient:     opts.AICheckClient,
		ollamaLookPath:    lookPath,
		restartFunc:       opts.RestartFunc,
		runningCaps:       opts.RunningCapabilities,
		clock:             clock,
		logger:            logger,
		aiCheck:           newAICheckCoordinator(clock),
	}, nil
}

func (s *ControlService) currentEffectiveLocked(ctx context.Context) (*EffectiveConfig, configcontrol.ActiveState, error) {
	active, rev, err := s.store.Active(ctx)
	if err != nil {
		return nil, configcontrol.ActiveState{}, err
	}
	overlayMap := map[string]any{}
	if rev != nil && strings.TrimSpace(rev.SnapshotJSON) != "" {
		decoded, err := unmarshalJSONMapPreserveInts([]byte(rev.SnapshotJSON))
		if err != nil {
			return nil, configcontrol.ActiveState{}, fmt.Errorf("decode active overlay snapshot: %w", err)
		}
		overlayMap = decoded
	}
	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	var nodeLocalPaths map[string]bool
	if !s.safeMode && active.ActiveRevision > 0 {
		revs, listErr := s.store.ListRevisionsUpTo(ctx, active.ActiveRevision)
		if listErr != nil {
			return nil, configcontrol.ActiveState{}, listErr
		}
		nodeLocalPaths = replayActiveNodeLocalPaths(revs)
	}
	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:           s.baseYAMLPath,
		BaseYAMLBytes:          s.baseYAMLBytes,
		OverlayMap:             overlayMap,
		DomainTableOverrides:   domainOverrides,
		NodeLocalOverridePaths: nodeLocalPaths,
		SafeMode:               s.safeMode,
		PendingRestartFields:   active.PendingRestartFields,
	})
	if err != nil {
		return nil, configcontrol.ActiveState{}, err
	}
	return eff, active, nil
}

func (s *ControlService) Schema(_ context.Context) ([]byte, error) {
	return Schema()
}

func (s *ControlService) GetConfig(ctx context.Context, section string) (*appchannel.ConfigDocumentResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}

	var configPayload any = eff.EffectiveMap
	provPayload := make(map[string]any, len(eff.Provenance))
	trimmed := strings.TrimSpace(section)
	if trimmed != "" {
		val, ok := eff.EffectiveMap[trimmed]
		if !ok {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("unknown config section %q", trimmed))
		}
		configPayload = map[string]any{trimmed: val}
		prefix := "/" + trimmed
		for ptr, meta := range eff.Provenance {
			if ptr == prefix || strings.HasPrefix(ptr, prefix+"/") {
				provPayload[ptr] = meta
			}
		}
	} else {
		for ptr, meta := range eff.Provenance {
			provPayload[ptr] = meta
		}
	}

	canonical, err := configcontrol.CanonicalJSON(map[string]any{
		"rev":    active.ActiveRevision,
		"config": configPayload,
	})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonical)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`

	return &appchannel.ConfigDocumentResponse{
		ActiveRevision:       active.ActiveRevision,
		GlobalRevision:       active.GlobalRevision,
		NodeLocalRevision:    active.NodeLocalRevision,
		ConfigMode:           eff.ConfigMode,
		SafeMode:             eff.SafeMode,
		PendingRestart:       active.PendingRestart,
		PendingRestartFields: active.PendingRestartFields,
		ETag:                 etag,
		Config:               configPayload,
		Provenance:           provPayload,
		HostCapabilities:     buildHostCapabilityStatuses(eff.Config, s.runningCaps, active.PendingRestartFields),
	}, nil
}

func (s *ControlService) GetSettings(ctx context.Context, canEdit bool) (*appchannel.SettingsReadModelResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	pages := SettingsPagesCatalog()
	configPayload := eff.EffectiveMap
	var provPayload map[string]any
	if canEdit {
		provPayload = make(map[string]any, len(eff.Provenance))
		for ptr, meta := range eff.Provenance {
			provPayload[ptr] = meta
		}
	} else {
		pages = FilterSettingsPagesForViewOnly(pages)
		configPayload, provPayload = filterSettingsForViewOnly(eff, pages, s.vaultScreen())
	}
	canonical, err := configcontrol.CanonicalJSON(map[string]any{
		"rev":        active.ActiveRevision,
		"can_edit":   canEdit,
		"config":     configPayload,
		"provenance": provPayload,
	})
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(canonical)
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`

	badges := []appchannel.SettingsRuntimeBadge{}
	if s.runtimeStatus != nil {
		if provided := s.runtimeStatus(ctx, eff.Config); len(provided) > 0 {
			badges = provided
		}
	}

	return &appchannel.SettingsReadModelResponse{
		ActiveRevision:       active.ActiveRevision,
		GlobalRevision:       active.GlobalRevision,
		NodeLocalRevision:    active.NodeLocalRevision,
		ConfigMode:           eff.ConfigMode,
		SafeMode:             eff.SafeMode,
		CanEdit:              canEdit,
		PendingRestart:       active.PendingRestart,
		PendingRestartFields: active.PendingRestartFields,
		ETag:                 etag,
		Config:               configPayload,
		Provenance:           provPayload,
		SettingsPages:        pages,
		StatusBadges:         badges,
		HostCapabilities:     buildHostCapabilityStatuses(eff.Config, s.runningCaps, active.PendingRestartFields),
	}, nil
}

func (s *ControlService) SurfaceIA(_ context.Context) (any, error) {
	return SurfaceIAContract(), nil
}

func (s *ControlService) computeBudgetBaselinesLocked(ctx context.Context, currentEff *EffectiveConfig, activeRev int64, domainOverrides map[string]any) (map[string]int64, error) {
	now := s.clock().UTC()
	cutoff := now.Add(-budgetBaselineWindow)

	currentCaps := extractBudgetCapsMicros(currentEff.Config)
	minNonZero := map[string]int64{}
	observeCaps := func(caps map[string]int64) {
		for field, val := range caps {
			if val <= 0 {
				continue
			}
			prev, exists := minNonZero[field]
			if !exists || val < prev {
				minNonZero[field] = val
			}
		}
	}

	observeCaps(currentCaps)
	if activeRev <= 0 {
		out := make(map[string]int64, len(currentCaps))
		for field := range currentCaps {
			out[field] = minNonZero[field]
		}
		return out, nil
	}

	revs, err := s.store.ListRevisionsUpTo(ctx, activeRev)
	if err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "load revision history for spending-limit baseline", err)
	}
	if len(revs) == 0 {
		out := make(map[string]int64, len(currentCaps))
		for field := range currentCaps {
			out[field] = minNonZero[field]
		}
		return out, nil
	}

	defaultCfg := Default()
	defaultCaps := extractBudgetCapsMicros(&defaultCfg)

	lastBeforeCutoffIdx := -1
	for i := range revs {
		if !revs[i].CreatedAt.After(cutoff) {
			lastBeforeCutoffIdx = i
		}
	}

	if lastBeforeCutoffIdx < 0 {
		observeCaps(extractBudgetCapsForOverlay(currentEff, defaultCaps, currentCaps, map[string]any{}, domainOverrides))
	} else {
		snap, decErr := unmarshalJSONMapPreserveInts([]byte(revs[lastBeforeCutoffIdx].SnapshotJSON))
		if decErr != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, fmt.Sprintf("decode revision %d snapshot for spending-limit baseline", revs[lastBeforeCutoffIdx].Revision), decErr)
		}
		observeCaps(extractBudgetCapsForOverlay(currentEff, defaultCaps, currentCaps, snap, domainOverrides))
	}
	for i := lastBeforeCutoffIdx + 1; i < len(revs); i++ {
		snap, decErr := unmarshalJSONMapPreserveInts([]byte(revs[i].SnapshotJSON))
		if decErr != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, fmt.Sprintf("decode revision %d snapshot for spending-limit baseline", revs[i].Revision), decErr)
		}
		observeCaps(extractBudgetCapsForOverlay(currentEff, defaultCaps, currentCaps, snap, domainOverrides))
	}

	out := make(map[string]int64, len(currentCaps))
	for field := range currentCaps {
		out[field] = minNonZero[field]
	}
	return out, nil
}

func (s *ControlService) Validate(ctx context.Context, req appchannel.ConfigValidateRequest) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	if req.BaseRevision != active.ActiveRevision {
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", req.BaseRevision, active.ActiveRevision))
	}
	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	baselines, err := s.computeBudgetBaselinesLocked(ctx, eff, active.ActiveRevision, domainOverrides)
	if err != nil {
		return nil, err
	}
	plan, err := ValidateAndClassifyPatchWithBaselines(eff, req.Patch, domainOverrides, baselines)
	if err != nil {
		return nil, err
	}
	if fileRefErr := forbiddenFileSecretRefError(plan); fileRefErr != nil {
		return nil, fileRefErr
	}
	if req.MeshScope != "" && req.MeshScope != MeshScopeGlobal && req.MeshScope != MeshScopeNodeLocal {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("invalid mesh_scope %q", req.MeshScope))
	}
	if req.MeshScope == MeshScopeGlobal {
		secretLookup, sErr := s.secretScopeLookup(ctx)
		if sErr != nil {
			return nil, sErr
		}
		if scopeErrs := ValidateMeshScopePartition(req.MeshScope, req.Patch, plan.Diff, secretLookup); len(scopeErrs) > 0 {
			plan.Valid = false
			plan.Errors = append(plan.Errors, scopeErrs...)
		}
	}
	return plan, nil
}

func (s *ControlService) ValidateMergePatch(ctx context.Context, patchJSON []byte) (*PatchPlan, error) {
	patchMap, err := parseStrictMergePatchJSON(patchJSON)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, _, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	return validateEffectiveMergePatch(eff, patchMap, domainOverrides)
}

func (s *ControlService) IssueChallenge(ctx context.Context, dev *appdevice.Device, req appchannel.ConfigChallengeRequest) (*configcontrol.Challenge, error) {
	if dev == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnlockInvalid, "authenticated device is required")
	}
	return s.store.IssueChallenge(ctx, dev.ID, dev.OwnerID, req.ActionKind, req.BaseRevision, req.PayloadSHA256)
}

func (s *ControlService) Apply(ctx context.Context, dev *appdevice.Device, req appchannel.ConfigApplyRequest) (*appchannel.ConfigApplyResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.RestartAfterApply && req.UnlockProof == nil {
		return nil, appchannel.NewConfigUnlockRequiredError("biometric unlock_proof is required when restart_after_apply is set", []string{"restart_after_apply"})
	}
	res, err := s.applyPatchLocked(ctx, dev, req.BaseRevision, req.Patch, req.MeshScope, req.Reason, configcontrol.ActionConfigApply, 0, "", req.UnlockProof)
	if err != nil {
		return nil, err
	}
	if req.RestartAfterApply && (res.RestartRequired || res.PendingRestart) {
		if !res.BiometricVerified {
			return nil, appchannel.NewConfigUnlockRequiredError("biometric verification is required to restart after apply", []string{"restart_after_apply"})
		}
		if s.restartFunc != nil {
			if restartErr := s.restartFunc(ctx); restartErr != nil {
				return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "restart failed after config apply", restartErr)
			}
		}
		res.Restarting = true
	}
	return res, nil
}

// commitAttempts bounds how often a save is planned again after another writer
// moved the active revision.
const commitAttempts = 3

func (s *ControlService) applyPatchLocked(
	ctx context.Context,
	dev *appdevice.Device,
	baseRevision int64,
	patch map[string]any,
	meshScope string,
	reason string,
	actionKind string,
	rollbackFrom int64,
	challengePayloadSHA string,
	unlockProof *configcontrol.UnlockProof,
) (*appchannel.ConfigApplyResponse, error) {
	var (
		beforeEff   *EffectiveConfig
		afterEff    *EffectiveConfig
		prevActive  configcontrol.ActiveState
		committed   *configcontrol.Revision
		nextActive  configcontrol.ActiveState
		autoRebased bool
	)

	// No transaction around this: planning reads vault secrets on their own pool
	// connections, which deadlocks against a held one, and CommitRevision itself
	// rejects a base revision that moved.
	planAndCommit := func() error {
		eff, active, err := s.currentEffectiveLocked(ctx)
		if err != nil {
			return err
		}
		beforeEff = eff
		prevActive = active

		var domainOverrides map[string]any
		if s.domainOverrides != nil {
			domainOverrides = s.domainOverrides(ctx)
		}
		baselines, baseErr := s.computeBudgetBaselinesLocked(ctx, eff, active.ActiveRevision, domainOverrides)
		if baseErr != nil {
			return baseErr
		}

		effectivePatch := patch
		commitBaseRev := active.ActiveRevision
		var unlockBaseRev *int64
		effectivePayloadSHA := challengePayloadSHA

		if baseRevision != active.ActiveRevision {
			if actionKind != configcontrol.ActionConfigApply || baseRevision < 0 || baseRevision > active.ActiveRevision {
				return fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", baseRevision, active.ActiveRevision))
			}
			rebasedPatch, basePlan, rebaseErr := s.attemptAutoRebaseLocked(ctx, eff, active.ActiveRevision, baseRevision, patch, domainOverrides, baselines)
			if rebaseErr != nil {
				return rebaseErr
			}
			effectivePatch = rebasedPatch
			origBase := baseRevision
			unlockBaseRev = &origBase
			if effectivePayloadSHA == "" {
				effectivePayloadSHA = basePlan.CanonicalPatchSHA256
			}
			autoRebased = true
		}

		plan, err := ValidateAndClassifyPatchWithBaselines(eff, effectivePatch, domainOverrides, baselines)
		if err != nil {
			return err
		}
		if len(plan.Tier3Fields) > 0 {
			return fault.New(configcontrol.ErrorCodeTier3Bootstrap, "cannot modify Tier 3 bootstrap fields: "+strings.Join(plan.Tier3Fields, ", "))
		}
		if len(plan.LockedFields) > 0 {
			return fault.New(configcontrol.ErrorCodeFieldLocked, "cannot modify locked fields: "+strings.Join(plan.LockedFields, ", "))
		}
		if fileRefErr := forbiddenFileSecretRefError(plan); fileRefErr != nil {
			return fileRefErr
		}
		if meshScope != "" && meshScope != configcontrol.MeshScopeGlobal && meshScope != configcontrol.MeshScopeNodeLocal {
			return fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("invalid mesh_scope %q", meshScope))
		}
		secretLookup, sErr := s.secretScopeLookup(ctx)
		if sErr != nil {
			return sErr
		}
		if meshScope == configcontrol.MeshScopeGlobal {
			if scopeErrs := ValidateMeshScopePartition(meshScope, effectivePatch, plan.Diff, secretLookup); len(scopeErrs) > 0 {
				msgs := make([]string, 0, len(scopeErrs))
				for _, se := range scopeErrs {
					msgs = append(msgs, se.Path+": "+se.Message)
				}
				return fault.New(configcontrol.ErrorCodeMeshScopeViolation, strings.Join(msgs, "; "))
			}
		}

		if !plan.Valid {
			msgs := make([]string, 0, len(plan.Errors))
			errCode := configcontrol.ErrorCodeInvalidArgument
			for _, fe := range plan.Errors {
				if fe.Code == string(configcontrol.ErrorCodePersonaToolsPolicyRequired) {
					errCode = configcontrol.ErrorCodePersonaToolsPolicyRequired
				}
				msgs = append(msgs, fe.Path+": "+fe.Message)
			}
			return fault.New(errCode, strings.Join(msgs, "; "))
		}

		if plan.BiometricRequired && unlockProof == nil {
			return appchannel.NewConfigUnlockRequiredError("biometric unlock_proof is required: "+strings.Join(plan.BiometricReasons, ", "), plan.BiometricReasons)
		}

		resolvedMeshScope := meshScope
		if resolvedMeshScope == "" {
			resolvedMeshScope = configcontrol.MeshScopeGlobal
			for _, d := range plan.Diff {
				if FieldMetaForPath(d.Path).MeshScope == MeshScopeNodeLocal {
					resolvedMeshScope = configcontrol.MeshScopeNodeLocal
					break
				}
			}
			if resolvedMeshScope == configcontrol.MeshScopeGlobal && PatchContainsNodeLocalRefs(effectivePatch, secretLookup) {
				resolvedMeshScope = configcontrol.MeshScopeNodeLocal
			}
		}

		sanitizedPatch := cloneAnyMap(effectivePatch)
		_ = configcontrol.StripDeprecatedConfigFields(sanitizedPatch)

		patchBytes, err := configcontrol.CanonicalJSON(sanitizedPatch)
		if err != nil {
			return err
		}
		snapBytes, err := configcontrol.CanonicalJSON(plan.MergedOverlayMap)
		if err != nil {
			return err
		}

		actorPrincipal := "owner"
		actorDevice := ""
		if dev != nil {
			if dev.PrincipalID != "" {
				actorPrincipal = dev.PrincipalID
			} else if dev.OwnerID != "" {
				actorPrincipal = dev.OwnerID
			}
			actorDevice = dev.ID
		}

		commitReq := configcontrol.CommitRequest{
			BaseRevision:         commitBaseRev,
			MeshScope:            resolvedMeshScope,
			PatchJSON:            string(patchBytes),
			SnapshotJSON:         string(snapBytes),
			TierApplied:          plan.TierRequired,
			RestartRequired:      plan.RestartRequired,
			RestartFields:        plan.RestartFields,
			Reason:               reason,
			ActorPrincipalID:     actorPrincipal,
			ActorDeviceID:        actorDevice,
			RollbackFromRevision: rollbackFrom,
		}
		if plan.BiometricRequired || unlockProof != nil {
			payloadSHA := effectivePayloadSHA
			if payloadSHA == "" {
				payloadSHA = plan.CanonicalPatchSHA256
			}
			commitReq.UnlockDevice = dev
			commitReq.UnlockActionKind = actionKind
			commitReq.UnlockBaseRevision = unlockBaseRev
			commitReq.UnlockPayloadSHA256 = payloadSHA
			commitReq.UnlockProof = unlockProof
		}

		cRev, nState, cErr := s.store.CommitRevision(ctx, &commitReq)
		if cErr != nil {
			return cErr
		}
		committed = cRev
		nextActive = nState
		afterEff = plan.ResultEffective
		return nil
	}
	// Some writers commit without s.mu. Planning again rebases an apply on their
	// revision; undo, rollback and import still end in the conflict.
	for attempt := 1; ; attempt++ {
		err := planAndCommit()
		if err == nil {
			break
		}
		if attempt == commitAttempts || !fault.HasCode(err, configcontrol.ErrorCodeRevisionConflict) {
			return nil, err
		}
	}

	var reloaded []string
	if s.reload != nil && afterEff != nil && !s.safeMode {
		var reloadErr error
		reloaded, reloadErr = s.reload.Apply(ctx, beforeEff.Config, afterEff.Config)
		if reloadErr != nil {
			_ = s.store.RevertActive(ctx, &prevActive)
			return nil, fmt.Errorf("hot reload after revision %d (reverted active revision): %w", committed.Revision, reloadErr)
		}
	}

	return &appchannel.ConfigApplyResponse{
		Revision:             committed.Revision,
		ActiveRevision:       nextActive.ActiveRevision,
		GlobalRevision:       nextActive.GlobalRevision,
		NodeLocalRevision:    nextActive.NodeLocalRevision,
		TierApplied:          committed.TierApplied,
		RestartRequired:      committed.RestartRequired,
		PendingRestart:       nextActive.PendingRestart,
		PendingRestartFields: nextActive.PendingRestartFields,
		BiometricVerified:    committed.BiometricVerified,
		AutoRebased:          autoRebased,
		ReloadedSubsystems:   reloaded,
	}, nil
}

func (s *ControlService) baseEffectiveCapsLocked(domainOverrides map[string]any) []string {
	eff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:         s.baseYAMLPath,
		BaseYAMLBytes:        s.baseYAMLBytes,
		OverlayMap:           map[string]any{},
		DomainTableOverrides: domainOverrides,
		SafeMode:             false,
	})
	if err != nil || eff == nil || eff.Config == nil {
		return nil
	}
	return slices.Clone(eff.Config.Capabilities.Enabled)
}

func (s *ControlService) attemptAutoRebaseLocked(
	ctx context.Context,
	activeEff *EffectiveConfig,
	activeRev int64,
	baseRev int64,
	patch map[string]any,
	domainOverrides map[string]any,
	baselines map[string]int64,
) (map[string]any, *PatchPlan, error) {
	revs, err := s.store.ListRevisionsUpTo(ctx, activeRev)
	if err != nil {
		return nil, nil, err
	}
	baseOverlay := map[string]any{}
	baseIdx := -1
	if baseRev > 0 {
		for i := range revs {
			if revs[i].Revision != baseRev {
				continue
			}
			baseIdx = i
			decoded, decErr := unmarshalJSONMapPreserveInts([]byte(revs[i].SnapshotJSON))
			if decErr != nil {
				return nil, nil, fmt.Errorf("decode base revision %d snapshot: %w", baseRev, decErr)
			}
			baseOverlay = decoded
			break
		}
		if baseIdx < 0 {
			return nil, nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d is not in active lineage", baseRev))
		}
	}

	baseEff, err := LoadEffective(&EffectiveOptions{
		BaseYAMLPath:         s.baseYAMLPath,
		BaseYAMLBytes:        s.baseYAMLBytes,
		OverlayMap:           baseOverlay,
		DomainTableOverrides: domainOverrides,
		SafeMode:             false,
	})
	if err != nil {
		return nil, nil, err
	}
	basePlan, err := ValidateAndClassifyPatchWithBaselines(baseEff, patch, domainOverrides, baselines)
	if err != nil {
		return nil, nil, err
	}
	if len(basePlan.Tier3Fields) > 0 {
		return nil, nil, fault.New(configcontrol.ErrorCodeTier3Bootstrap, "cannot modify Tier 3 bootstrap fields: "+strings.Join(basePlan.Tier3Fields, ", "))
	}
	if len(basePlan.LockedFields) > 0 {
		return nil, nil, fault.New(configcontrol.ErrorCodeFieldLocked, "cannot modify locked fields: "+strings.Join(basePlan.LockedFields, ", "))
	}
	if !basePlan.Valid {
		msgs := make([]string, 0, len(basePlan.Errors))
		for _, fe := range basePlan.Errors {
			msgs = append(msgs, fe.Path+": "+fe.Message)
		}
		return nil, nil, fault.New(configcontrol.ErrorCodeInvalidArgument, strings.Join(msgs, "; "))
	}

	defaultCaps := s.baseEffectiveCapsLocked(domainOverrides)
	incomingUnits := diffSnapshots(baseOverlay, basePlan.MergedOverlayMap, defaultCaps)

	var conflicts []appchannel.ConfigFieldConflict
	conflictByKey := map[string]int{}
	prevOverlay := baseOverlay
	for i := baseIdx + 1; i < len(revs); i++ {
		rev := &revs[i]
		revOverlay, decErr := unmarshalJSONMapPreserveInts([]byte(rev.SnapshotJSON))
		if decErr != nil {
			return nil, nil, fmt.Errorf("decode intervening revision %d snapshot: %w", rev.Revision, decErr)
		}
		interUnits := diffSnapshots(prevOverlay, revOverlay, defaultCaps)
		for inIdx := range incomingUnits {
			inU := &incomingUnits[inIdx]
			for intIdx := range interUnits {
				intU := &interUnits[intIdx]
				if !changeUnitsConflict(inU, intU) {
					continue
				}
				var curVal, yourVal any
				switch inU.Kind {
				case changeUnitKindSet:
					curVal = intU.AfterPresent
					yourVal = inU.AfterPresent
				case changeUnitKindKeyedArray:
					curVal = intU.AfterValue
					yourVal = inU.AfterValue
				default:
					curVal, _ = getNestedMapPath(activeEff.EffectiveMap, inU.BasePath)
					yourVal = inU.AfterValue
				}
				sensitive := isSensitiveConflictField(inU.BasePath, s.vaultScreen(), curVal, yourVal)
				entry := appchannel.ConfigFieldConflict{
					Path:            inU.Key,
					ChangedByDevice: rev.ActorDeviceID,
					ChangedAt:       rev.CreatedAt,
					Sensitive:       sensitive,
				}
				if !sensitive {
					entry.CurrentValue = curVal
					entry.YourValue = yourVal
				}
				if idx, exists := conflictByKey[inU.Key]; exists {
					conflicts[idx] = entry
				} else {
					conflictByKey[inU.Key] = len(conflicts)
					conflicts = append(conflicts, entry)
				}
			}
		}
		prevOverlay = revOverlay
	}
	if len(conflicts) > 0 {
		return nil, nil, appchannel.NewConfigFieldChangedError(activeRev, conflicts, "settings changed on another device")
	}

	rebasedOverlay := applyChangeUnitsToOverlay(activeEff.OverlayMap, incomingUnits, false, defaultCaps)
	rebasedPatch := buildMergePatchDiff(activeEff.OverlayMap, rebasedOverlay)

	latestPlan, err := ValidateAndClassifyPatchWithBaselines(activeEff, rebasedPatch, domainOverrides, baselines)
	if err != nil {
		return nil, nil, err
	}
	if !latestPlan.Valid || hasNewBiometricEscalation(basePlan, latestPlan) {
		var escConflicts []appchannel.ConfigFieldConflict
		lastRev := &revs[len(revs)-1]
		for inIdx := range incomingUnits {
			inU := &incomingUnits[inIdx]
			curVal := currentValueForChangeUnit(activeEff.EffectiveMap, inU)
			yourVal := inU.AfterValue
			if inU.Kind == changeUnitKindSet {
				yourVal = inU.AfterPresent
			}
			sensitive := isSensitiveConflictField(inU.BasePath, s.vaultScreen(), curVal, yourVal)
			entry := appchannel.ConfigFieldConflict{
				Path:            inU.Key,
				ChangedByDevice: lastRev.ActorDeviceID,
				ChangedAt:       lastRev.CreatedAt,
				Sensitive:       sensitive,
			}
			if !sensitive {
				entry.CurrentValue = curVal
				entry.YourValue = yourVal
			}
			escConflicts = append(escConflicts, entry)
		}
		return nil, nil, appchannel.NewConfigFieldChangedError(activeRev, escConflicts, "settings changed on another device and require fresh confirmation")
	}
	return rebasedPatch, basePlan, nil
}

func (s *ControlService) ListRevisions(ctx context.Context, limit int, beforeRevision int64) ([]configcontrol.Revision, error) {
	revs, err := s.store.ListRevisions(ctx, limit, beforeRevision)
	if err != nil {
		return nil, err
	}
	if s.vault != nil {
		for i := range revs {
			revs[i].PatchJSON = s.vault.Redact(revs[i].PatchJSON)
			revs[i].SnapshotJSON = s.vault.Redact(revs[i].SnapshotJSON)
		}
	}
	return revs, nil
}

type undoAnalysis struct {
	entry        appchannel.ConfigChangeEntry
	inversePatch map[string]any
	plan         *PatchPlan
}

func (s *ControlService) vaultScreen() secret.Screen {
	if s == nil || s.vault == nil {
		return nil
	}
	return s.vault
}

func (s *ControlService) existingVaultNames(ctx context.Context) (map[string]bool, error) {
	items, err := s.secrets.List(ctx)
	if err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "list vault secrets for undo analysis", err)
	}
	out := make(map[string]bool, len(items))
	for i := range items {
		out[items[i].Name] = true
	}
	return out, nil
}

func (s *ControlService) analyzeLineageChangesLocked(
	ctx context.Context,
	eff *EffectiveConfig,
	activeRev int64,
	domainOverrides map[string]any,
	baselines map[string]int64,
	targetRevision int64,
	limit int,
	beforeRevision int64,
) ([]undoAnalysis, error) {
	if activeRev <= 0 {
		return []undoAnalysis{}, nil
	}
	lineage, err := s.store.ListRevisionsUpTo(ctx, activeRev)
	if err != nil {
		return nil, err
	}
	defaultCaps := s.baseEffectiveCapsLocked(domainOverrides)
	var vaultNames map[string]bool
	if s.secrets != nil {
		vaultNames, err = s.existingVaultNames(ctx)
		if err != nil {
			return nil, err
		}
	}

	overlays := make([]map[string]any, len(lineage))
	unitsByIdx := make([][]changeUnit, len(lineage))
	summaries := make([]string, len(lineage))
	detailsList := make([][]string, len(lineage))

	prevOverlay := map[string]any{}
	for i := range lineage {
		decoded, decErr := unmarshalJSONMapPreserveInts([]byte(lineage[i].SnapshotJSON))
		if decErr != nil {
			return nil, fmt.Errorf("decode revision %d snapshot: %w", lineage[i].Revision, decErr)
		}
		overlays[i] = decoded
		units := diffSnapshots(prevOverlay, decoded, defaultCaps)
		unitsByIdx[i] = units
		summaries[i], detailsList[i] = formatRevisionSummaryAndDetails(&lineage[i], units, s.vaultScreen())
		prevOverlay = decoded
	}

	selectedIdx := make(map[int]bool, len(lineage))
	if targetRevision > 0 {
		for i := range lineage {
			if lineage[i].Revision == targetRevision {
				selectedIdx[i] = true
				break
			}
		}
	} else {
		count := 0
		for i := len(lineage) - 1; i >= 0; i-- {
			if beforeRevision > 0 && lineage[i].Revision >= beforeRevision {
				continue
			}
			selectedIdx[i] = true
			count++
			if limit > 0 && count >= limit {
				break
			}
		}
	}

	results := make([]undoAnalysis, len(lineage))
	for i := range lineage {
		if !selectedIdx[i] {
			continue
		}
		rev := &lineage[i]
		units := unitsByIdx[i]
		touched := make([]string, 0, len(units))
		for uIdx := range units {
			touched = append(touched, units[uIdx].Key)
		}
		entry := appchannel.ConfigChangeEntry{
			Revision:          rev.Revision,
			ParentRevision:    rev.ParentRevision,
			Summary:           summaries[i],
			Details:           detailsList[i],
			TouchedPaths:      touched,
			Reason:            rev.Reason,
			ActorPrincipalID:  rev.ActorPrincipalID,
			ActorDeviceID:     rev.ActorDeviceID,
			BiometricVerified: rev.BiometricVerified,
			RestartRequired:   rev.RestartRequired,
			CreatedAt:         rev.CreatedAt,
			Undo:              undoResultNo,
		}

		if irrev, irrevReason := isIrreversibleRevision(rev); irrev {
			entry.UndoReason = irrevReason
			results[i] = undoAnalysis{entry: entry}
			continue
		}
		if len(units) == 0 {
			entry.UndoReason = "This revision did not change any settings."
			results[i] = undoAnalysis{entry: entry}
			continue
		}
		if missing := missingVaultRefsForUndo(units, vaultNames); len(missing) > 0 {
			entry.UndoReason = fmt.Sprintf("Referenced saved key %q was deleted and cannot be restored.", missing[0])
			results[i] = undoAnalysis{entry: entry}
			continue
		}

		var conflictRef *appchannel.ConflictingRevisionRef
		for j := len(lineage) - 1; j > i; j-- {
			laterUnits := unitsByIdx[j]
			matched := false
			for uIdx := range units {
				for luIdx := range laterUnits {
					if changeUnitsConflict(&units[uIdx], &laterUnits[luIdx]) {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if matched {
				conflictRef = &appchannel.ConflictingRevisionRef{
					Revision:      lineage[j].Revision,
					Summary:       summaries[j],
					ActorDeviceID: lineage[j].ActorDeviceID,
					CreatedAt:     lineage[j].CreatedAt,
				}
				break
			}
		}
		if conflictRef != nil {
			entry.Undo = undoResultLaterChange
			entry.UndoReason = "A later change modified the same setting."
			entry.ConflictingRevision = conflictRef
			results[i] = undoAnalysis{entry: entry}
			continue
		}

		targetOverlay := applyChangeUnitsToOverlay(eff.OverlayMap, units, true, defaultCaps)
		inversePatch := buildMergePatchDiff(eff.OverlayMap, targetOverlay)
		plan, planErr := ValidateAndClassifyPatchWithBaselines(eff, inversePatch, domainOverrides, baselines)
		if planErr != nil {
			entry.UndoReason = planErr.Error()
			results[i] = undoAnalysis{entry: entry}
			continue
		}
		if !plan.Valid || len(plan.Tier3Fields) > 0 || len(plan.LockedFields) > 0 {
			switch {
			case len(plan.LockedFields) > 0:
				entry.UndoReason = "Locked fields cannot be undone: " + strings.Join(plan.LockedFields, ", ")
			case len(plan.Tier3Fields) > 0:
				entry.UndoReason = "Bootstrap settings cannot be undone."
			case len(plan.Errors) > 0:
				entry.UndoReason = plan.Errors[0].Path + ": " + plan.Errors[0].Message
			default:
				entry.UndoReason = "Undoing this change would leave an invalid configuration."
			}
			results[i] = undoAnalysis{entry: entry}
			continue
		}

		entry.Undo = undoResultYes
		entry.UndoRequiresProof = plan.BiometricRequired
		entry.UndoRestartRequired = plan.RestartRequired
		results[i] = undoAnalysis{
			entry:        entry,
			inversePatch: inversePatch,
			plan:         plan,
		}
	}
	return results, nil
}

func (s *ControlService) ListChanges(ctx context.Context, limit int, beforeRevision int64) (*appchannel.ConfigChangesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 || limit > 200 {
		limit = 50
	}
	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	baselines, err := s.computeBudgetBaselinesLocked(ctx, eff, active.ActiveRevision, domainOverrides)
	if err != nil {
		return nil, err
	}
	analyses, err := s.analyzeLineageChangesLocked(ctx, eff, active.ActiveRevision, domainOverrides, baselines, 0, limit, beforeRevision)
	if err != nil {
		return nil, err
	}

	changes := make([]appchannel.ConfigChangeEntry, 0, min(limit, len(analyses)))
	for i := len(analyses) - 1; i >= 0; i-- {
		e := analyses[i].entry
		if e.Revision == 0 {
			continue
		}
		if beforeRevision > 0 && e.Revision >= beforeRevision {
			continue
		}
		changes = append(changes, e)
		if len(changes) >= limit {
			break
		}
	}
	return &appchannel.ConfigChangesResponse{
		ActiveRevision: active.ActiveRevision,
		Changes:        changes,
	}, nil
}

func (s *ControlService) UndoChange(ctx context.Context, dev *appdevice.Device, targetRevision int64, req appchannel.ConfigUndoRequest) (*appchannel.ConfigApplyResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if targetRevision <= 0 {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "target revision must be positive")
	}
	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	baseRev := req.BaseRevision
	if baseRev == 0 {
		baseRev = active.ActiveRevision
	} else if baseRev != active.ActiveRevision {
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", req.BaseRevision, active.ActiveRevision))
	}
	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	baselines, err := s.computeBudgetBaselinesLocked(ctx, eff, active.ActiveRevision, domainOverrides)
	if err != nil {
		return nil, err
	}
	analyses, err := s.analyzeLineageChangesLocked(ctx, eff, active.ActiveRevision, domainOverrides, baselines, targetRevision, 0, 0)
	if err != nil {
		return nil, err
	}

	var matched *undoAnalysis
	for i := range analyses {
		if analyses[i].entry.Revision == targetRevision {
			matched = &analyses[i]
			break
		}
	}
	if matched == nil {
		return nil, fault.New(configcontrol.ErrorCodeRevisionNotFound, fmt.Sprintf("revision %d not found in active lineage", targetRevision))
	}
	switch matched.entry.Undo {
	case undoResultLaterChange:
		return nil, appchannel.NewConfigUndoConflictError(matched.entry.ConflictingRevision, matched.entry.UndoReason)
	case undoResultNo:
		return nil, fault.New(configcontrol.ErrorCodeUndoNotAllowed, matched.entry.UndoReason)
	}

	if (matched.plan.BiometricRequired || req.RestartAfterApply) && req.UnlockProof == nil {
		reasons := matched.plan.BiometricReasons
		if req.RestartAfterApply && !slices.Contains(reasons, "restart_after_apply") {
			reasons = append(slices.Clone(reasons), "restart_after_apply")
		}
		return nil, appchannel.NewConfigUnlockRequiredError("biometric unlock_proof is required to undo this change", reasons)
	}

	challengeSHA, err := configcontrol.BuildConfigUndoPayloadSHA256(targetRevision, req.RestartAfterApply)
	if err != nil {
		return nil, err
	}
	reason := fmt.Sprintf("undo_revision:%d", targetRevision)
	res, err := s.applyPatchLocked(ctx, dev, baseRev, matched.inversePatch, "", reason, configcontrol.ActionConfigUndo, 0, challengeSHA, req.UnlockProof)
	if err != nil {
		return nil, err
	}
	if req.RestartAfterApply && (res.RestartRequired || res.PendingRestart) {
		if !res.BiometricVerified {
			return nil, appchannel.NewConfigUnlockRequiredError("biometric verification is required to restart after undo", []string{"restart_after_apply"})
		}
		if s.restartFunc != nil {
			if restartErr := s.restartFunc(ctx); restartErr != nil {
				return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "restart failed after undo", restartErr)
			}
		}
		res.Restarting = true
	}
	return res, nil
}

func (s *ControlService) Rollback(ctx context.Context, dev *appdevice.Device, req appchannel.ConfigRollbackRequest) (*appchannel.ConfigApplyResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req.TargetRevision < 0 {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "target_revision must be non-negative")
	}

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	if req.BaseRevision != active.ActiveRevision {
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", req.BaseRevision, active.ActiveRevision))
	}

	targetOverlay := map[string]any{}
	if req.TargetRevision > 0 {
		targetRev, getErr := s.store.GetRevision(ctx, req.TargetRevision)
		if getErr != nil {
			return nil, getErr
		}
		decoded, decErr := unmarshalJSONMapPreserveInts([]byte(targetRev.SnapshotJSON))
		if decErr != nil {
			return nil, fmt.Errorf("decode target revision snapshot: %w", decErr)
		}
		targetOverlay = decoded
	}

	patch := buildMergePatchDiff(eff.OverlayMap, targetOverlay)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = fmt.Sprintf("rollback to revision %d", req.TargetRevision)
	}
	challengeSHA, err := configcontrol.CanonicalSHA256(map[string]any{
		"action":          configcontrol.ActionConfigRollback,
		"target_revision": req.TargetRevision,
		"reason":          req.Reason,
	})
	if err != nil {
		return nil, err
	}
	return s.applyPatchLocked(ctx, dev, req.BaseRevision, patch, req.MeshScope, reason, configcontrol.ActionConfigRollback, req.TargetRevision, challengeSHA, req.UnlockProof)
}

func (s *ControlService) ExportYAML(ctx context.Context) (yamlBytes []byte, revision int64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, 0, err
	}
	raw, err := ExportEffectiveYAML(eff)
	if err != nil {
		return nil, 0, err
	}
	return raw, active.ActiveRevision, nil
}

func (s *ControlService) ImportYAML(ctx context.Context, dev *appdevice.Device, req appchannel.ConfigImportRequest) (*appchannel.ConfigApplyResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	importedMap, err := ParseYAMLToMap([]byte(req.YAML))
	if err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid YAML import", err)
	}
	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	if req.BaseRevision != active.ActiveRevision {
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", req.BaseRevision, active.ActiveRevision))
	}

	patch := buildImportDelta(eff.EffectiveMap, importedMap)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "yaml import"
	}
	challengeSHA, err := configcontrol.CanonicalSHA256(map[string]any{
		"action": configcontrol.ActionConfigImport,
		"yaml":   req.YAML,
	})
	if err != nil {
		return nil, err
	}
	return s.applyPatchLocked(ctx, dev, req.BaseRevision, patch, req.MeshScope, reason, configcontrol.ActionConfigImport, 0, challengeSHA, req.UnlockProof)
}

func (s *ControlService) collectAllSecretUsages(ctx context.Context, cfg *Config) (map[string][]configcontrol.SecretUsage, error) {
	usages := CollectConfigVaultUsages(cfg)
	if s.secretUsage != nil {
		extra, err := s.secretUsage(ctx)
		if err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "collect external secret references", err)
		}
		if len(extra) > 0 {
			usages = MergeSecretUsages(usages, extra)
		}
	}
	return usages, nil
}

func (s *ControlService) ListSecrets(ctx context.Context) ([]configcontrol.SecretMeta, error) {
	if s.secrets == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnavailable, "secret vault is unavailable")
	}
	items, err := s.secrets.List(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	eff, _, effErr := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if effErr != nil {
		return nil, effErr
	}
	if eff != nil {
		usages, uErr := s.collectAllSecretUsages(ctx, eff.Config)
		if uErr != nil {
			return nil, uErr
		}
		for i := range items {
			if used := usages[items[i].Name]; len(used) > 0 {
				items[i].UsedBy = used
			}
		}
	}
	return items, nil
}

func (s *ControlService) PutSecret(ctx context.Context, dev *appdevice.Device, req appchannel.SecretWriteRequest) (configcontrol.SecretMeta, error) {
	if s.secrets == nil {
		return configcontrol.SecretMeta{}, fault.New(configcontrol.ErrorCodeUnavailable, "secret vault is unavailable")
	}
	if !secret.ValidVaultName(req.Name) {
		return configcontrol.SecretMeta{}, fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid vault secret name")
	}
	if strings.TrimSpace(req.Value) == "" {
		return configcontrol.SecretMeta{}, fault.New(configcontrol.ErrorCodeInvalidArgument, "secret value must not be empty")
	}
	if req.UnlockProof == nil {
		return configcontrol.SecretMeta{}, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required to write vault secrets")
	}
	payloadSHA, err := configcontrol.CanonicalSHA256(map[string]any{
		"name":       req.Name,
		"mesh_scope": req.MeshScope,
	})
	if err != nil {
		return configcontrol.SecretMeta{}, err
	}
	active, _, err := s.store.Active(ctx)
	if err != nil {
		return configcontrol.SecretMeta{}, err
	}
	if err := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionSecretWrite, active.ActiveRevision, payloadSHA, req.UnlockProof); err != nil {
		return configcontrol.SecretMeta{}, err
	}
	actor := "owner"
	if dev != nil && dev.ID != "" {
		actor = "device:" + dev.ID
	}
	meta, err := s.secrets.Put(ctx, req.Name, req.Value, req.MeshScope, actor)
	if err != nil {
		return configcontrol.SecretMeta{}, err
	}
	if reloadErr := s.reloadAffectedBySecret(ctx, req.Name); reloadErr != nil {
		return configcontrol.SecretMeta{}, reloadErr
	}
	return meta, nil
}

func (s *ControlService) reloadAffectedBySecret(ctx context.Context, secretName string) error {
	if s.reload == nil || s.safeMode {
		return nil
	}
	s.mu.Lock()
	eff, _, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	sections := VaultSecretReferencedSections(eff.Config, secretName)
	if len(sections) == 0 {
		s.mu.Unlock()
		return nil
	}
	_, reloadErr := s.reload.ApplySections(ctx, eff.Config, eff.Config, sections)
	s.mu.Unlock()
	if reloadErr != nil {
		return fmt.Errorf("hot reload after vault secret update %q: %w", secretName, reloadErr)
	}
	return nil
}

func (s *ControlService) DeleteSecret(ctx context.Context, dev *appdevice.Device, name string, req appchannel.SecretDeleteRequest) error {
	if s.secrets == nil {
		return fault.New(configcontrol.ErrorCodeUnavailable, "secret vault is unavailable")
	}
	if !secret.ValidVaultName(name) {
		return fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid vault secret name")
	}
	if req.UnlockProof == nil {
		return fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required to delete vault secrets")
	}

	s.mu.Lock()
	eff, active, err := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if !req.Force {
		usages, uErr := s.collectAllSecretUsages(ctx, eff.Config)
		if uErr != nil {
			return uErr
		}
		if ConfigReferencesVaultSecret(eff.Config, name) || len(usages[name]) > 0 {
			return fault.New(configcontrol.ErrorCodeSecretInUse, fmt.Sprintf("vault secret %q is referenced by active configuration or integrations", name))
		}
	}

	payloadSHA, err := configcontrol.CanonicalSHA256(map[string]any{
		"name":  name,
		"force": req.Force,
	})
	if err != nil {
		return err
	}
	if err := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionSecretDelete, active.ActiveRevision, payloadSHA, req.UnlockProof); err != nil {
		return err
	}
	if err := s.secrets.Delete(ctx, name); err != nil {
		return err
	}
	_ = s.reloadAffectedBySecret(ctx, name)
	return nil
}

func canonicalProviderHost(provider string) string {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "openai":
		return "api.openai.com"
	case "anthropic":
		return "api.anthropic.com"
	case "gemini":
		return "generativelanguage.googleapis.com"
	case "openrouter":
		return "openrouter.ai"
	case "discord":
		return "discord.com"
	case "telegram":
		return "api.telegram.org"
	default:
		return ""
	}
}

func (s *ControlService) TestConnection(ctx context.Context, dev *appdevice.Device, req *appchannel.TestConnectionRequest) (*appchannel.TestConnectionResponse, error) {
	if req == nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "test connection request is required")
	}
	kindLower := strings.ToLower(strings.TrimSpace(req.Kind))
	if kindLower == "model" || kindLower == "models" {
		return s.testModelConnectionWithDiscovery(ctx, dev, req)
	}

	probeURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	if probeURL == "" {
		providerKey := strings.ToLower(strings.TrimSpace(req.Provider))
		if preset, ok := model.BuiltinProviders()[providerKey]; ok {
			probeURL = model.EndpointURL(preset.BaseURL, "/models")
		} else {
			switch providerKey {
			case "discord":
				probeURL = "https://discord.com/api/v10/users/@me"
			case "telegram":
				probeURL = "https://api.telegram.org"
			default:
				return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "base_url or known provider is required")
			}
		}
	}

	parsedTarget, parseErr := url.Parse(probeURL)
	if parseErr != nil || parsedTarget.Hostname() == "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid target URL")
	}
	targetHost := strings.ToLower(parsedTarget.Hostname())
	canonicalHost := canonicalProviderHost(req.Provider)
	isCanonical := canonicalHost != "" && targetHost == canonicalHost

	credRefStr := strings.TrimSpace(req.CredentialRef)
	requiresBiometric := req.AllowPrivateEndpoint || (credRefStr != "" && !isCanonical)
	if requiresBiometric {
		if req.UnlockProof == nil {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required for private or custom-host credential probe")
		}
		active, _, actErr := s.store.Active(ctx)
		if actErr != nil {
			return nil, actErr
		}
		payloadSHA, shaErr := probeUnlockPayloadSHA256("test_connection", probeURL, credRefStr, req.AllowPrivateEndpoint)
		if shaErr != nil {
			return nil, shaErr
		}
		if err := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionConfigApply, active.ActiveRevision, payloadSHA, req.UnlockProof); err != nil {
			return nil, err
		}
	}

	credential := strings.TrimSpace(req.TransientCredential)
	if credential == "" && credRefStr != "" {
		resolved, err := s.resolveVaultOnlyCredential(ctx, credRefStr, "test-connection")
		if err != nil {
			return nil, err
		}
		credential = resolved
	}

	probeCtx, cancel := context.WithTimeout(ctx, testConnectionTimeout)
	defer cancel()

	if strings.EqualFold(strings.TrimSpace(req.Provider), "telegram") && probeURL == "https://api.telegram.org" && credential != "" && !req.AllowPrivateEndpoint {
		return s.probeChannelConnectivity(probeCtx, "telegram", credential)
	}

	var client *http.Client
	if req.AllowPrivateEndpoint {
		ep, err := egress.ParsePrivateServiceEndpoint(probeURL)
		if err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid private service endpoint", err)
		}
		client, err = egress.NewPrivateServiceClient(ep, s.egressResolver)
		if err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "cannot build private service client", err)
		}
	} else {
		if _, err := egress.Validate(probeCtx, probeURL, s.egressResolver); err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "egress policy rejected target URL", err)
		}
		client = egress.NewAPIClient(s.egressResolver)
	}
	client.Timeout = testConnectionTimeout

	httpReq, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "build probe request", err)
	}
	if credential != "" {
		switch strings.ToLower(strings.TrimSpace(req.Provider)) {
		case "anthropic":
			httpReq.Header.Set("x-api-key", credential)
			httpReq.Header.Set("anthropic-version", "2023-06-01")
		case "discord":
			httpReq.Header.Set("Authorization", "Bot "+credential)
		default:
			httpReq.Header.Set("Authorization", "Bearer "+credential)
		}
	}

	start := time.Now()
	resp, err := client.Do(httpReq)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return &appchannel.TestConnectionResponse{
			OK:        false,
			LatencyMS: latency,
			Message:   "connection probe failed",
		}, nil
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	msg := http.StatusText(resp.StatusCode)
	return &appchannel.TestConnectionResponse{
		OK:        ok,
		Status:    resp.StatusCode,
		LatencyMS: latency,
		Message:   msg,
	}, nil
}

func (s *ControlService) testModelConnectionWithDiscovery(
	ctx context.Context,
	dev *appdevice.Device,
	req *appchannel.TestConnectionRequest,
) (*appchannel.TestConnectionResponse, error) {
	s.mu.Lock()
	eff, active, err := s.currentEffectiveLocked(ctx)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	discoverReq := &appchannel.DiscoverModelsRequest{
		Provider:             req.Provider,
		Protocol:             req.Protocol,
		BaseURL:              req.BaseURL,
		CredentialRef:        req.CredentialRef,
		TransientCredential:  req.TransientCredential,
		AllowPrivateEndpoint: req.AllowPrivateEndpoint,
		UnlockProof:          req.UnlockProof,
	}
	target, err := resolveDiscoveryTarget(eff, discoverReq)
	if err != nil {
		return nil, err
	}

	parsedTarget, parseErr := url.Parse(target.baseURL)
	if parseErr != nil || parsedTarget.Hostname() == "" {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "invalid target URL")
	}
	targetHost := strings.ToLower(parsedTarget.Hostname())
	canonicalHost := canonicalProviderHost(req.Provider)
	isCanonical := (canonicalHost != "" && targetHost == canonicalHost) || isCanonicalModelHost(targetHost)

	credRefStr := strings.TrimSpace(req.CredentialRef)
	transientCred := strings.TrimSpace(req.TransientCredential)
	isCommitted := isCommittedProviderTarget(eff, target.protocol, target.baseURL, target.credRef)

	if credRefStr != "" {
		parsedRef, refErr := secret.ParseRef(credRefStr)
		if refErr != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid credential_ref", refErr)
		}
		if _, isVault := parsedRef.VaultName(); !isVault {
			return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "test-connection credential_ref must use vault:// scheme")
		}
	}

	usesStoredRef := credRefStr != "" || (transientCred == "" && target.credRef != "")
	requiresBiometric := (req.AllowPrivateEndpoint && !isCommitted) || (usesStoredRef && !isCanonical && !isCommitted)
	if requiresBiometric {
		if req.UnlockProof == nil {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required for private or custom-host credential probe")
		}
		payloadSHA, shaErr := probeUnlockPayloadSHA256("test_connection", target.proofBaseURL, target.credRef, req.AllowPrivateEndpoint)
		if shaErr != nil {
			return nil, shaErr
		}
		if verifyErr := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionConfigApply, active.ActiveRevision, payloadSHA, req.UnlockProof); verifyErr != nil {
			return nil, verifyErr
		}
	}

	resolvedCred := transientCred
	if resolvedCred == "" && target.credRef != "" {
		if credRefStr != "" {
			val, resErr := s.resolveVaultOnlyCredential(ctx, credRefStr, "test-connection")
			if resErr != nil {
				return nil, resErr
			}
			resolvedCred = val
		} else {
			val, resErr := s.resolveDiscoveryCredential(ctx, target.credRef)
			if resErr != nil {
				return nil, fault.New(
					configcontrol.ErrorCodeInvalidArgument,
					sanitizeDiscoveryError(resErr.Error(), transientCred, "", s.vault),
				)
			}
			resolvedCred = val
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, testConnectionTimeout)
	defer cancel()

	discRes, err := s.executeModelDiscovery(probeCtx, &target, resolvedCred, transientCred, req.AllowPrivateEndpoint)
	if err != nil {
		return nil, err
	}

	msg := http.StatusText(discRes.Status)
	if !discRes.OK && discRes.Error != "" {
		msg = discRes.Error
	} else if discRes.OK && !discRes.DiscoverySupported && discRes.DiscoveryNote != "" {
		msg = discRes.DiscoveryNote
	}
	models := discRes.Models
	if models == nil {
		models = []appchannel.DiscoveredModel{}
	}
	return &appchannel.TestConnectionResponse{
		OK:                 discRes.OK,
		Status:             discRes.Status,
		LatencyMS:          discRes.LatencyMS,
		Message:            msg,
		DiscoverySupported: discRes.DiscoverySupported,
		DiscoveryNote:      discRes.DiscoveryNote,
		DiscoveredModels:   models,
	}, nil
}

func (s *ControlService) resolveVaultOnlyCredential(ctx context.Context, credRef, opName string) (string, error) {
	parsed, err := secret.ParseRef(credRef)
	if err != nil {
		return "", fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "invalid credential_ref", err)
	}
	vaultName, isVault := parsed.VaultName()
	if !isVault {
		return "", fault.New(configcontrol.ErrorCodeInvalidArgument, opName+" credential_ref must use vault:// scheme")
	}
	if s.secrets != nil {
		if val, getErr := s.secrets.Get(ctx, vaultName); getErr == nil && strings.TrimSpace(val) != "" {
			return val, nil
		}
	}
	if s.vault != nil {
		if raw := s.vault.Raw(vaultName); strings.TrimSpace(raw) != "" {
			return raw, nil
		}
	}
	resolved, err := parsed.Reference().Resolve()
	if err != nil {
		return "", fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "cannot resolve credential_ref", err)
	}
	return resolved, nil
}

func (s *ControlService) probeChannelConnectivity(ctx context.Context, provider, credential string) (*appchannel.TestConnectionResponse, error) {
	var probeURL string
	var authHeader string
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "discord":
		probeURL = "https://discord.com/api/v10/users/@me"
		if credential != "" {
			authHeader = "Bot " + credential
		}
	case "telegram":
		if credential == "" {
			probeURL = "https://api.telegram.org"
		} else {
			probeURL = "https://api.telegram.org/bot" + credential + "/getMe"
		}
	default:
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "unsupported channel provider for connectivity probe")
	}

	if _, err := egress.Validate(ctx, probeURL, s.egressResolver); err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeInvalidArgument, "egress policy rejected target URL", err)
	}
	client := egress.NewAPIClient(s.egressResolver)
	client.Timeout = testConnectionTimeout

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, "build channel probe request")
	}
	if authHeader != "" {
		httpReq.Header.Set("Authorization", authHeader)
	}

	start := time.Now()
	resp, doErr := client.Do(httpReq)
	latency := time.Since(start).Milliseconds()
	if doErr != nil {
		return &appchannel.TestConnectionResponse{
			OK:        false,
			LatencyMS: latency,
			Message:   sanitizeDiscoveryError("connection probe failed", "", credential, s.vault),
		}, nil
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	return &appchannel.TestConnectionResponse{
		OK:        ok,
		Status:    resp.StatusCode,
		LatencyMS: latency,
		Message:   http.StatusText(resp.StatusCode),
	}, nil
}

func (s *ControlService) Restart(ctx context.Context, dev *appdevice.Device, req appchannel.SystemRestartRequest) (*appchannel.SystemRestartResponse, error) {
	if req.UnlockProof == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required for system restart")
	}
	active, _, err := s.store.Active(ctx)
	if err != nil {
		return nil, err
	}
	payloadSHA, err := configcontrol.CanonicalSHA256(map[string]any{
		"action": configcontrol.ActionSystemRestart,
		"reason": req.Reason,
	})
	if err != nil {
		return nil, err
	}
	if err := s.store.VerifyAndConsumeChallenge(ctx, dev, configcontrol.ActionSystemRestart, active.ActiveRevision, payloadSHA, req.UnlockProof); err != nil {
		return nil, err
	}
	if s.restartFunc != nil {
		if err := s.restartFunc(ctx); err != nil {
			return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "restart failed", err)
		}
	}
	return &appchannel.SystemRestartResponse{
		Restarting:  true,
		ScheduledAt: s.clock().UTC(),
	}, nil
}

func (s *ControlService) PreflightRelayPatch(
	ctx context.Context,
	dev *appdevice.Device,
	baseRevision int64,
	patch map[string]any,
	challengePayloadSHA string,
	unlockProof *configcontrol.UnlockProof,
) error {
	s.mu.Lock()
	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	plan, planErr := ValidateAndClassifyPatch(eff, patch, domainOverrides)
	s.mu.Unlock()
	if planErr != nil {
		return planErr
	}
	if len(plan.LockedFields) > 0 {
		lockedFile := ""
		if eff.ConfigMode == ConfigModeGitOpsLocked {
			for _, lf := range plan.LockedFields {
				if hasOverlappingPath(eff.YAMLPaths, lf) {
					lockedFile = eff.BaseConfigPath
					break
				}
			}
		}
		return appchannel.NewConfigLockedError(lockedFile, "cannot modify locked fields: "+strings.Join(plan.LockedFields, ", "))
	}
	if baseRevision != active.ActiveRevision {
		return fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", baseRevision, active.ActiveRevision))
	}
	if !plan.Valid {
		msgs := make([]string, 0, len(plan.Errors))
		for _, fe := range plan.Errors {
			msgs = append(msgs, fe.Path+": "+fe.Message)
		}
		return fault.New(configcontrol.ErrorCodeInvalidArgument, strings.Join(msgs, "; "))
	}
	if unlockProof == nil {
		return fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required")
	}
	return s.store.VerifyChallengeWithoutConsuming(ctx, dev, configcontrol.ActionConfigApply, baseRevision, challengePayloadSHA, unlockProof)
}

func (s *ControlService) CommitRelayPatch(
	ctx context.Context,
	dev *appdevice.Device,
	baseRevision int64,
	patch map[string]any,
	challengePayloadSHA string,
	unlockProof *configcontrol.UnlockProof,
) (*appchannel.ConfigApplyResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if unlockProof == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required")
	}
	eff, _, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.applyPatchLocked(ctx, dev, baseRevision, patch, configcontrol.MeshScopeNodeLocal, "relay enable", configcontrol.ActionConfigApply, 0, challengePayloadSHA, unlockProof)
	if err != nil {
		if fault.HasCode(err, configcontrol.ErrorCodeFieldLocked) {
			lockedFile := ""
			if eff.ConfigMode == ConfigModeGitOpsLocked {
				lockedFile = eff.BaseConfigPath
			}
			return nil, appchannel.NewConfigLockedError(lockedFile, err.Error())
		}
		return nil, err
	}
	return res, nil
}

func (s *ControlService) PersistSmartHomeSection(ctx context.Context, enabled bool, baseURL, tokenRef, tlsCAFile string) error {
	if s == nil || s.store == nil {
		return fault.New(configcontrol.ErrorCodeUnavailable, "config control service is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return err
	}
	shPatch := map[string]any{
		"enabled":     enabled,
		"base_url":    baseURL,
		"token_ref":   tokenRef,
		"tls_ca_file": tlsCAFile,
	}
	patch := map[string]any{"smarthome": shPatch}
	plan, err := ValidateAndClassifyPatch(eff, patch, nil)
	if err != nil {
		return err
	}
	if !plan.Valid {
		msgs := make([]string, 0, len(plan.Errors))
		for _, fe := range plan.Errors {
			msgs = append(msgs, fe.Path+": "+fe.Message)
		}
		return fault.New(configcontrol.ErrorCodeInvalidArgument, strings.Join(msgs, "; "))
	}
	patchBytes, err := configcontrol.CanonicalJSON(patch)
	if err != nil {
		return err
	}
	snapBytes, err := configcontrol.CanonicalJSON(plan.MergedOverlayMap)
	if err != nil {
		return err
	}
	_, _, err = s.store.CommitRevision(ctx, &configcontrol.CommitRequest{
		BaseRevision:     active.ActiveRevision,
		MeshScope:        configcontrol.MeshScopeNodeLocal,
		PatchJSON:        string(patchBytes),
		SnapshotJSON:     string(snapBytes),
		TierApplied:      TierHot,
		RestartRequired:  false,
		Reason:           "smarthome connection update",
		ActorPrincipalID: "owner",
	})
	return err
}

func (s *ControlService) PersistConstitutionEnabled(ctx context.Context) error {
	if s == nil || s.store == nil {
		return fault.New(configcontrol.ErrorCodeUnavailable, "config control service is unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return err
	}
	if eff != nil && eff.Config != nil && eff.Config.Constitution.Enabled {
		return nil
	}
	patch := map[string]any{"constitution": map[string]any{"enabled": true}}
	plan, err := ValidateAndClassifyPatch(eff, patch, nil)
	if err != nil {
		return err
	}
	if !plan.Valid {
		msgs := make([]string, 0, len(plan.Errors))
		for _, fe := range plan.Errors {
			msgs = append(msgs, fe.Path+": "+fe.Message)
		}
		return fault.New(configcontrol.ErrorCodeInvalidArgument, strings.Join(msgs, "; "))
	}
	patchBytes, err := configcontrol.CanonicalJSON(patch)
	if err != nil {
		return err
	}
	snapBytes, err := configcontrol.CanonicalJSON(plan.MergedOverlayMap)
	if err != nil {
		return err
	}
	_, _, err = s.store.CommitRevision(ctx, &configcontrol.CommitRequest{
		BaseRevision:     active.ActiveRevision,
		MeshScope:        configcontrol.MeshScopeNodeLocal,
		PatchJSON:        string(patchBytes),
		SnapshotJSON:     string(snapBytes),
		TierApplied:      TierHot,
		RestartRequired:  false,
		Reason:           "auto-activate limits on first signed limit",
		ActorPrincipalID: "owner",
	})
	return err
}

func (s *ControlService) Store() *configcontrol.Store {
	return s.store
}

func (s *ControlService) SecretStore() *configcontrol.SecretStore {
	if s == nil {
		return nil
	}
	return s.secrets
}

func (s *ControlService) secretScopeLookup(ctx context.Context) (SecretScopeLookup, error) {
	if s.secrets == nil {
		return func(string) (string, bool) { return "", false }, nil
	}
	items, err := s.secrets.List(ctx)
	if err != nil {
		return nil, fault.Wrap(configcontrol.ErrorCodeUnavailable, "list secret scopes for mesh partition check", err)
	}
	scopes := make(map[string]string, len(items))
	for i := range items {
		scopes[items[i].Name] = items[i].MeshScope
	}
	return func(name string) (string, bool) {
		sc, ok := scopes[name]
		return sc, ok
	}, nil
}

func replayActiveNodeLocalPaths(revs []configcontrol.Revision) map[string]bool {
	active := map[string]bool{}
	for i := range revs {
		rev := &revs[i]
		if strings.TrimSpace(rev.PatchJSON) == "" {
			continue
		}
		patchMap, err := unmarshalJSONMapPreserveInts([]byte(rev.PatchJSON))
		if err != nil {
			continue
		}
		applyNodeLocalReplay(active, patchMap, "", rev.MeshScope == configcontrol.MeshScopeNodeLocal)
	}
	return active
}

func applyNodeLocalReplay(active map[string]bool, m map[string]any, prefix string, isNodeLocal bool) {
	for k, v := range m {
		next := k
		if prefix != "" {
			next = prefix + "." + k
		}
		if v == nil {
			clearNodeLocalPathOrPrefix(active, next)
			continue
		}
		if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
			applyNodeLocalReplay(active, sub, next, isNodeLocal)
			continue
		}
		if isNodeLocal {
			active[next] = true
		} else {
			clearNodeLocalPathOrPrefix(active, next)
		}
	}
}

func clearNodeLocalPathOrPrefix(active map[string]bool, target string) {
	delete(active, target)
	prefix := target + "."
	for k := range active {
		if strings.HasPrefix(k, prefix) {
			delete(active, k)
		}
	}
}

func buildMergePatchDiff(current, target map[string]any) map[string]any {
	patch := map[string]any{}
	for k := range current {
		if _, exists := target[k]; !exists {
			patch[k] = nil
		}
	}
	for k, tv := range target {
		cv, existed := current[k]
		if !existed {
			patch[k] = cloneAnyValue(tv)
			continue
		}
		cMap, cIsMap := cv.(map[string]any)
		tMap, tIsMap := tv.(map[string]any)
		if cIsMap && tIsMap {
			sub := buildMergePatchDiff(cMap, tMap)
			if len(sub) > 0 {
				patch[k] = sub
			}
			continue
		}
		if !reflect.DeepEqual(cv, tv) {
			patch[k] = cloneAnyValue(tv)
		}
	}
	return patch
}

func buildImportDelta(current, imported map[string]any) map[string]any {
	patch := map[string]any{}
	for k, iv := range imported {
		cv, existed := current[k]
		if !existed {
			patch[k] = cloneAnyValue(iv)
			continue
		}
		cMap, cIsMap := cv.(map[string]any)
		iMap, iIsMap := iv.(map[string]any)
		if cIsMap && iIsMap {
			sub := buildImportDelta(cMap, iMap)
			if len(sub) > 0 {
				patch[k] = sub
			}
			continue
		}
		if !reflect.DeepEqual(cv, iv) {
			patch[k] = cloneAnyValue(iv)
		}
	}
	return patch
}
