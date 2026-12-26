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

const testConnectionTimeout = 10 * time.Second

type DomainOverridesProvider func(ctx context.Context) map[string]any

type ControlServiceOptions struct {
	BaseYAMLPath        string
	BaseYAMLBytes       []byte
	SafeMode            bool
	Store               *configcontrol.Store
	Secrets             *configcontrol.SecretStore
	Vault               *secret.Vault
	Reload              *ReloadCoordinator
	DomainOverrides     DomainOverridesProvider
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
	plan, err := ValidateAndClassifyPatch(eff, req.Patch, domainOverrides)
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
		return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required when restart_after_apply is set")
	}
	res, err := s.applyPatchLocked(ctx, dev, req.BaseRevision, req.Patch, req.MeshScope, req.Reason, configcontrol.ActionConfigApply, 0, "", req.UnlockProof)
	if err != nil {
		return nil, err
	}
	if req.RestartAfterApply && (res.RestartRequired || res.PendingRestart) {
		if !res.BiometricVerified {
			return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric verification is required to restart after apply")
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
	eff, active, err := s.currentEffectiveLocked(ctx)
	if err != nil {
		return nil, err
	}
	if baseRevision != active.ActiveRevision {
		return nil, fault.New(configcontrol.ErrorCodeRevisionConflict, fmt.Sprintf("base_revision %d does not match active revision %d", baseRevision, active.ActiveRevision))
	}

	var domainOverrides map[string]any
	if s.domainOverrides != nil {
		domainOverrides = s.domainOverrides(ctx)
	}
	plan, err := ValidateAndClassifyPatch(eff, patch, domainOverrides)
	if err != nil {
		return nil, err
	}
	if len(plan.Tier3Fields) > 0 {
		return nil, fault.New(configcontrol.ErrorCodeTier3Bootstrap, "cannot modify Tier 3 bootstrap fields: "+strings.Join(plan.Tier3Fields, ", "))
	}
	if len(plan.LockedFields) > 0 {
		return nil, fault.New(configcontrol.ErrorCodeFieldLocked, "cannot modify locked fields: "+strings.Join(plan.LockedFields, ", "))
	}
	if fileRefErr := forbiddenFileSecretRefError(plan); fileRefErr != nil {
		return nil, fileRefErr
	}
	if meshScope != "" && meshScope != configcontrol.MeshScopeGlobal && meshScope != configcontrol.MeshScopeNodeLocal {
		return nil, fault.New(configcontrol.ErrorCodeInvalidArgument, fmt.Sprintf("invalid mesh_scope %q", meshScope))
	}
	secretLookup, sErr := s.secretScopeLookup(ctx)
	if sErr != nil {
		return nil, sErr
	}
	if meshScope == configcontrol.MeshScopeGlobal {
		if scopeErrs := ValidateMeshScopePartition(meshScope, patch, plan.Diff, secretLookup); len(scopeErrs) > 0 {
			msgs := make([]string, 0, len(scopeErrs))
			for _, se := range scopeErrs {
				msgs = append(msgs, se.Path+": "+se.Message)
			}
			return nil, fault.New(configcontrol.ErrorCodeMeshScopeViolation, strings.Join(msgs, "; "))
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
		return nil, fault.New(errCode, strings.Join(msgs, "; "))
	}

	if plan.BiometricRequired && unlockProof == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnlockRequired, "biometric unlock_proof is required: "+strings.Join(plan.BiometricReasons, ", "))
	}

	if meshScope == "" {
		meshScope = configcontrol.MeshScopeGlobal
		for _, d := range plan.Diff {
			if FieldMetaForPath(d.Path).MeshScope == MeshScopeNodeLocal {
				meshScope = configcontrol.MeshScopeNodeLocal
				break
			}
		}
		if meshScope == configcontrol.MeshScopeGlobal && PatchContainsNodeLocalRefs(patch, secretLookup) {
			meshScope = configcontrol.MeshScopeNodeLocal
		}
	}

	sanitizedPatch := cloneAnyMap(patch)
	configcontrol.StripDeprecatedConfigFields(sanitizedPatch)

	patchBytes, err := configcontrol.CanonicalJSON(sanitizedPatch)
	if err != nil {
		return nil, err
	}
	snapBytes, err := configcontrol.CanonicalJSON(plan.MergedOverlayMap)
	if err != nil {
		return nil, err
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
		BaseRevision:         baseRevision,
		MeshScope:            meshScope,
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
		payloadSHA := challengePayloadSHA
		if payloadSHA == "" {
			payloadSHA = plan.CanonicalPatchSHA256
		}
		commitReq.UnlockDevice = dev
		commitReq.UnlockActionKind = actionKind
		commitReq.UnlockPayloadSHA256 = payloadSHA
		commitReq.UnlockProof = unlockProof
	}

	committed, nextActive, err := s.store.CommitRevision(ctx, &commitReq)
	if err != nil {
		return nil, err
	}

	var reloaded []string
	if s.reload != nil && plan.ResultEffective != nil && !s.safeMode {
		reloaded, err = s.reload.Apply(ctx, eff.Config, plan.ResultEffective.Config)
		if err != nil {
			_ = s.store.RevertActive(ctx, &active)
			return nil, fmt.Errorf("hot reload after revision %d (reverted active revision): %w", committed.Revision, err)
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
		ReloadedSubsystems:   reloaded,
	}, nil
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

func (s *ControlService) ListSecrets(ctx context.Context) ([]configcontrol.SecretMeta, error) {
	if s.secrets == nil {
		return nil, fault.New(configcontrol.ErrorCodeUnavailable, "secret vault is unavailable")
	}
	return s.secrets.List(ctx)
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
	if !req.Force && ConfigReferencesVaultSecret(eff.Config, name) {
		return fault.New(configcontrol.ErrorCodeSecretInUse, fmt.Sprintf("vault secret %q is referenced by active configuration", name))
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
