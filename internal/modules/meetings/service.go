package meetings

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/speech"
)

const maxSeenChunksPerSession = 2048

type activeSession struct {
	mu               sync.Mutex
	meeting          Meeting
	handle           *CaptureHandle
	provider         CaptureProvider
	chunker          *AudioChunker
	costMicros       int64
	budgetWarned     bool
	durationWarned   bool
	lastRollingNotes time.Time
	lastRollingSeq   int64
	rollingNotesMD   string
	lastHeartbeat    time.Time
	pauseReason      string
	seenChunks       map[string]AudioChunkResult
	seenOrder        []string
	closed           bool
}

type ServiceOptions struct {
	Config             Config
	ConfigGetter       func() Config
	Store              *Store
	LocalCapture       CaptureProvider
	BotCapture         CaptureProvider
	STTRouter          *STTRouter
	Diarizer           Diarizer
	Synthesizer        Synthesizer
	Calendar           CalendarCorrelator
	Publisher          EventPublisher
	ApprovalGate       ApprovalGate
	Dispatcher         FollowUpDispatcher
	MemoryCleaner      MemoryCleaner
	UsageLogAnonymizer UsageLogAnonymizer
	ExpiryNotifier     ExpiryNotifier
	Listeners          ListenerLister
	ProviderMeta       ProviderMetaReader
	DurableStarter     DurableStarter
	AudioCleaner       AudioArtifactCleaner
	Clock              func() time.Time
	Logger             *slog.Logger
}

type Service struct {
	cfgAtom            atomic.Pointer[Config]
	cfgGetter          func() Config
	store              *Store
	localCapture       CaptureProvider
	botCapture         CaptureProvider
	stt                *STTRouter
	diarizer           Diarizer
	synthesizer        Synthesizer
	calendar           CalendarCorrelator
	publisher          EventPublisher
	approvalGate       ApprovalGate
	dispatcher         FollowUpDispatcher
	memoryCleaner      MemoryCleaner
	usageLogAnonymizer UsageLogAnonymizer
	expiryNotifier     ExpiryNotifier
	listeners          ListenerLister
	providerMetaReader ProviderMetaReader
	durableStarter     DurableStarter
	audioCleaner       AudioArtifactCleaner
	clock              func() time.Time
	logger             *slog.Logger

	mu     sync.Mutex
	active map[string]*activeSession
}

func NewService(opts *ServiceOptions) (*Service, error) {
	if opts == nil || opts.Store == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "meetings service requires store")
	}
	clock := opts.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	diarizer := opts.Diarizer
	if diarizer == nil {
		diarizer = NewAcousticDiarizer()
	}
	s := &Service{
		cfgGetter:          opts.ConfigGetter,
		store:              opts.Store,
		localCapture:       opts.LocalCapture,
		botCapture:         opts.BotCapture,
		stt:                opts.STTRouter,
		diarizer:           diarizer,
		synthesizer:        opts.Synthesizer,
		calendar:           opts.Calendar,
		publisher:          opts.Publisher,
		approvalGate:       opts.ApprovalGate,
		dispatcher:         opts.Dispatcher,
		memoryCleaner:      opts.MemoryCleaner,
		usageLogAnonymizer: opts.UsageLogAnonymizer,
		expiryNotifier:     opts.ExpiryNotifier,
		listeners:          opts.Listeners,
		providerMetaReader: opts.ProviderMeta,
		durableStarter:     opts.DurableStarter,
		audioCleaner:       opts.AudioCleaner,
		clock:              clock,
		logger:             logger,
		active:             make(map[string]*activeSession),
	}
	cfgCopy := opts.Config
	s.cfgAtom.Store(&cfgCopy)
	return s, nil
}

func (s *Service) Config() Config {
	if s == nil {
		return Default()
	}
	if s.cfgGetter != nil {
		return s.cfgGetter()
	}
	if p := s.cfgAtom.Load(); p != nil {
		return *p
	}
	return Default()
}

func (s *Service) ApplyConfig(cfg *Config) {
	if s == nil || cfg == nil {
		return
	}
	cfgCopy := *cfg
	s.cfgAtom.Store(&cfgCopy)
}

func (s *Service) providerMeta(ctx context.Context) ProviderMetadata {
	var meta ProviderMetadata
	if s.providerMetaReader != nil {
		meta = s.providerMetaReader.ReadProviderMetadata(ctx)
	}
	if s.stt != nil {
		if s.stt.HasLocalSTT() {
			meta.LocalSTTReady = true
			if meta.LocalSTTProvider == "" {
				meta.LocalSTTProvider = s.stt.LocalProviderID()
			}
		}
		if s.stt.HasCloudSTT() {
			meta.CloudSTTReady = true
			if meta.CloudSTTProviderID == "" {
				meta.CloudSTTProviderID = s.stt.CloudProviderID()
			}
			if meta.CloudSTTProviderName == "" {
				meta.CloudSTTProviderName = meta.CloudSTTProviderID
			}
		}
		if meta.DefaultPrivacyMode == "" {
			meta.DefaultPrivacyMode = s.stt.DefaultPrivacyMode()
		}
	}
	if insp, ok := s.synthesizer.(LLMReadinessInspector); ok && insp != nil {
		if insp.HasLocalLLM() {
			meta.LocalLLMReady = true
			if meta.LocalLLMModel == "" {
				meta.LocalLLMModel = insp.LocalModelName()
			}
		}
		if insp.HasCloudLLM() {
			meta.CloudLLMReady = true
			if meta.CloudLLMProviderName == "" {
				meta.CloudLLMProviderName = insp.CloudModelName()
			}
		}
	}
	return meta
}

func (s *Service) effectivePrivacyMode(ctx context.Context, meta *ProviderMetadata) string {
	if mode := privacy.PrivacyModeFromContext(ctx); mode != "" {
		return mode
	}
	if meta != nil && meta.DefaultPrivacyMode != "" {
		return meta.DefaultPrivacyMode
	}
	return ""
}

func (s *Service) activeEgressProviders(ctx context.Context, private bool, meta *ProviderMetadata) []EgressProviderInfo {
	if private || s.effectivePrivacyMode(ctx, meta) == string(privacy.ModeLocalOnly) {
		return []EgressProviderInfo{}
	}
	cfg := s.Config()
	out := make([]EgressProviderInfo, 0, 2)
	if meta.CloudSTTReady && (!meta.LocalSTTReady || cfg.AllowCloudSTTFallback) {
		name := strings.TrimSpace(meta.CloudSTTProviderName)
		if name == "" {
			name = strings.TrimSpace(meta.CloudSTTProviderID)
		}
		role := "speech"
		if meta.LocalSTTReady {
			role = "speech_fallback"
		}
		out = append(out, EgressProviderInfo{
			ID:              meta.CloudSTTProviderID,
			Name:            name,
			Role:            role,
			RetentionDays:   meta.CloudSTTRetentionDays,
			RetentionPolicy: meta.CloudSTTPolicy,
			DataRegion:      meta.CloudSTTRegion,
		})
	}
	if !meta.LocalLLMReady && meta.CloudLLMReady {
		name := strings.TrimSpace(meta.CloudLLMProviderName)
		if name == "" {
			name = strings.TrimSpace(meta.CloudLLMProviderID)
		}
		out = append(out, EgressProviderInfo{
			ID:              meta.CloudLLMProviderID,
			Name:            name,
			Role:            "notes",
			RetentionDays:   meta.CloudLLMRetentionDays,
			RetentionPolicy: meta.CloudLLMPolicy,
		})
	}
	return out
}

func (s *Service) GetCapabilities(ctx context.Context, ownerID string) (*CapabilitiesResponse, error) {
	cfg := s.Config()
	meta := s.providerMeta(ctx)
	var listeners []ListenerDeviceInfo
	if s.listeners != nil && strings.TrimSpace(ownerID) != "" {
		if list, err := s.listeners.ListMeetingListeners(ctx, ownerID); err == nil {
			listeners = list
		}
	}
	if listeners == nil {
		listeners = []ListenerDeviceInfo{}
	}
	return &CapabilitiesResponse{
		Enabled:                cfg.Enabled,
		LocalSTTReady:          meta.LocalSTTReady,
		LocalSTTProvider:       meta.LocalSTTProvider,
		LocalLLMReady:          meta.LocalLLMReady,
		LocalLLMModel:          meta.LocalLLMModel,
		CloudSTTReady:          meta.CloudSTTReady,
		CloudSTTProviderName:   meta.CloudSTTProviderName,
		CloudSTTRetentionDays:  meta.CloudSTTRetentionDays,
		CloudLLMReady:          meta.CloudLLMReady,
		CloudLLMProviderName:   meta.CloudLLMProviderName,
		CloudLLMRetentionDays:  meta.CloudLLMRetentionDays,
		PrivateReady:           meta.LocalSTTReady && meta.LocalLLMReady,
		Listeners:              listeners,
		DefaultJurisdiction:    cfg.DefaultJurisdictionMode,
		MaxSessionCostMicros:   cfg.MaxSessionCostMicros,
		DefaultDurationSeconds: int64(time.Duration(cfg.MaxDuration).Seconds()),
	}, nil
}

func (s *Service) GetDisclosure(ctx context.Context, private bool, locale string) DisclosureResponse {
	cfg := s.Config()
	meta := s.providerMeta(ctx)
	providers := s.activeEgressProviders(ctx, private, &meta)
	return buildDisclosure(private, locale, cfg.DefaultJurisdictionMode, providers)
}

func (s *Service) ListUpcomingMeetings(ctx context.Context, ownerID string, hours int) (*UpcomingMeetingsResponse, error) {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return nil, newErr(ErrorCodeOwnerOnly, "owner_id is required")
	}
	if hours <= 0 {
		hours = 12
	}
	if hours > 168 {
		hours = 168
	}
	now := s.clock()
	resp := &UpcomingMeetingsResponse{Events: []UpcomingEvent{}}
	reader, ok := s.calendar.(UpcomingCalendarReader)
	if !ok || reader == nil {
		return resp, nil
	}
	events, err := reader.ListUpcoming(ctx, ownerID, now.Add(-15*time.Minute), now.Add(time.Duration(hours)*time.Hour))
	if err != nil {
		s.logger.WarnContext(ctx, "list upcoming calendar events failed", "component", "meetings", "error_code", string(ErrorCodeUnavailable))
		events = nil
	}
	ignores, err := s.store.ListIgnores(ctx, ownerID)
	if err != nil {
		return nil, err
	}
	ignoredEvents := make(map[string]struct{}, len(ignores))
	ignoredSeries := make(map[string]struct{}, len(ignores))
	for _, ig := range ignores {
		if ig.Scope == IgnoreScopeOne && ig.EventRef != "" {
			ignoredEvents[ig.EventRef] = struct{}{}
		}
		if ig.Scope == IgnoreScopeSeries && ig.SeriesKey != "" {
			ignoredSeries[ig.SeriesKey] = struct{}{}
		}
	}

	filtered := make([]UpcomingEvent, 0, len(events))
	for i := range events {
		ev := events[i]
		if _, skip := ignoredEvents[ev.EventRef]; skip {
			continue
		}
		if ev.SeriesKey != "" {
			if _, skip := ignoredSeries[ev.SeriesKey]; skip {
				continue
			}
		}
		hasOther := false
		for _, att := range ev.Attendees {
			if !att.IsSelf {
				hasOther = true
				break
			}
		}
		if !hasOther {
			continue
		}
		if ev.Attendees == nil {
			ev.Attendees = []Attendee{}
		}
		filtered = append(filtered, ev)
		if resp.HighlightEvent == nil {
			if !ev.StartsAt.After(now.Add(10*time.Minute)) && ev.EndsAt.After(now) {
				cp := ev
				resp.HighlightEvent = &cp
			}
		}
	}
	resp.Events = filtered
	return resp, nil
}

func (s *Service) IgnoreUpcomingMeeting(ctx context.Context, ownerID string, req *IgnoreMeetingRequest) error {
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return newErr(ErrorCodeOwnerOnly, "owner_id is required")
	}
	if req == nil {
		return newErr(ErrorCodeInvalidArgument, "ignore request is required")
	}
	scope := strings.TrimSpace(req.Scope)
	eventRef := strings.TrimSpace(req.EventRef)
	seriesKey := strings.TrimSpace(req.SeriesKey)
	switch scope {
	case IgnoreScopeOne:
		if eventRef == "" {
			return newErr(ErrorCodeInvalidArgument, "event_ref is required when scope is one")
		}
	case IgnoreScopeSeries:
		if seriesKey == "" {
			return newErr(ErrorCodeInvalidArgument, "series_key is required when scope is series")
		}
	default:
		return errorf(ErrorCodeInvalidArgument, "invalid ignore scope %q", scope)
	}
	return s.store.InsertIgnore(ctx, &MeetingIgnore{
		ID:        newID("mig"),
		OwnerID:   ownerID,
		Scope:     scope,
		EventRef:  eventRef,
		SeriesKey: seriesKey,
		CreatedAt: s.clock(),
	})
}

func (s *Service) validateConsent(cfg *Config, att *ConsentAttestation, ownerID string, now time.Time) (ConsentAttestation, error) {
	if att == nil {
		return ConsentAttestation{}, newErr(ErrorCodeConsentRequired, "consent attestation is required before starting meeting capture")
	}
	resolved := *att
	if strings.TrimSpace(resolved.JurisdictionMode) == "" {
		resolved.JurisdictionMode = cfg.DefaultJurisdictionMode
	}
	if !ValidJurisdictionMode(resolved.JurisdictionMode) {
		return ConsentAttestation{}, errorf(ErrorCodeConsentRequired, "invalid jurisdiction_mode %q", resolved.JurisdictionMode)
	}
	if !resolved.ParticipantsNotified {
		return ConsentAttestation{}, newErr(ErrorCodeConsentRequired, "participants_notified must be true before starting capture")
	}
	if resolved.JurisdictionMode == JurisdictionAllParty && !resolved.AllPartyConfirmed {
		return ConsentAttestation{}, newErr(ErrorCodeConsentRequired, "all_party_confirmed must be true under all_party jurisdiction")
	}
	if !ValidDisclosureMethod(resolved.DisclosureMethod) {
		return ConsentAttestation{}, errorf(ErrorCodeConsentRequired, "invalid disclosure_method %q", resolved.DisclosureMethod)
	}
	if strings.TrimSpace(resolved.AttestedBy) == "" {
		resolved.AttestedBy = ownerID
	}
	if strings.TrimSpace(resolved.AttestedBy) == "" {
		return ConsentAttestation{}, newErr(ErrorCodeConsentRequired, "consent attested_by must not be empty")
	}
	if resolved.AttestedAt.IsZero() {
		resolved.AttestedAt = now
	}
	return resolved, nil
}

func (s *Service) checkStartReadiness(ctx context.Context, confidential bool) error {
	meta := s.providerMeta(ctx)
	localOnly := confidential || s.effectivePrivacyMode(ctx, &meta) == string(privacy.ModeLocalOnly)
	if localOnly {
		if !meta.LocalSTTReady {
			return newErr(ErrorCodeLocalSTTMissing, "private meeting requires a local speech provider before starting")
		}
		if !meta.LocalLLMReady {
			return newErr(ErrorCodeLocalLLMMissing, "private meeting requires a local AI model before starting")
		}
		return nil
	}
	if !meta.LocalSTTReady && !meta.CloudSTTReady {
		return newErr(ErrorCodeSTTMissing, "a speech transcription service must be configured before starting")
	}
	return nil
}

func (s *Service) StartMeeting(ctx context.Context, req *StartMeetingRequest) (*Meeting, error) {
	cfg := s.Config()
	if !cfg.Enabled {
		return nil, newErr(ErrorCodeDisabled, "meetings module is disabled")
	}
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "start meeting request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		return nil, newErr(ErrorCodeOwnerOnly, "owner_id is required")
	}
	if req.RetainAudio {
		return nil, newErr(ErrorCodeRetainAudioDisallowed, "retaining meeting audio is unconditionally disallowed")
	}
	if req.CaptureMode == CaptureModeVisibleBot {
		return nil, newErr(ErrorCodeBotUnsupported, "joining a video call as a bot participant is not supported")
	}
	if req.CaptureMode == "" {
		req.CaptureMode = CaptureModeLocalDevice
	}
	if req.CaptureMode != CaptureModeLocalDevice {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid capture_mode %q", req.CaptureMode)
	}

	now := s.clock()
	consent, err := s.validateConsent(&cfg, &req.Consent, ownerID, now)
	if err != nil {
		return nil, err
	}

	if err := s.checkStartReadiness(ctx, req.Confidential); err != nil {
		return nil, err
	}

	disc := s.GetDisclosure(ctx, req.Confidential, consent.DisclosureLocale)
	if strings.TrimSpace(consent.DisclosureHash) == "" || strings.TrimSpace(consent.DisclosureHash) != disc.DisclosureHash {
		return nil, newErr(ErrorCodeDisclosureStale, "disclosure notice has changed or was not acknowledged; refresh the disclosure before starting")
	}
	consent.DisclosureHash = disc.DisclosureHash
	consent.DisclosureLocale = disc.DisclosureLocale

	listenerKind := strings.TrimSpace(req.ListenerKind)
	listenerDeviceID := strings.TrimSpace(req.ListenerDeviceID)
	if listenerDeviceID == "" {
		listenerDeviceID = strings.TrimSpace(req.DeviceID)
	}
	if listenerKind == "" {
		listenerKind = ListenerKindDeviceNode
	}
	if !ValidListenerKind(listenerKind) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid listener_kind %q", listenerKind)
	}
	if listenerDeviceID == "" {
		return nil, newErr(ErrorCodeInvalidArgument, "listener_device_id is required")
	}

	title := strings.TrimSpace(req.Title)
	agenda := strings.TrimSpace(req.Agenda)
	seriesKey := strings.TrimSpace(req.SeriesKey)
	attendees := req.Attendees
	var calProvider, calEventRef string

	if s.calendar != nil {
		if calCtx, calErr := s.calendar.MatchEvent(ctx, ownerID, strings.TrimSpace(req.CalendarEventRef), now); calErr == nil && calCtx != nil {
			calProvider = calCtx.Provider
			calEventRef = calCtx.EventRef
			if seriesKey == "" {
				seriesKey = strings.TrimSpace(calCtx.SeriesKey)
			}
			if title == "" && strings.TrimSpace(calCtx.Title) != "" {
				title = strings.TrimSpace(calCtx.Title)
			}
			if agenda == "" {
				agenda = strings.TrimSpace(calCtx.Agenda)
			}
			if len(attendees) == 0 && len(calCtx.Attendees) > 0 {
				attendees = calCtx.Attendees
			}
		}
	}
	if title == "" {
		title = "Meeting " + now.UTC().Format("2006-01-02 15:04 UTC")
	}
	if attendees == nil {
		attendees = []Attendee{}
	}

	agentID := strings.TrimSpace(req.AgentID)
	if agentID == "" {
		agentID = defaultAgentID
	}

	meetingID := newID("mtg")
	var provider CaptureProvider
	var handle *CaptureHandle
	if listenerKind == ListenerKindDeviceNode {
		if s.localCapture == nil {
			return nil, newErr(ErrorCodeUnavailable, "local device capture provider is not configured")
		}
		provider = s.localCapture
		h, startErr := provider.Start(ctx, &StartCaptureRequest{
			MeetingID:      meetingID,
			OwnerID:        ownerID,
			OwnerName:      req.OwnerName,
			DeviceID:       listenerDeviceID,
			DisclosureText: disc.DisclosureText,
			Confidential:   req.Confidential,
		})
		if startErr != nil {
			return nil, startErr
		}
		handle = h
		if strings.TrimSpace(handle.DeviceID) != "" {
			listenerDeviceID = strings.TrimSpace(handle.DeviceID)
		}
	}

	retention := time.Duration(cfg.DefaultRetention)
	if req.Confidential {
		retention = time.Duration(cfg.ConfidentialRetention)
	}
	if retention <= 0 {
		retention = 90 * 24 * time.Hour
	}

	maxDur := time.Duration(cfg.MaxDuration)
	if maxDur <= 0 || maxDur > HardMaxDuration {
		maxDur = 2 * time.Hour
	}
	deadline := now.Add(maxDur)

	m := Meeting{
		ID:                 meetingID,
		OwnerID:            ownerID,
		AgentID:            agentID,
		ProjectID:          strings.TrimSpace(req.ProjectID),
		Title:              title,
		Status:             StatusCapturing,
		CaptureMode:        CaptureModeLocalDevice,
		DeviceID:           listenerDeviceID,
		ListenerDeviceID:   listenerDeviceID,
		ListenerKind:       listenerKind,
		MeetingURLRedacted: redactMeetingURL(req.MeetingURL),
		CalendarProvider:   calProvider,
		CalendarEventRef:   calEventRef,
		SeriesKey:          seriesKey,
		Agenda:             agenda,
		Attendees:          attendees,
		Confidential:       req.Confidential,
		RetainAudio:        false,
		Consent:            consent,
		DisclosureText:     disc.DisclosureText,
		DisclosureLocale:   disc.DisclosureLocale,
		EgressProviders:    disc.EgressProviders,
		CostMicros:         0,
		DeadlineAt:         &deadline,
		ExtensionCount:     0,
		Gaps:               []MeetingGap{},
		Tainted:            true,
		StartedAt:          now,
		ExpiresAt:          now.Add(retention),
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	if err := s.store.CreateMeeting(ctx, &m); err != nil {
		if provider != nil && handle != nil {
			_ = provider.Stop(ctx, handle, "persist_failed")
		}
		return nil, err
	}

	s.mu.Lock()
	s.active[m.ID] = &activeSession{
		meeting:          m,
		handle:           handle,
		provider:         provider,
		chunker:          NewAudioChunkerWithClock(s.clock),
		lastRollingNotes: now,
		lastHeartbeat:    now,
		seenChunks:       make(map[string]AudioChunkResult),
	}
	s.mu.Unlock()

	s.logger.InfoContext(ctx, "meeting started",
		"component", "meetings",
		"meeting_id", m.ID,
		"status", string(m.Status),
		"egress_zone", egressZoneLabel(m.Confidential, len(m.EgressProviders)),
	)

	s.publish(ctx, ownerID, m.ID, FrameTypeState, map[string]any{
		"meeting_id":   m.ID,
		"status":       m.Status,
		"capture_mode": m.CaptureMode,
		"confidential": m.Confidential,
		"started_at":   formatUTCNano(m.StartedAt),
		"deadline_at":  formatUTCNano(deadline),
	})
	return &m, nil
}

func egressZoneLabel(confidential bool, cloudCount int) string {
	if confidential || cloudCount == 0 {
		return EgressZoneLocal
	}
	return EgressZoneCloud
}

func (s *Service) IngestAudioChunk(ctx context.Context, ownerID, deviceID, meetingID string, meta *AudioChunkMeta, pcm16 []byte) (*AudioChunkResult, error) {
	defer clear(pcm16)

	cfg := s.Config()
	if !cfg.Enabled {
		return nil, newErr(ErrorCodeDisabled, "meetings module is disabled")
	}
	if meta == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "audio chunk metadata is required")
	}
	if meta.Codec != CodecPCM1616K {
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported audio codec %q", meta.Codec)
	}
	if meta.Channels != 1 && meta.Channels != 2 {
		return nil, newErr(ErrorCodeInvalidArgument, "channels must be 1 or 2")
	}
	durationMS := meta.CapturedEndMS - meta.CapturedStartMS
	if durationMS <= 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "captured_end_ms must be greater than captured_start_ms")
	}
	if durationMS > maxChunkDurationMS {
		return nil, newErr(ErrorCodePayloadTooLarge, "audio chunk duration exceeds 10s limit")
	}
	if len(pcm16) > MaxAudioChunkBytes {
		return nil, newErr(ErrorCodePayloadTooLarge, "audio chunk payload exceeds 640 KiB limit")
	}
	idemKey := strings.TrimSpace(meta.IdempotencyKey)
	if idemKey == "" || len(idemKey) > 128 {
		return nil, newErr(ErrorCodeInvalidArgument, "idempotency_key must be between 1 and 128 characters")
	}
	if meta.ChunkSeq <= 0 {
		return nil, newErr(ErrorCodeInvalidArgument, "chunk_seq must be positive")
	}

	sess, err := s.ensureActiveSession(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}

	now := s.clock()
	sess.mu.Lock()
	if sess.meeting.OwnerID != ownerID {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotFound, "meeting not found")
	}
	if sess.meeting.ListenerDeviceID != "" && strings.TrimSpace(deviceID) != sess.meeting.ListenerDeviceID {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeListenerMismatch, "audio upload device does not match the bound meeting listener")
	}
	if sess.closed || sess.meeting.Status != StatusCapturing {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotCapturing, "meeting is not currently capturing")
	}
	if prev, ok := sess.seenChunks[idemKey]; ok {
		sess.lastHeartbeat = now
		sess.mu.Unlock()
		cp := prev
		return &cp, nil
	}
	if meta.ChunkSeq <= sess.meeting.LastChunkSeq {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeConflict, "chunk_seq must be strictly greater than last_chunk_seq")
	}
	limitAct := s.evalLimitsLocked(sess, &cfg)
	if limitAct.stopLimit {
		sess.mu.Unlock()
		s.executeLimitAction(ctx, &limitAct)
		return nil, newErr(ErrorCodeDurationExceeded, "meeting reached maximum duration limit and stopped cleanly")
	}
	sess.lastHeartbeat = now
	meeting := sess.meeting
	sess.mu.Unlock()

	if limitAct.warnDuration {
		s.executeLimitAction(ctx, &limitAct)
	}

	if meta.GapBeforeMS > 0 {
		gapStart := max(meta.CapturedStartMS-meta.GapBeforeMS, int64(0))
		gap := MeetingGap{
			StartMS:    gapStart,
			EndMS:      meta.CapturedStartMS,
			DurationMS: meta.GapBeforeMS,
			Reason:     GapReasonOfflineOverflow,
			RecordedAt: now,
		}
		if gaps, gErr := s.store.AppendGap(ctx, ownerID, meetingID, gap, now); gErr == nil {
			sess.mu.Lock()
			sess.meeting.Gaps = gaps
			sess.mu.Unlock()
		}
		s.publish(ctx, ownerID, meetingID, FrameTypeGap, map[string]any{
			"meeting_id":  meetingID,
			"start_ms":    gap.StartMS,
			"end_ms":      gap.EndMS,
			"duration_ms": gap.DurationMS,
			"reason":      gap.Reason,
		})
	}

	if s.stt == nil {
		return nil, newErr(ErrorCodeUnavailable, "STT router is not configured")
	}

	type channelWork struct {
		channel int
		pcm     []byte
	}
	var works []channelWork
	if meta.Channels == 2 {
		ch0, ch1 := splitInterleavedDualChannelPCM16(pcm16)
		defer clear(ch0)
		defer clear(ch1)
		rms0 := computePCM16RMS(ch0)
		rms1 := computePCM16RMS(ch1)
		switch {
		case rms0 >= defaultVADThreshold && rms1 >= defaultVADThreshold:
			works = []channelWork{
				{channel: 0, pcm: ch0},
				{channel: 1, pcm: ch1},
			}
		case rms0 >= rms1:
			works = []channelWork{{channel: 0, pcm: ch0}}
		default:
			works = []channelWork{{channel: 1, pcm: ch1}}
		}
	} else {
		works = []channelWork{{channel: 0, pcm: pcm16}}
	}

	var lastSeg *TranscriptSegment
	for _, w := range works {
		speakerLabel, isOwner := s.diarizer.AssignSpeaker(ctx, meetingID, &DiarizedAudioFrame{
			Frame: speech.AudioFrame{
				PCM16:      w.pcm,
				SampleRate: pcm16SampleRate,
				Channels:   meta.Channels,
			},
			Channel: w.channel,
		})
		sttRes, tErr := s.stt.TranscribeChunk(ctx, &meeting, w.pcm, durationMS)
		if tErr != nil {
			return nil, tErr
		}
		seg, rErr := s.recordTranscribedSegment(ctx, sess, speakerLabel, isOwner, meta.CapturedStartMS, meta.CapturedEndMS, sttRes)
		if rErr != nil {
			return nil, rErr
		}
		lastSeg = seg
	}
	seg := lastSeg

	sess.mu.Lock()
	if meta.ChunkSeq > sess.meeting.LastChunkSeq {
		sess.meeting.LastChunkSeq = meta.ChunkSeq
	}
	sess.meeting.LastAudioAt = &now
	costNow := sess.costMicros
	res := AudioChunkResult{
		Accepted:   true,
		ChunkSeq:   meta.ChunkSeq,
		Segment:    seg,
		CostMicros: costNow,
	}
	if sess.seenChunks == nil {
		sess.seenChunks = make(map[string]AudioChunkResult)
	}
	if len(sess.seenOrder) >= maxSeenChunksPerSession {
		evict := sess.seenOrder[0]
		sess.seenOrder = sess.seenOrder[1:]
		delete(sess.seenChunks, evict)
	}
	sess.seenChunks[idemKey] = res
	sess.seenOrder = append(sess.seenOrder, idemKey)
	sess.mu.Unlock()

	if err := s.store.UpdateCaptureProgress(ctx, ownerID, meetingID, meta.ChunkSeq, now, costNow, now); err != nil {
		s.logger.WarnContext(ctx, "update capture progress failed", "component", "meetings", "meeting_id", meetingID, "error_code", string(ErrorCodeStorageFailed))
	}

	return &res, nil
}

func (s *Service) Heartbeat(ctx context.Context, ownerID, deviceID, meetingID string) error {
	sess, err := s.ensureActiveSession(ctx, ownerID, meetingID)
	if err != nil {
		return err
	}
	now := s.clock()
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.meeting.OwnerID != ownerID {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	if sess.meeting.ListenerDeviceID != "" && strings.TrimSpace(deviceID) != sess.meeting.ListenerDeviceID {
		return newErr(ErrorCodeListenerMismatch, "heartbeat device does not match the bound meeting listener")
	}
	if sess.closed || (sess.meeting.Status != StatusCapturing && sess.meeting.Status != StatusPaused) {
		return newErr(ErrorCodeNotCapturing, "meeting is not active")
	}
	sess.lastHeartbeat = now
	return nil
}

func (s *Service) IngestAudioFrame(ctx context.Context, ownerID, meetingID string, frame *DiarizedAudioFrame, forceFlush bool) (*TranscriptSegment, bool, error) {
	if frame == nil {
		return nil, false, newErr(ErrorCodeInvalidArgument, "audio frame must not be nil")
	}
	defer clear(frame.Frame.PCM16)

	cfg := s.Config()
	if !cfg.Enabled {
		return nil, false, newErr(ErrorCodeDisabled, "meetings module is disabled")
	}
	sess := s.getActive(meetingID)
	if sess == nil {
		return nil, false, newErr(ErrorCodeNotFound, "no active capturing meeting")
	}
	sess.mu.Lock()
	if sess.closed || sess.meeting.OwnerID != ownerID || sess.meeting.Status != StatusCapturing {
		sess.mu.Unlock()
		return nil, false, newErr(ErrorCodeNotCapturing, "meeting is not actively capturing")
	}
	meeting := sess.meeting
	limitAct := s.evalLimitsLocked(sess, &cfg)
	if limitAct.stopLimit {
		sess.mu.Unlock()
		s.executeLimitAction(ctx, &limitAct)
		return nil, false, newErr(ErrorCodeDurationExceeded, "meeting reached maximum duration limit and stopped cleanly")
	}
	speakerLabel, isOwner := s.diarizer.AssignSpeaker(ctx, meetingID, frame)
	chunk, ready := sess.chunker.Push(frame.Frame.PCM16, speakerLabel, isOwner, forceFlush)
	sess.lastHeartbeat = s.clock()
	sess.mu.Unlock()
	if limitAct.warnDuration {
		s.executeLimitAction(ctx, &limitAct)
	}

	if !ready || len(chunk.PCM16) == 0 {
		return nil, false, nil
	}
	defer clear(chunk.PCM16)

	if s.stt == nil {
		return nil, false, newErr(ErrorCodeUnavailable, "STT router is not configured")
	}
	sttRes, err := s.stt.TranscribeChunk(ctx, &meeting, chunk.PCM16, chunk.EndMS-chunk.StartMS)
	if err != nil {
		return nil, false, err
	}

	seg, err := s.recordTranscribedSegment(ctx, sess, chunk.Speaker, chunk.IsOwner, chunk.StartMS, chunk.EndMS, sttRes)
	if err != nil {
		return nil, false, err
	}
	return seg, true, nil
}

func (s *Service) IngestSegment(ctx context.Context, ownerID, meetingID, speakerLabel string, isOwner bool, startMS, endMS int64, text string, confidence float64, sttProvider, egressZone string, costMicros int64) (*TranscriptSegment, error) {
	cfg := s.Config()
	minConf := cfg.MinSegmentConfidence
	if s.stt != nil {
		minConf = s.stt.MinSegmentConfidence()
	}
	if confidence < minConf {
		if strings.TrimSpace(text) == "" {
			text = "[unclear — inaudible]"
		} else if !strings.HasPrefix(text, "[unclear") {
			text = "[unclear — " + text + "]"
		}
	}
	unclear := confidence < minConf || strings.TrimSpace(text) == ""
	if unclear && strings.TrimSpace(text) == "" {
		text = "[unclear — inaudible]"
	}
	if egressZone == "" {
		egressZone = EgressZoneLocal
	}
	sess := s.getActive(meetingID)
	if sess != nil {
		sess.mu.Lock()
		if sess.closed || sess.meeting.OwnerID != ownerID || sess.meeting.Status != StatusCapturing {
			sess.mu.Unlock()
			return nil, newErr(ErrorCodeNotCapturing, "meeting is not actively capturing")
		}
		limitAct := s.evalLimitsLocked(sess, &cfg)
		sess.lastHeartbeat = s.clock()
		sess.mu.Unlock()
		if limitAct.warnDuration || limitAct.stopLimit {
			s.executeLimitAction(ctx, &limitAct)
		}
		if limitAct.stopLimit {
			return nil, newErr(ErrorCodeDurationExceeded, "meeting reached maximum duration limit and stopped cleanly")
		}
		return s.recordTranscribedSegment(ctx, sess, speakerLabel, isOwner, startMS, endMS, &STTResult{
			Text:       text,
			Confidence: confidence,
			Unclear:    unclear,
			ProviderID: sttProvider,
			EgressZone: egressZone,
			CostMicros: costMicros,
		})
	}
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	if m.Status != StatusCapturing {
		return nil, newErr(ErrorCodeNotCapturing, "meeting is not capturing")
	}
	return s.persistSegment(ctx, &m, speakerLabel, isOwner, startMS, endMS, &STTResult{
		Text:       text,
		Confidence: confidence,
		Unclear:    unclear,
		ProviderID: sttProvider,
		EgressZone: egressZone,
		CostMicros: costMicros,
	})
}

func (s *Service) recordTranscribedSegment(ctx context.Context, sess *activeSession, speakerLabel string, isOwner bool, startMS, endMS int64, res *STTResult) (*TranscriptSegment, error) {
	cfg := s.Config()
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotCapturing, "meeting capture closed")
	}
	meeting := sess.meeting
	sess.mu.Unlock()

	seg, err := s.persistSegment(ctx, &meeting, speakerLabel, isOwner, startMS, endMS, res)
	if err != nil {
		return nil, err
	}

	now := s.clock()
	sess.mu.Lock()
	sess.costMicros += res.CostMicros
	sess.meeting.CostMicros = sess.costMicros
	costNow := sess.costMicros
	shouldWarnBudget := !sess.budgetWarned && cfg.MaxSessionCostMicros > 0 && costNow*100 >= cfg.MaxSessionCostMicros*80
	if shouldWarnBudget {
		sess.budgetWarned = true
	}
	overBudget := cfg.MaxSessionCostMicros > 0 && costNow >= cfg.MaxSessionCostMicros
	shouldRoll := s.synthesizer != nil && now.Sub(sess.lastRollingNotes) >= time.Duration(cfg.RollingNotesInterval)
	prevNotes := sess.rollingNotesMD
	prevSeq := sess.lastRollingSeq
	sess.mu.Unlock()

	_ = s.store.UpdateCostMicros(ctx, meeting.OwnerID, meeting.ID, costNow, now)

	if shouldWarnBudget {
		headroom := max(cfg.MaxSessionCostMicros-costNow, int64(0))
		s.publish(ctx, meeting.OwnerID, meeting.ID, FrameTypeBudgetWarning, map[string]any{
			"meeting_id":           meeting.ID,
			"kind":                 "cost",
			"cost_micros":          costNow,
			"max_cost_micros":      cfg.MaxSessionCostMicros,
			"cost_headroom_micros": headroom,
		})
	}
	if overBudget {
		s.stopForLimit(ctx, sess, StopReasonBudgetLimit)
		return seg, nil
	}
	if shouldRoll {
		s.refreshRollingNotes(ctx, sess, prevNotes, prevSeq)
	}
	return seg, nil
}

func (s *Service) persistSegment(ctx context.Context, meeting *Meeting, speakerLabel string, isOwner bool, startMS, endMS int64, res *STTResult) (*TranscriptSegment, error) {
	if strings.TrimSpace(speakerLabel) == "" {
		speakerLabel = "Speaker 1"
	}
	now := s.clock()
	_ = s.store.UpsertSpeaker(ctx, &Speaker{
		MeetingID:    meeting.ID,
		SpeakerLabel: speakerLabel,
		DisplayName:  speakerLabel,
		IsOwner:      isOwner,
		UpdatedAt:    now,
	})
	seg := TranscriptSegment{
		ID:           newID("mseg"),
		MeetingID:    meeting.ID,
		SpeakerLabel: speakerLabel,
		StartMS:      max(startMS, 0),
		EndMS:        max(endMS, startMS),
		Text:         res.Text,
		Confidence:   clampConfidence(res.Confidence),
		Unclear:      res.Unclear,
		STTProvider:  res.ProviderID,
		EgressZone:   res.EgressZone,
		CreatedAt:    now,
	}
	if err := s.store.InsertNextSegment(ctx, &seg); err != nil {
		return nil, err
	}
	s.publish(ctx, meeting.OwnerID, meeting.ID, FrameTypeSegment, seg)
	return &seg, nil
}

func clampConfidence(c float64) float64 {
	if c < 0 {
		return 0
	}
	if c > 1 {
		return 1
	}
	return c
}

func computeMaxExtensionsRemaining(startedAt time.Time, deadlineAt *time.Time) int {
	if deadlineAt == nil || deadlineAt.IsZero() {
		return 0
	}
	hardCap := startedAt.Add(HardMaxDuration)
	if !hardCap.After(*deadlineAt) {
		return 0
	}
	rem := hardCap.Sub(*deadlineAt)
	return int((rem + ExtensionStep - 1) / ExtensionStep)
}

type limitAction struct {
	warnDuration   bool
	stopLimit      bool
	elapsedSeconds int64
	maxSeconds     int64
	deadlineAt     time.Time
	canExtend      bool
	costMicros     int64
	maxCostMicros  int64
	meeting        Meeting
	handle         *CaptureHandle
	provider       CaptureProvider
}

func (s *Service) evalLimitsLocked(sess *activeSession, cfg *Config) limitAction {
	now := s.clock()
	maxDur := time.Duration(cfg.MaxDuration)
	if maxDur <= 0 {
		maxDur = 2 * time.Hour
	}
	deadline := sess.meeting.StartedAt.Add(maxDur)
	if sess.meeting.DeadlineAt != nil && !sess.meeting.DeadlineAt.IsZero() {
		deadline = *sess.meeting.DeadlineAt
	}
	elapsed := now.Sub(sess.meeting.StartedAt)
	totalLimit := deadline.Sub(sess.meeting.StartedAt)
	warnBefore := time.Duration(cfg.WarningBeforeLimit)
	act := limitAction{
		elapsedSeconds: int64(elapsed.Seconds()),
		maxSeconds:     int64(totalLimit.Seconds()),
		deadlineAt:     deadline,
		canExtend:      computeMaxExtensionsRemaining(sess.meeting.StartedAt, &deadline) > 0,
		costMicros:     sess.costMicros,
		maxCostMicros:  cfg.MaxSessionCostMicros,
		meeting:        sess.meeting,
	}
	if warnBefore > 0 && !sess.durationWarned && !now.Before(deadline.Add(-warnBefore)) {
		sess.durationWarned = true
		act.warnDuration = true
	}
	if !now.Before(deadline) {
		sess.closed = true
		sess.chunker.ZeroAndReset()
		act.stopLimit = true
		act.handle = sess.handle
		act.provider = sess.provider
	}
	return act
}

func (s *Service) executeLimitAction(ctx context.Context, act *limitAction) {
	if act == nil {
		return
	}
	if act.warnDuration {
		headroom := max(act.maxCostMicros-act.costMicros, int64(0))
		s.publish(ctx, act.meeting.OwnerID, act.meeting.ID, FrameTypeBudgetWarning, map[string]any{
			"meeting_id":           act.meeting.ID,
			"kind":                 "duration",
			"elapsed_seconds":      act.elapsedSeconds,
			"max_seconds":          act.maxSeconds,
			"deadline_at":          formatUTCNano(act.deadlineAt),
			"can_extend":           act.canExtend,
			"cost_micros":          act.costMicros,
			"max_cost_micros":      act.maxCostMicros,
			"cost_headroom_micros": headroom,
		})
	}
	if act.stopLimit {
		s.removeActive(act.meeting.ID)
		if act.provider != nil && act.handle != nil {
			_ = act.provider.Stop(ctx, act.handle, StopReasonDurationLimit)
		}
		s.diarizer.ResetSession(act.meeting.ID)
		now := s.clock()
		_ = s.store.UpdateMeetingStatus(ctx, act.meeting.OwnerID, act.meeting.ID, StatusStoppedLimit, StopReasonDurationLimit, &now, now)
		s.publish(ctx, act.meeting.OwnerID, act.meeting.ID, FrameTypeState, map[string]any{
			"meeting_id":  act.meeting.ID,
			"status":      StatusStoppedLimit,
			"stop_reason": StopReasonDurationLimit,
		})
		s.enqueueSynthesisAfterLimit(ctx, act.meeting.OwnerID, act.meeting.ID, StopReasonDurationLimit)
	}
}

func (s *Service) stopForLimit(ctx context.Context, sess *activeSession, reason string) {
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return
	}
	sess.closed = true
	sess.chunker.ZeroAndReset()
	handle := sess.handle
	provider := sess.provider
	meeting := sess.meeting
	sess.mu.Unlock()

	s.removeActive(meeting.ID)
	if provider != nil && handle != nil {
		_ = provider.Stop(ctx, handle, reason)
	}
	s.diarizer.ResetSession(meeting.ID)
	now := s.clock()
	_ = s.store.UpdateMeetingStatus(ctx, meeting.OwnerID, meeting.ID, StatusStoppedLimit, reason, &now, now)
	s.publish(ctx, meeting.OwnerID, meeting.ID, FrameTypeState, map[string]any{
		"meeting_id":  meeting.ID,
		"status":      StatusStoppedLimit,
		"stop_reason": reason,
	})
	s.enqueueSynthesisAfterLimit(ctx, meeting.OwnerID, meeting.ID, reason)
}

func (s *Service) enqueueSynthesisAfterLimit(ctx context.Context, ownerID, meetingID, reason string) {
	if s.durableStarter == nil {
		return
	}
	payload, err := json.Marshal(synthesisJobPayload{
		MeetingID:   meetingID,
		OwnerID:     ownerID,
		Reason:      reason,
		FinalStatus: StatusStoppedLimit,
	})
	if err != nil {
		return
	}
	_, _ = s.durableStarter.Start(ctx, durable.StartRequest{
		Handler: SynthesisHandlerName,
		Key:     "meeting_synth:" + meetingID,
		Payload: payload,
		Reuse:   durable.ReuseEnded,
	})
}

func (s *Service) PauseMeeting(ctx context.Context, ownerID, meetingID, reason string) (*PauseMeetingResult, error) {
	if strings.TrimSpace(reason) == "" {
		reason = PauseReasonManual
	}
	if !ValidPauseReason(reason) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid pause reason %q", reason)
	}
	sess, err := s.ensureActiveSession(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	now := s.clock()
	sess.mu.Lock()
	if sess.meeting.OwnerID != ownerID {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotFound, "meeting not found")
	}
	if sess.closed || sess.meeting.Status != StatusCapturing {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotCapturing, "meeting is not currently capturing")
	}
	sess.chunker.ZeroAndReset()
	handle := sess.handle
	provider := sess.provider
	sess.meeting.Status = StatusPaused
	sess.meeting.PausedAt = &now
	sess.meeting.PauseReason = reason
	sess.meeting.UpdatedAt = now
	sess.pauseReason = reason
	m := sess.meeting
	sess.mu.Unlock()

	if provider != nil && handle != nil {
		_ = provider.Stop(ctx, handle, "paused_"+reason)
	}
	if err := s.store.UpdatePauseState(ctx, ownerID, meetingID, StatusPaused, reason, &now, nil, now); err != nil {
		return nil, err
	}

	s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
		"meeting_id": meetingID,
		"status":     StatusPaused,
		"paused_at":  formatUTCNano(now),
	})

	res := &PauseMeetingResult{Meeting: m}
	if reason == PauseReasonLateJoiner {
		disc := s.GetDisclosure(ctx, m.Confidential, m.DisclosureLocale)
		res.Disclosure = &disc
	}
	return res, nil
}

func (s *Service) ResumeMeeting(ctx context.Context, ownerID, meetingID string, reconfirmed bool, disclosureHash string) (*Meeting, error) {
	cfg := s.Config()
	if !cfg.Enabled {
		return nil, newErr(ErrorCodeDisabled, "meetings module is disabled")
	}
	sess, err := s.ensureActiveSession(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	now := s.clock()
	sess.mu.Lock()
	if sess.meeting.OwnerID != ownerID {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotFound, "meeting not found")
	}
	if sess.closed || sess.meeting.Status != StatusPaused {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeConflict, "meeting is not paused")
	}
	pauseReason := sess.pauseReason
	pausedAt := sess.meeting.PausedAt
	m := sess.meeting
	sess.mu.Unlock()

	var lateReconfirmedAt *time.Time
	if pauseReason == PauseReasonLateJoiner {
		if !reconfirmed {
			return nil, newErr(ErrorCodeConsentRequired, "late-joiner reconfirmation is required before resuming")
		}
		disc := s.GetDisclosure(ctx, m.Confidential, m.DisclosureLocale)
		if strings.TrimSpace(disclosureHash) == "" || strings.TrimSpace(disclosureHash) != disc.DisclosureHash {
			return nil, newErr(ErrorCodeDisclosureStale, "disclosure notice has changed; re-read the updated disclosure before resuming")
		}
		lateReconfirmedAt = &now
	}

	var newHandle *CaptureHandle
	var provider CaptureProvider
	if m.ListenerKind == ListenerKindDeviceNode {
		if s.localCapture == nil {
			return nil, newErr(ErrorCodeUnavailable, "local device capture provider is not configured")
		}
		provider = s.localCapture
		h, startErr := provider.Start(ctx, &StartCaptureRequest{
			MeetingID:      m.ID,
			OwnerID:        ownerID,
			DeviceID:       m.ListenerDeviceID,
			DisclosureText: m.DisclosureText,
			Confidential:   m.Confidential,
		})
		if startErr != nil {
			return nil, startErr
		}
		newHandle = h
	}

	if pausedAt != nil && !pausedAt.IsZero() {
		gapStart := max(pausedAt.Sub(m.StartedAt).Milliseconds(), int64(0))
		gapEnd := max(now.Sub(m.StartedAt).Milliseconds(), gapStart)
		gapReason := GapReasonPausedManual
		switch pauseReason {
		case PauseReasonLateJoiner:
			gapReason = GapReasonPausedLateJoiner
		case PauseReasonPhoneCall:
			gapReason = GapReasonPausedPhoneCall
		}
		gap := MeetingGap{
			StartMS:    gapStart,
			EndMS:      gapEnd,
			DurationMS: gapEnd - gapStart,
			Reason:     gapReason,
			RecordedAt: now,
		}
		if gaps, gErr := s.store.AppendGap(ctx, ownerID, meetingID, gap, now); gErr == nil {
			m.Gaps = gaps
		}
		s.publish(ctx, ownerID, meetingID, FrameTypeGap, map[string]any{
			"meeting_id":  meetingID,
			"start_ms":    gap.StartMS,
			"end_ms":      gap.EndMS,
			"duration_ms": gap.DurationMS,
			"reason":      gap.Reason,
		})
	}

	if err := s.store.UpdatePauseState(ctx, ownerID, meetingID, StatusCapturing, "", nil, lateReconfirmedAt, now); err != nil {
		if provider != nil && newHandle != nil {
			_ = provider.Stop(ctx, newHandle, "resume_failed")
		}
		return nil, err
	}

	sess.mu.Lock()
	sess.meeting.Status = StatusCapturing
	sess.meeting.PausedAt = nil
	sess.meeting.PauseReason = ""
	if lateReconfirmedAt != nil {
		sess.meeting.LateJoinerReconfirmedAt = lateReconfirmedAt
	}
	sess.meeting.Gaps = m.Gaps
	sess.meeting.UpdatedAt = now
	sess.handle = newHandle
	sess.provider = provider
	sess.pauseReason = ""
	sess.lastHeartbeat = now
	updated := sess.meeting
	sess.mu.Unlock()

	s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
		"meeting_id":  meetingID,
		"status":      StatusCapturing,
		"deadline_at": formatNullableDeadline(updated.DeadlineAt),
	})
	return &updated, nil
}

func formatNullableDeadline(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return formatUTCNano(*t)
}

func (s *Service) ExtendMeeting(ctx context.Context, ownerID, meetingID string) (*ExtendMeetingResult, error) {
	cfg := s.Config()
	sess, err := s.ensureActiveSession(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	now := s.clock()
	sess.mu.Lock()
	if sess.meeting.OwnerID != ownerID {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotFound, "meeting not found")
	}
	if sess.closed || (sess.meeting.Status != StatusCapturing && sess.meeting.Status != StatusPaused) {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeNotCapturing, "meeting is not active")
	}
	hardCap := sess.meeting.StartedAt.Add(HardMaxDuration)
	curDeadline := sess.meeting.StartedAt.Add(time.Duration(cfg.MaxDuration))
	if sess.meeting.DeadlineAt != nil && !sess.meeting.DeadlineAt.IsZero() {
		curDeadline = *sess.meeting.DeadlineAt
	}
	if !hardCap.After(curDeadline) {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeMaxDurationReached, "meeting has reached the maximum 4-hour duration ceiling")
	}
	newDeadline := curDeadline.Add(ExtensionStep)
	if newDeadline.After(hardCap) {
		newDeadline = hardCap
	}
	newCount := sess.meeting.ExtensionCount + 1
	costNow := sess.costMicros
	startedAt := sess.meeting.StartedAt
	sess.mu.Unlock()

	if err := s.store.UpdateExtension(ctx, ownerID, meetingID, newDeadline, newCount, now); err != nil {
		return nil, err
	}

	sess.mu.Lock()
	sess.meeting.DeadlineAt = &newDeadline
	sess.meeting.ExtensionCount = newCount
	sess.meeting.UpdatedAt = now
	sess.durationWarned = false
	status := sess.meeting.Status
	sess.mu.Unlock()

	rem := computeMaxExtensionsRemaining(startedAt, &newDeadline)
	headroom := max(cfg.MaxSessionCostMicros-costNow, int64(0))
	s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
		"meeting_id":  meetingID,
		"status":      status,
		"deadline_at": formatUTCNano(newDeadline),
	})
	return &ExtendMeetingResult{
		MeetingID:              meetingID,
		DeadlineAt:             newDeadline,
		ExtensionCount:         newCount,
		MaxExtensionsRemaining: rem,
		CostMicros:             costNow,
		MaxCostMicros:          cfg.MaxSessionCostMicros,
		CostHeadroomMicros:     headroom,
	}, nil
}

func (s *Service) refreshRollingNotes(ctx context.Context, sess *activeSession, existing string, afterSeq int64) {
	sess.mu.Lock()
	meeting := sess.meeting
	sess.mu.Unlock()

	segs, err := s.store.ListSegments(ctx, meeting.OwnerID, meeting.ID, afterSeq+1, 200)
	if err != nil || len(segs) == 0 {
		return
	}
	ownerNotes := s.buildExistingNotesContext(ctx, meeting.ID, existing)
	snap, err := s.synthesizer.UpdateRollingNotes(ctx, &meeting, ownerNotes, segs)
	if err != nil || snap == nil {
		return
	}
	now := s.clock()
	note, found, _ := s.store.GetNote(ctx, meeting.ID)
	if !found || note == nil {
		note = &MeetingNote{MeetingID: meeting.ID}
	}
	note.RollingNotesMD = snap.RollingNotesMD
	note.UpdatedAt = now
	_ = s.store.UpsertNote(ctx, note)

	items, _ := s.store.ListNoteItems(ctx, meeting.ID, false)
	snap.Items = items

	sess.mu.Lock()
	sess.rollingNotesMD = snap.RollingNotesMD
	sess.lastRollingNotes = now
	sess.lastRollingSeq = segs[len(segs)-1].Seq
	sess.mu.Unlock()

	s.publish(ctx, meeting.OwnerID, meeting.ID, FrameTypeNotesDelta, map[string]any{
		"meeting_id":       meeting.ID,
		"rolling_notes_md": snap.RollingNotesMD,
		"items":            items,
		"updated_at":       formatUTCNano(now),
	})
}

func (s *Service) buildExistingNotesContext(ctx context.Context, meetingID, rollingMD string) string {
	items, err := s.store.ListNoteItems(ctx, meetingID, false)
	if err != nil || len(items) == 0 {
		return rollingMD
	}
	var b strings.Builder
	if strings.TrimSpace(rollingMD) != "" {
		b.WriteString(rollingMD)
		b.WriteString("\n")
	}
	for i := range items {
		it := &items[i]
		b.WriteString("- [")
		b.WriteString(string(it.Kind))
		b.WriteString("] ")
		b.WriteString(it.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *Service) TriggerRollingNotes(ctx context.Context, ownerID, meetingID string) (*RollingNotesSnapshot, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	if s.synthesizer == nil {
		return nil, newErr(ErrorCodeUnavailable, "synthesizer is not configured")
	}
	segs, err := s.store.ListSegments(ctx, ownerID, meetingID, 1, 500)
	if err != nil {
		return nil, err
	}
	existing := ""
	if note, found, _ := s.store.GetNote(ctx, meetingID); found && note != nil {
		existing = note.RollingNotesMD
	}
	existingContext := s.buildExistingNotesContext(ctx, meetingID, existing)
	snap, err := s.synthesizer.UpdateRollingNotes(ctx, &m, existingContext, segs)
	if err != nil {
		return nil, err
	}
	now := s.clock()
	note, found, _ := s.store.GetNote(ctx, meetingID)
	if !found || note == nil {
		note = &MeetingNote{MeetingID: meetingID}
	}
	note.RollingNotesMD = snap.RollingNotesMD
	note.UpdatedAt = now
	if err := s.store.UpsertNote(ctx, note); err != nil {
		return nil, err
	}
	items, _ := s.store.ListNoteItems(ctx, meetingID, false)
	snap.Items = items
	s.publish(ctx, ownerID, meetingID, FrameTypeNotesDelta, map[string]any{
		"meeting_id":       meetingID,
		"rolling_notes_md": snap.RollingNotesMD,
		"items":            items,
		"updated_at":       formatUTCNano(now),
	})
	return snap, nil
}

type synthesisJobPayload struct {
	MeetingID   string        `json:"meeting_id"`
	OwnerID     string        `json:"owner_id"`
	Reason      string        `json:"reason"`
	FinalStatus MeetingStatus `json:"final_status,omitempty"`
}

func (s *Service) StopMeeting(ctx context.Context, ownerID, meetingID, reason string) (*StopMeetingResult, error) {
	if strings.TrimSpace(reason) == "" {
		reason = StopReasonNormal
	}
	if reason != StopReasonNormal && reason != StopReasonParticipantObjection {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid stop reason %q", reason)
	}

	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}

	sess := s.removeActive(meetingID)
	if sess != nil {
		sess.mu.Lock()
		sess.closed = true
		sess.chunker.ZeroAndReset()
		handle := sess.handle
		provider := sess.provider
		sess.mu.Unlock()

		if provider != nil && handle != nil {
			_ = provider.Stop(ctx, handle, reason)
		}
	}
	s.diarizer.ResetSession(meetingID)

	now := s.clock()
	if reason == StopReasonParticipantObjection {
		if err := s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusStoppedObjection, reason, &now, now); err != nil {
			return nil, err
		}
		m.Status = StatusStoppedObjection
		m.StopReason = reason
		m.EndedAt = &now
		m.UpdatedAt = now
		s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
			"meeting_id":           meetingID,
			"status":               StatusStoppedObjection,
			"stop_reason":          reason,
			"disposition_required": true,
		})
		return &StopMeetingResult{
			Meeting:             m,
			DispositionRequired: true,
		}, nil
	}

	if err := s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusSynthesizing, reason, &now, now); err != nil {
		return nil, err
	}
	m.Status = StatusSynthesizing
	m.StopReason = reason
	m.EndedAt = &now
	m.UpdatedAt = now
	s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
		"meeting_id":  meetingID,
		"status":      StatusSynthesizing,
		"stop_reason": reason,
	})

	if s.durableStarter != nil {
		payload, mErr := json.Marshal(synthesisJobPayload{
			MeetingID:   meetingID,
			OwnerID:     ownerID,
			Reason:      reason,
			FinalStatus: StatusCompleted,
		})
		if mErr != nil {
			return nil, wrapError(ErrorCodeUnavailable, "marshal synthesis payload", mErr)
		}
		if _, sErr := s.durableStarter.Start(ctx, durable.StartRequest{
			Handler: SynthesisHandlerName,
			Key:     "meeting_synth:" + meetingID,
			Payload: payload,
			Reuse:   durable.ReuseEnded,
		}); sErr != nil {
			return nil, wrapError(ErrorCodeUnavailable, "enqueue durable synthesis job", sErr)
		}
		return &StopMeetingResult{Meeting: m}, nil
	}

	savedNote, savedDrafts, err := s.runSynthesis(ctx, ownerID, meetingID, reason, StatusCompleted)
	if err != nil {
		return nil, err
	}
	updated, gErr := s.store.GetMeeting(ctx, ownerID, meetingID)
	if gErr == nil {
		m = updated
	}
	return &StopMeetingResult{
		Meeting: m,
		Note:    savedNote,
		Drafts:  savedDrafts,
	}, nil
}

func (s *Service) HandleSynthesis(ctx context.Context, inv durable.Invocation) error {
	var job synthesisJobPayload
	if err := json.Unmarshal(inv.Payload(), &job); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "decode synthesis job payload", err)
	}
	finalStatus := job.FinalStatus
	if finalStatus == "" {
		finalStatus = StatusCompleted
	}
	_, _, err := s.runSynthesis(ctx, job.OwnerID, job.MeetingID, job.Reason, finalStatus)
	return err
}

func (s *Service) runSynthesis(ctx context.Context, ownerID, meetingID, reason string, finalStatus MeetingStatus) (*MeetingNote, []FollowUpDraft, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		if fault.HasCode(err, ErrorCodeNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	if m.Status == StatusCompleted || m.Status == StatusStoppedObjection {
		note, _, _ := s.store.GetNote(ctx, meetingID)
		drafts, _ := s.store.ListFollowUpDrafts(ctx, meetingID)
		return note, drafts, nil
	}

	var savedNote *MeetingNote
	var savedDrafts []FollowUpDraft

	if s.synthesizer != nil {
		segs, segErr := s.store.ListSegments(ctx, ownerID, meetingID, 1, 1000)
		if segErr != nil {
			return nil, nil, segErr
		}
		synth, drafts, synthErr := s.synthesizer.SynthesizePostMeeting(ctx, &m, segs)
		if synthErr != nil {
			now := s.clock()
			_ = s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusFailed, reason, m.EndedAt, now)
			errCode := string(ErrorCodeUnavailable)
			if c, ok := fault.CodeOf[ErrorCode](synthErr); ok {
				errCode = string(c)
			}
			s.publish(ctx, ownerID, meetingID, FrameTypeSynthesisReady, map[string]any{
				"meeting_id":  meetingID,
				"status":      StatusFailed,
				"draft_count": 0,
				"error_code":  errCode,
			})
			return nil, nil, synthErr
		}
		synthTime := s.clock()
		note, found, _ := s.store.GetNote(ctx, meetingID)
		if !found || note == nil {
			note = &MeetingNote{MeetingID: meetingID}
		}
		note.ExecutiveSummary = synth.ExecutiveSummary
		note.Decisions = synth.Decisions
		note.OpenQuestions = synth.OpenQuestions
		note.ActionItems = synth.ActionItems
		note.UnclearPassages = synth.UnclearPassages
		note.SynthesisModel = synth.Model
		note.SynthesizedAt = &synthTime
		note.UpdatedAt = synthTime
		if err := s.store.UpsertNote(ctx, note); err != nil {
			return nil, nil, err
		}
		savedNote = note

		aiItems := synthesisToNoteItems(meetingID, synth, synthTime)
		if err := s.store.ReplaceAISynthesizedNoteItems(ctx, meetingID, aiItems, synthTime); err != nil {
			return nil, nil, err
		}

		existingDrafts, _ := s.store.ListFollowUpDrafts(ctx, meetingID)
		if len(existingDrafts) == 0 {
			for i := range drafts {
				drafts[i].MeetingID = meetingID
				drafts[i].Status = FollowUpStatusDraft
				drafts[i].IsExternalSink = IsExternalSinkKind(drafts[i].Kind)
				if drafts[i].PayloadSHA256 == "" {
					drafts[i].PayloadSHA256 = ComputeDraftPayloadSHA256(drafts[i].Kind, drafts[i].Title, drafts[i].Recipients, drafts[i].Payload)
				}
				if err := s.store.InsertFollowUpDraft(ctx, &drafts[i]); err != nil {
					return nil, nil, err
				}
			}
			savedDrafts = drafts
		} else {
			savedDrafts = existingDrafts
		}
	}

	doneAt := s.clock()
	if err := s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, finalStatus, reason, m.EndedAt, doneAt); err != nil {
		return nil, nil, err
	}

	s.publish(ctx, ownerID, meetingID, FrameTypeSynthesisReady, map[string]any{
		"meeting_id":  meetingID,
		"status":      finalStatus,
		"draft_count": len(savedDrafts),
	})
	return savedNote, savedDrafts, nil
}

func synthesisToNoteItems(meetingID string, synth *MeetingSynthesis, now time.Time) []MeetingNoteItem {
	if synth == nil {
		return nil
	}
	items := make([]MeetingNoteItem, 0, len(synth.Decisions)+len(synth.ActionItems)+len(synth.OpenQuestions))
	for _, d := range synth.Decisions {
		items = append(items, MeetingNoteItem{
			ID:          newID("mni"),
			MeetingID:   meetingID,
			Kind:        NoteItemDecision,
			Text:        d.Summary,
			OwnerLabel:  d.Owner,
			SegmentSeq:  d.SegmentSeq,
			TimestampMS: d.TimestampMS,
			Uncertain:   d.Uncertain,
			ByOwner:     false,
			Revision:    1,
			UpdatedAt:   now,
		})
	}
	for _, a := range synth.ActionItems {
		items = append(items, MeetingNoteItem{
			ID:          newID("mni"),
			MeetingID:   meetingID,
			Kind:        NoteItemActionItem,
			Text:        a.Task,
			OwnerLabel:  a.Owner,
			DueDate:     a.DueDate,
			SegmentSeq:  a.SegmentSeq,
			TimestampMS: a.TimestampMS,
			Uncertain:   a.Uncertain,
			ByOwner:     false,
			Revision:    1,
			UpdatedAt:   now,
		})
	}
	for _, q := range synth.OpenQuestions {
		items = append(items, MeetingNoteItem{
			ID:          newID("mni"),
			MeetingID:   meetingID,
			Kind:        NoteItemOpenQuestion,
			Text:        q.Question,
			OwnerLabel:  q.AskedBy,
			SegmentSeq:  q.SegmentSeq,
			TimestampMS: q.TimestampMS,
			Uncertain:   q.Uncertain,
			ByOwner:     false,
			Revision:    1,
			UpdatedAt:   now,
		})
	}
	return items
}

func (s *Service) RehydrateOnStartup(ctx context.Context) (activeCount, synthCount int, err error) {
	activeMeetings, err := s.store.ListMeetingsByStatuses(ctx, StatusCapturing, StatusPaused)
	if err != nil {
		return 0, 0, err
	}
	now := s.clock()
	s.mu.Lock()
	for i := range activeMeetings {
		m := activeMeetings[i]
		if _, exists := s.active[m.ID]; exists {
			continue
		}
		lastHB := now
		if m.LastAudioAt != nil && !m.LastAudioAt.IsZero() {
			lastHB = *m.LastAudioAt
		}
		sess := &activeSession{
			meeting:          m,
			chunker:          NewAudioChunkerWithClock(s.clock),
			costMicros:       m.CostMicros,
			lastRollingNotes: now,
			lastHeartbeat:    lastHB,
			pauseReason:      m.PauseReason,
			seenChunks:       make(map[string]AudioChunkResult),
		}
		if m.ListenerKind == ListenerKindDeviceNode && s.localCapture != nil {
			sess.provider = s.localCapture
			sess.handle = &CaptureHandle{
				MeetingID: m.ID,
				OwnerID:   m.OwnerID,
				Mode:      CaptureModeLocalDevice,
				DeviceID:  m.ListenerDeviceID,
			}
		}
		s.active[m.ID] = sess
		activeCount++
	}
	s.mu.Unlock()

	synthMeetings, err := s.store.ListMeetingsByStatuses(ctx, StatusSynthesizing)
	if err != nil {
		return activeCount, 0, err
	}
	for i := range synthMeetings {
		m := synthMeetings[i]
		if s.durableStarter != nil {
			payload, mErr := json.Marshal(synthesisJobPayload{
				MeetingID:   m.ID,
				OwnerID:     m.OwnerID,
				Reason:      m.StopReason,
				FinalStatus: StatusCompleted,
			})
			if mErr == nil {
				if _, sErr := s.durableStarter.Start(ctx, durable.StartRequest{
					Handler: SynthesisHandlerName,
					Key:     "meeting_synth:" + m.ID,
					Payload: payload,
					Reuse:   durable.ReuseEnded,
				}); sErr == nil {
					synthCount++
				}
			}
		} else {
			if _, _, rErr := s.runSynthesis(ctx, m.OwnerID, m.ID, m.StopReason, StatusCompleted); rErr == nil {
				synthCount++
			}
		}
	}
	return activeCount, synthCount, nil
}

func (s *Service) SweepWatchdog(ctx context.Context) (sweptRAM, disconnectedBrowsers, stoppedLimits int) {
	cfg := s.Config()
	now := s.clock()

	s.mu.Lock()
	sessions := make([]*activeSession, 0, len(s.active))
	for _, sess := range s.active {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()

	for _, sess := range sessions {
		sess.mu.Lock()
		if sess.closed {
			sess.mu.Unlock()
			continue
		}
		if sess.chunker != nil && sess.chunker.SweepStale(now, ServerRAMMaxTTL) {
			sweptRAM++
		}
		if sess.meeting.Status != StatusCapturing {
			sess.mu.Unlock()
			continue
		}
		if sess.meeting.ListenerKind == ListenerKindBrowser && !sess.lastHeartbeat.IsZero() && now.Sub(sess.lastHeartbeat) > BrowserLeaseTTL {
			sess.closed = true
			sess.chunker.ZeroAndReset()
			m := sess.meeting
			lastHB := sess.lastHeartbeat
			sess.mu.Unlock()

			s.removeActive(m.ID)
			s.diarizer.ResetSession(m.ID)
			gapStart := max(lastHB.Sub(m.StartedAt).Milliseconds(), int64(0))
			gapEnd := max(now.Sub(m.StartedAt).Milliseconds(), gapStart)
			gap := MeetingGap{
				StartMS:    gapStart,
				EndMS:      gapEnd,
				DurationMS: gapEnd - gapStart,
				Reason:     GapReasonListenerDisconnected,
				RecordedAt: now,
			}
			_, _ = s.store.AppendGap(ctx, m.OwnerID, m.ID, gap, now)
			s.publish(ctx, m.OwnerID, m.ID, FrameTypeGap, map[string]any{
				"meeting_id":  m.ID,
				"start_ms":    gap.StartMS,
				"end_ms":      gap.EndMS,
				"duration_ms": gap.DurationMS,
				"reason":      gap.Reason,
			})
			_ = s.store.UpdateMeetingStatus(ctx, m.OwnerID, m.ID, StatusSynthesizing, StopReasonListenerDisconnected, &now, now)
			s.publish(ctx, m.OwnerID, m.ID, FrameTypeState, map[string]any{
				"meeting_id":  m.ID,
				"status":      StatusSynthesizing,
				"stop_reason": StopReasonListenerDisconnected,
			})
			if s.durableStarter != nil {
				if payload, mErr := json.Marshal(synthesisJobPayload{
					MeetingID:   m.ID,
					OwnerID:     m.OwnerID,
					Reason:      StopReasonListenerDisconnected,
					FinalStatus: StatusCompleted,
				}); mErr == nil {
					_, _ = s.durableStarter.Start(ctx, durable.StartRequest{
						Handler: SynthesisHandlerName,
						Key:     "meeting_synth:" + m.ID,
						Payload: payload,
						Reuse:   durable.ReuseEnded,
					})
				}
			} else {
				_, _, _ = s.runSynthesis(ctx, m.OwnerID, m.ID, StopReasonListenerDisconnected, StatusCompleted)
			}
			disconnectedBrowsers++
			continue
		}

		limitAct := s.evalLimitsLocked(sess, &cfg)
		sess.mu.Unlock()
		if limitAct.warnDuration || limitAct.stopLimit {
			s.executeLimitAction(ctx, &limitAct)
			if limitAct.stopLimit {
				stoppedLimits++
			}
		}
	}
	return sweptRAM, disconnectedBrowsers, stoppedLimits
}

func (s *Service) RunWatchdog(ctx context.Context) error {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.SweepWatchdog(ctx)
		}
	}
}

func (s *Service) ResolveObjectionDisposition(ctx context.Context, ownerID, meetingID, disposition string) (*ObjectionDispositionResult, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	if m.Status != StatusStoppedObjection {
		return nil, newErr(ErrorCodeConflict, "meeting is not awaiting objection disposition")
	}
	switch disposition {
	case DispositionPurgeAll:
		erased, err := s.EraseMeetingWithResult(ctx, ownerID, meetingID)
		if err != nil {
			return nil, err
		}
		return &ObjectionDispositionResult{
			MeetingID:       meetingID,
			Disposition:     DispositionPurgeAll,
			CloudDisclaimer: erased.CloudDisclaimer,
		}, nil
	case DispositionRetainSoFar:
		now := s.clock()
		if err := s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusCompleted, m.StopReason, m.EndedAt, now); err != nil {
			return nil, err
		}
		s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
			"meeting_id":  meetingID,
			"status":      StatusCompleted,
			"disposition": DispositionRetainSoFar,
		})
		return &ObjectionDispositionResult{
			MeetingID:   meetingID,
			Disposition: DispositionRetainSoFar,
		}, nil
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "invalid disposition %q", disposition)
	}
}

func (s *Service) ListMeetings(ctx context.Context, ownerID string, limit int) ([]Meeting, error) {
	return s.store.ListMeetingsFiltered(ctx, ownerID, limit, "", "")
}

func (s *Service) ListMeetingsFiltered(ctx context.Context, ownerID string, limit int, projectID, query string) ([]Meeting, error) {
	return s.store.ListMeetingsFiltered(ctx, ownerID, limit, projectID, query)
}

func (s *Service) UpdateMeeting(ctx context.Context, ownerID, meetingID string, req *UpdateMeetingRequest) (*Meeting, error) {
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "update meeting request is required")
	}
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	now := s.clock()
	title := m.Title
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if trimmed == "" {
			return nil, newErr(ErrorCodeInvalidArgument, "title must not be empty")
		}
		title = trimmed
	}
	projectID := m.ProjectID
	if req.ProjectID != nil {
		projectID = strings.TrimSpace(*req.ProjectID)
	}
	expiresAt := m.ExpiresAt
	clearNotified := false
	if req.ExtendRetentionDays != nil {
		days := *req.ExtendRetentionDays
		if days < 1 || days > 365 {
			return nil, newErr(ErrorCodeInvalidArgument, "extend_retention_days must be between 1 and 365")
		}
		target := now.Add(time.Duration(days) * 24 * time.Hour)
		maxAllowed := m.StartedAt.Add(maxRetentionDuration)
		if target.After(maxAllowed) {
			target = maxAllowed
		}
		if target.After(expiresAt) {
			expiresAt = target
			if expiresAt.After(now.Add(ExpiryNoticeWindow)) {
				clearNotified = true
			}
		}
	}
	if err := s.store.UpdateMeetingFields(ctx, ownerID, meetingID, title, projectID, expiresAt, clearNotified, now); err != nil {
		return nil, err
	}
	updated, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

func (s *Service) GetMeetingDetail(ctx context.Context, ownerID, meetingID string) (*MeetingDetail, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	note, _, err := s.store.GetNote(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	noteItems, err := s.store.ListNoteItems(ctx, meetingID, false)
	if err != nil {
		return nil, err
	}
	speakers, err := s.store.ListSpeakers(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	drafts, err := s.store.ListFollowUpDrafts(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	cfg := s.Config()
	return &MeetingDetail{
		Meeting:                m,
		Note:                   note,
		NoteItems:              noteItems,
		Speakers:               speakers,
		Drafts:                 drafts,
		Gaps:                   m.Gaps,
		EgressProviders:        m.EgressProviders,
		CostMicros:             m.CostMicros,
		MaxCostMicros:          cfg.MaxSessionCostMicros,
		DeadlineAt:             m.DeadlineAt,
		ExtensionCount:         m.ExtensionCount,
		MaxExtensionsRemaining: computeMaxExtensionsRemaining(m.StartedAt, m.DeadlineAt),
	}, nil
}

func (s *Service) GetTranscript(ctx context.Context, ownerID, meetingID string, fromSeq int64, limit int) ([]TranscriptSegment, error) {
	return s.store.ListSegments(ctx, ownerID, meetingID, fromSeq, limit)
}

func (s *Service) SearchTranscripts(ctx context.Context, ownerID, query string, limit int) ([]SearchHit, error) {
	return s.store.SearchSegments(ctx, ownerID, query, limit)
}

func (s *Service) CreateNoteItem(ctx context.Context, ownerID, meetingID string, req *CreateNoteItemRequest) (*MeetingNoteItem, error) {
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "create note item request is required")
	}
	if _, err := s.store.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return nil, err
	}
	now := s.clock()
	item := MeetingNoteItem{
		ID:          newID("mni"),
		MeetingID:   meetingID,
		Kind:        req.Kind,
		Text:        strings.TrimSpace(req.Text),
		OwnerLabel:  strings.TrimSpace(req.OwnerLabel),
		DueDate:     strings.TrimSpace(req.DueDate),
		SegmentSeq:  req.SegmentSeq,
		TimestampMS: req.TimestampMS,
		ByOwner:     true,
		Deleted:     false,
		Revision:    1,
		UpdatedAt:   now,
	}
	if err := s.store.InsertNoteItem(ctx, &item); err != nil {
		return nil, err
	}
	s.publishNoteItemsDelta(ctx, ownerID, meetingID, now)
	return &item, nil
}

func (s *Service) UpdateNoteItem(ctx context.Context, ownerID, meetingID, itemID string, req *UpdateNoteItemRequest) (*MeetingNoteItem, error) {
	now := s.clock()
	updated, err := s.store.UpdateNoteItem(ctx, ownerID, meetingID, itemID, req, now)
	if err != nil {
		return nil, err
	}
	s.publishNoteItemsDelta(ctx, ownerID, meetingID, now)
	return &updated, nil
}

func (s *Service) DeleteNoteItem(ctx context.Context, ownerID, meetingID, itemID string) error {
	now := s.clock()
	if err := s.store.SoftDeleteNoteItem(ctx, ownerID, meetingID, itemID, now); err != nil {
		return err
	}
	s.publishNoteItemsDelta(ctx, ownerID, meetingID, now)
	return nil
}

func (s *Service) publishNoteItemsDelta(ctx context.Context, ownerID, meetingID string, now time.Time) {
	items, err := s.store.ListNoteItems(ctx, meetingID, false)
	if err != nil {
		return
	}
	s.publish(ctx, ownerID, meetingID, FrameTypeNotesDelta, map[string]any{
		"meeting_id": meetingID,
		"items":      items,
		"updated_at": formatUTCNano(now),
	})
}

func (s *Service) RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string) (Speaker, error) {
	return s.RenameSpeakerWithOwnerFlag(ctx, ownerID, meetingID, speakerLabel, displayName, nil)
}

func (s *Service) RenameSpeakerWithOwnerFlag(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string, isOwner *bool) (Speaker, error) {
	if strings.TrimSpace(speakerLabel) == "" || strings.TrimSpace(displayName) == "" {
		return Speaker{}, newErr(ErrorCodeInvalidArgument, "speaker_label and display_name are required")
	}
	return s.store.RenameSpeaker(ctx, ownerID, meetingID, strings.TrimSpace(speakerLabel), strings.TrimSpace(displayName), isOwner, s.clock())
}

func (s *Service) AskPrivateQuestion(ctx context.Context, ownerID, meetingID, question string) (*PrivateQAResponse, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	if s.synthesizer == nil {
		return nil, newErr(ErrorCodeUnavailable, "synthesizer is not configured")
	}
	segs, err := s.store.ListSegments(ctx, ownerID, meetingID, 1, 1000)
	if err != nil {
		return nil, err
	}
	resp, err := s.synthesizer.AnswerPrivateQuestion(ctx, &m, question, segs)
	if err != nil {
		return nil, err
	}
	s.publish(ctx, ownerID, meetingID, FrameTypeQAAnnotation, resp)
	return resp, nil
}

func (s *Service) UpdateFollowUpDraft(ctx context.Context, ownerID, meetingID, draftID string, req *UpdateFollowUpDraftRequest) (*FollowUpDraft, error) {
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "update draft request is required")
	}
	cur, err := s.store.GetFollowUpDraft(ctx, ownerID, meetingID, draftID)
	if err != nil {
		return nil, err
	}
	title := cur.Title
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if trimmed == "" {
			return nil, newErr(ErrorCodeInvalidArgument, "draft title must not be empty")
		}
		title = trimmed
	}
	recipients := cur.Recipients
	if req.Recipients != nil {
		recipients = req.Recipients
	}
	payload := cur.Payload
	if len(req.Payload) > 0 {
		if !json.Valid(req.Payload) {
			return nil, newErr(ErrorCodeInvalidArgument, "draft payload must be valid JSON")
		}
		payload = req.Payload
	}
	if req.Subject != nil || req.Body != nil {
		payloadMap := make(map[string]any)
		_ = json.Unmarshal(payload, &payloadMap)
		if req.Subject != nil {
			payloadMap["subject"] = strings.TrimSpace(*req.Subject)
		}
		if req.Body != nil {
			payloadMap["body"] = *req.Body
		}
		encoded, mErr := json.Marshal(payloadMap)
		if mErr != nil {
			return nil, wrapError(ErrorCodeInvalidArgument, "marshal updated draft payload", mErr)
		}
		payload = encoded
	}
	newHash := ComputeDraftPayloadSHA256(cur.Kind, title, recipients, payload)
	updated, prevToken, err := s.store.EditFollowUpDraft(ctx, ownerID, meetingID, draftID, title, recipients, payload, newHash, s.clock())
	if err != nil {
		return nil, err
	}
	if prevToken != "" {
		if boundGate, ok := s.approvalGate.(PayloadBoundApprovalGate); ok && boundGate != nil {
			_ = boundGate.CancelApproval(ctx, ownerID, prevToken)
		}
	}
	return &updated, nil
}

func (s *Service) RequestFollowUpSendApproval(ctx context.Context, ownerID, meetingID, draftID string) (*ApprovalReceipt, error) {
	draft, err := s.store.GetFollowUpDraft(ctx, ownerID, meetingID, draftID)
	if err != nil {
		return nil, err
	}
	if !draft.IsExternalSink {
		return nil, newErr(ErrorCodeInvalidArgument, "draft is not an external sink; use followup-apply")
	}
	if draft.Status == FollowUpStatusApplied || draft.Status == FollowUpStatusDismissed {
		return nil, errorf(ErrorCodeConflict, "follow-up draft is already %s", draft.Status)
	}
	if s.approvalGate == nil {
		return nil, newErr(ErrorCodeApprovalRequired, "approval gate is required to send external follow-ups")
	}
	payloadHash := ComputeDraftPayloadSHA256(draft.Kind, draft.Title, draft.Recipients, draft.Payload)
	subject, body := extractDraftSubjectBody(draft.Title, draft.Payload)
	receipt, err := s.approvalGate.RequestExternalFollowUpApproval(ctx, &ApprovalRequest{
		OwnerID:         ownerID,
		MeetingID:       meetingID,
		DraftID:         draftID,
		Kind:            draft.Kind,
		Title:           draft.Title,
		Recipients:      draft.Recipients,
		Subject:         subject,
		Body:            body,
		PayloadSHA256:   payloadHash,
		ExactDisplay:    true,
		NoStandingGrant: true,
		FreshApproval:   true,
	})
	if err != nil {
		return nil, wrapError(ErrorCodeApprovalRequired, "failed to open follow-up approval card", err)
	}
	if receipt == nil || strings.TrimSpace(receipt.TokenID) == "" {
		return nil, newErr(ErrorCodeApprovalRequired, "approval gate returned empty token")
	}
	if err := s.store.UpdateFollowUpDraft(ctx, draft.ID, FollowUpStatusDraft, receipt.TokenID, "", s.clock()); err != nil {
		return nil, err
	}
	receipt.PayloadSHA256 = payloadHash
	return receipt, nil
}

type followUpDispatchPayload struct {
	OwnerID         string `json:"owner_id"`
	MeetingID       string `json:"meeting_id"`
	DraftID         string `json:"draft_id"`
	ApprovalTokenID string `json:"approval_token_id"`
}

func (s *Service) MarkFollowUpApprovedAndEnqueue(ctx context.Context, ownerID, meetingID, draftID, approvalTokenID string) error {
	draft, err := s.store.GetFollowUpDraft(ctx, ownerID, meetingID, draftID)
	if err != nil {
		return err
	}
	if !draft.IsExternalSink {
		return newErr(ErrorCodeInvalidArgument, "draft is not an external sink; use followup-apply")
	}
	if draft.Status == FollowUpStatusApplied || draft.Status == FollowUpStatusDismissed {
		return nil
	}
	tokenID := strings.TrimSpace(approvalTokenID)
	boundToken := strings.TrimSpace(draft.ApprovalTokenID)
	if boundToken != "" && tokenID != "" && tokenID != boundToken {
		return newErr(ErrorCodeApprovalRequired, "approval_token_id does not match the approval card bound to this draft")
	}
	if tokenID == "" {
		tokenID = boundToken
	}
	if tokenID == "" {
		return newErr(ErrorCodeApprovalRequired, "fresh owner approval token is required before sending external follow-up")
	}
	currentHash := ComputeDraftPayloadSHA256(draft.Kind, draft.Title, draft.Recipients, draft.Payload)
	if draft.PayloadSHA256 != "" && draft.PayloadSHA256 != currentHash {
		return newErr(ErrorCodeDraftPayloadChanged, "draft payload changed after approval; re-approve the updated draft")
	}
	now := s.clock()
	if err := s.store.UpdateFollowUpDraft(ctx, draft.ID, FollowUpStatusApproved, tokenID, "", now); err != nil {
		return err
	}
	if s.durableStarter == nil {
		return nil
	}
	payload, err := json.Marshal(followUpDispatchPayload{
		OwnerID:         ownerID,
		MeetingID:       meetingID,
		DraftID:         draftID,
		ApprovalTokenID: tokenID,
	})
	if err != nil {
		return wrapError(ErrorCodeUnavailable, "marshal follow-up dispatch payload", err)
	}
	if _, err := s.durableStarter.Start(ctx, durable.StartRequest{
		Handler: FollowUpDispatchHandlerName,
		Key:     "meeting_followup:" + draft.ID + ":" + tokenID,
		Payload: payload,
		Reuse:   durable.ReuseEnded,
	}); err != nil {
		return wrapError(ErrorCodeUnavailable, "enqueue durable follow-up dispatch job", err)
	}
	return nil
}

func (s *Service) HandleFollowUpDispatch(ctx context.Context, inv durable.Invocation) error {
	var job followUpDispatchPayload
	if err := json.Unmarshal(inv.Payload(), &job); err != nil {
		return wrapError(ErrorCodeInvalidArgument, "decode follow-up dispatch payload", err)
	}
	_, err := s.SendApprovedFollowUp(ctx, job.OwnerID, job.MeetingID, job.DraftID, job.ApprovalTokenID)
	if fault.HasCode(err, ErrorCodeNotFound) || fault.HasCode(err, ErrorCodeConflict) {
		return nil
	}
	return err
}

func (s *Service) SendApprovedFollowUp(ctx context.Context, ownerID, meetingID, draftID, approvalTokenID string) (*FollowUpDraft, error) {
	draft, err := s.store.GetFollowUpDraft(ctx, ownerID, meetingID, draftID)
	if err != nil {
		return nil, err
	}
	if !draft.IsExternalSink {
		return nil, newErr(ErrorCodeInvalidArgument, "draft is not an external sink; use followup-apply")
	}
	if draft.Status == FollowUpStatusApplied || draft.Status == FollowUpStatusDismissed {
		return nil, errorf(ErrorCodeConflict, "follow-up draft is already %s", draft.Status)
	}
	tokenID := strings.TrimSpace(approvalTokenID)
	boundToken := strings.TrimSpace(draft.ApprovalTokenID)
	if boundToken != "" && tokenID != "" && tokenID != boundToken {
		return nil, newErr(ErrorCodeApprovalRequired, "approval_token_id does not match the approval card bound to this draft")
	}
	if tokenID == "" {
		tokenID = boundToken
	}
	if tokenID == "" {
		return nil, newErr(ErrorCodeApprovalRequired, "fresh owner approval token is required before sending external follow-up")
	}
	if s.approvalGate == nil {
		return nil, newErr(ErrorCodeApprovalRequired, "approval gate is not configured; refusing unapproved external send")
	}
	currentHash := ComputeDraftPayloadSHA256(draft.Kind, draft.Title, draft.Recipients, draft.Payload)
	if draft.PayloadSHA256 != "" && draft.PayloadSHA256 != currentHash {
		return nil, newErr(ErrorCodeDraftPayloadChanged, "draft payload changed after approval; re-approve the updated draft")
	}
	if boundGate, ok := s.approvalGate.(PayloadBoundApprovalGate); ok && boundGate != nil {
		approved, payloadMatches, vErr := boundGate.VerifyApprovalForPayload(ctx, ownerID, tokenID, currentHash)
		if vErr != nil {
			return nil, wrapError(ErrorCodeApprovalRequired, "verify follow-up approval failed", vErr)
		}
		if !payloadMatches {
			return nil, newErr(ErrorCodeDraftPayloadChanged, "draft payload does not match the approved payload digest")
		}
		if !approved {
			return nil, newErr(ErrorCodeApprovalRequired, "external follow-up approval token is not approved")
		}
	} else {
		approved, vErr := s.approvalGate.VerifyApproval(ctx, ownerID, tokenID)
		if vErr != nil || !approved {
			return nil, newErr(ErrorCodeApprovalRequired, "external follow-up approval token is not approved")
		}
	}
	if s.dispatcher == nil {
		return nil, newErr(ErrorCodeUnavailable, "follow-up dispatcher is not configured")
	}
	effectID, err := s.dispatcher.SendExternal(ctx, ownerID, &draft)
	if err != nil {
		_ = s.store.UpdateFollowUpDraft(ctx, draft.ID, FollowUpStatusFailed, tokenID, "", s.clock())
		return nil, wrapError(ErrorCodeUnavailable, "external follow-up dispatch failed", err)
	}
	now := s.clock()
	if err := s.store.UpdateFollowUpDraft(ctx, draft.ID, FollowUpStatusApplied, tokenID, effectID, now); err != nil {
		return nil, err
	}
	draft.Status = FollowUpStatusApplied
	draft.ApprovalTokenID = tokenID
	draft.EffectIntentID = effectID
	draft.UpdatedAt = now
	return &draft, nil
}

func (s *Service) ApplyOwnerFollowUp(ctx context.Context, ownerID, meetingID, draftID string) (*FollowUpDraft, error) {
	draft, err := s.store.GetFollowUpDraft(ctx, ownerID, meetingID, draftID)
	if err != nil {
		return nil, err
	}
	if draft.IsExternalSink {
		return nil, newErr(ErrorCodeApprovalRequired, "external sink drafts must use followup-send with fresh owner approval")
	}
	if draft.Status == FollowUpStatusApplied || draft.Status == FollowUpStatusDismissed {
		return nil, errorf(ErrorCodeConflict, "follow-up draft is already %s", draft.Status)
	}
	if s.dispatcher == nil {
		return nil, newErr(ErrorCodeUnavailable, "follow-up dispatcher is not configured")
	}
	effectID, err := s.dispatcher.ApplyOwnerItem(ctx, ownerID, &draft)
	if err != nil {
		_ = s.store.UpdateFollowUpDraft(ctx, draft.ID, FollowUpStatusFailed, "", "", s.clock())
		return nil, wrapError(ErrorCodeUnavailable, "owner follow-up apply failed", err)
	}
	now := s.clock()
	if err := s.store.UpdateFollowUpDraft(ctx, draft.ID, FollowUpStatusApplied, "", effectID, now); err != nil {
		return nil, err
	}
	draft.Status = FollowUpStatusApplied
	draft.EffectIntentID = effectID
	draft.UpdatedAt = now
	return &draft, nil
}

func (s *Service) RecordMemoryLink(ctx context.Context, meetingID, targetKind, targetID string) error {
	return s.store.InsertMemoryLink(ctx, &MeetingMemoryLink{
		MeetingID:  meetingID,
		TargetKind: targetKind,
		TargetID:   targetID,
		CreatedAt:  s.clock(),
	})
}

func (s *Service) GetDeletePreview(ctx context.Context, ownerID, meetingID string) (*DeletePreviewResponse, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	segments, noteItems, drafts, speakers, err := s.store.GetDeleteCounts(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	links, err := s.store.ListMemoryLinks(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	linkedItems := make([]LinkedMemoryItem, 0, len(links))
	if insp, ok := s.memoryCleaner.(LinkedMemoryInspector); ok && insp != nil {
		if detailed, lErr := insp.ListLinkedMemory(ctx, ownerID, meetingID, links); lErr == nil {
			linkedItems = detailed
		}
	}
	if len(linkedItems) == 0 && len(links) > 0 {
		for _, l := range links {
			linkedItems = append(linkedItems, LinkedMemoryItem{
				Kind: l.TargetKind,
				ID:   l.TargetID,
			})
		}
	}
	providers := m.EgressProviders
	if providers == nil {
		providers = []EgressProviderInfo{}
	}
	return &DeletePreviewResponse{
		MeetingID:         m.ID,
		Title:             m.Title,
		SegmentCount:      segments,
		NoteItemCount:     noteItems,
		DraftCount:        drafts,
		SpeakerCount:      speakers,
		LinkedMemoryItems: linkedItems,
		CloudProviders:    providers,
		CloudDisclaimer:   formatCloudErasureDisclaimer(providers),
	}, nil
}

func (s *Service) EraseMeeting(ctx context.Context, ownerID, meetingID string) error {
	_, err := s.EraseMeetingWithResult(ctx, ownerID, meetingID)
	return err
}

func (s *Service) EraseMeetingWithResult(ctx context.Context, ownerID, meetingID string) (*EraseMeetingResult, error) {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	links, _ := s.store.ListMemoryLinks(ctx, meetingID)

	if sess := s.removeActive(meetingID); sess != nil {
		sess.mu.Lock()
		sess.closed = true
		sess.chunker.ZeroAndReset()
		handle := sess.handle
		provider := sess.provider
		sess.mu.Unlock()
		if provider != nil && handle != nil {
			_ = provider.Stop(ctx, handle, "erased")
		}
	}
	s.diarizer.ResetSession(meetingID)

	drafts, _ := s.store.ListFollowUpDrafts(ctx, meetingID)
	if boundGate, ok := s.approvalGate.(PayloadBoundApprovalGate); ok && boundGate != nil {
		for i := range drafts {
			if drafts[i].ApprovalTokenID != "" && drafts[i].Status == FollowUpStatusDraft {
				_ = boundGate.CancelApproval(ctx, ownerID, drafts[i].ApprovalTokenID)
			}
		}
	}

	deleted, err := s.store.DeleteMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	if !deleted {
		return nil, newErr(ErrorCodeNotFound, "meeting not found")
	}

	if insp, ok := s.memoryCleaner.(LinkedMemoryInspector); ok && insp != nil {
		if err := insp.EraseLinkedMemory(ctx, ownerID, meetingID, links); err != nil {
			s.logger.WarnContext(ctx, "erase meeting linked memory failed", "component", "meetings", "meeting_id", meetingID, "error_code", string(ErrorCodeStorageFailed))
		}
	} else if s.memoryCleaner != nil {
		if err := s.memoryCleaner.EraseMeetingMemory(ctx, ownerID, meetingID); err != nil {
			s.logger.WarnContext(ctx, "erase meeting memory failed", "component", "meetings", "meeting_id", meetingID, "error_code", string(ErrorCodeStorageFailed))
		}
	}

	if s.usageLogAnonymizer != nil {
		if err := s.usageLogAnonymizer.AnonymizeMeetingUsageLogs(ctx, ownerID, meetingID); err != nil {
			s.logger.WarnContext(ctx, "anonymize meeting usage logs failed", "component", "meetings", "meeting_id", meetingID, "error_code", string(ErrorCodeStorageFailed))
		}
	}

	s.logger.InfoContext(ctx, "meeting erased", "component", "meetings", "meeting_id", meetingID)

	return &EraseMeetingResult{
		MeetingID:       meetingID,
		Erased:          true,
		CloudDisclaimer: formatCloudErasureDisclaimer(m.EgressProviders),
	}, nil
}

func (s *Service) NotifyExpiringMeetings(ctx context.Context) (int, error) {
	now := s.clock()
	horizon := now.Add(ExpiryNoticeWindow)
	upcoming, err := s.store.ListExpiringSoonUnnotified(ctx, now, horizon, 100)
	if err != nil {
		return 0, err
	}
	notified := 0
	for i := range upcoming {
		m := upcoming[i]
		marked, mErr := s.store.MarkExpiryNotified(ctx, m.ID, now)
		if mErr != nil || !marked {
			continue
		}
		m.ExpiryNotifiedAt = &now
		if s.expiryNotifier != nil {
			if nErr := s.expiryNotifier.NotifyMeetingExpiring(ctx, &m); nErr != nil {
				s.logger.WarnContext(ctx, "emit meeting expiring update failed", "component", "meetings", "meeting_id", m.ID, "error_code", string(ErrorCodeUnavailable))
			}
		}
		notified++
	}
	return notified, nil
}

func (s *Service) ReapExpired(ctx context.Context) (int, error) {
	_, _ = s.NotifyExpiringMeetings(ctx)
	expired, err := s.store.ListExpiredMeetings(ctx, s.clock(), 100)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, ref := range expired {
		if err := s.EraseMeeting(ctx, ref.OwnerID, ref.ID); err == nil {
			count++
		}
	}
	return count, nil
}

func (s *Service) RunRetentionReaper(ctx context.Context) error {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if _, err := s.ReapExpired(ctx); err != nil {
				s.logger.WarnContext(ctx, "meetings retention sweep failed", "component", "meetings", "error_code", string(ErrorCodeStorageFailed))
			}
		}
	}
}

func (s *Service) ensureActiveSession(ctx context.Context, ownerID, meetingID string) (*activeSession, error) {
	if sess := s.getActive(meetingID); sess != nil {
		return sess, nil
	}
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return nil, err
	}
	if m.Status != StatusCapturing && m.Status != StatusPaused {
		return nil, newErr(ErrorCodeNotCapturing, "meeting is not active")
	}
	now := s.clock()
	lastHB := now
	if m.LastAudioAt != nil && !m.LastAudioAt.IsZero() {
		lastHB = *m.LastAudioAt
	}
	sess := &activeSession{
		meeting:          m,
		chunker:          NewAudioChunkerWithClock(s.clock),
		costMicros:       m.CostMicros,
		lastRollingNotes: now,
		lastHeartbeat:    lastHB,
		seenChunks:       make(map[string]AudioChunkResult),
	}
	if m.ListenerKind == ListenerKindDeviceNode && s.localCapture != nil {
		sess.provider = s.localCapture
		sess.handle = &CaptureHandle{
			MeetingID: m.ID,
			OwnerID:   m.OwnerID,
			Mode:      CaptureModeLocalDevice,
			DeviceID:  m.ListenerDeviceID,
		}
	}
	s.mu.Lock()
	if existing, ok := s.active[m.ID]; ok {
		s.mu.Unlock()
		return existing, nil
	}
	s.active[m.ID] = sess
	s.mu.Unlock()
	return sess, nil
}

func (s *Service) getActive(meetingID string) *activeSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active[meetingID]
}

func (s *Service) removeActive(meetingID string) *activeSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess := s.active[meetingID]
	delete(s.active, meetingID)
	return sess
}

func (s *Service) publish(ctx context.Context, ownerID, meetingID, eventType string, payload any) {
	if s.publisher == nil {
		return
	}
	_ = s.publisher.PublishMeetingEvent(ctx, &MeetingEvent{
		OwnerID:   ownerID,
		MeetingID: meetingID,
		Type:      eventType,
		Payload:   payload,
	})
}

func extractDraftSubjectBody(fallbackTitle string, payload json.RawMessage) (subject, body string) {
	var parsed struct {
		Subject string `json:"subject"`
		Body    string `json:"body"`
		Text    string `json:"text"`
	}
	_ = json.Unmarshal(payload, &parsed)
	subject = strings.TrimSpace(parsed.Subject)
	if subject == "" {
		subject = fallbackTitle
	}
	body = strings.TrimSpace(parsed.Body)
	if body == "" {
		body = strings.TrimSpace(parsed.Text)
	}
	if body == "" {
		body = string(payload)
	}
	return subject, body
}
