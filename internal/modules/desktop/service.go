package desktop

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	ComponentDesktop            = "desktop"
	DesktopPolicyApprovalPrefix = "desktop_policy:"
	DesktopModeApprovalPrefix   = "desktop_mode:"
	defaultPolicyApprovalTTL    = 5 * time.Minute
	maxPendingPolicyRequests    = 128
	retentionSweepBatchLimit    = 200
)

type activeSession struct {
	rec                    SessionRecord
	backend                DesktopBackend
	allowedApps            []string
	sensitiveApps          []string
	builtinDenylistEnabled bool
	devicePubKey           []byte
	lastSnap               *AccessibilitySnapshot
	visionTainted          bool
	previewCancel          context.CancelFunc
	batchMu                sync.Mutex
}

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type ApprovalCardCreator interface {
	CreateCard(ctx context.Context, card *durable.ApprovalCard) error
}

type ServiceDeps struct {
	Config           Config
	Store            *Store
	VirtualBackend   DesktopBackend
	NodeBackend      DesktopBackend
	NodeInspector    NodeDeviceInspector
	NodeDirectory    DesktopNodeDirectory
	RemoteAbort      RemoteAbortBroadcaster
	Artifacts        storage.ArtifactStore
	ApprovalCards    ApprovalCardCreator
	OnApprovalOpened func(ctx context.Context, card *durable.ApprovalCard)
	SecretSource     secret.Source
	VaultResolver    VaultSecretResolver
	TaintRecorder    SessionTaintRecorder
	TalkBridge       TalkBridge
	EgressChecker    LocalOnlyEgressChecker
	Grounder         UIGrounder
	SkillStager      SkillDraftStager
	HaltGate         HaltGate
	Classifier       CommitClassifier
	DoomDetector     DoomLoopDetector
	Hub              *turn.SessionHub
	Telemetry        *telemetryRecorder
	Logger           *slog.Logger
	Now              func() time.Time
}

type pendingPolicyGrant struct {
	policy    NodePolicy
	expiresAt time.Time
}

type pendingModeEscalation struct {
	ownerID   string
	sessionID string
	deviceID  string
	mode      SessionMode
	expiresAt time.Time
}

type pendingStartTarget struct {
	deviceID       string
	manifestSHA256 string
	expiresAt      time.Time
}

type Service struct {
	cfg              Config
	store            *Store
	virtualBackend   DesktopBackend
	nodeBackend      DesktopBackend
	nodeInspector    NodeDeviceInspector
	nodeDirectory    DesktopNodeDirectory
	remoteAbort      RemoteAbortBroadcaster
	artifacts        storage.ArtifactStore
	approvalCards    ApprovalCardCreator
	onApprovalOpened func(ctx context.Context, card *durable.ApprovalCard)
	secretSource     secret.Source
	vaultResolver    VaultSecretResolver
	taintRecorder    SessionTaintRecorder
	egressChecker    LocalOnlyEgressChecker
	grounder         UIGrounder
	skillStager      SkillDraftStager
	haltGate         HaltGate
	astral           *AstralCoordinator
	classifier       CommitClassifier
	doomDetector     DoomLoopDetector
	rateLimiter      *actionRateLimiter
	hub              *turn.SessionHub
	telemetry        *telemetryRecorder
	logger           *slog.Logger
	now              func() time.Time

	mu                  sync.Mutex
	sessions            map[string]*activeSession
	activeNodeLeases    map[string]string
	pendingStartTargets map[string]pendingStartTarget
	panicGen            uint64
	devicePanicGen      map[string]uint64
	pendingPolicies     map[string]pendingPolicyGrant
	pendingEscalations  map[string]pendingModeEscalation
	batchCancels        map[string]map[uint64]batchCancelEntry
	nextBatchID         uint64
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop service deps must not be nil")
	}
	if err := deps.Config.Validate(); err != nil {
		return nil, Wrapf(ErrorCodeInvalidArgument, err, "invalid desktop config")
	}
	if deps.Store == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "desktop store must not be nil")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	classifier := deps.Classifier
	if classifier == nil {
		classifier = NewCommitClassifier()
	}
	doom := deps.DoomDetector
	if doom == nil {
		doom = NewDoomLoopDetector(deps.Config.Safety.DoomLoopWindow, deps.Config.Safety.DoomLoopRepeatLimit)
	}
	return &Service{
		cfg:              deps.Config,
		store:            deps.Store,
		virtualBackend:   deps.VirtualBackend,
		nodeBackend:      deps.NodeBackend,
		nodeInspector:    deps.NodeInspector,
		nodeDirectory:    deps.NodeDirectory,
		remoteAbort:      deps.RemoteAbort,
		artifacts:        deps.Artifacts,
		approvalCards:    deps.ApprovalCards,
		onApprovalOpened: deps.OnApprovalOpened,
		secretSource:     deps.SecretSource,
		vaultResolver:    deps.VaultResolver,
		taintRecorder:    deps.TaintRecorder,
		egressChecker:    deps.EgressChecker,
		grounder:         deps.Grounder,
		skillStager:      deps.SkillStager,
		haltGate:         deps.HaltGate,
		astral: NewAstralCoordinator(&AstralCoordinatorDeps{
			FPS: AdaptiveFPSConfig{
				ActiveFPS:           deps.Config.Astral.AdaptiveFPSActive,
				MotionBurstFPS:      deps.Config.Astral.AdaptiveFPSMotionBurst,
				MotionBurstDuration: time.Duration(deps.Config.Astral.MotionBurstDuration),
			},
			TaintRecorder: deps.TaintRecorder,
			TalkBridge:    deps.TalkBridge,
			Hub:           deps.Hub,
			Now:           now,
		}),
		classifier:          classifier,
		doomDetector:        doom,
		rateLimiter:         newActionRateLimiter(deps.Config.Safety.MaxActionsPerMinute, now),
		hub:                 deps.Hub,
		telemetry:           deps.Telemetry,
		logger:              logger,
		now:                 now,
		sessions:            make(map[string]*activeSession),
		activeNodeLeases:    make(map[string]string),
		pendingStartTargets: make(map[string]pendingStartTarget),
		devicePanicGen:      make(map[string]uint64),
		pendingPolicies:     make(map[string]pendingPolicyGrant),
		pendingEscalations:  make(map[string]pendingModeEscalation),
		batchCancels:        make(map[string]map[uint64]batchCancelEntry),
	}, nil
}

func pendingStartKey(ownerID, convSessionID, requested string) string {
	return strings.TrimSpace(ownerID) + "|" + strings.TrimSpace(convSessionID) + "|" + strings.TrimSpace(requested)
}

func (s *Service) RecordPendingStartTarget(ownerID, convSessionID, requested, deviceID, manifestSHA256 string) {
	if s == nil || strings.TrimSpace(deviceID) == "" {
		return
	}
	now := s.now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.pendingStartTargets {
		if now.After(v.expiresAt) {
			delete(s.pendingStartTargets, k)
		}
	}
	if len(s.pendingStartTargets) >= maxPendingPolicyRequests {
		for k := range s.pendingStartTargets {
			delete(s.pendingStartTargets, k)
			break
		}
	}
	s.pendingStartTargets[pendingStartKey(ownerID, convSessionID, requested)] = pendingStartTarget{
		deviceID:       strings.TrimSpace(deviceID),
		manifestSHA256: strings.TrimSpace(manifestSHA256),
		expiresAt:      now.Add(defaultPolicyApprovalTTL),
	}
}

func (s *Service) ConsumePendingStartTarget(ownerID, convSessionID, requested string) (deviceID, manifestSHA256 string) {
	if s == nil {
		return "", ""
	}
	now := s.now().UTC()
	key := pendingStartKey(ownerID, convSessionID, requested)
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.pendingStartTargets[key]
	if !ok {
		return "", ""
	}
	delete(s.pendingStartTargets, key)
	if now.After(entry.expiresAt) {
		return "", ""
	}
	return entry.deviceID, entry.manifestSHA256
}

func BridgePreviewFrames[T any](ctx context.Context, src <-chan T, onDone func(), convert func(T) PreviewFrame) <-chan PreviewFrame {
	out := make(chan PreviewFrame, 8)
	go func() {
		defer close(out)
		if onDone != nil {
			defer onDone()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case item, ok := <-src:
				if !ok {
					return
				}
				select {
				case out <- convert(item):
				default:
				}
			}
		}
	}()
	return out
}

func (s *Service) ListDesktopSessions(ctx context.Context, ownerID string, limit int) ([]SessionRecord, error) {
	if s == nil || s.store == nil {
		return nil, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	return s.store.ListOwnerSessions(ctx, ownerID, limit)
}

func (s *Service) Astral() *AstralCoordinator {
	if s == nil {
		return nil
	}
	return s.astral
}

type StartSessionInput struct {
	OwnerID               string
	ConversationSessionID string
	Target                TargetKind
	Mode                  SessionMode
	TalkSessionID         string
	DeviceID              string
	PinnedDeviceID        string
	PinnedManifestSHA256  string
	Resolution            string
	FreshApproved         bool
	Origin                string
	IsOwnerPersona        bool
}

func resolveSessionMode(target TargetKind, requested SessionMode) (SessionMode, error) {
	mode := SessionMode(strings.ToLower(strings.TrimSpace(string(requested))))
	if target == TargetVirtual {
		if mode == "" {
			return ModeBackground, nil
		}
		if mode != ModeBackground {
			return "", Errorf(ErrorCodeInvalidArgument, "virtual desktop target only supports background mode")
		}
		return ModeBackground, nil
	}
	if mode == "" {
		return ModeGuide, nil
	}
	if mode != ModeGuide && mode != ModeCopilot {
		return "", Errorf(ErrorCodeInvalidArgument, "live node target only supports guide or copilot mode")
	}
	return mode, nil
}

func isUnattendedOrigin(origin string) bool {
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case "schedule", "child", "workflow", "proactive", "webhook", "self_improve":
		return true
	default:
		return false
	}
}

func (s *Service) StartSession(ctx context.Context, in *StartSessionInput) (SessionRecord, error) {
	if in == nil {
		return SessionRecord{}, Errorf(ErrorCodeInvalidArgument, "start session input must not be nil")
	}
	if s.haltGate != nil {
		if err := halt.Check(ctx, s.haltGate, in.OwnerID); err != nil {
			return SessionRecord{}, err
		}
	}
	if !s.cfg.Enabled {
		return SessionRecord{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop computer use is disabled")
	}
	if !in.IsOwnerPersona {
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop computer use is restricted to the owner")
	}
	if isUnattendedOrigin(in.Origin) {
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop computer use is prohibited for unattended origins")
	}
	if strings.TrimSpace(in.OwnerID) == "" || strings.TrimSpace(in.ConversationSessionID) == "" {
		return SessionRecord{}, Errorf(ErrorCodeInvalidArgument, "owner_id and conversation_session_id are required")
	}

	target := in.Target
	if target == "" {
		target = s.cfg.DefaultTarget
	}
	if target != TargetVirtual && target != TargetNode {
		return SessionRecord{}, Errorf(ErrorCodeInvalidArgument, "unsupported desktop target")
	}
	requestedMode := in.Mode
	if target == TargetNode && strings.TrimSpace(string(requestedMode)) == "" {
		if defMode := strings.ToLower(strings.TrimSpace(s.cfg.Astral.DefaultLiveMode)); defMode != "" {
			requestedMode = SessionMode(defMode)
		}
	}
	mode, err := resolveSessionMode(target, requestedMode)
	if err != nil {
		return SessionRecord{}, err
	}

	var (
		backend                DesktopBackend
		allowedApps            []string
		sensitiveApps          []string
		builtinDenylistEnabled = true
		devicePubKey           []byte
		panicHotkey            = s.cfg.LiveNode.PanicHotkey
	)

	if strings.EqualFold(strings.TrimSpace(s.cfg.Grounding.Preset), GroundingPresetLocalOnly) {
		if s.egressChecker == nil {
			return SessionRecord{}, Errorf(ErrorCodeLocalEgressRequired, "100%% local mode requires verified local-only egress across turn LLM, Talk transport, and grounder")
		}
		if err := s.egressChecker.VerifyLocalOnlyEgress(ctx); err != nil {
			return SessionRecord{}, err
		}
	}
	targetDeviceID := strings.TrimSpace(in.DeviceID)
	if target == TargetVirtual {
		if s.virtualBackend == nil {
			return SessionRecord{}, Errorf(ErrorCodeCapabilityUnavailable, "virtual desktop backend is unavailable")
		}
		backend = s.virtualBackend
	} else {
		if !s.cfg.LiveNode.Enabled {
			return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "live desktop node control is disabled")
		}
		if s.nodeBackend == nil {
			return SessionRecord{}, Errorf(ErrorCodeCapabilityUnavailable, "live desktop node backend is unavailable")
		}
		if !in.FreshApproved {
			return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "live desktop session requires fresh owner approval")
		}
		pinnedDeviceID := strings.TrimSpace(in.PinnedDeviceID)
		if pinnedDeviceID != "" {
			if targetDeviceID != "" && targetDeviceID != pinnedDeviceID && s.nodeDirectory != nil {
				resolved, rErr := s.ResolveStartNodeTarget(ctx, in.OwnerID, targetDeviceID)
				if rErr != nil {
					return SessionRecord{}, rErr
				}
				if resolved.DeviceID != pinnedDeviceID {
					return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "approved target desktop device changed before session start")
				}
			}
			targetDeviceID = pinnedDeviceID
		} else if s.nodeDirectory != nil {
			resolved, rErr := s.ResolveStartNodeTarget(ctx, in.OwnerID, targetDeviceID)
			if rErr != nil {
				return SessionRecord{}, rErr
			}
			targetDeviceID = resolved.DeviceID
		}
		backend = s.nodeBackend
	}

	now := s.now().UTC()
	sessionID := "dsess_" + rand.Text()
	leaseAcquired := false
	s.mu.Lock()
	startPanicGen := s.panicGen
	startDevicePanicGen := s.devicePanicGen[targetDeviceID]
	if target == TargetNode && targetDeviceID != "" {
		if existingID, busy := s.activeNodeLeases[targetDeviceID]; busy && existingID != "" {
			s.mu.Unlock()
			return SessionRecord{}, Errorf(ErrorCodeNodeBusy, "desktop node %q already has an active session (%s)", targetDeviceID, existingID)
		}
		s.activeNodeLeases[targetDeviceID] = sessionID
		leaseAcquired = true
	}
	s.mu.Unlock()
	releaseLease := func() {
		if !leaseAcquired {
			return
		}
		s.mu.Lock()
		if s.activeNodeLeases[targetDeviceID] == sessionID {
			delete(s.activeNodeLeases, targetDeviceID)
		}
		s.mu.Unlock()
	}

	if target == TargetNode {
		policy, status, gateErr := s.verifyLiveNodeGates(ctx, in.OwnerID, targetDeviceID, "", mode == ModeCopilot)
		if gateErr != nil {
			releaseLease()
			return SessionRecord{}, gateErr
		}
		pinnedManifest := strings.TrimSpace(in.PinnedManifestSHA256)
		if pinnedManifest != "" && (status.ManifestSHA256 != pinnedManifest || policy.ManifestSHA256 != pinnedManifest) {
			releaseLease()
			return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "approved desktop node manifest changed before session start")
		}
		allowedApps = slices.Clone(policy.AllowedApps)
		sensitiveApps = slices.Clone(policy.SensitiveApps)
		builtinDenylistEnabled = policy.EffectiveBuiltinDenylistEnabled()
		devicePubKey = slices.Clone(status.EncryptionPublicKey)
		if policy.PanicHotkey != "" {
			panicHotkey = policy.PanicHotkey
		}
	}

	rec := SessionRecord{
		ID:                    sessionID,
		OwnerID:               in.OwnerID,
		ConversationSessionID: in.ConversationSessionID,
		TargetKind:            target,
		Mode:                  mode,
		TalkSessionID:         strings.TrimSpace(in.TalkSessionID),
		DeviceID:              targetDeviceID,
		State:                 StateStarting,
		StepCount:             0,
		MaxSteps:              s.cfg.Safety.MaxStepsPerSession,
		StartedAt:             now,
		UpdatedAt:             now,
	}
	if err := s.store.CreateSession(ctx, &rec); err != nil {
		releaseLease()
		return SessionRecord{}, err
	}

	res := in.Resolution
	if res == "" {
		res = s.cfg.Virtual.Resolution
	}
	if _, err := backend.Start(ctx, &StartBackendRequest{
		SessionID:              sessionID,
		OwnerID:                in.OwnerID,
		Target:                 target,
		Mode:                   string(mode),
		DeviceID:               targetDeviceID,
		AllowedApps:            allowedApps,
		SensitiveApps:          sensitiveApps,
		BuiltinDenylistEnabled: builtinDenylistEnabled,
		Resolution:             res,
		PanicHotkey:            panicHotkey,
	}); err != nil {
		releaseLease()
		endTime := s.now().UTC()
		_, _ = s.store.UpdateSessionStateIfCurrent(ctx, sessionID, StateStarting, StateFailed, 0, "backend_start_failed", endTime, endTime)
		s.telemetry.recordSession(ctx, target, StateFailed)
		return SessionRecord{}, err
	}

	s.mu.Lock()
	abortedDuringStart := s.panicGen != startPanicGen || s.devicePanicGen[targetDeviceID] != startDevicePanicGen
	s.mu.Unlock()
	if abortedDuringStart {
		releaseLease()
		_ = backend.Abort(ctx, sessionID, "panic_during_start")
		return SessionRecord{}, Errorf(ErrorCodePanicAborted, "desktop session aborted by panic during startup")
	}

	rec.State = StateActive
	rec.UpdatedAt = s.now().UTC()
	promoted, err := s.store.UpdateSessionStateIfCurrent(ctx, sessionID, StateStarting, StateActive, 0, "", time.Time{}, rec.UpdatedAt)
	if err != nil {
		releaseLease()
		_ = backend.Close(ctx, sessionID)
		return SessionRecord{}, err
	}
	if !promoted {
		releaseLease()
		_ = backend.Abort(ctx, sessionID, "panic_during_start")
		return SessionRecord{}, Errorf(ErrorCodePanicAborted, "desktop session aborted before activation")
	}

	sess := &activeSession{
		rec:                    rec,
		backend:                backend,
		allowedApps:            allowedApps,
		sensitiveApps:          sensitiveApps,
		builtinDenylistEnabled: builtinDenylistEnabled,
		devicePubKey:           devicePubKey,
	}
	if s.cfg.Preview.Enabled && s.hub != nil {
		pCtx, pCancel := context.WithCancel(context.WithoutCancel(ctx))
		sess.previewCancel = pCancel
		go s.streamPreviewLoop(pCtx, sess)
	}

	s.mu.Lock()
	s.sessions[sessionID] = sess
	s.mu.Unlock()
	s.astral.BindSession(&AstralBindInput{
		SessionID:             rec.ID,
		OwnerID:               rec.OwnerID,
		ConversationSessionID: rec.ConversationSessionID,
		TalkSessionID:         rec.TalkSessionID,
		Mode:                  rec.Mode,
	})

	s.publishSessionState(rec.OwnerID, rec.ID, rec.State, "")
	s.logger.InfoContext(ctx, "desktop session started", "component", ComponentDesktop, "session_id", sessionID, "target_kind", string(target), "mode", string(mode))
	return rec, nil
}

func (s *Service) verifyLiveNodeGates(ctx context.Context, ownerID, deviceID, targetAppID string, requireInputMonitoring bool) (NodePolicy, NodeDeviceStatus, error) {
	if strings.TrimSpace(deviceID) == "" {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodeInvalidArgument, "device_id is required for live node target")
	}
	if s.nodeInspector == nil {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodeCapabilityUnavailable, "live node inspector is unavailable")
	}
	status, err := s.nodeInspector.InspectDesktopNode(ctx, deviceID)
	if err != nil {
		return NodePolicy{}, NodeDeviceStatus{}, Wrapf(ErrorCodePolicyDenied, err, "inspect live desktop node")
	}
	if !status.Active || status.OwnerID != ownerID || !status.HasDesktopUseCapability {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodePolicyDenied, "device lacks active desktop-use capability")
	}

	policy, found, err := s.store.GetNodePolicy(ctx, deviceID)
	if err != nil {
		return NodePolicy{}, NodeDeviceStatus{}, err
	}
	if !found || !policy.OwnerEnabled || policy.OwnerID != ownerID {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodePolicyDenied, "live desktop policy is not enabled for device")
	}
	if policy.ManifestSHA256 == "" || status.ManifestSHA256 == "" || policy.ManifestSHA256 != status.ManifestSHA256 {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodeManifestDrift, "live desktop capability manifest digest mismatch")
	}
	if status.AccessibilityPermission != "granted" || status.ScreenRecordingPerm != "granted" {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodePolicyDenied, "required OS accessibility or screen recording permission is not granted")
	}
	if requireInputMonitoring && !status.InputMonitoringAvailable {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodePolicyDenied, "OS input monitoring for physical kill-switch is unavailable")
	}
	if (policy.RequireScreenUnlocked || requireInputMonitoring) && !status.ScreenUnlocked {
		return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodeDeviceLocked, "target desktop device screen is locked")
	}
	if targetAppID != "" {
		if !MatchesAppList(targetAppID, policy.AllowedApps) {
			return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodeAppNotAllowed, "target application is not in device allowlist")
		}
		if MatchesAppList(targetAppID, policy.SensitiveApps) || (policy.EffectiveBuiltinDenylistEnabled() && IsBuiltinSensitiveApp(targetAppID, "")) {
			return NodePolicy{}, NodeDeviceStatus{}, Errorf(ErrorCodeAppNotAllowed, "target application is protected by privacy shield")
		}
	}
	return policy, status, nil
}

type TransitionModeInput struct {
	OwnerID       string
	SessionID     string
	RequestedMode SessionMode
	FreshApproved bool
}

func (s *Service) TransitionSessionMode(ctx context.Context, in *TransitionModeInput) (ModeTransitionResult, error) {
	if s == nil || in == nil {
		return ModeTransitionResult{}, Errorf(ErrorCodeInvalidArgument, "desktop service and transition input must not be nil")
	}
	ownerID := strings.TrimSpace(in.OwnerID)
	sessionID := strings.TrimSpace(in.SessionID)
	if ownerID == "" || sessionID == "" {
		return ModeTransitionResult{}, Errorf(ErrorCodeInvalidArgument, "owner_id and session_id are required")
	}
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		return ModeTransitionResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	if sess.rec.OwnerID != ownerID {
		s.mu.Unlock()
		return ModeTransitionResult{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	state := sess.rec.State
	target := sess.rec.TargetKind
	curMode := sess.rec.Mode
	deviceID := sess.rec.DeviceID
	convSessionID := sess.rec.ConversationSessionID
	backend := sess.backend
	s.mu.Unlock()

	if state == StateAbortedPanic {
		return ModeTransitionResult{}, Errorf(ErrorCodePanicAborted, "desktop session was panic aborted")
	}
	if state != StateActive && state != StatePausedOwner {
		return ModeTransitionResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session is not active")
	}

	if strings.TrimSpace(string(in.RequestedMode)) == "" {
		return ModeTransitionResult{}, Errorf(ErrorCodeInvalidArgument, "mode is required")
	}
	nextMode, err := resolveSessionMode(target, in.RequestedMode)
	if err != nil {
		return ModeTransitionResult{}, err
	}
	if nextMode == curMode {
		return ModeTransitionResult{
			SessionID: sessionID,
			Mode:      curMode,
			State:     state,
		}, nil
	}

	if curMode == ModeGuide && nextMode == ModeCopilot && !in.FreshApproved {
		if _, _, gateErr := s.verifyLiveNodeGates(ctx, ownerID, deviceID, "", true); gateErr != nil {
			return ModeTransitionResult{}, gateErr
		}
		if s.approvalCards == nil {
			return ModeTransitionResult{}, Errorf(ErrorCodePolicyDenied, "escalating from guide to copilot requires fresh owner approval")
		}
		now := s.now().UTC()
		s.mu.Lock()
		for k := range s.pendingEscalations {
			if now.After(s.pendingEscalations[k].expiresAt) {
				delete(s.pendingEscalations, k)
			}
		}
		if len(s.pendingEscalations) >= maxPendingPolicyRequests {
			s.mu.Unlock()
			return ModeTransitionResult{}, Errorf(ErrorCodeResourceExhausted, "too many pending desktop mode escalation requests")
		}
		s.mu.Unlock()

		reqID := rand.Text()
		approvalID := DesktopModeApprovalPrefix + reqID
		tokenID := "dtok_" + rand.Text()
		expiresAt := now.Add(defaultPolicyApprovalTTL)
		digestInput := fmt.Sprintf("mode_escalate|%s|%s|%s|%s", sessionID, deviceID, curMode, nextMode)
		sum := sha256.Sum256([]byte(digestInput))
		card := &durable.ApprovalCard{
			TokenID:         tokenID,
			ApprovalID:      approvalID,
			Kind:            durable.ApprovalKindDeviceGrant,
			RiskClass:       durable.ApprovalRiskTrustGrant,
			FreshApproval:   true,
			SignalName:      approvalID,
			SessionID:       convSessionID,
			TurnID:          reqID,
			ToolName:        DesktopModeApprovalPrefix + "escalate",
			ToolVersion:     "v1",
			ArgumentsDigest: hex.EncodeToString(sum[:]),
			Requester:       ownerID,
			RequesterClass:  string(principal.ClassOwner),
			PersonaID:       "main",
			Channel:         durable.ApprovalChannelApp,
			CardText:        fmt.Sprintf("Allow Aura to switch session %s from Guide to Co-Pilot mode", sessionID),
			State:           durable.ApprovalCardStatePending,
			CreatedAt:       now,
			ExpiresAt:       expiresAt,
		}
		if createErr := s.approvalCards.CreateCard(ctx, card); createErr != nil {
			return ModeTransitionResult{}, Wrapf(ErrorCodeStorageFailed, createErr, "create mode escalation approval card")
		}
		s.mu.Lock()
		s.pendingEscalations[approvalID] = pendingModeEscalation{
			ownerID:   ownerID,
			sessionID: sessionID,
			deviceID:  deviceID,
			mode:      nextMode,
			expiresAt: expiresAt,
		}
		s.mu.Unlock()
		if s.onApprovalOpened != nil {
			s.onApprovalOpened(ctx, card)
		}
		return ModeTransitionResult{
			SessionID:        sessionID,
			ApprovalRequired: true,
			ApprovalTokenID:  tokenID,
			RequestedMode:    nextMode,
		}, nil
	}

	if nextMode == ModeCopilot {
		if _, _, gateErr := s.verifyLiveNodeGates(ctx, ownerID, deviceID, "", true); gateErr != nil {
			return ModeTransitionResult{}, gateErr
		}
	}

	if modeAware, ok := backend.(ModeAwareBackend); ok {
		if upErr := modeAware.UpdateMode(ctx, sessionID, nextMode); upErr != nil {
			return ModeTransitionResult{}, upErr
		}
	}

	now := s.now().UTC()
	s.mu.Lock()
	cur := s.sessions[sessionID]
	if cur == nil {
		s.mu.Unlock()
		return ModeTransitionResult{}, Errorf(ErrorCodeSessionNotFound, "desktop session is no longer active")
	}
	if cur.rec.State == StateAbortedPanic {
		s.mu.Unlock()
		return ModeTransitionResult{}, Errorf(ErrorCodePanicAborted, "desktop session was panic aborted")
	}
	if err := s.store.UpdateSessionMode(ctx, sessionID, nextMode, now); err != nil {
		s.mu.Unlock()
		return ModeTransitionResult{}, err
	}
	cur.rec.Mode = nextMode
	cur.rec.UpdatedAt = now
	state = cur.rec.State
	s.mu.Unlock()
	if nextMode == ModeGuide {
		s.cancelActiveBatches(sessionID, "mode_deescalated")
	}
	s.astral.UpdateMode(sessionID, nextMode)
	return ModeTransitionResult{
		SessionID: sessionID,
		Mode:      nextMode,
		State:     state,
	}, nil
}

func (s *Service) getActiveSession(sessionID string) (*activeSession, error) {
	s.mu.Lock()
	sess := s.sessions[sessionID]
	s.mu.Unlock()
	if sess == nil {
		return nil, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	return sess, nil
}

func (s *Service) requireRunnableSession(ctx context.Context, sessionID, targetAppID string) (*activeSession, error) {
	return s.requireSessionChecked(ctx, sessionID, targetAppID, false)
}

func (s *Service) requireMutatingSession(ctx context.Context, sessionID, targetAppID string) (*activeSession, error) {
	return s.requireSessionChecked(ctx, sessionID, targetAppID, true)
}

func (s *Service) requireSessionChecked(ctx context.Context, sessionID, targetAppID string, mutating bool) (*activeSession, error) {
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		return nil, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	state := sess.rec.State
	target := sess.rec.TargetKind
	mode := sess.rec.Mode
	ownerID := sess.rec.OwnerID
	deviceID := sess.rec.DeviceID
	if s.haltGate != nil {
		s.mu.Unlock()
		if err := halt.Check(ctx, s.haltGate, ownerID); err != nil {
			return nil, err
		}
		s.mu.Lock()
		sess = s.sessions[sessionID]
		if sess == nil {
			s.mu.Unlock()
			return nil, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
		}
		state = sess.rec.State
	}
	stepCount := sess.rec.StepCount
	maxSteps := sess.rec.MaxSteps
	s.mu.Unlock()

	switch state {
	case StateActive:
	case StateAbortedPanic:
		return nil, Errorf(ErrorCodePanicAborted, "desktop session was panic aborted")
	case StatePausedOwner, StatePausedDoomLoop, StatePausedUnexpectedDialog:
		return nil, Errorf(ErrorCodeSessionPaused, "desktop session is paused (%s)", state)
	default:
		return nil, Errorf(ErrorCodeSessionNotFound, "desktop session is not active (%s)", state)
	}

	if mutating && mode == ModeGuide {
		return nil, Errorf(ErrorCodeGuideModeReadOnly, "guide mode is read-only; switch to copilot mode to perform input actions")
	}
	if stepCount >= maxSteps {
		return nil, Errorf(ErrorCodeStepLimitExceeded, "desktop session step limit (%d) exceeded", maxSteps)
	}
	if !s.rateLimiter.Reserve(sessionID, 1, s.effectiveActionsPerMinute(mode)) {
		return nil, Errorf(ErrorCodeRateLimited, "desktop action rate limit exceeded")
	}
	if target == TargetNode {
		if _, _, err := s.verifyLiveNodeGates(ctx, ownerID, deviceID, targetAppID, mode == ModeCopilot); err != nil {
			return nil, err
		}
	}
	return sess, nil
}

func (s *Service) StopSession(ctx context.Context, sessionID string) (SessionRecord, error) {
	return s.stopSessionChecked(ctx, "", "", sessionID, false)
}

func (s *Service) StopSessionForCaller(ctx context.Context, ownerID, conversationSessionID, sessionID string, enforceConversationScope bool) (SessionRecord, error) {
	if strings.TrimSpace(ownerID) == "" {
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	return s.stopSessionChecked(ctx, ownerID, conversationSessionID, sessionID, enforceConversationScope)
}

func (s *Service) stopSessionChecked(ctx context.Context, ownerID, conversationSessionID, sessionID string, enforceConversationScope bool) (SessionRecord, error) {
	now := s.now().UTC()
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		rec, found, err := s.store.GetSession(ctx, sessionID)
		if err != nil {
			return SessionRecord{}, err
		}
		if !found {
			return SessionRecord{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
		}
		if ownerID != "" && rec.OwnerID != ownerID {
			return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
		}
		if enforceConversationScope && conversationSessionID != "" && rec.ConversationSessionID != conversationSessionID {
			return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller conversation")
		}
		return rec, nil
	}
	if ownerID != "" && sess.rec.OwnerID != ownerID {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	if enforceConversationScope && conversationSessionID != "" && sess.rec.ConversationSessionID != conversationSessionID {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller conversation")
	}
	sess.rec.State = StateCompleted
	sess.rec.EndedAt = now
	sess.rec.UpdatedAt = now
	rec := sess.rec
	backend := sess.backend
	previewCancel := sess.previewCancel
	delete(s.sessions, sessionID)
	if rec.DeviceID != "" && s.activeNodeLeases[rec.DeviceID] == sessionID {
		delete(s.activeNodeLeases, rec.DeviceID)
	}
	for k, esc := range s.pendingEscalations {
		if esc.sessionID == sessionID {
			delete(s.pendingEscalations, k)
		}
	}
	s.mu.Unlock()

	if previewCancel != nil {
		previewCancel()
	}
	s.cancelActiveBatches(sessionID, "stopped")
	_ = backend.Close(ctx, sessionID)
	s.astral.UnbindSession(sessionID)
	s.doomDetector.Reset(sessionID)
	s.rateLimiter.Reset(sessionID)

	if err := s.store.UpdateSessionState(ctx, sessionID, StateCompleted, rec.StepCount, "", now, now); err != nil {
		return SessionRecord{}, err
	}
	s.telemetry.recordSession(ctx, rec.TargetKind, StateCompleted)
	s.publishSessionState(rec.OwnerID, sessionID, StateCompleted, "")
	return rec, nil
}

func (s *Service) AbortSession(ctx context.Context, sessionID, source, reason string) (SessionRecord, error) {
	return s.abortSessionChecked(ctx, "", sessionID, source, reason)
}

func (s *Service) AbortSessionForOwner(ctx context.Context, ownerID, sessionID, source, reason string) (SessionRecord, error) {
	if strings.TrimSpace(ownerID) == "" {
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	return s.abortSessionChecked(ctx, ownerID, sessionID, source, reason)
}

func (s *Service) abortSessionChecked(ctx context.Context, ownerID, sessionID, source, reason string) (SessionRecord, error) {
	now := s.now().UTC()
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		rec, found, err := s.store.GetSession(ctx, sessionID)
		if err != nil {
			return SessionRecord{}, err
		}
		if !found {
			return SessionRecord{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
		}
		if ownerID != "" && rec.OwnerID != ownerID {
			return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
		}
		return rec, nil
	}
	if ownerID != "" && sess.rec.OwnerID != ownerID {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	sess.rec.State = StateAbortedPanic
	sess.rec.AbortReason = reason
	sess.rec.EndedAt = now
	sess.rec.UpdatedAt = now
	rec := sess.rec
	backend := sess.backend
	previewCancel := sess.previewCancel
	delete(s.sessions, sessionID)
	if rec.DeviceID != "" && s.activeNodeLeases[rec.DeviceID] == sessionID {
		delete(s.activeNodeLeases, rec.DeviceID)
	}
	for k, esc := range s.pendingEscalations {
		if esc.sessionID == sessionID {
			delete(s.pendingEscalations, k)
		}
	}
	s.mu.Unlock()

	if previewCancel != nil {
		previewCancel()
	}
	_ = backend.Abort(ctx, sessionID, reason)
	s.cancelActiveBatches(sessionID, "physical_override")
	s.astral.UnbindSession(sessionID)
	s.doomDetector.Reset(sessionID)
	s.rateLimiter.Reset(sessionID)

	if err := s.store.UpdateSessionState(ctx, sessionID, StateAbortedPanic, rec.StepCount, reason, now, now); err != nil {
		return SessionRecord{}, err
	}
	s.telemetry.recordPanicAbort(ctx, source)
	s.telemetry.recordSession(ctx, rec.TargetKind, StateAbortedPanic)
	s.publishSessionState(rec.OwnerID, sessionID, StateAbortedPanic, reason)
	s.logger.WarnContext(ctx, "desktop session panic aborted", "component", ComponentDesktop, "session_id", sessionID, "source", source, "reason", reason)
	return rec, nil
}

func (s *Service) ListDesktopNodes(ctx context.Context, ownerID string) ([]DesktopNodeInfo, error) {
	if s == nil {
		return nil, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	if s.nodeDirectory == nil {
		return []DesktopNodeInfo{}, nil
	}
	nodes, err := s.nodeDirectory.ListPairedDesktopNodes(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	policies, err := s.store.ListNodePolicies(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	policyByDevice := make(map[string]NodePolicy, len(policies))
	for i := range policies {
		policyByDevice[policies[i].DeviceID] = policies[i]
	}

	s.mu.Lock()
	activeByDevice := make(map[string]SessionRecord)
	for _, sess := range s.sessions {
		if sess.rec.OwnerID == ownerID && sess.rec.DeviceID != "" {
			activeByDevice[sess.rec.DeviceID] = sess.rec
		}
	}
	s.mu.Unlock()

	out := make([]DesktopNodeInfo, 0, len(nodes))
	for i := range nodes {
		n := nodes[i]
		if pol, ok := policyByDevice[n.DeviceID]; ok {
			n.AstralEnabled = pol.OwnerEnabled && pol.RevokedAt.IsZero()
			n.AllowedAppsCount = len(pol.AllowedApps)
			if n.ManifestSHA256 == "" {
				n.ManifestSHA256 = pol.ManifestSHA256
			}
		} else {
			n.AstralEnabled = false
			n.AllowedAppsCount = 0
		}
		if active, ok := activeByDevice[n.DeviceID]; ok {
			n.ActiveSessionID = active.ID
			n.ActiveMode = string(active.Mode)
		}
		out = append(out, n)
	}
	return out, nil
}

func (s *Service) ResolveStartNodeTarget(ctx context.Context, ownerID, requested string) (DesktopNodeInfo, error) {
	nodes, err := s.ListDesktopNodes(ctx, ownerID)
	if err != nil {
		return DesktopNodeInfo{}, err
	}
	var eligible []DesktopNodeInfo
	for i := range nodes {
		if nodes[i].AstralEnabled {
			eligible = append(eligible, nodes[i])
		}
	}
	if len(eligible) == 0 {
		return DesktopNodeInfo{}, Errorf(ErrorCodePolicyDenied, "no paired desktop nodes have Aura Astral enabled")
	}
	trimmed := strings.TrimSpace(requested)
	if trimmed != "" {
		for i := range eligible {
			if eligible[i].DeviceID == trimmed {
				return eligible[i], nil
			}
		}
		var nameMatches []DesktopNodeInfo
		for i := range eligible {
			if strings.EqualFold(strings.TrimSpace(eligible[i].DisplayName), trimmed) {
				nameMatches = append(nameMatches, eligible[i])
			}
		}
		if len(nameMatches) == 1 {
			return nameMatches[0], nil
		}
		if len(nameMatches) > 1 {
			return DesktopNodeInfo{}, buildAmbiguousTargetError(nameMatches)
		}
		return DesktopNodeInfo{}, Errorf(ErrorCodePolicyDenied, "desktop node %q is not opted in for Aura Astral", trimmed)
	}
	var onlineEligible []DesktopNodeInfo
	for i := range eligible {
		if eligible[i].Online {
			onlineEligible = append(onlineEligible, eligible[i])
		}
	}
	if len(onlineEligible) == 0 {
		return DesktopNodeInfo{}, Errorf(ErrorCodePolicyDenied, "no opted-in desktop nodes are currently online")
	}
	if len(onlineEligible) == 1 {
		return onlineEligible[0], nil
	}
	return DesktopNodeInfo{}, buildAmbiguousTargetError(onlineEligible)
}

func buildAmbiguousTargetError(candidates []DesktopNodeInfo) error {
	type candidate struct {
		DeviceID    string `json:"device_id"`
		DisplayName string `json:"display_name"`
		OS          string `json:"os"`
	}
	cands := make([]candidate, 0, len(candidates))
	names := make([]string, 0, len(candidates))
	for i := range candidates {
		cands = append(cands, candidate{
			DeviceID:    candidates[i].DeviceID,
			DisplayName: candidates[i].DisplayName,
			OS:          candidates[i].OS,
		})
		names = append(names, fmt.Sprintf("%s (%s)", candidates[i].DisplayName, candidates[i].OS))
	}
	rawCands, mErr := json.Marshal(cands)
	if mErr != nil {
		rawCands = []byte("[]")
	}
	return Errorf(ErrorCodeTargetNodeAmbiguous, "multiple opted-in desktop nodes match (%s); specify target device: %s", strings.Join(names, ", "), string(rawCands))
}

func (s *Service) AbortDeviceSessions(ctx context.Context, ownerID, deviceID, reason string) (PanicAllResult, error) {
	if s == nil || s.store == nil {
		return PanicAllResult{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	trimmedDevice := strings.TrimSpace(deviceID)
	if trimmedDevice == "" {
		return PanicAllResult{AbortedSessionIDs: []string{}}, nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = "device panic halted"
	}
	now := s.now().UTC()
	abortedRows, err := s.store.AbortDeviceNonTerminalSessions(ctx, ownerID, trimmedDevice, reason, now)
	if err != nil {
		return PanicAllResult{}, err
	}

	s.mu.Lock()
	s.devicePanicGen[trimmedDevice]++
	delete(s.activeNodeLeases, trimmedDevice)
	var activeToTearDown []*activeSession
	for id, sess := range s.sessions {
		if sess.rec.DeviceID == trimmedDevice && (ownerID == "" || sess.rec.OwnerID == ownerID) {
			activeToTearDown = append(activeToTearDown, sess)
			delete(s.sessions, id)
		}
	}
	for k, esc := range s.pendingEscalations {
		if esc.deviceID == trimmedDevice && (ownerID == "" || esc.ownerID == ownerID) {
			delete(s.pendingEscalations, k)
		}
	}
	s.mu.Unlock()

	for _, sess := range activeToTearDown {
		if sess.previewCancel != nil {
			sess.previewCancel()
		}
		if sess.backend != nil {
			_ = sess.backend.Abort(ctx, sess.rec.ID, reason)
		}
		s.cancelActiveBatches(sess.rec.ID, "physical_override")
		s.astral.UnbindSession(sess.rec.ID)
		s.doomDetector.Reset(sess.rec.ID)
		s.rateLimiter.Reset(sess.rec.ID)
	}

	abortedIDs := make([]string, 0, len(abortedRows))
	for i := range abortedRows {
		r := &abortedRows[i]
		abortedIDs = append(abortedIDs, r.ID)
		s.telemetry.recordPanicAbort(ctx, "node_panic")
		s.telemetry.recordSession(ctx, r.TargetKind, StateAbortedPanic)
		s.publishSessionState(r.OwnerID, r.ID, StateAbortedPanic, reason)
	}
	return PanicAllResult{
		AbortedSessionIDs: abortedIDs,
		AbortedCount:      len(abortedIDs),
	}, nil
}

func (s *Service) AbortAllActiveSessions(ctx context.Context, ownerID, reason string) (PanicAllResult, error) {
	if s == nil || s.store == nil {
		return PanicAllResult{}, Errorf(ErrorCodeCapabilityUnavailable, "desktop service unavailable")
	}
	now := s.now().UTC()
	if strings.TrimSpace(reason) == "" {
		reason = "global panic stop"
	}
	abortedRows, err := s.store.AbortAllNonTerminalSessions(ctx, ownerID, reason, now)
	if err != nil {
		return PanicAllResult{}, err
	}

	s.mu.Lock()
	s.panicGen++
	var activeToTearDown []*activeSession
	for id, sess := range s.sessions {
		if ownerID == "" || sess.rec.OwnerID == ownerID {
			activeToTearDown = append(activeToTearDown, sess)
			delete(s.sessions, id)
		}
	}
	if ownerID == "" {
		clear(s.activeNodeLeases)
	} else {
		abortedSet := make(map[string]struct{}, len(abortedRows)+len(activeToTearDown))
		for i := range abortedRows {
			abortedSet[abortedRows[i].ID] = struct{}{}
		}
		for _, sess := range activeToTearDown {
			abortedSet[sess.rec.ID] = struct{}{}
		}
		for devID, leaseSessID := range s.activeNodeLeases {
			if _, hit := abortedSet[leaseSessID]; hit {
				delete(s.activeNodeLeases, devID)
			}
		}
	}
	for k, esc := range s.pendingEscalations {
		if ownerID == "" || esc.ownerID == ownerID {
			delete(s.pendingEscalations, k)
		}
	}
	s.mu.Unlock()

	remoteDevices := make(map[string]struct{})
	for _, sess := range activeToTearDown {
		if sess.previewCancel != nil {
			sess.previewCancel()
		}
		if sess.backend != nil {
			_ = sess.backend.Abort(ctx, sess.rec.ID, reason)
		}
		s.cancelActiveBatches(sess.rec.ID, "physical_override")
		s.astral.UnbindSession(sess.rec.ID)
		s.doomDetector.Reset(sess.rec.ID)
		s.rateLimiter.Reset(sess.rec.ID)
		if sess.rec.TargetKind == TargetNode && sess.rec.DeviceID != "" {
			remoteDevices[sess.rec.DeviceID] = struct{}{}
		}
	}

	abortedIDs := make([]string, 0, len(abortedRows))
	for i := range abortedRows {
		r := &abortedRows[i]
		abortedIDs = append(abortedIDs, r.ID)
		if r.TargetKind == TargetNode && r.DeviceID != "" {
			remoteDevices[r.DeviceID] = struct{}{}
		}
		s.telemetry.recordPanicAbort(ctx, "global_panic")
		s.telemetry.recordSession(ctx, r.TargetKind, StateAbortedPanic)
		s.publishSessionState(r.OwnerID, r.ID, StateAbortedPanic, reason)
	}
	if s.remoteAbort != nil {
		for devID := range remoteDevices {
			_ = s.remoteAbort.BroadcastNodeAbort(ctx, devID)
		}
	}
	return PanicAllResult{
		AbortedSessionIDs: abortedIDs,
		AbortedCount:      len(abortedIDs),
	}, nil
}

func (s *Service) PauseSession(ctx context.Context, sessionID string) (SessionRecord, error) {
	return s.transitionPause(ctx, "", sessionID, StatePausedOwner, "owner_takeover")
}

func (s *Service) PauseSessionForOwner(ctx context.Context, ownerID, sessionID string) (SessionRecord, error) {
	if strings.TrimSpace(ownerID) == "" {
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	return s.transitionPause(ctx, ownerID, sessionID, StatePausedOwner, "owner_takeover")
}

func (s *Service) transitionPause(ctx context.Context, ownerID, sessionID string, state SessionState, reason string) (SessionRecord, error) {
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	if ownerID != "" && sess.rec.OwnerID != ownerID {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	if sess.rec.State == StateAbortedPanic {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePanicAborted, "desktop session was panic aborted")
	}
	sess.rec.State = state
	sess.rec.AbortReason = reason
	sess.rec.UpdatedAt = s.now().UTC()
	rec := sess.rec
	s.mu.Unlock()

	s.cancelActiveBatches(sessionID, "paused")
	if err := s.store.UpdateSessionState(ctx, sessionID, rec.State, rec.StepCount, reason, time.Time{}, rec.UpdatedAt); err != nil {
		return SessionRecord{}, err
	}
	s.publishSessionState(rec.OwnerID, sessionID, rec.State, reason)
	return rec, nil
}

func (s *Service) ResumeSession(ctx context.Context, sessionID string) (SessionRecord, error) {
	return s.resumeSessionChecked(ctx, "", sessionID)
}

func (s *Service) ResumeSessionForOwner(ctx context.Context, ownerID, sessionID string) (SessionRecord, error) {
	if strings.TrimSpace(ownerID) == "" {
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	return s.resumeSessionChecked(ctx, ownerID, sessionID)
}

func (s *Service) resumeSessionChecked(ctx context.Context, ownerID, sessionID string) (SessionRecord, error) {
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	if ownerID != "" && sess.rec.OwnerID != ownerID {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	if sess.rec.State == StateAbortedPanic {
		s.mu.Unlock()
		return SessionRecord{}, Errorf(ErrorCodePanicAborted, "cannot resume panic-aborted desktop session")
	}
	sess.rec.State = StateActive
	sess.rec.AbortReason = ""
	sess.rec.UpdatedAt = s.now().UTC()
	rec := sess.rec
	s.mu.Unlock()

	s.doomDetector.Reset(sessionID)
	if err := s.store.UpdateSessionState(ctx, sessionID, StateActive, rec.StepCount, "", time.Time{}, rec.UpdatedAt); err != nil {
		return SessionRecord{}, err
	}
	s.publishSessionState(rec.OwnerID, sessionID, StateActive, "")
	return rec, nil
}

func (s *Service) RelayOwnerInput(ctx context.Context, sessionID string, req *ActionRequest) error {
	return s.relayOwnerInputChecked(ctx, "", sessionID, req)
}

func (s *Service) RelayOwnerInputForOwner(ctx context.Context, ownerID, sessionID string, req *ActionRequest) error {
	if strings.TrimSpace(ownerID) == "" {
		return Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	return s.relayOwnerInputChecked(ctx, ownerID, sessionID, req)
}

func (s *Service) relayOwnerInputChecked(ctx context.Context, ownerID, sessionID string, req *ActionRequest) error {
	if req == nil {
		return Errorf(ErrorCodeInvalidArgument, "input request must not be nil")
	}
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess == nil {
		s.mu.Unlock()
		return Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	if ownerID != "" && sess.rec.OwnerID != ownerID {
		s.mu.Unlock()
		return Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	target := sess.rec.TargetKind
	state := sess.rec.State
	backend := sess.backend
	s.mu.Unlock()

	if target != TargetVirtual {
		return Errorf(ErrorCodePolicyDenied, "owner input relay is only supported on virtual desktop sessions")
	}
	if state != StatePausedOwner {
		return Errorf(ErrorCodePolicyDenied, "owner input relay requires session to be in paused_owner takeover state")
	}
	req.SessionID = sessionID
	return backend.PerformAction(ctx, req)
}

func (s *Service) VerifySessionOwner(ctx context.Context, ownerID, sessionID string) error {
	if strings.TrimSpace(ownerID) == "" {
		return Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	s.mu.Lock()
	sess := s.sessions[sessionID]
	if sess != nil {
		recOwner := sess.rec.OwnerID
		s.mu.Unlock()
		if recOwner != ownerID {
			return Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
		}
		return nil
	}
	s.mu.Unlock()
	rec, found, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return err
	}
	if !found {
		return Errorf(ErrorCodeSessionNotFound, "desktop session not found")
	}
	if rec.OwnerID != ownerID {
		return Errorf(ErrorCodePolicyDenied, "desktop session does not belong to caller")
	}
	return nil
}

func (s *Service) Inspect(ctx context.Context, sessionID string) (*AccessibilitySnapshot, error) {
	start := time.Now()
	sess, err := s.requireRunnableSession(ctx, sessionID, "")
	if err != nil {
		return nil, err
	}
	rawSnap, err := sess.backend.Inspect(ctx, sessionID)
	if err != nil {
		s.recordStepWithLocator(ctx, sess, "desktop.inspect", "inspect", "", "", "{}", CommitClassRead, "", "", "", "", "", "", OutcomeFailed, faultCode(err), time.Since(start))
		return nil, err
	}
	bounded := SanitizeAndBoundSnapshot(
		rawSnap,
		s.cfg.Perception.MaxA11yNodes,
		s.cfg.Perception.MaxA11yDepth,
		int(s.cfg.Perception.MaxA11yBytes),
	)
	s.mu.Lock()
	sess.lastSnap = bounded
	s.mu.Unlock()

	s.recordStepWithLocator(ctx, sess, "desktop.inspect", "inspect", bounded.FocusedAppID, "accessibility_snapshot", "{}", CommitClassRead, "", "", "", "", "", "", OutcomeSucceeded, "", time.Since(start))
	return bounded, nil
}

func (s *Service) GroundTarget(ctx context.Context, sessionID, targetDescription string) (GroundResult, error) {
	if s.grounder == nil {
		return GroundResult{}, Errorf(ErrorCodeCapabilityUnavailable, "visual grounder is unavailable")
	}
	if strings.TrimSpace(targetDescription) == "" {
		return GroundResult{}, Errorf(ErrorCodeInvalidArgument, "target description is required")
	}
	sess, err := s.requireRunnableSession(ctx, sessionID, "")
	if err != nil {
		return GroundResult{}, err
	}
	snap, err := sess.backend.Inspect(ctx, sessionID)
	if err != nil {
		return GroundResult{}, err
	}
	bounded := SanitizeAndBoundSnapshot(snap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))
	capture, _, capErr := s.captureAndStore(ctx, sess)
	if capErr != nil {
		return GroundResult{}, capErr
	}
	return s.grounder.Ground(ctx, &GroundRequest{
		SessionID:              sessionID,
		TargetDescription:      targetDescription,
		MaskedFrame:            capture,
		Snapshot:               bounded,
		DisplayWidth:           bounded.DisplayWidth,
		DisplayHeight:          bounded.DisplayHeight,
		AllowedApps:            slices.Clone(sess.allowedApps),
		SensitiveApps:          slices.Clone(sess.sensitiveApps),
		BuiltinDenylistEnabled: sess.builtinDenylistEnabled,
		MaskPaddingPx:          s.cfg.Perception.MaskPaddingPx,
	})
}

type ScreenshotResult struct {
	ArtifactID  string    `json:"artifact_id,omitempty"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	Perceptual  string    `json:"perceptual"`
	MaskedCount int       `json:"masked_count"`
	PNGBytes    []byte    `json:"-"`
	CapturedAt  time.Time `json:"captured_at"`
}

func (s *Service) Screenshot(ctx context.Context, sessionID string) (ScreenshotResult, error) {
	start := time.Now()
	sess, err := s.requireRunnableSession(ctx, sessionID, "")
	if err != nil {
		return ScreenshotResult{}, err
	}
	capture, artifactID, err := s.captureAndStore(ctx, sess)
	if err != nil {
		s.recordStepWithLocator(ctx, sess, "desktop.screenshot", "screenshot", "", "", "{}", CommitClassRead, "", "", "", "", "", "", OutcomeFailed, faultCode(err), time.Since(start))
		return ScreenshotResult{}, err
	}
	s.recordStepWithLocator(ctx, sess, "desktop.screenshot", "screenshot", "", "masked_screenshot", "{}", CommitClassRead, "", "", artifactID, "", capture.Perceptual, "", OutcomeSucceeded, "", time.Since(start))
	return ScreenshotResult{
		ArtifactID:  artifactID,
		Width:       capture.Width,
		Height:      capture.Height,
		Perceptual:  capture.Perceptual,
		MaskedCount: capture.MaskedCount,
		PNGBytes:    capture.PNGBytes,
		CapturedAt:  capture.CapturedAt,
	}, nil
}

func (s *Service) captureAndStore(ctx context.Context, sess *activeSession) (*MaskedCapture, string, error) {
	capture, err := sess.backend.CaptureMasked(ctx, sess.rec.ID)
	if err != nil {
		return nil, "", err
	}
	if len(capture.PNGBytes) > int(s.cfg.Perception.MaxScreenshotBytes) {
		return nil, "", Errorf(ErrorCodeResourceExhausted, "screenshot exceeds max_screenshot_bytes")
	}
	artifactID := ""
	if s.artifacts != nil && len(capture.PNGBytes) > 0 {
		ref, putErr := s.artifacts.Put(ctx, bytes.NewReader(capture.PNGBytes), &storage.ArtifactMetadata{
			ID:        "dart_" + rand.Text(),
			SessionID: sess.rec.ConversationSessionID,
			Filename:  "desktop-masked.png",
			MediaType: "image/png",
		})
		if putErr != nil {
			return nil, "", Wrapf(ErrorCodeStorageFailed, putErr, "store masked screenshot artifact")
		}
		artifactID = ref.ID
	}
	if len(capture.PNGBytes) > 0 {
		if s.taintRecorder == nil {
			return nil, "", Errorf(ErrorCodeCapabilityUnavailable, "vision taint recorder is unavailable")
		}
		if strings.TrimSpace(sess.rec.ConversationSessionID) == "" {
			return nil, "", Errorf(ErrorCodeInvalidArgument, "conversation_session_id is required to record vision taint")
		}
		s.mu.Lock()
		needTaint := !sess.visionTainted
		s.mu.Unlock()
		if needTaint {
			if taintErr := s.taintRecorder.RecordSessionTaint(ctx, sess.rec.ConversationSessionID, turn.TaintMark{
				Source:    turn.TaintSourceLiveVision,
				Detail:    "desktop_screenshot",
				Principal: sess.rec.OwnerID,
			}); taintErr != nil {
				return nil, "", Wrapf(ErrorCodeStorageFailed, taintErr, "persist desktop vision session taint")
			}
			s.mu.Lock()
			sess.visionTainted = true
			s.mu.Unlock()
		}
	}
	return capture, artifactID, nil
}

func (s *Service) Navigate(ctx context.Context, req *ActionRequest) error {
	start := time.Now()
	if req == nil {
		return Errorf(ErrorCodeInvalidArgument, "navigate request must not be nil")
	}
	sess, err := s.requireMutatingSession(ctx, req.SessionID, req.TargetAppID)
	if err != nil {
		return err
	}

	snap, err := sess.backend.Inspect(ctx, req.SessionID)
	if err != nil {
		return err
	}
	snap = SanitizeAndBoundSnapshot(snap, s.cfg.Perception.MaxA11yNodes, s.cfg.Perception.MaxA11yDepth, int(s.cfg.Perception.MaxA11yBytes))

	if err := s.checkUnexpectedDialogAndAllowlist(ctx, sess, snap); err != nil {
		s.recordStepWithLocator(ctx, sess, "desktop.navigate", req.ActionKind, snap.FocusedAppID, req.NodeRefID, "{}", CommitClassNavigate, req.EffectIntentID, "", "", "", "", "", OutcomePaused, faultCode(err), time.Since(start))
		return err
	}

	classification := s.classifier.Classify(req, snap)
	if classification.IsCommitStep {
		err := Errorf(ErrorCodeCommitStepRequired, "%s (%s)", classification.Summary, classification.ReasonCode)
		s.recordStepWithLocator(ctx, sess, "desktop.navigate", req.ActionKind, snap.FocusedAppID, req.NodeRefID, "{}", CommitClassNavigate, req.EffectIntentID, "", "", "", "", "", OutcomeDenied, string(ErrorCodeCommitStepRequired), time.Since(start))
		return err
	}

	return s.executeTrackedAction(ctx, sess, "desktop.navigate", CommitClassNavigate, "", req, snap, start)
}

func (s *Service) Type(ctx context.Context, req *ActionRequest) error {
	start := time.Now()
	if req == nil {
		return Errorf(ErrorCodeInvalidArgument, "type request must not be nil")
	}
	var screen secret.Screen
	if s.secretSource != nil {
		snap, err := s.secretSource.Snapshot(ctx)
		if err != nil {
			return Wrapf(ErrorCodeBackendFailed, err, "load secret screen")
		}
		screen = snap
	}
	if _, matched := secret.MatchSensitive(req.Text, screen); matched {
		return Errorf(ErrorCodeSecretInPlaintext, "plaintext secret detected; use desktop.type_secret with a vault:// reference")
	}

	sess, err := s.requireMutatingSession(ctx, req.SessionID, req.TargetAppID)
	if err != nil {
		return err
	}
	snap, err := sess.backend.Inspect(ctx, req.SessionID)
	if err != nil {
		return err
	}
	if err := s.checkUnexpectedDialogAndAllowlist(ctx, sess, snap); err != nil {
		return err
	}
	if matchesSensitiveApp(snap.FocusedAppID) || matchesSensitiveApp(snap.FocusedWindow) || matchesSensitiveApp(req.TargetAppID) {
		return Errorf(ErrorCodeCommitStepRequired, "typing into terminal, system settings, keychain, or elevation dialog requires desktop.commit")
	}
	if strings.TrimSpace(req.NodeRefID) == "" {
		return Errorf(ErrorCodeCommitStepRequired, "desktop.type requires a verified non-password accessibility node_ref_id")
	}
	node, ok := findA11yNode(snap.Nodes, req.NodeRefID)
	if !ok {
		return Errorf(ErrorCodeCommitStepRequired, "target node_ref_id could not be verified in accessibility snapshot")
	}
	if node.PasswordField {
		return Errorf(ErrorCodeSecretInPlaintext, "cannot use desktop.type on a password field; use desktop.type-secret")
	}
	if !node.Editable {
		return Errorf(ErrorCodeCommitStepRequired, "target accessibility node is not editable")
	}
	if matchesSensitiveApp(node.AppID) || matchesSensitiveApp(node.WindowTitle) {
		return Errorf(ErrorCodeCommitStepRequired, "typing into a sensitive application requires desktop.commit")
	}
	if snap.FocusedRefID != "" {
		if focused, ok := findA11yNode(snap.Nodes, snap.FocusedRefID); ok && focused.PasswordField {
			return Errorf(ErrorCodeSecretInPlaintext, "focused element is a password field; use desktop.type-secret")
		}
	}
	req.ActionKind = "type"
	return s.executeTrackedAction(ctx, sess, "desktop.type", CommitClassType, "", req, snap, start)
}

type TypeSecretInput struct {
	SessionID       string
	EffectIntentID  string
	ApprovalTokenID string
	NodeRefID       string
	TargetAppID     string
	SecretRef       string
	FreshApproved   bool
}

func (s *Service) TypeSecret(ctx context.Context, in *TypeSecretInput) error {
	start := time.Now()
	if in == nil {
		return Errorf(ErrorCodeInvalidArgument, "type_secret input must not be nil")
	}
	if !in.FreshApproved {
		return Errorf(ErrorCodePolicyDenied, "desktop.type_secret requires fresh owner approval")
	}
	parsed, err := secret.ParseRef(in.SecretRef)
	if err != nil {
		return Wrapf(ErrorCodeInvalidArgument, err, "invalid secret_ref")
	}
	vaultName, ok := parsed.VaultName()
	if !ok || vaultName == "" {
		return Errorf(ErrorCodeInvalidArgument, "desktop.type_secret only accepts vault:// secret references")
	}
	if s.vaultResolver == nil {
		return Errorf(ErrorCodeCapabilityUnavailable, "vault secret resolver is unavailable")
	}

	sess, err := s.requireMutatingSession(ctx, in.SessionID, in.TargetAppID)
	if err != nil {
		return err
	}
	snap, err := sess.backend.Inspect(ctx, in.SessionID)
	if err != nil {
		return err
	}
	if err := s.checkUnexpectedDialogAndAllowlist(ctx, sess, snap); err != nil {
		return err
	}
	node, found := findA11yNode(snap.Nodes, in.NodeRefID)
	if !found || !node.PasswordField {
		return Errorf(ErrorCodePolicyDenied, "target element is not a verified password field")
	}
	preCap, preArtID, capErr := s.captureAndStore(ctx, sess)
	if capErr != nil {
		return capErr
	}

	plaintext, err := s.vaultResolver.LookupVaultSecret(ctx, vaultName)
	if err != nil {
		return Wrapf(ErrorCodePolicyDenied, err, "resolve vault secret")
	}
	defer ZeroBytes(plaintext)

	injectReq := &SecretInjectRequest{
		SessionID:      in.SessionID,
		EffectIntentID: in.EffectIntentID,
		NodeRefID:      in.NodeRefID,
		TargetAppID:    in.TargetAppID,
		VaultKeyName:   vaultName,
	}

	if sess.rec.TargetKind == TargetNode {
		intentID := in.EffectIntentID
		if intentID == "" {
			intentID = "intent_" + rand.Text()
		}
		sealed, sealErr := SealSecretForNode(sess.devicePubKey, intentID, sess.rec.DeviceID, plaintext)
		if sealErr != nil {
			return sealErr
		}
		injectReq.EffectIntentID = intentID
		injectReq.SealedPayload = sealed
	} else {
		buf := make([]byte, len(plaintext))
		copy(buf, plaintext)
		injectReq.PlaintextBytes = buf
		defer ZeroBytes(buf)
	}

	secretLoc := BuildStepLocator("type_secret", &ActionRequest{
		NodeRefID: in.NodeRefID,
	}, snap, false, "vault://"+vaultName)
	secretLocator := marshalStepLocator(&secretLoc)
	if err := sess.backend.InjectSecret(ctx, injectReq); err != nil {
		s.recordStepWithLocator(ctx, sess, OpTypeSecret, "type_secret", in.TargetAppID, "vault://"+vaultName, secretLocator, CommitClassSecretInject, in.EffectIntentID, in.ApprovalTokenID, preArtID, "", hashOf(preCap), "", OutcomeFailed, faultCode(err), time.Since(start))
		return err
	}

	postCap, postArtID, _ := s.captureAndStore(ctx, sess)
	s.recordStepWithLocator(ctx, sess, OpTypeSecret, "type_secret", in.TargetAppID, "vault://"+vaultName, secretLocator, CommitClassSecretInject, in.EffectIntentID, in.ApprovalTokenID, preArtID, postArtID, hashOf(preCap), hashOf(postCap), OutcomeSucceeded, "", time.Since(start))
	return nil
}

type CommitActionInput struct {
	Action          ActionRequest
	ApprovalTokenID string
	FreshApproved   bool
}

func (s *Service) Commit(ctx context.Context, in *CommitActionInput) error {
	start := time.Now()
	if in == nil {
		return Errorf(ErrorCodeInvalidArgument, "commit input must not be nil")
	}
	if !in.FreshApproved {
		return Errorf(ErrorCodePolicyDenied, "desktop.commit requires fresh owner approval")
	}
	sess, err := s.requireMutatingSession(ctx, in.Action.SessionID, in.Action.TargetAppID)
	if err != nil {
		return err
	}
	snap, err := sess.backend.Inspect(ctx, in.Action.SessionID)
	if err != nil {
		return err
	}
	if err := s.checkFocusedAppPolicy(sess, snap); err != nil {
		return err
	}
	return s.executeTrackedAction(ctx, sess, "desktop.commit", CommitClassCommit, in.ApprovalTokenID, &in.Action, snap, start)
}

func (s *Service) BuildCommitPreview(ctx context.Context, req *ActionRequest) ([]byte, error) {
	if req == nil {
		return nil, Errorf(ErrorCodeInvalidArgument, "preview request must not be nil")
	}
	sess, err := s.getActiveSession(req.SessionID)
	if err != nil {
		return nil, err
	}
	capture, err := sess.backend.CaptureMasked(ctx, req.SessionID)
	if err != nil {
		return nil, err
	}
	target := image.Rect(req.X-16, req.Y-16, req.X+16, req.Y+16)
	if req.NodeRefID != "" {
		if snap, snapErr := sess.backend.Inspect(ctx, req.SessionID); snapErr == nil {
			if node, ok := findA11yNode(snap.Nodes, req.NodeRefID); ok && !node.Bounds.Empty() {
				target = node.Bounds
			}
		}
	}
	return RenderCrosshairPNG(capture.PNGBytes, target)
}

func (s *Service) BuildCommitPreviewArtifact(ctx context.Context, req *ActionRequest) (artifactID, digest string, target image.Rectangle, err error) {
	if req == nil {
		return "", "", image.Rectangle{}, Errorf(ErrorCodeInvalidArgument, "preview request must not be nil")
	}
	sess, err := s.getActiveSession(req.SessionID)
	if err != nil {
		return "", "", image.Rectangle{}, err
	}
	pngBytes, err := s.BuildCommitPreview(ctx, req)
	if err != nil {
		return "", "", image.Rectangle{}, err
	}
	sum := sha256.Sum256(pngBytes)
	digest = hex.EncodeToString(sum[:])

	target = image.Rect(req.X-16, req.Y-16, req.X+16, req.Y+16)
	if req.NodeRefID != "" {
		if snap, snapErr := sess.backend.Inspect(ctx, req.SessionID); snapErr == nil {
			if node, ok := findA11yNode(snap.Nodes, req.NodeRefID); ok && !node.Bounds.Empty() {
				target = node.Bounds
			}
		}
	}
	if s.artifacts != nil && len(pngBytes) > 0 {
		ref, putErr := s.artifacts.Put(ctx, bytes.NewReader(pngBytes), &storage.ArtifactMetadata{
			ID:        "dprev_" + rand.Text(),
			SessionID: sess.rec.ConversationSessionID,
			Filename:  "desktop-commit-preview.png",
			MediaType: "image/png",
		})
		if putErr == nil {
			artifactID = ref.ID
		}
	}
	return artifactID, digest, target, nil
}

func (s *Service) checkFocusedAppPolicy(sess *activeSession, snap *AccessibilitySnapshot) error {
	if sess == nil || snap == nil {
		return nil
	}
	if sess.rec.TargetKind == TargetNode && snap.FocusedAppID != "" && !MatchesAppList(snap.FocusedAppID, sess.allowedApps) {
		return Errorf(ErrorCodeAppNotAllowed, "focused application is not in device allowlist")
	}
	if MatchesAppList(snap.FocusedAppID, sess.sensitiveApps) ||
		(sess.builtinDenylistEnabled && IsBuiltinSensitiveApp(snap.FocusedAppID, snap.FocusedWindow)) {
		return Errorf(ErrorCodeAppNotAllowed, "focused application is protected by privacy shield")
	}
	return nil
}

func (s *Service) checkUnexpectedDialogAndAllowlist(ctx context.Context, sess *activeSession, snap *AccessibilitySnapshot) error {
	if snap == nil {
		return nil
	}
	if err := s.checkFocusedAppPolicy(sess, snap); err != nil {
		_, _ = s.transitionPause(ctx, "", sess.rec.ID, StatePausedUnexpectedDialog, "unallowed_app_focused")
		return err
	}
	if snap.UnexpectedModal {
		_, _ = s.transitionPause(ctx, "", sess.rec.ID, StatePausedUnexpectedDialog, "unexpected_modal")
		return Errorf(ErrorCodeUnexpectedDialog, "unexpected modal or system dialog detected; paused for owner review")
	}
	return nil
}

func (s *Service) executeTrackedAction(ctx context.Context, sess *activeSession, opID string, commitClass CommitClass, approvalTokenID string, req *ActionRequest, snap *AccessibilitySnapshot, start time.Time) error {
	preCap, preArtID, capErr := s.captureAndStore(ctx, sess)
	if capErr != nil {
		return capErr
	}
	preHash := hashOf(preCap)

	stepLoc := BuildStepLocator(req.ActionKind, req, snap, false, "")
	stepLocator := marshalStepLocator(&stepLoc)

	if err := sess.backend.PerformAction(ctx, req); err != nil {
		s.recordStepWithLocator(ctx, sess, opID, req.ActionKind, focusedApp(snap, req), redactedTargetSummary(req), stepLocator, commitClass, req.EffectIntentID, approvalTokenID, preArtID, "", preHash, "", OutcomeFailed, faultCode(err), time.Since(start))
		return err
	}

	postCap, postArtID, _ := s.captureAndStore(ctx, sess)
	postHash := hashOf(postCap)

	actionSig := req.ActionKind + ":" + req.NodeRefID + ":" + req.KeyCombo
	if tripped, reason := s.doomDetector.RecordAndCheck(sess.rec.ID, actionSig, preHash, postHash); tripped {
		_, _ = s.transitionPause(ctx, "", sess.rec.ID, StatePausedDoomLoop, reason)
		s.telemetry.recordDoomLoop(ctx)
		s.recordStepWithLocator(ctx, sess, opID, req.ActionKind, focusedApp(snap, req), redactedTargetSummary(req), stepLocator, commitClass, req.EffectIntentID, approvalTokenID, preArtID, postArtID, preHash, postHash, OutcomePaused, string(ErrorCodeDoomLoopDetected), time.Since(start))
		return Errorf(ErrorCodeDoomLoopDetected, "%s", reason)
	}

	s.recordStepWithLocator(ctx, sess, opID, req.ActionKind, focusedApp(snap, req), redactedTargetSummary(req), stepLocator, commitClass, req.EffectIntentID, approvalTokenID, preArtID, postArtID, preHash, postHash, OutcomeSucceeded, "", time.Since(start))
	return nil
}

func (s *Service) recordStepWithLocator(ctx context.Context, sess *activeSession, opID, actionKind, appID, summary, stepLocatorJSON string, commitClass CommitClass, intentID, approvalTokenID, preArtID, postArtID, preHash, postHash string, outcome ActionOutcome, errCode string, dur time.Duration) {
	s.mu.Lock()
	sess.rec.StepCount++
	stepSeq := sess.rec.StepCount
	now := s.now().UTC()
	sess.rec.UpdatedAt = now
	state := sess.rec.State
	abortReason := sess.rec.AbortReason
	target := sess.rec.TargetKind
	s.mu.Unlock()

	_ = s.store.UpdateSessionState(ctx, sess.rec.ID, state, stepSeq, abortReason, time.Time{}, now)
	_ = s.store.AppendAudit(ctx, &ActionAuditEntry{
		ID:                       "daud_" + rand.Text(),
		SessionID:                sess.rec.ID,
		StepSeq:                  stepSeq,
		EffectIntentID:           intentID,
		OperationID:              opID,
		ActionKind:               actionKind,
		TargetAppID:              appID,
		TargetSummaryRedacted:    summary,
		StepLocatorJSON:          stepLocatorJSON,
		CommitClass:              commitClass,
		ApprovalTokenID:          approvalTokenID,
		PreScreenshotArtifactID:  preArtID,
		PostScreenshotArtifactID: postArtID,
		PreScreenHash:            preHash,
		PostScreenHash:           postHash,
		Outcome:                  outcome,
		ErrorCode:                errCode,
		DurationMs:               dur.Milliseconds(),
		CreatedAt:                now,
	})
	s.telemetry.recordAction(ctx, opID, target, commitClass, outcome, dur)
}

func (s *Service) SetNodePolicy(ctx context.Context, policy *NodePolicy) (NodePolicy, error) {
	if policy == nil {
		return NodePolicy{}, Errorf(ErrorCodeInvalidArgument, "policy must not be nil")
	}
	apps, err := NormalizeAllowedApps(policy.AllowedApps)
	if err != nil {
		return NodePolicy{}, err
	}
	sensitiveApps, err := NormalizeSensitiveApps(policy.SensitiveApps)
	if err != nil {
		return NodePolicy{}, err
	}
	cp := *policy
	cp.AllowedApps = apps
	cp.SensitiveApps = sensitiveApps
	builtinEnabled := policy.EffectiveBuiltinDenylistEnabled()
	cp.BuiltinDenylistEnabled = &builtinEnabled
	cp.UpdatedAt = s.now().UTC()
	if cp.OwnerEnabled && cp.ApprovedAt.IsZero() {
		cp.ApprovedAt = cp.UpdatedAt
	}
	if err := s.store.UpsertNodePolicy(ctx, &cp); err != nil {
		return NodePolicy{}, err
	}
	return cp, nil
}

type PendingPolicyResponse struct {
	ApprovalID             string   `json:"approval_id"`
	TokenID                string   `json:"token_id"`
	DeviceID               string   `json:"device_id"`
	State                  string   `json:"state"`
	AllowedApps            []string `json:"allowed_apps"`
	SensitiveApps          []string `json:"sensitive_apps"`
	BuiltinDenylistEnabled bool     `json:"builtin_denylist_enabled"`
	OwnerEnabled           bool     `json:"owner_enabled"`
}

func (s *Service) RequestNodePolicyUpdate(ctx context.Context, policy *NodePolicy) (PendingPolicyResponse, error) {
	if policy == nil {
		return PendingPolicyResponse{}, Errorf(ErrorCodeInvalidArgument, "policy must not be nil")
	}
	if strings.TrimSpace(policy.DeviceID) == "" || strings.TrimSpace(policy.OwnerID) == "" {
		return PendingPolicyResponse{}, Errorf(ErrorCodeInvalidArgument, "device_id and owner_id are required")
	}
	apps, err := NormalizeAllowedApps(policy.AllowedApps)
	if err != nil {
		return PendingPolicyResponse{}, err
	}
	sensitiveApps, err := NormalizeSensitiveApps(policy.SensitiveApps)
	if err != nil {
		return PendingPolicyResponse{}, err
	}
	var inspectedManifest string
	if s.nodeInspector != nil {
		status, inspectErr := s.nodeInspector.InspectDesktopNode(ctx, policy.DeviceID)
		if inspectErr != nil {
			return PendingPolicyResponse{}, Wrapf(ErrorCodePolicyDenied, inspectErr, "verify target desktop device ownership")
		}
		if !status.Active || status.OwnerID != policy.OwnerID {
			return PendingPolicyResponse{}, Errorf(ErrorCodePolicyDenied, "target device is not owned by caller")
		}
		inspectedManifest = strings.TrimSpace(status.ManifestSHA256)
	}
	if s.approvalCards == nil {
		return PendingPolicyResponse{}, Errorf(ErrorCodeCapabilityUnavailable, "approval card store is unavailable for desktop policy grant")
	}

	reqID := "dpol_" + rand.Text()
	approvalID := DesktopPolicyApprovalPrefix + reqID
	tokenID := "aprdpol_" + rand.Text()
	now := s.now().UTC()
	expiresAt := now.Add(defaultPolicyApprovalTTL)

	cp := *policy
	cp.AllowedApps = apps
	cp.SensitiveApps = sensitiveApps
	builtinEnabled := policy.EffectiveBuiltinDenylistEnabled()
	cp.BuiltinDenylistEnabled = &builtinEnabled
	cp.OwnerEnabled = true
	cp.ApprovalTokenID = tokenID
	if strings.TrimSpace(cp.ManifestSHA256) == "" && inspectedManifest != "" {
		cp.ManifestSHA256 = inspectedManifest
	}
	if strings.TrimSpace(cp.PanicHotkey) == "" {
		cp.PanicHotkey = s.cfg.LiveNode.PanicHotkey
	}

	rawArgs, err := json.Marshal(struct {
		DeviceID               string   `json:"device_id"`
		AllowedApps            []string `json:"allowed_apps"`
		SensitiveApps          []string `json:"sensitive_apps"`
		BuiltinDenylistEnabled bool     `json:"builtin_denylist_enabled"`
		ManifestSHA256         string   `json:"manifest_sha256"`
		PanicHotkey            string   `json:"panic_hotkey"`
	}{
		DeviceID:               cp.DeviceID,
		AllowedApps:            cp.AllowedApps,
		SensitiveApps:          cp.SensitiveApps,
		BuiltinDenylistEnabled: builtinEnabled,
		ManifestSHA256:         cp.ManifestSHA256,
		PanicHotkey:            cp.PanicHotkey,
	})
	if err != nil {
		return PendingPolicyResponse{}, Wrapf(ErrorCodeInvalidArgument, err, "encode policy approval payload")
	}
	sum := sha256.Sum256(rawArgs)
	argsText := string(rawArgs)

	cardText := fmt.Sprintf("Enable live desktop control on device %s for apps: %s", cp.DeviceID, strings.Join(cp.AllowedApps, ", "))
	if len(cp.SensitiveApps) > 0 {
		cardText += fmt.Sprintf(" (always masked: %s)", strings.Join(cp.SensitiveApps, ", "))
	}
	if !builtinEnabled {
		cardText += " [WARNING: built-in password manager & incognito shield disabled]"
	}

	card := &durable.ApprovalCard{
		TokenID:           tokenID,
		ApprovalID:        approvalID,
		Kind:              durable.ApprovalKindDeviceGrant,
		RiskClass:         durable.ApprovalRiskTrustGrant,
		FreshApproval:     true,
		SignalName:        approvalID,
		SessionID:         "system/desktop_policy/" + reqID,
		TurnID:            reqID,
		ToolName:          DesktopPolicyApprovalPrefix + cp.DeviceID,
		ToolVersion:       "v1",
		ArgumentsDigest:   hex.EncodeToString(sum[:]),
		Requester:         cp.OwnerID,
		RequesterClass:    string(principal.ClassOwner),
		PersonaID:         "main",
		Channel:           durable.ApprovalChannelApp,
		CardText:          cardText,
		FullArgumentsText: &argsText,
		State:             durable.ApprovalCardStatePending,
		CreatedAt:         now,
		ExpiresAt:         expiresAt,
	}
	if err := s.approvalCards.CreateCard(ctx, card); err != nil {
		return PendingPolicyResponse{}, Wrapf(ErrorCodeStorageFailed, err, "create desktop policy approval card")
	}

	s.mu.Lock()
	for k := range s.pendingPolicies {
		if now.After(s.pendingPolicies[k].expiresAt) {
			delete(s.pendingPolicies, k)
		}
	}
	if len(s.pendingPolicies) >= maxPendingPolicyRequests {
		s.mu.Unlock()
		return PendingPolicyResponse{}, Errorf(ErrorCodeResourceExhausted, "too many pending desktop policy requests")
	}
	s.pendingPolicies[approvalID] = pendingPolicyGrant{policy: cp, expiresAt: expiresAt}
	s.mu.Unlock()
	if s.onApprovalOpened != nil {
		s.onApprovalOpened(ctx, card)
	}

	return PendingPolicyResponse{
		ApprovalID:             approvalID,
		TokenID:                tokenID,
		DeviceID:               cp.DeviceID,
		State:                  "pending_approval",
		AllowedApps:            cp.AllowedApps,
		SensitiveApps:          cp.SensitiveApps,
		BuiltinDenylistEnabled: builtinEnabled,
		OwnerEnabled:           false,
	}, nil
}

func (s *Service) OnResolved(ctx context.Context, card *durable.ApprovalCard, decision string) error {
	if s == nil {
		return Errorf(ErrorCodeInvalidArgument, "desktop service must not be nil")
	}
	if card == nil || card.EffectiveKind() != durable.ApprovalKindDeviceGrant {
		return nil
	}
	if strings.HasPrefix(card.ApprovalID, DesktopModeApprovalPrefix) || strings.HasPrefix(card.ToolName, DesktopModeApprovalPrefix) {
		s.mu.Lock()
		esc, ok := s.pendingEscalations[card.ApprovalID]
		delete(s.pendingEscalations, card.ApprovalID)
		s.mu.Unlock()
		if !ok || strings.ToLower(strings.TrimSpace(decision)) != "approved" {
			return nil
		}
		if s.now().UTC().After(esc.expiresAt) {
			return Errorf(ErrorCodeTimeout, "desktop mode escalation approval expired")
		}
		_, err := s.TransitionSessionMode(ctx, &TransitionModeInput{
			OwnerID:       esc.ownerID,
			SessionID:     esc.sessionID,
			RequestedMode: esc.mode,
			FreshApproved: true,
		})
		return err
	}
	if !strings.HasPrefix(card.ApprovalID, DesktopPolicyApprovalPrefix) && !strings.HasPrefix(card.ToolName, DesktopPolicyApprovalPrefix) {
		return nil
	}
	s.mu.Lock()
	pending, ok := s.pendingPolicies[card.ApprovalID]
	delete(s.pendingPolicies, card.ApprovalID)
	s.mu.Unlock()
	if !ok {
		return nil
	}
	if strings.ToLower(strings.TrimSpace(decision)) != "approved" {
		return nil
	}
	if s.now().UTC().After(pending.expiresAt) {
		return Errorf(ErrorCodeTimeout, "desktop policy approval request expired")
	}
	pol := pending.policy
	pol.OwnerEnabled = true
	pol.ApprovedAt = s.now().UTC()
	if card.ResolvedBy != "" {
		pol.ApprovedBy = card.ResolvedBy
	}
	pol.ApprovalTokenID = card.TokenID
	_, err := s.SetNodePolicy(ctx, &pol)
	return err
}

func (s *Service) OnTerminal(_ context.Context, card *durable.ApprovalCard, _ string) error {
	if s == nil {
		return Errorf(ErrorCodeInvalidArgument, "desktop service must not be nil")
	}
	if card == nil {
		return nil
	}
	s.mu.Lock()
	delete(s.pendingPolicies, card.ApprovalID)
	delete(s.pendingEscalations, card.ApprovalID)
	s.mu.Unlock()
	return nil
}

func (s *Service) RevokeNodePolicy(ctx context.Context, deviceID string) error {
	return s.revokeNodePolicyChecked(ctx, "", deviceID)
}

func (s *Service) RevokeNodePolicyForOwner(ctx context.Context, ownerID, deviceID string) error {
	if strings.TrimSpace(ownerID) == "" {
		return Errorf(ErrorCodePolicyDenied, "owner identity is required")
	}
	return s.revokeNodePolicyChecked(ctx, ownerID, deviceID)
}

func (s *Service) revokeNodePolicyChecked(ctx context.Context, ownerID, deviceID string) error {
	if ownerID != "" {
		pol, found, err := s.store.GetNodePolicy(ctx, deviceID)
		if err != nil {
			return err
		}
		if found && pol.OwnerID != ownerID {
			return Errorf(ErrorCodePolicyDenied, "desktop device policy does not belong to caller")
		}
		if !found && s.nodeInspector != nil {
			status, inspectErr := s.nodeInspector.InspectDesktopNode(ctx, deviceID)
			if inspectErr == nil && status.OwnerID != "" && status.OwnerID != ownerID {
				return Errorf(ErrorCodePolicyDenied, "desktop device does not belong to caller")
			}
		}
	}
	now := s.now().UTC()
	if err := s.store.RevokeNodePolicy(ctx, deviceID, now); err != nil {
		return err
	}
	s.mu.Lock()
	var toAbort []string
	for id, sess := range s.sessions {
		if sess.rec.TargetKind == TargetNode && sess.rec.DeviceID == deviceID {
			toAbort = append(toAbort, id)
		}
	}
	s.mu.Unlock()
	for _, id := range toAbort {
		_, _ = s.AbortSession(ctx, id, "policy_revoke", "node_policy_revoked")
	}
	return nil
}

func (s *Service) ListAudit(ctx context.Context, sessionID string, limit int) ([]ActionAuditEntry, error) {
	return s.store.ListAudit(ctx, sessionID, limit)
}

func (s *Service) ListAuditForOwner(ctx context.Context, ownerID, sessionID string, limit int) ([]ActionAuditEntry, error) {
	if err := s.VerifySessionOwner(ctx, ownerID, sessionID); err != nil {
		return nil, err
	}
	return s.store.ListAudit(ctx, sessionID, limit)
}

func (s *Service) PruneExpiredAuditArtifacts(ctx context.Context) (int, error) {
	if s == nil {
		return 0, Errorf(ErrorCodeInvalidArgument, "desktop service must not be nil")
	}
	if s.artifacts == nil {
		return 0, nil
	}
	retention := time.Duration(s.cfg.Safety.AuditArtifactRetention)
	if retention <= 0 {
		return 0, nil
	}
	cutoff := s.now().UTC().Add(-retention)
	ids, err := s.store.ListExpiredAuditArtifacts(ctx, cutoff, retentionSweepBatchLimit)
	if err != nil {
		return 0, err
	}
	unlinked := 0
	for _, id := range ids {
		if err := s.artifacts.Unlink(ctx, id); err == nil {
			unlinked++
		}
	}
	return unlinked, nil
}

func (s *Service) GetSession(ctx context.Context, sessionID string) (SessionRecord, bool, error) {
	return s.store.GetSession(ctx, sessionID)
}

func (s *Service) CloseAll(ctx context.Context) {
	s.mu.Lock()
	ids := make([]string, 0, len(s.sessions))
	for id := range s.sessions {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		_, _ = s.StopSession(ctx, id)
	}
}

func (s *Service) streamPreviewLoop(ctx context.Context, sess *activeSession) {
	frames, err := sess.backend.SubscribePreview(ctx, sess.rec.ID, s.cfg.Preview.FPS)
	if err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			s.PublishPreviewFrame(ctx, sess.rec.OwnerID, &frame)
		}
	}
}

func (s *Service) PublishPreviewFrame(ctx context.Context, ownerID string, frame *PreviewFrame) {
	if s.hub == nil || frame == nil || ownerID == "" {
		return
	}
	frameBytes := frame.Bytes
	mediaType := frame.MediaType
	width := frame.Width
	height := frame.Height
	if (s.cfg.Preview.MaxWidth > 0 && width > s.cfg.Preview.MaxWidth) ||
		(s.cfg.Preview.MaxHeight > 0 && height > s.cfg.Preview.MaxHeight) ||
		len(frameBytes) > int(s.cfg.Preview.MaxFrameBytes) {
		if img, decErr := png.Decode(bytes.NewReader(frameBytes)); decErr == nil {
			if jpegBytes, w, h, encErr := EncodeMaskedPreviewJPEG(img, nil, s.cfg.Preview.MaxWidth, s.cfg.Preview.MaxHeight, int(s.cfg.Preview.MaxFrameBytes)); encErr == nil {
				frameBytes = jpegBytes
				mediaType = "image/jpeg"
				width = w
				height = h
			}
		}
	}
	if len(frameBytes) > int(s.cfg.Preview.MaxFrameBytes) {
		s.telemetry.recordPreviewFrame(ctx, "dropped_oversize")
		return
	}
	payload, err := json.Marshal(struct {
		SessionID  string       `json:"session_id"`
		Seq        uint64       `json:"seq"`
		MediaType  string       `json:"media_type"`
		DataB64    string       `json:"data_b64"`
		Width      int          `json:"width"`
		Height     int          `json:"height"`
		Crosshair  *image.Point `json:"crosshair,omitempty"`
		StepLabel  string       `json:"step_label,omitempty"`
		CapturedAt string       `json:"captured_at"`
	}{
		SessionID:  frame.SessionID,
		Seq:        frame.Seq,
		MediaType:  mediaType,
		DataB64:    base64.StdEncoding.EncodeToString(frameBytes),
		Width:      width,
		Height:     height,
		Crosshair:  frame.Crosshair,
		StepLabel:  frame.StepLabel,
		CapturedAt: formatUTCNano(frame.CapturedAt),
	})
	if err != nil {
		return
	}
	s.hub.Publish(ownerID, &turn.HubFrame{
		Stream:    turn.HubStreamDesktop,
		Type:      "desktop.preview.frame",
		SessionID: frame.SessionID,
		Payload:   payload,
	})
	s.telemetry.recordPreviewFrame(ctx, "published")
}

func (s *Service) publishSessionState(ownerID, sessionID string, state SessionState, reason string) {
	if s.hub == nil || ownerID == "" {
		return
	}
	payload, err := json.Marshal(struct {
		SessionID string       `json:"session_id"`
		State     SessionState `json:"state"`
		Reason    string       `json:"reason,omitempty"`
	}{
		SessionID: sessionID,
		State:     state,
		Reason:    reason,
	})
	if err != nil {
		return
	}
	s.hub.Publish(ownerID, &turn.HubFrame{
		Stream:    turn.HubStreamDesktop,
		Type:      "desktop.session.state",
		SessionID: sessionID,
		Payload:   payload,
	})
}

func hashOf(capture *MaskedCapture) string {
	if capture == nil {
		return ""
	}
	return capture.Perceptual
}

func focusedApp(snap *AccessibilitySnapshot, req *ActionRequest) string {
	if snap != nil && snap.FocusedAppID != "" {
		return snap.FocusedAppID
	}
	if req != nil {
		return req.TargetAppID
	}
	return ""
}

func redactedTargetSummary(req *ActionRequest) string {
	if req == nil {
		return ""
	}
	if req.NodeRefID != "" {
		return req.ActionKind + " " + req.NodeRefID
	}
	return req.ActionKind
}

func faultCode(err error) string {
	if err == nil {
		return ""
	}
	code, _ := fault.CodeString(err)
	return code
}
