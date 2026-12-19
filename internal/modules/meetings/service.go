package meetings

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"
)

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
	closed           bool
}

type ServiceOptions struct {
	Config        Config
	Store         *Store
	LocalCapture  CaptureProvider
	BotCapture    CaptureProvider
	STTRouter     *STTRouter
	Diarizer      Diarizer
	Synthesizer   Synthesizer
	Calendar      CalendarCorrelator
	Publisher     EventPublisher
	ApprovalGate  ApprovalGate
	Dispatcher    FollowUpDispatcher
	MemoryCleaner MemoryCleaner
	AudioCleaner  AudioArtifactCleaner
	Clock         func() time.Time
	Logger        *slog.Logger
}

type Service struct {
	cfg           Config
	store         *Store
	localCapture  CaptureProvider
	botCapture    CaptureProvider
	stt           *STTRouter
	diarizer      Diarizer
	synthesizer   Synthesizer
	calendar      CalendarCorrelator
	publisher     EventPublisher
	approvalGate  ApprovalGate
	dispatcher    FollowUpDispatcher
	memoryCleaner MemoryCleaner
	audioCleaner  AudioArtifactCleaner
	clock         func() time.Time
	logger        *slog.Logger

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
		logger = slog.Default()
	}
	diarizer := opts.Diarizer
	if diarizer == nil {
		diarizer = NewAcousticDiarizer()
	}
	return &Service{
		cfg:           opts.Config,
		store:         opts.Store,
		localCapture:  opts.LocalCapture,
		botCapture:    opts.BotCapture,
		stt:           opts.STTRouter,
		diarizer:      diarizer,
		synthesizer:   opts.Synthesizer,
		calendar:      opts.Calendar,
		publisher:     opts.Publisher,
		approvalGate:  opts.ApprovalGate,
		dispatcher:    opts.Dispatcher,
		memoryCleaner: opts.MemoryCleaner,
		audioCleaner:  opts.AudioCleaner,
		clock:         clock,
		logger:        logger,
		active:        make(map[string]*activeSession),
	}, nil
}

func (s *Service) Config() Config {
	return s.cfg
}

func (s *Service) validateConsent(att *ConsentAttestation, ownerID string, now time.Time) (ConsentAttestation, error) {
	if att == nil {
		return ConsentAttestation{}, newErr(ErrorCodeConsentRequired, "consent attestation is required before starting meeting capture")
	}
	resolved := *att
	if strings.TrimSpace(resolved.JurisdictionMode) == "" {
		resolved.JurisdictionMode = s.cfg.DefaultJurisdictionMode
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

func (s *Service) StartMeeting(ctx context.Context, req *StartMeetingRequest) (*Meeting, error) {
	if !s.cfg.Enabled {
		return nil, newErr(ErrorCodeDisabled, "meetings module is disabled")
	}
	if req == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "start meeting request must not be nil")
	}
	ownerID := strings.TrimSpace(req.OwnerID)
	if ownerID == "" {
		return nil, newErr(ErrorCodeOwnerOnly, "owner_id is required")
	}
	if !ValidCaptureMode(req.CaptureMode) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid capture_mode %q", req.CaptureMode)
	}
	now := s.clock()
	consent, err := s.validateConsent(&req.Consent, ownerID, now)
	if err != nil {
		return nil, err
	}

	retainAudio := req.RetainAudio
	if req.Confidential {
		retainAudio = false
	}
	if retainAudio && !s.cfg.RetainAudioAllowed {
		return nil, newErr(ErrorCodeRetainAudioDisallowed, "retain_audio is disabled by configuration")
	}

	title := strings.TrimSpace(req.Title)
	agenda := strings.TrimSpace(req.Agenda)
	attendees := req.Attendees
	var calProvider, calEventRef string

	if s.calendar != nil {
		if calCtx, calErr := s.calendar.MatchEvent(ctx, ownerID, strings.TrimSpace(req.CalendarEventRef), now); calErr == nil && calCtx != nil {
			calProvider = calCtx.Provider
			calEventRef = calCtx.EventRef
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

	var provider CaptureProvider
	switch req.CaptureMode {
	case CaptureModeLocalDevice:
		provider = s.localCapture
	case CaptureModeVisibleBot:
		provider = s.botCapture
	}
	if provider == nil {
		return nil, errorf(ErrorCodeUnavailable, "capture provider for mode %q is not configured", req.CaptureMode)
	}

	meetingID := newID("mtg")
	handle, err := provider.Start(ctx, &StartCaptureRequest{
		MeetingID:    meetingID,
		OwnerID:      ownerID,
		OwnerName:    req.OwnerName,
		DeviceID:     req.DeviceID,
		MeetingURL:   req.MeetingURL,
		Confidential: req.Confidential,
	})
	if err != nil {
		return nil, err
	}

	retention := time.Duration(s.cfg.DefaultRetention)
	if req.Confidential {
		retention = time.Duration(s.cfg.ConfidentialRetention)
	}
	if retention <= 0 {
		retention = 90 * 24 * time.Hour
	}

	m := Meeting{
		ID:                 meetingID,
		OwnerID:            ownerID,
		AgentID:            agentID,
		Title:              title,
		Status:             StatusCapturing,
		CaptureMode:        req.CaptureMode,
		DeviceID:           handle.DeviceID,
		BotAdapterID:       handle.BotAdapter,
		MeetingURLRedacted: redactMeetingURL(req.MeetingURL),
		CalendarProvider:   calProvider,
		CalendarEventRef:   calEventRef,
		Agenda:             agenda,
		Attendees:          attendees,
		Confidential:       req.Confidential,
		RetainAudio:        retainAudio,
		Consent:            consent,
		Tainted:            true,
		StartedAt:          now,
		ExpiresAt:          now.Add(retention),
		CreatedAt:          now,
		UpdatedAt:          now,
	}

	if err := s.store.CreateMeeting(ctx, &m); err != nil {
		_ = provider.Stop(ctx, handle, "persist_failed")
		return nil, err
	}

	s.mu.Lock()
	s.active[m.ID] = &activeSession{
		meeting:          m,
		handle:           handle,
		provider:         provider,
		chunker:          NewAudioChunker(),
		lastRollingNotes: now,
	}
	s.mu.Unlock()

	s.publish(ctx, ownerID, m.ID, FrameTypeState, map[string]any{
		"meeting_id":   m.ID,
		"status":       m.Status,
		"capture_mode": m.CaptureMode,
		"confidential": m.Confidential,
		"started_at":   formatUTCNano(m.StartedAt),
	})
	return &m, nil
}

func (s *Service) IngestAudioFrame(ctx context.Context, ownerID, meetingID string, frame *DiarizedAudioFrame, forceFlush bool) (*TranscriptSegment, bool, error) {
	if frame == nil {
		return nil, false, newErr(ErrorCodeInvalidArgument, "audio frame must not be nil")
	}
	sess := s.getActive(meetingID)
	if sess == nil {
		return nil, false, newErr(ErrorCodeNotFound, "no active capturing meeting")
	}
	sess.mu.Lock()
	if sess.closed || sess.meeting.OwnerID != ownerID {
		sess.mu.Unlock()
		return nil, false, newErr(ErrorCodeConflict, "meeting is not actively capturing")
	}
	meeting := sess.meeting
	limitAct := s.evalLimitsLocked(sess)
	if limitAct.stopLimit {
		sess.mu.Unlock()
		s.executeLimitAction(ctx, &limitAct)
		return nil, false, newErr(ErrorCodeDurationExceeded, "meeting reached maximum duration limit and stopped cleanly")
	}
	speakerLabel, isOwner := s.diarizer.AssignSpeaker(ctx, meetingID, frame)
	chunk, ready := sess.chunker.Push(frame.Frame.PCM16, speakerLabel, isOwner, forceFlush)
	sess.mu.Unlock()
	if limitAct.warnDuration {
		s.executeLimitAction(ctx, &limitAct)
	}

	if !ready || len(chunk.PCM16) == 0 {
		return nil, false, nil
	}

	if s.stt == nil {
		return nil, false, newErr(ErrorCodeUnavailable, "STT router is not configured")
	}
	sttRes, err := s.stt.TranscribeChunk(ctx, &meeting, chunk.PCM16, chunk.EndMS-chunk.StartMS)
	clear(chunk.PCM16)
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
	if s.stt != nil && confidence < s.stt.minSegmentConfidence {
		if strings.TrimSpace(text) == "" {
			text = "[unclear — inaudible]"
		} else if !strings.HasPrefix(text, "[unclear") {
			text = "[unclear — " + text + "]"
		}
	}
	unclear := confidence < s.cfg.MinSegmentConfidence || strings.TrimSpace(text) == ""
	if unclear && strings.TrimSpace(text) == "" {
		text = "[unclear — inaudible]"
	}
	if egressZone == "" {
		egressZone = EgressZoneLocal
	}
	sess := s.getActive(meetingID)
	if sess != nil {
		sess.mu.Lock()
		if sess.closed || sess.meeting.OwnerID != ownerID {
			sess.mu.Unlock()
			return nil, newErr(ErrorCodeConflict, "meeting is not actively capturing")
		}
		limitAct := s.evalLimitsLocked(sess)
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
		return nil, newErr(ErrorCodeConflict, "meeting is not capturing")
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
	sess.mu.Lock()
	if sess.closed {
		sess.mu.Unlock()
		return nil, newErr(ErrorCodeConflict, "meeting capture closed")
	}
	meeting := sess.meeting
	sess.mu.Unlock()

	seg, err := s.persistSegment(ctx, &meeting, speakerLabel, isOwner, startMS, endMS, res)
	if err != nil {
		return nil, err
	}

	sess.mu.Lock()
	sess.costMicros += res.CostMicros
	costNow := sess.costMicros
	shouldWarnBudget := !sess.budgetWarned && s.cfg.MaxSessionCostMicros > 0 && costNow*100 >= s.cfg.MaxSessionCostMicros*80
	if shouldWarnBudget {
		sess.budgetWarned = true
	}
	overBudget := s.cfg.MaxSessionCostMicros > 0 && costNow >= s.cfg.MaxSessionCostMicros
	shouldRoll := s.synthesizer != nil && s.clock().Sub(sess.lastRollingNotes) >= time.Duration(s.cfg.RollingNotesInterval)
	prevNotes := sess.rollingNotesMD
	prevSeq := sess.lastRollingSeq
	sess.mu.Unlock()

	if shouldWarnBudget {
		s.publish(ctx, meeting.OwnerID, meeting.ID, FrameTypeBudgetWarning, map[string]any{
			"meeting_id":      meeting.ID,
			"kind":            "cost",
			"cost_micros":     costNow,
			"max_cost_micros": s.cfg.MaxSessionCostMicros,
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

type limitAction struct {
	warnDuration   bool
	stopLimit      bool
	elapsedSeconds int64
	maxSeconds     int64
	meeting        Meeting
	handle         *CaptureHandle
	provider       CaptureProvider
}

func (s *Service) evalLimitsLocked(sess *activeSession) limitAction {
	elapsed := s.clock().Sub(sess.meeting.StartedAt)
	maxDur := time.Duration(s.cfg.MaxDuration)
	warnBefore := time.Duration(s.cfg.WarningBeforeLimit)
	act := limitAction{
		elapsedSeconds: int64(elapsed.Seconds()),
		maxSeconds:     int64(maxDur.Seconds()),
		meeting:        sess.meeting,
	}
	if maxDur > 0 && warnBefore > 0 && !sess.durationWarned && elapsed >= maxDur-warnBefore {
		sess.durationWarned = true
		act.warnDuration = true
	}
	if maxDur > 0 && elapsed >= maxDur {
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
		s.publish(ctx, act.meeting.OwnerID, act.meeting.ID, FrameTypeBudgetWarning, map[string]any{
			"meeting_id":      act.meeting.ID,
			"kind":            "duration",
			"elapsed_seconds": act.elapsedSeconds,
			"max_seconds":     act.maxSeconds,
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
}

func (s *Service) refreshRollingNotes(ctx context.Context, sess *activeSession, existing string, afterSeq int64) {
	sess.mu.Lock()
	meeting := sess.meeting
	sess.mu.Unlock()

	segs, err := s.store.ListSegments(ctx, meeting.OwnerID, meeting.ID, afterSeq+1, 200)
	if err != nil || len(segs) == 0 {
		return
	}
	snap, err := s.synthesizer.UpdateRollingNotes(ctx, &meeting, existing, segs)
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

	sess.mu.Lock()
	sess.rollingNotesMD = snap.RollingNotesMD
	sess.lastRollingNotes = now
	sess.lastRollingSeq = segs[len(segs)-1].Seq
	sess.mu.Unlock()

	s.publish(ctx, meeting.OwnerID, meeting.ID, FrameTypeNotesDelta, snap)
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
	snap, err := s.synthesizer.UpdateRollingNotes(ctx, &m, existing, segs)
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
	s.publish(ctx, ownerID, meetingID, FrameTypeNotesDelta, snap)
	return snap, nil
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

	var savedNote *MeetingNote
	var savedDrafts []FollowUpDraft

	if s.synthesizer != nil {
		segs, segErr := s.store.ListSegments(ctx, ownerID, meetingID, 1, 1000)
		if segErr == nil {
			synth, drafts, synthErr := s.synthesizer.SynthesizePostMeeting(ctx, &m, segs)
			if synthErr != nil {
				_ = s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusFailed, reason, &now, s.clock())
				return nil, synthErr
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
				return nil, err
			}
			savedNote = note
			for i := range drafts {
				drafts[i].MeetingID = meetingID
				drafts[i].Status = FollowUpStatusDraft
				drafts[i].IsExternalSink = IsExternalSinkKind(drafts[i].Kind)
				if err := s.store.InsertFollowUpDraft(ctx, &drafts[i]); err != nil {
					return nil, err
				}
			}
			savedDrafts = drafts
		}
	}

	doneAt := s.clock()
	if err := s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusCompleted, reason, &now, doneAt); err != nil {
		return nil, err
	}
	m.Status = StatusCompleted
	m.UpdatedAt = doneAt

	s.publish(ctx, ownerID, meetingID, FrameTypeSynthesisReady, map[string]any{
		"meeting_id":  meetingID,
		"status":      StatusCompleted,
		"draft_count": len(savedDrafts),
	})
	return &StopMeetingResult{
		Meeting: m,
		Note:    savedNote,
		Drafts:  savedDrafts,
	}, nil
}

func (s *Service) ResolveObjectionDisposition(ctx context.Context, ownerID, meetingID, disposition string) error {
	m, err := s.store.GetMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return err
	}
	if m.Status != StatusStoppedObjection {
		return newErr(ErrorCodeConflict, "meeting is not awaiting objection disposition")
	}
	switch disposition {
	case DispositionPurgeAll:
		return s.EraseMeeting(ctx, ownerID, meetingID)
	case DispositionRetainSoFar:
		now := s.clock()
		if err := s.store.UpdateMeetingStatus(ctx, ownerID, meetingID, StatusCompleted, m.StopReason, m.EndedAt, now); err != nil {
			return err
		}
		s.publish(ctx, ownerID, meetingID, FrameTypeState, map[string]any{
			"meeting_id":  meetingID,
			"status":      StatusCompleted,
			"disposition": DispositionRetainSoFar,
		})
		return nil
	default:
		return errorf(ErrorCodeInvalidArgument, "invalid disposition %q", disposition)
	}
}

func (s *Service) ListMeetings(ctx context.Context, ownerID string, limit int) ([]Meeting, error) {
	return s.store.ListMeetings(ctx, ownerID, limit)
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
	speakers, err := s.store.ListSpeakers(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	drafts, err := s.store.ListFollowUpDrafts(ctx, meetingID)
	if err != nil {
		return nil, err
	}
	return &MeetingDetail{
		Meeting:  m,
		Note:     note,
		Speakers: speakers,
		Drafts:   drafts,
	}, nil
}

func (s *Service) GetTranscript(ctx context.Context, ownerID, meetingID string, fromSeq int64, limit int) ([]TranscriptSegment, error) {
	return s.store.ListSegments(ctx, ownerID, meetingID, fromSeq, limit)
}

func (s *Service) SearchTranscripts(ctx context.Context, ownerID, query string, limit int) ([]SearchHit, error) {
	return s.store.SearchSegments(ctx, ownerID, query, limit)
}

func (s *Service) RenameSpeaker(ctx context.Context, ownerID, meetingID, speakerLabel, displayName string) (Speaker, error) {
	if strings.TrimSpace(speakerLabel) == "" || strings.TrimSpace(displayName) == "" {
		return Speaker{}, newErr(ErrorCodeInvalidArgument, "speaker_label and display_name are required")
	}
	return s.store.RenameSpeaker(ctx, ownerID, meetingID, strings.TrimSpace(speakerLabel), strings.TrimSpace(displayName), s.clock())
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
	return receipt, nil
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
	approved, err := s.approvalGate.VerifyApproval(ctx, ownerID, tokenID)
	if err != nil || !approved {
		return nil, newErr(ErrorCodeApprovalRequired, "external follow-up approval token is not approved")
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

func (s *Service) EraseMeeting(ctx context.Context, ownerID, meetingID string) error {
	if _, err := s.store.GetMeeting(ctx, ownerID, meetingID); err != nil {
		return err
	}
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

	audioArtifactID, deleted, err := s.store.DeleteMeeting(ctx, ownerID, meetingID)
	if err != nil {
		return err
	}
	if !deleted {
		return newErr(ErrorCodeNotFound, "meeting not found")
	}
	if audioArtifactID != "" && s.audioCleaner != nil {
		if err := s.audioCleaner.DeleteAudioArtifact(ctx, audioArtifactID); err != nil {
			s.logger.WarnContext(ctx, "delete meeting audio artifact failed", "component", "meetings", "meeting_id", meetingID, "error", err)
		}
	}
	if s.memoryCleaner != nil {
		if err := s.memoryCleaner.EraseMeetingMemory(ctx, ownerID, meetingID); err != nil {
			s.logger.WarnContext(ctx, "erase meeting memory failed", "component", "meetings", "meeting_id", meetingID, "error", err)
		}
	}
	return nil
}

func (s *Service) ReapExpired(ctx context.Context) (int, error) {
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
				s.logger.WarnContext(ctx, "meetings retention sweep failed", "component", "meetings", "error", err)
			}
		}
	}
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
