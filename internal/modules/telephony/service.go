package telephony

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/multimodal"
	platformtelephony "github.com/anggasct/aura/internal/platform/telephony"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

const (
	callTokenTTL            = 60 * time.Second
	telephonyPriceModelID   = "telephony:pstn"
	defaultOwnerCallerLabel = "Aura"
)

type ServiceDeps struct {
	Store               *SQLiteStore
	Config              Config
	Provider            platformtelephony.TelephonyProviderPort
	RealtimePort        multimodal.RealtimeMultimodalPort
	OwnerTalkOpener     OwnerTalkOpener
	PushDispatcher      PushDispatcher
	FallbackNotifier    FallbackNotifier
	QuietHours          QuietHoursChecker
	ConstitutionGate    ConstitutionGate
	TaintRecorder       SessionTaintRecorder
	AuditLogger         AuditLogger
	Synthesizer         SpeechSynthesizer
	RecordingSink       RecordingSink
	EffectExecutor      EffectExecutor
	UsageLedger         *usage.Ledger
	MicrosPerSecond     int64
	RingTimeoutOverride time.Duration
	Now                 func() time.Time
	Logger              *slog.Logger
}

type Service struct {
	store               *SQLiteStore
	cfg                 Config
	guard               *platformtelephony.NumberGuard
	provider            platformtelephony.TelephonyProviderPort
	realtimePort        multimodal.RealtimeMultimodalPort
	ownerTalkOpener     OwnerTalkOpener
	pushDispatcher      PushDispatcher
	fallbackNotifier    FallbackNotifier
	quietHours          QuietHoursChecker
	constitutionGate    ConstitutionGate
	taintRecorder       SessionTaintRecorder
	auditLogger         AuditLogger
	synthesizer         SpeechSynthesizer
	recordingSink       RecordingSink
	effectExecutor      EffectExecutor
	usageLedger         *usage.Ledger
	microsPerSecond     int64
	ringTimeoutOverride time.Duration
	now                 func() time.Time
	logger              *slog.Logger

	mu     sync.Mutex
	active map[string]*activeCall
}

func NewService(deps *ServiceDeps) (*Service, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "telephony service requires non-nil deps and store")
	}
	guard, err := platformtelephony.NewNumberGuard(deps.Config.BlockedPrefixes, deps.Config.BlockedNumbers)
	if err != nil {
		return nil, err
	}
	nowFn := deps.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	microsPerSec := deps.MicrosPerSecond
	if microsPerSec <= 0 {
		microsPerSec = DefaultMicrosPerSecond
	}
	return &Service{
		store:               deps.Store,
		cfg:                 deps.Config,
		guard:               guard,
		provider:            deps.Provider,
		realtimePort:        deps.RealtimePort,
		ownerTalkOpener:     deps.OwnerTalkOpener,
		pushDispatcher:      deps.PushDispatcher,
		fallbackNotifier:    deps.FallbackNotifier,
		quietHours:          deps.QuietHours,
		constitutionGate:    deps.ConstitutionGate,
		taintRecorder:       deps.TaintRecorder,
		auditLogger:         deps.AuditLogger,
		synthesizer:         deps.Synthesizer,
		recordingSink:       deps.RecordingSink,
		effectExecutor:      deps.EffectExecutor,
		usageLedger:         deps.UsageLedger,
		microsPerSecond:     microsPerSec,
		ringTimeoutOverride: deps.RingTimeoutOverride,
		now:                 nowFn,
		logger:              defaultLogger(deps.Logger),
		active:              make(map[string]*activeCall),
	}, nil
}

func (s *Service) checkConstitutionHalt(ctx context.Context, ownerID string) error {
	if s.constitutionGate == nil {
		return nil
	}
	halted, err := s.constitutionGate.IsHalted(ctx, ownerID)
	if err != nil {
		return codedError(ErrorCodeConstitutionHalted, "constitution halt check failed", err)
	}
	if halted {
		return errorf(ErrorCodeConstitutionHalted, "telephony blocked by active constitution halt")
	}
	return nil
}

func (s *Service) GetStatus(ctx context.Context, ownerID string) (map[string]any, error) {
	pref, err := s.store.GetPreference(ctx, ownerID, &s.cfg)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	activeCount := len(s.active)
	s.mu.Unlock()
	providerName := ""
	if s.provider != nil {
		providerName = s.provider.Name()
	}
	return map[string]any{
		"enabled":                   s.cfg.Enabled,
		"active_calls":              activeCount,
		"provider_configured":       s.provider != nil,
		"provider_name":             providerName,
		"owner_phone_e164":          pref.OwnerPhoneE164,
		"app_call_ring_timeout_sec": pref.AppCallRingTimeoutSec,
		"pstn_fallback_enabled":     pref.PSTNFallbackEnabled,
		"quiet_hours_bypass_urgent": pref.QuietHoursBypassUrgent,
		"default_provider_id":       pref.DefaultProviderID,
		"caller_id_e164":            pref.CallerIDE164,
		"disclosure_name":           pref.DisclosureName,
		"recording_mode":            string(pref.RecordingMode),
		"recording_consent":         string(pref.RecordingConsent),
		"max_call_duration_sec":     pref.MaxCallDurationSec,
		"max_call_usd_micros":       pref.MaxCallUSDMicros,
		"monthly_budget_usd_micros": pref.MonthlyBudgetUSDMicros,
	}, nil
}

type ConfigureRequest struct {
	OwnerID                string
	OwnerPhoneE164         *string
	AppCallRingTimeoutSec  *int
	PSTNFallbackEnabled    *bool
	QuietHoursBypassUrgent *bool
	DefaultProviderID      *string
	CallerIDE164           *string
	DisclosureName         *string
	RecordingMode          *RecordingMode
	RecordingConsent       *RecordingConsent
	MaxCallDurationSec     *int
	MaxCallUSDMicros       *int64
	MonthlyBudgetUSDMicros *int64
}

func (s *Service) Configure(ctx context.Context, req *ConfigureRequest) (Preference, error) {
	if req == nil || strings.TrimSpace(req.OwnerID) == "" {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "configure request requires owner_id")
	}
	pref, err := s.store.GetPreference(ctx, req.OwnerID, &s.cfg)
	if err != nil {
		return Preference{}, err
	}
	if req.OwnerPhoneE164 != nil {
		trimmed := strings.TrimSpace(*req.OwnerPhoneE164)
		if trimmed == "" {
			pref.OwnerPhoneE164 = ""
		} else {
			norm, nerr := s.guard.CheckAndNormalize(trimmed)
			if nerr != nil {
				return Preference{}, mapPlatformNumberErr(nerr)
			}
			pref.OwnerPhoneE164 = norm
		}
	}
	if req.CallerIDE164 != nil {
		trimmed := strings.TrimSpace(*req.CallerIDE164)
		if trimmed == "" {
			pref.CallerIDE164 = ""
		} else {
			norm, nerr := platformtelephony.NormalizeE164(trimmed)
			if nerr != nil {
				return Preference{}, mapPlatformNumberErr(nerr)
			}
			pref.CallerIDE164 = norm
		}
	}
	if req.AppCallRingTimeoutSec != nil {
		if *req.AppCallRingTimeoutSec < 10 || *req.AppCallRingTimeoutSec > 60 {
			return Preference{}, errorf(ErrorCodeInvalidArgument, "app_call_ring_timeout_sec must be between 10 and 60")
		}
		pref.AppCallRingTimeoutSec = *req.AppCallRingTimeoutSec
	}
	if req.PSTNFallbackEnabled != nil {
		pref.PSTNFallbackEnabled = *req.PSTNFallbackEnabled
	}
	if req.QuietHoursBypassUrgent != nil {
		pref.QuietHoursBypassUrgent = *req.QuietHoursBypassUrgent
	}
	if req.DefaultProviderID != nil {
		pref.DefaultProviderID = strings.TrimSpace(*req.DefaultProviderID)
	}
	if req.DisclosureName != nil {
		pref.DisclosureName = strings.TrimSpace(*req.DisclosureName)
	}
	if req.RecordingMode != nil {
		switch *req.RecordingMode {
		case RecordingOff, RecordingAnnounceAndRecord:
			pref.RecordingMode = *req.RecordingMode
		default:
			return Preference{}, errorf(ErrorCodeInvalidArgument, "invalid recording_mode")
		}
	}
	if req.RecordingConsent != nil {
		switch *req.RecordingConsent {
		case ConsentAnnounced, ConsentExplicitVerbal:
			pref.RecordingConsent = *req.RecordingConsent
		default:
			return Preference{}, errorf(ErrorCodeInvalidArgument, "invalid recording_consent")
		}
	}
	if req.MaxCallDurationSec != nil {
		if *req.MaxCallDurationSec < 30 || *req.MaxCallDurationSec > 3600 {
			return Preference{}, errorf(ErrorCodeInvalidArgument, "max_call_duration_sec must be between 30 and 3600")
		}
		pref.MaxCallDurationSec = *req.MaxCallDurationSec
	}
	if req.MaxCallUSDMicros != nil {
		if *req.MaxCallUSDMicros <= 0 {
			return Preference{}, errorf(ErrorCodeInvalidArgument, "max_call_usd_micros must be positive")
		}
		pref.MaxCallUSDMicros = *req.MaxCallUSDMicros
	}
	if req.MonthlyBudgetUSDMicros != nil {
		if *req.MonthlyBudgetUSDMicros <= 0 {
			return Preference{}, errorf(ErrorCodeInvalidArgument, "monthly_budget_usd_micros must be positive")
		}
		pref.MonthlyBudgetUSDMicros = *req.MonthlyBudgetUSDMicros
	}
	if err := s.store.UpsertPreference(ctx, &pref); err != nil {
		return Preference{}, err
	}
	return pref, nil
}

func (s *Service) CallOwner(ctx context.Context, req *OwnerCallRequest) (CallRecord, error) {
	if req == nil || strings.TrimSpace(req.OwnerID) == "" {
		return CallRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	if !s.cfg.Enabled {
		return CallRecord{}, errorf(ErrorCodeDisabled, "telephony is disabled")
	}
	if err := s.checkConstitutionHalt(ctx, req.OwnerID); err != nil {
		return CallRecord{}, err
	}
	pref, err := s.store.GetPreference(ctx, req.OwnerID, &s.cfg)
	if err != nil {
		return CallRecord{}, err
	}
	now := s.now().UTC()
	if s.quietHours != nil && s.quietHours.InQuietHours(now) {
		if !req.Urgent || !pref.QuietHoursBypassUrgent {
			return CallRecord{}, errorf(ErrorCodeQuietHours, "owner call blocked during quiet hours")
		}
	}
	if gap := time.Duration(s.cfg.MinOwnerCallGap); gap > 0 {
		if lastAt, ok, lerr := s.store.LastOwnerCallAt(ctx, req.OwnerID); lerr == nil && ok {
			if now.Sub(lastAt) < gap {
				return CallRecord{}, errorf(ErrorCodeCooldownActive, "owner call cooldown is active")
			}
		}
	}

	callID, err := randomHexID()
	if err != nil {
		return CallRecord{}, err
	}
	callToken, err := randomHexID()
	if err != nil {
		return CallRecord{}, err
	}
	rec := CallRecord{
		ID:             callID,
		OwnerID:        req.OwnerID,
		Direction:      platformtelephony.DirectionToOwner,
		Transport:      TransportAppNative,
		EffectIntentID: req.EffectIntentID,
		State:          StateRinging,
		RecordingMode:  RecordingOff,
		StartedAt:      now.Format(time.RFC3339Nano),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := s.store.CreateCall(ctx, &rec); err != nil {
		return CallRecord{}, err
	}

	ac := &activeCall{
		record:             rec,
		reason:             strings.TrimSpace(req.Reason),
		callToken:          callToken,
		callTokenExpiresAt: now.Add(callTokenTTL),
		answeredCh:         make(chan OwnerAudioSink, 1),
		declinedCh:         make(chan struct{}, 1),
		doneCh:             make(chan struct{}),
	}
	s.mu.Lock()
	s.active[callID] = ac
	s.mu.Unlock()

	if s.pushDispatcher != nil {
		_ = s.pushDispatcher.SendIncomingCall(ctx, req.OwnerID, &IncomingCallPush{
			CallID:      callID,
			CallToken:   callToken,
			CallerLabel: defaultOwnerCallerLabel,
			Reason:      strings.TrimSpace(req.Reason),
			Urgent:      req.Urgent,
			ExpiresAt:   ac.callTokenExpiresAt,
		})
	}

	ringTimeout := time.Duration(pref.AppCallRingTimeoutSec) * time.Second
	if s.ringTimeoutOverride > 0 {
		ringTimeout = s.ringTimeoutOverride
	} else if ringTimeout <= 0 {
		ringTimeout = DefaultAppCallRingTimeout
	}
	timer := time.NewTimer(ringTimeout)
	defer timer.Stop()

	select {
	case sink := <-ac.answeredCh:
		ac.mu.Lock()
		ac.ownerSink = sink
		ac.record.State = StateActive
		ac.record.AnsweredAt = s.now().UTC().Format(time.RFC3339Nano)
		ac.record.CostMicros = 0
		rec = ac.record
		ac.mu.Unlock()
		_ = s.store.UpdateCall(ctx, &rec)
		s.emitStateFrame(ctx, ac)
		if s.ownerTalkOpener != nil {
			if ls, oerr := s.ownerTalkOpener.OpenOwnerTalk(ctx, callID, req.OwnerID, req.Reason, sink); oerr == nil && ls != nil {
				ac.mu.Lock()
				ac.liveSession = ls
				ac.mu.Unlock()
			}
		}
		return rec, nil
	case <-ac.declinedCh:
		s.finalizeCall(ctx, ac, StateCancelled, "owner_declined")
		return s.store.GetCall(ctx, callID)
	case <-timer.C:
		if pref.PSTNFallbackEnabled && pref.OwnerPhoneE164 != "" && s.provider != nil {
			return s.fallbackOwnerCallToPSTN(ctx, ac, &pref, req)
		}
		s.finalizeCall(ctx, ac, StateNoAnswer, "app_ring_timeout")
		if s.fallbackNotifier != nil {
			_ = s.fallbackNotifier.NotifyOwnerMissedCall(ctx, req.OwnerID, callID, req.Reason, req.Urgent)
		}
		return s.store.GetCall(ctx, callID)
	case <-ctx.Done():
		s.finalizeCall(context.WithoutCancel(ctx), ac, StateCancelled, "context_cancelled")
		return CallRecord{}, ctx.Err()
	}
}

func (s *Service) fallbackOwnerCallToPSTN(ctx context.Context, ac *activeCall, pref *Preference, req *OwnerCallRequest) (CallRecord, error) {
	streamNonce, err := randomHexID()
	if err != nil {
		return CallRecord{}, err
	}
	reservationID, err := s.reserveTelephonyBudget(ctx, ac.record.ID, int64(pref.MaxCallDurationSec))
	if err != nil {
		s.finalizeCall(ctx, ac, StateFailed, "budget_exceeded")
		if s.fallbackNotifier != nil {
			_ = s.fallbackNotifier.NotifyOwnerMissedCall(ctx, req.OwnerID, ac.record.ID, req.Reason, req.Urgent)
		}
		return CallRecord{}, err
	}
	callerID := pref.CallerIDE164
	if callerID == "" {
		callerID = s.cfg.Provider.CallerIDE164
	}
	dialReq := &platformtelephony.DialRequest{
		CallID:         ac.record.ID,
		IdempotencyKey: "owner:" + ac.record.ID,
		FromE164:       callerID,
		ToE164:         pref.OwnerPhoneE164,
		StreamNonce:    streamNonce,
		WebhookURL:     s.webhookURL(ac.record.ID),
		MediaStreamURL: s.mediaStreamURL(ac.record.ID),
		MaxDuration:    time.Duration(pref.MaxCallDurationSec) * time.Second,
	}
	dialRes, err := s.executeDialExternal(ctx, ac.record.EffectIntentID, "telephony.call-owner", dialReq)
	if err != nil {
		s.settleTelephonyBudget(ctx, reservationID, 0)
		s.finalizeCall(ctx, ac, StateNoAnswer, "pstn_fallback_failed")
		if s.fallbackNotifier != nil {
			_ = s.fallbackNotifier.NotifyOwnerMissedCall(ctx, req.OwnerID, ac.record.ID, req.Reason, req.Urgent)
		}
		return s.store.GetCall(ctx, ac.record.ID)
	}
	ac.mu.Lock()
	ac.streamNonce = streamNonce
	ac.reservationID = reservationID
	ac.maxDuration = time.Duration(pref.MaxCallDurationSec) * time.Second
	ac.maxCallUSDMicros = pref.MaxCallUSDMicros
	ac.microsPerSecond = s.microsPerSecond
	ac.record.Transport = TransportPSTN
	ac.record.ProviderID = s.provider.Name()
	ac.record.ProviderCallSID = dialRes.ProviderCallSID
	ac.record.CalleeNumberE164 = pref.OwnerPhoneE164
	ac.record.State = StateDialing
	rec := ac.record
	ac.mu.Unlock()
	_ = s.store.UpdateCall(ctx, &rec)
	return rec, nil
}

func (s *Service) AnswerOwnerCall(ctx context.Context, callID, callToken string, sink OwnerAudioSink) error {
	s.mu.Lock()
	ac, ok := s.active[callID]
	s.mu.Unlock()
	if !ok {
		return errorf(ErrorCodeNotFound, "active call %q not found", callID)
	}
	ac.mu.Lock()
	expectedToken := ac.callToken
	expiresAt := ac.callTokenExpiresAt
	ac.mu.Unlock()
	if expectedToken == "" || subtle.ConstantTimeCompare([]byte(expectedToken), []byte(strings.TrimSpace(callToken))) != 1 {
		return errorf(ErrorCodeCallTokenInvalid, "invalid call token")
	}
	if !expiresAt.IsZero() && s.now().UTC().After(expiresAt) {
		return errorf(ErrorCodeCallTokenInvalid, "call token expired")
	}
	select {
	case ac.answeredCh <- sink:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return errorf(ErrorCodeInvalidState, "call already answered or closed")
	}
}

func (s *Service) DeclineOwnerCall(ownerID, callID string) error {
	ac, err := s.activeCallForOwner(ownerID, callID)
	if err != nil {
		return err
	}
	select {
	case ac.declinedCh <- struct{}{}:
		return nil
	default:
		return nil
	}
}

func BuildOutboundApprovalPreview(brief *CallBrief, disclosureScript string, estimatedCostUSD float64) (string, error) {
	if brief == nil {
		return "", errorf(ErrorCodeInvalidArgument, "call brief is required")
	}
	esc := tools.EscapeDisplayText
	var b strings.Builder
	b.WriteString("Target: ")
	b.WriteString(esc(brief.CalleeName))
	b.WriteString(" (")
	b.WriteString(esc(brief.CalleeNumberE164))
	b.WriteString(")\nPurpose: ")
	b.WriteString(esc(brief.Purpose))
	if len(brief.AllowedCommitments) > 0 {
		b.WriteString("\nAllowed commitments: ")
		for i, c := range brief.AllowedCommitments {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(esc(c))
		}
	}
	if len(brief.ForbiddenActions) > 0 {
		b.WriteString("\nForbidden actions: ")
		for i, f := range brief.ForbiddenActions {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(esc(f))
		}
	}
	if len(brief.ShareableOwnerFacts) > 0 {
		b.WriteString("\nShareable facts: ")
		for i, fact := range brief.ShareableOwnerFacts {
			if i > 0 {
				b.WriteString("; ")
			}
			b.WriteString(esc(fact))
		}
	}
	fmt.Fprintf(&b, "\nMax duration: %ds | Estimated max cost: $%.4f", brief.MaxDurationSeconds, estimatedCostUSD)
	b.WriteString("\nDisclosure: ")
	b.WriteString(esc(disclosureScript))
	out := b.String()
	if utf8.RuneCountInString(out) > MaxApprovalPreviewRunes {
		return "", errorf(ErrorCodeApprovalDisplayTooLarge, "outbound call approval preview exceeds display bounds")
	}
	return out, nil
}

func (s *Service) CallOutbound(ctx context.Context, req *OutboundCallRequest) (CallRecord, error) {
	if req == nil || strings.TrimSpace(req.OwnerID) == "" {
		return CallRecord{}, errorf(ErrorCodeInvalidArgument, "outbound call request requires owner_id")
	}
	if !s.cfg.Enabled {
		return CallRecord{}, errorf(ErrorCodeDisabled, "telephony is disabled")
	}
	if err := s.checkConstitutionHalt(ctx, req.OwnerID); err != nil {
		return CallRecord{}, err
	}
	if s.provider == nil {
		return CallRecord{}, errorf(ErrorCodeProviderUnconfigured, "telephony PSTN provider is not configured")
	}
	if strings.TrimSpace(req.ApprovalGrantID) == "" {
		return CallRecord{}, errorf(ErrorCodeApprovalRequired, "outbound third-party call requires fresh owner approval")
	}

	normalizedTo, err := s.guard.CheckAndNormalize(req.Brief.CalleeNumberE164)
	if err != nil {
		return CallRecord{}, mapPlatformNumberErr(err)
	}
	pref, err := s.store.GetPreference(ctx, req.OwnerID, &s.cfg)
	if err != nil {
		return CallRecord{}, err
	}

	recMode := req.RecordingMode
	if recMode == "" {
		recMode = RecordingMode(strings.TrimSpace(req.Brief.RecordingMode))
	}
	if recMode == "" {
		recMode = pref.RecordingMode
	}
	if recMode == "" {
		recMode = RecordingOff
	}

	disclosureName := strings.TrimSpace(req.Brief.DisclosureName)
	if disclosureName == "" {
		disclosureName = pref.DisclosureName
	}
	disclosureScript := strings.TrimSpace(req.Brief.DisclosureScript)
	if disclosureScript == "" {
		disclosureScript, err = BuildDisclosureScript(disclosureName, recMode)
		if err != nil {
			return CallRecord{}, err
		}
	}
	if err := ValidateDisclosureForRecording(recMode, disclosureScript); err != nil {
		return CallRecord{}, err
	}

	maxDurSec := req.Brief.MaxDurationSeconds
	if maxDurSec <= 0 || maxDurSec > pref.MaxCallDurationSec {
		maxDurSec = pref.MaxCallDurationSec
	}

	brief := req.Brief
	brief.CalleeNumberE164 = normalizedTo
	brief.MaxDurationSeconds = maxDurSec
	brief.DisclosureScript = disclosureScript
	brief.RecordingMode = string(recMode)

	estimatedCostMicros := int64(maxDurSec) * s.microsPerSecond
	if pref.MaxCallUSDMicros > 0 && estimatedCostMicros > pref.MaxCallUSDMicros {
		return CallRecord{}, errorf(ErrorCodeBudgetExceeded, "estimated outbound call cost exceeds per-call cap")
	}
	if _, err := BuildOutboundApprovalPreview(&brief, disclosureScript, float64(estimatedCostMicros)/1_000_000.0); err != nil {
		return CallRecord{}, err
	}

	briefBytes, err := json.Marshal(brief)
	if err != nil {
		return CallRecord{}, codedError(ErrorCodeInvalidArgument, "marshal call brief", err)
	}
	briefHash := sha256.Sum256(briefBytes)

	callID, err := randomHexID()
	if err != nil {
		return CallRecord{}, err
	}
	streamNonce, err := randomHexID()
	if err != nil {
		return CallRecord{}, err
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		sessionID = "telephony:" + callID
	}

	reservationID, err := s.reserveTelephonyBudget(ctx, callID, int64(maxDurSec))
	if err != nil {
		return CallRecord{}, err
	}

	now := s.now().UTC()
	rec := CallRecord{
		ID:               callID,
		OwnerID:          req.OwnerID,
		Direction:        platformtelephony.DirectionOutboundThirdParty,
		Transport:        TransportPSTN,
		ProviderID:       s.provider.Name(),
		SessionID:        sessionID,
		CalleeName:       brief.CalleeName,
		CalleeNumberE164: normalizedTo,
		BriefJSON:        string(briefBytes),
		BriefSHA256:      hex.EncodeToString(briefHash[:]),
		ApprovalGrantID:  req.ApprovalGrantID,
		EffectIntentID:   req.EffectIntentID,
		State:            StateDialing,
		RecordingMode:    recMode,
		StartedAt:        now.Format(time.RFC3339Nano),
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := s.store.CreateCall(ctx, &rec); err != nil {
		s.settleTelephonyBudget(ctx, reservationID, 0)
		return CallRecord{}, err
	}

	callerID := pref.CallerIDE164
	if callerID == "" {
		callerID = s.cfg.Provider.CallerIDE164
	}
	dialReq := &platformtelephony.DialRequest{
		CallID:           callID,
		IdempotencyKey:   "outbound:" + callID,
		FromE164:         callerID,
		ToE164:           normalizedTo,
		StreamNonce:      streamNonce,
		WebhookURL:       s.webhookURL(callID),
		MediaStreamURL:   s.mediaStreamURL(callID),
		MaxDuration:      time.Duration(maxDurSec) * time.Second,
		MachineDetection: brief.VoicemailPolicy != "",
	}
	dialRes, err := s.executeDialExternal(ctx, req.EffectIntentID, "telephony.call-outbound", dialReq)
	if err != nil {
		s.settleTelephonyBudget(ctx, reservationID, 0)
		rec.State = StateFailed
		rec.TerminationReason = "dial_failed"
		rec.EndedAt = s.now().UTC().Format(time.RFC3339Nano)
		_ = s.store.UpdateCall(ctx, &rec)
		return CallRecord{}, err
	}

	rec.ProviderCallSID = dialRes.ProviderCallSID
	rec.State = StateRinging
	if err := s.store.UpdateCall(ctx, &rec); err != nil {
		return CallRecord{}, err
	}

	ac := &activeCall{
		record:           rec,
		brief:            brief,
		streamNonce:      streamNonce,
		reservationID:    reservationID,
		maxDuration:      time.Duration(maxDurSec) * time.Second,
		maxCallUSDMicros: pref.MaxCallUSDMicros,
		microsPerSecond:  s.microsPerSecond,
		recordingConsent: pref.RecordingConsent,
		disclosureScript: disclosureScript,
		doneCh:           make(chan struct{}),
	}
	s.mu.Lock()
	s.active[callID] = ac
	s.mu.Unlock()

	if s.auditLogger != nil {
		_ = s.auditLogger.RecordTelephonyAudit(ctx, req.OwnerID, callID, "outbound_dialed", map[string]any{
			"callee_number_e164": normalizedTo,
			"brief_sha256":       rec.BriefSHA256,
			"approval_grant_id":  req.ApprovalGrantID,
		})
	}
	return rec, nil
}

func (s *Service) executeDialExternal(ctx context.Context, intentID, opID string, req *platformtelephony.DialRequest) (platformtelephony.DialResult, error) {
	if s.effectExecutor == nil {
		return s.provider.Dial(ctx, req)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return platformtelephony.DialResult{}, err
	}
	raw, err := s.effectExecutor.ExecuteExternal(ctx, intentID, opID, payload, func(callCtx context.Context) (json.RawMessage, error) {
		res, derr := s.provider.Dial(callCtx, req)
		if derr != nil {
			return nil, derr
		}
		return json.Marshal(res)
	})
	if err != nil {
		return platformtelephony.DialResult{}, err
	}
	var out platformtelephony.DialResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return platformtelephony.DialResult{}, err
	}
	return out, nil
}

func (s *Service) AttachOutboundMediaStream(ctx context.Context, callID string, stream platformtelephony.MediaStream) error {
	s.mu.Lock()
	ac, ok := s.active[callID]
	s.mu.Unlock()
	if !ok {
		return errorf(ErrorCodeNotFound, "active call %q not found", callID)
	}
	ac.mu.Lock()
	if ac.mediaStream != nil {
		ac.mu.Unlock()
		return errorf(ErrorCodeInvalidState, "media stream already attached")
	}
	ac.mediaStream = stream
	ac.record.AnsweredAt = s.now().UTC().Format(time.RFC3339Nano)
	dir := ac.record.Direction
	ac.mu.Unlock()
	if dir == platformtelephony.DirectionToOwner {
		go s.runOwnerPSTNBridge(ctx, ac, stream)
		return nil
	}
	go s.runOutboundBridge(ctx, ac, stream)
	return nil
}

func (s *Service) AcceptProviderMediaStream(ctx context.Context, callID string, w http.ResponseWriter, r *http.Request) error {
	if s.provider == nil {
		return errorf(ErrorCodeProviderUnconfigured, "telephony provider not configured")
	}
	s.mu.Lock()
	ac, ok := s.active[callID]
	s.mu.Unlock()
	if !ok {
		return errorf(ErrorCodeNotFound, "active call %q not found", callID)
	}
	ac.mu.Lock()
	if ac.streamAccepted || ac.streamAccepting || ac.mediaStream != nil || ac.streamNonce == "" {
		ac.mu.Unlock()
		return errorf(ErrorCodeInvalidState, "media stream nonce already consumed")
	}
	ac.streamAccepting = true
	nonce := ac.streamNonce
	ac.mu.Unlock()

	stream, err := s.provider.AcceptMediaStream(ctx, callID, nonce, w, r)
	if err != nil {
		ac.mu.Lock()
		ac.streamAccepting = false
		ac.mu.Unlock()
		return err
	}
	ac.mu.Lock()
	ac.streamAccepted = true
	ac.streamAccepting = false
	ac.streamNonce = ""
	ac.mu.Unlock()
	return s.AttachOutboundMediaStream(ctx, callID, stream)
}

func (s *Service) HandleProviderWebhook(ctx context.Context, r *http.Request, body []byte) (platformtelephony.ProviderWebhookEvent, error) {
	if s.provider == nil {
		return platformtelephony.ProviderWebhookEvent{}, errorf(ErrorCodeProviderUnconfigured, "telephony provider not configured")
	}
	ev, err := s.provider.VerifyWebhook(r, body)
	if err != nil {
		return platformtelephony.ProviderWebhookEvent{}, err
	}
	callID := ev.CallID
	if callID == "" && ev.ProviderCallSID != "" {
		if rec, rerr := s.store.GetCallByProviderSID(ctx, s.provider.Name(), ev.ProviderCallSID); rerr == nil {
			callID = rec.ID
		}
	}
	if callID == "" {
		return ev, nil
	}
	s.mu.Lock()
	ac := s.active[callID]
	s.mu.Unlock()
	switch ev.Kind {
	case platformtelephony.ProviderEventCompleted:
		if ac != nil {
			s.finalizeCall(ctx, ac, StateCompleted, "provider_completed")
		}
	case platformtelephony.ProviderEventBusy:
		if ac != nil {
			s.finalizeCall(ctx, ac, StateBusy, "callee_busy")
		}
	case platformtelephony.ProviderEventNoAnswer:
		if ac != nil {
			s.finalizeCall(ctx, ac, StateNoAnswer, "no_answer")
		}
	case platformtelephony.ProviderEventFailed:
		if ac != nil {
			s.finalizeCall(ctx, ac, StateFailed, "provider_failed")
		}
	default:
	}
	return ev, nil
}

func (s *Service) activeCallForOwner(ownerID, callID string) (*activeCall, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	s.mu.Lock()
	ac, ok := s.active[callID]
	s.mu.Unlock()
	if !ok {
		return nil, errorf(ErrorCodeNotFound, "active call %q not found", callID)
	}
	ac.mu.Lock()
	recOwner := ac.record.OwnerID
	ac.mu.Unlock()
	if recOwner != ownerID {
		return nil, errorf(ErrorCodeNotFound, "active call %q not found", callID)
	}
	return ac, nil
}

func (s *Service) SetListenEnabled(ownerID, callID string, enabled bool, sink OwnerAudioSink) error {
	ac, err := s.activeCallForOwner(ownerID, callID)
	if err != nil {
		return err
	}
	ac.mu.Lock()
	if sink != nil {
		ac.ownerSink = sink
	}
	ac.mu.Unlock()
	ac.listenEnabled.Store(enabled)
	return nil
}

func (s *Service) Takeover(ctx context.Context, ownerID, callID string, sink OwnerAudioSink) (CallRecord, error) {
	ac, err := s.activeCallForOwner(ownerID, callID)
	if err != nil {
		return CallRecord{}, err
	}
	ac.takenOver.Store(true)
	ac.listenEnabled.Store(true)
	ac.detachLiveSession()

	ac.mu.Lock()
	if sink != nil {
		ac.ownerSink = sink
	}
	ac.record.State = StateTakenOver
	rec := ac.record
	ac.mu.Unlock()

	if err := s.store.UpdateCall(ctx, &rec); err != nil {
		return CallRecord{}, err
	}
	s.emitStateFrame(ctx, ac)
	if s.auditLogger != nil {
		_ = s.auditLogger.RecordTelephonyAudit(ctx, rec.OwnerID, callID, "owner_takeover", map[string]any{
			"state": string(StateTakenOver),
		})
	}
	return rec, nil
}

func (s *Service) ForwardOwnerAudio(ctx context.Context, ownerID, callID string, pcm16 []byte, seq uint32, gap bool) error {
	ac, err := s.activeCallForOwner(ownerID, callID)
	if err != nil {
		return err
	}
	ac.mu.Lock()
	stream := ac.mediaStream
	ls := ac.liveSession
	takenOver := ac.takenOver.Load()
	dir := ac.record.Direction
	ac.mu.Unlock()

	if takenOver && stream != nil {
		return stream.Send(ctx, platformtelephony.MediaFrame{
			Encoding: platformtelephony.EncodingPCM16K,
			Payload:  pcm16,
			Seq:      seq,
			Gap:      gap,
		})
	}
	if dir == platformtelephony.DirectionToOwner && ls != nil {
		return ls.SendAudio(ctx, multimodal.PCM16Frame{
			PCM16:      pcm16,
			SampleRate: multimodal.DefaultSampleRate,
			Channels:   multimodal.DefaultChannels,
			Seq:        seq,
			Gap:        gap,
		})
	}
	return nil
}

func (s *Service) ConfirmRecordingConsent(ctx context.Context, ownerID, callID string) error {
	ac, err := s.activeCallForOwner(ownerID, callID)
	if err != nil {
		return err
	}
	ac.mu.Lock()
	ac.record.RecordingConsentGiven = true
	rec := ac.record
	ac.mu.Unlock()
	return s.store.UpdateCall(ctx, &rec)
}

func (s *Service) Hangup(ctx context.Context, ownerID, callID string) (CallRecord, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return CallRecord{}, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	s.mu.Lock()
	ac, ok := s.active[callID]
	s.mu.Unlock()
	if !ok {
		rec, err := s.store.GetCall(ctx, callID)
		if err != nil {
			return CallRecord{}, err
		}
		if rec.OwnerID != ownerID {
			return CallRecord{}, errorf(ErrorCodeNotFound, "telephony call %q not found", callID)
		}
		return rec, nil
	}
	ac.mu.Lock()
	recOwner := ac.record.OwnerID
	sid := ac.record.ProviderCallSID
	ac.mu.Unlock()
	if recOwner != ownerID {
		return CallRecord{}, errorf(ErrorCodeNotFound, "telephony call %q not found", callID)
	}
	if sid != "" && s.provider != nil {
		_ = s.provider.Hangup(ctx, sid)
	}
	s.finalizeCall(ctx, ac, StateCompleted, "owner_hangup")
	return s.store.GetCall(ctx, callID)
}

func (s *Service) HangupAllActive(ctx context.Context, ownerID string) int {
	if s == nil {
		return 0
	}
	ownerID = strings.TrimSpace(ownerID)
	s.mu.Lock()
	ids := make([]string, 0, len(s.active))
	for callID, ac := range s.active {
		ac.mu.Lock()
		match := ownerID == "" || ac.record.OwnerID == ownerID
		ac.mu.Unlock()
		if match {
			ids = append(ids, callID)
		}
	}
	s.mu.Unlock()
	ended := 0
	for _, callID := range ids {
		if _, err := s.Hangup(ctx, ownerID, callID); err == nil {
			ended++
		}
	}
	return ended
}

func (s *Service) WaitCallDone(ctx context.Context, callID string) error {
	s.mu.Lock()
	ac, ok := s.active[callID]
	s.mu.Unlock()
	if !ok {
		return nil
	}
	select {
	case <-ac.doneCh:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) finalizeCall(ctx context.Context, ac *activeCall, finalState CallState, reason string) {
	ac.finalizeOnce.Do(func() {
		ac.detachLiveSession()
		ac.mu.Lock()
		if IsTerminalState(ac.record.State) {
			ac.mu.Unlock()
			s.mu.Lock()
			delete(s.active, ac.record.ID)
			s.mu.Unlock()
			ac.closeDone()
			return
		}
		now := s.now().UTC()
		ac.record.State = finalState
		ac.record.EndedAt = now.Format(time.RFC3339Nano)
		ac.record.TerminationReason = reason
		if ac.record.AnsweredAt != "" {
			if ans, err := time.Parse(time.RFC3339Nano, ac.record.AnsweredAt); err == nil {
				dur := int(now.Sub(ans).Seconds())
				if dur < 0 {
					dur = 0
				}
				ac.record.DurationSeconds = dur
			}
		}
		if ac.record.Transport == TransportPSTN {
			ac.record.CostMicros = int64(ac.record.DurationSeconds) * ac.microsPerSecond
		} else {
			ac.record.CostMicros = 0
		}

		shouldPersistRecording := ac.record.RecordingMode == RecordingAnnounceAndRecord &&
			len(ac.recordingBuf) > 0 &&
			(ac.recordingConsent == ConsentAnnounced || ac.record.RecordingConsentGiven)
		var recBytes []byte
		if shouldPersistRecording {
			recBytes = ac.recordingBuf
		}
		ac.recordingBuf = nil
		resID := ac.reservationID
		rec := ac.record
		sink := ac.ownerSink
		ac.mu.Unlock()

		if shouldPersistRecording && s.recordingSink != nil {
			if blobRef, err := s.recordingSink.SaveRecording(ctx, rec.ID, recBytes); err == nil {
				rec.RecordingBlobRef = blobRef
			}
		}

		if resID != "" {
			s.settleTelephonyBudget(ctx, resID, int64(rec.DurationSeconds))
		}

		_ = s.store.UpdateCall(ctx, &rec)
		if sink != nil {
			payload, merr := json.Marshal(CallEndedFrame{
				CallID:            rec.ID,
				TerminationReason: rec.TerminationReason,
				DurationSec:       rec.DurationSeconds,
				CostUSD:           float64(rec.CostMicros) / 1_000_000.0,
				Summary:           rec.SummaryText,
				FollowUps:         []FollowUpItem{},
			})
			if merr == nil {
				_ = sink.SendJSON(ctx, &turn.HubFrame{
					Stream:  turn.HubStreamAudio,
					Type:    "telephony.ended",
					Payload: payload,
				})
			}
		}
		s.mu.Lock()
		delete(s.active, ac.record.ID)
		s.mu.Unlock()
		ac.closeDone()
	})
}

func (s *Service) reserveTelephonyBudget(ctx context.Context, callID string, estSeconds int64) (string, error) {
	if s.usageLedger == nil {
		return "", nil
	}
	if estSeconds <= 0 {
		estSeconds = int64(DefaultMaxCallDuration.Seconds())
	}
	res, err := s.usageLedger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:              "telephony:" + callID,
		Attempt:                   1,
		ModelDefinitionID:         telephonyPriceModelID,
		BudgetPool:                usage.PoolTelephony,
		ScopeKey:                  "telephony_call:" + callID,
		EstimatedTelephonySeconds: estSeconds,
	})
	if err != nil {
		return "", codedError(ErrorCodeBudgetExceeded, "telephony budget reservation denied", err)
	}
	return res.ID, nil
}

func (s *Service) settleTelephonyBudget(ctx context.Context, reservationID string, durationSeconds int64) {
	if s.usageLedger == nil || reservationID == "" {
		return
	}
	_, _ = s.usageLedger.Settle(ctx, &usage.SettleRequest{
		ReservationID:           reservationID,
		ActualModelDefinitionID: telephonyPriceModelID,
		Usage: usage.Usage{
			TelephonySeconds: durationSeconds,
		},
	})
}

func (s *Service) ListCalls(ctx context.Context, ownerID string, limit int) ([]CallRecord, error) {
	return s.store.ListCalls(ctx, ownerID, limit)
}

func (s *Service) GetTranscript(ctx context.Context, ownerID, callID string) ([]TranscriptTurn, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "owner_id is required")
	}
	rec, err := s.store.GetCall(ctx, callID)
	if err != nil {
		return nil, err
	}
	if rec.OwnerID != ownerID {
		return nil, errorf(ErrorCodeNotFound, "telephony call %q not found", callID)
	}
	return s.store.ListTranscript(ctx, callID)
}

func (s *Service) CloseAll() {
	s.mu.Lock()
	calls := make([]*activeCall, 0, len(s.active))
	for _, ac := range s.active {
		calls = append(calls, ac)
	}
	s.mu.Unlock()
	for _, ac := range calls {
		ac.closeDone()
	}
}

func (s *Service) webhookURL(callID string) string {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.PublicWebhookBaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/v1/telephony/webhook?call_id=" + callID
}

func (s *Service) mediaStreamURL(callID string) string {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.PublicWebhookBaseURL), "/")
	if base == "" {
		return ""
	}
	wsBase := strings.Replace(base, "https://", "wss://", 1)
	return wsBase + "/v1/telephony/media?call_id=" + callID
}

func mapPlatformNumberErr(err error) error {
	if err == nil {
		return nil
	}
	return codedError(ErrorCodeEmergencyNumberBlocked, err.Error(), err)
}
