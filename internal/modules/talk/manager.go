package talk

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/halt"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
)

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type ManagerDeps struct {
	Store             *SQLiteStore
	Config            Config
	SpeechConfig      speech.Config
	STT               speech.SpeechToTextPort
	TTS               speech.TextToSpeechPort
	RealtimePort      multimodal.RealtimeMultimodalPort
	RealtimePorts     map[string]multimodal.RealtimeMultimodalPort
	ToolExecutor      ToolExecutor
	TaintRecorder     SessionTaintRecorder
	UsageLedger       *usage.Ledger
	ModelDefinitionID string
	Turns             TurnSubmitter
	Hub               HubSubscriber
	ActivityPublisher ActivityPublisher
	OnBargeIn         func(talkID, sessionID string)
	HaltGate          HaltGate
	Now               func() time.Time
	Logger            *slog.Logger
}

type Manager struct {
	store         *SQLiteStore
	realtimeCfg   RealtimeConfig
	speechCfg     speech.Config
	stt           speech.SpeechToTextPort
	tts           speech.TextToSpeechPort
	realtimePort  multimodal.RealtimeMultimodalPort
	realtimePorts map[string]multimodal.RealtimeMultimodalPort
	toolExecutor  ToolExecutor
	taintRecorder SessionTaintRecorder
	usageLedger   *usage.Ledger
	modelDefID    string
	turns         TurnSubmitter
	hub           HubSubscriber
	activityPub   ActivityPublisher
	onBargeIn     func(talkID, sessionID string)
	haltGate      HaltGate
	now           func() time.Time
	logger        *slog.Logger

	mu       sync.Mutex
	sessions map[string]*TalkSession
}

var _ speech.RealtimeSpeechPort = (*Manager)(nil)

func NewManager(deps *ManagerDeps) (*Manager, error) {
	if deps == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "talk manager deps must not be nil")
	}
	if deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "talk manager requires a store")
	}
	now := deps.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	rtCfg := deps.Config.Realtime
	if strings.TrimSpace(rtCfg.Adapter) == "" {
		rtCfg = DefaultRealtimeConfig()
	}
	ports := make(map[string]multimodal.RealtimeMultimodalPort, len(deps.RealtimePorts)+1)
	for k, p := range deps.RealtimePorts {
		if p != nil && strings.TrimSpace(k) != "" {
			ports[strings.TrimSpace(k)] = p
		}
	}
	if deps.RealtimePort != nil {
		if name := strings.TrimSpace(deps.RealtimePort.Name()); name != "" {
			if _, exists := ports[name]; !exists {
				ports[name] = deps.RealtimePort
			}
		}
	}
	return &Manager{
		store:         deps.Store,
		realtimeCfg:   rtCfg,
		speechCfg:     deps.SpeechConfig,
		stt:           deps.STT,
		tts:           deps.TTS,
		realtimePort:  deps.RealtimePort,
		realtimePorts: ports,
		toolExecutor:  deps.ToolExecutor,
		taintRecorder: deps.TaintRecorder,
		usageLedger:   deps.UsageLedger,
		modelDefID:    strings.TrimSpace(deps.ModelDefinitionID),
		turns:         deps.Turns,
		hub:           deps.Hub,
		activityPub:   deps.ActivityPublisher,
		onBargeIn:     deps.OnBargeIn,
		haltGate:      deps.HaltGate,
		now:           now,
		logger:        logger,
		sessions:      map[string]*TalkSession{},
	}, nil
}

func (m *Manager) hasServerSTT() bool {
	if m == nil || m.stt == nil {
		return false
	}
	return strings.TrimSpace(m.speechCfg.STTProvider) != ""
}

func (m *Manager) hasServerTTS() bool {
	if m == nil || m.tts == nil {
		return false
	}
	return strings.TrimSpace(m.speechCfg.TTSProvider) != ""
}

type resolvedNegotiation struct {
	mode     string
	stt      string
	tts      string
	errCode  string
	errMsg   string
	fallback string
}

func (m *Manager) resolveEffective(modePref, ttsPref string) resolvedNegotiation {
	sttOK := m.hasServerSTT()
	ttsOK := m.hasServerTTS()
	var res resolvedNegotiation

	switch modePref {
	case "", ModeAuto:
		if sttOK {
			res.mode = ModeTwoWay
			res.stt = EffectiveServer
		} else {
			res.mode = ModeOnDevice
			res.stt = EffectiveDevice
		}
	case ModeTwoWay:
		if sttOK {
			res.mode = ModeTwoWay
			res.stt = EffectiveServer
		} else {
			res.mode = ModeOnDevice
			res.stt = EffectiveDevice
			res.errCode = "stt_unavailable"
			res.errMsg = "server speech-to-text is not configured; falling back to on-device recognition"
			res.fallback = FallbackOnDevice
		}
	default:
		res.mode = ModeOnDevice
		res.stt = EffectiveDevice
	}

	switch ttsPref {
	case "", TTSModeAuto:
		if ttsOK {
			res.tts = EffectiveServer
		} else {
			res.tts = EffectiveDevice
		}
	case TTSModeServer:
		if ttsOK {
			res.tts = EffectiveServer
		} else {
			res.tts = EffectiveDevice
			if res.errCode == "" {
				res.errCode = "tts_unavailable"
				res.errMsg = "server text-to-speech is not configured; falling back to device speech"
				res.fallback = FallbackDeviceTTS
			}
		}
	default:
		res.tts = EffectiveDevice
	}

	return res
}

func (m *Manager) Status(ctx context.Context, ownerID string) (StatusSummary, error) {
	if m == nil || m.store == nil {
		return StatusSummary{}, errorf(ErrorCodeUnavailable, "talk manager is unavailable")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	pref, err := m.store.GetPreference(ctx, ownerID)
	if err != nil {
		return StatusSummary{}, err
	}
	neg := m.resolveEffective(pref.Mode, pref.TTSMode)

	m.mu.Lock()
	active := 0
	visionActive := false
	activeWorkers := 0
	for _, sess := range m.sessions {
		if sess.OwnerID() == ownerID {
			active++
			if sess.VisionActive() {
				visionActive = true
			}
			activeWorkers += sess.ActiveWorkerCount()
		}
	}
	m.mu.Unlock()

	adapter := cmp.Or(pref.RealtimeAdapter, m.realtimeCfg.Adapter, multimodal.AdapterCascade)
	return StatusSummary{
		ActiveSessions:       active,
		STTProvider:          strings.TrimSpace(m.speechCfg.STTProvider),
		TTSProvider:          strings.TrimSpace(m.speechCfg.TTSProvider),
		STTConfigured:        m.hasServerSTT(),
		TTSConfigured:        m.hasServerTTS(),
		EffectiveDefaultMode: neg.mode,
		EffectiveDefaultSTT:  neg.stt,
		EffectiveDefaultTTS:  neg.tts,
		Adapter:              adapter,
		VisionActive:         visionActive,
		ActiveWorkers:        activeWorkers,
		Preference:           pref,
	}, nil
}

func (m *Manager) Configure(ctx context.Context, ownerID string, req *ConfigureRequest) (Preference, error) {
	if m == nil || m.store == nil {
		return Preference{}, errorf(ErrorCodeUnavailable, "talk manager is unavailable")
	}
	if req == nil {
		return Preference{}, errorf(ErrorCodeInvalidArgument, "configure request must not be nil")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	pref, err := m.store.GetPreference(ctx, ownerID)
	if err != nil {
		return Preference{}, err
	}
	if req.Mode != nil {
		pref.Mode = *req.Mode
	}
	if req.TTSMode != nil {
		pref.TTSMode = *req.TTSMode
	}
	if req.Voice != nil {
		pref.Voice = *req.Voice
	}
	if req.Speed != nil {
		pref.Speed = *req.Speed
	}
	if req.Language != nil {
		pref.Language = *req.Language
	}
	if req.WakeWordEnabled != nil {
		pref.WakeWordEnabled = *req.WakeWordEnabled
	}
	if req.WakePhrase != nil {
		pref.WakePhrase = *req.WakePhrase
	}
	if req.BargeInEnabled != nil {
		pref.BargeInEnabled = *req.BargeInEnabled
	}
	if req.VisionEnabled != nil {
		if *req.VisionEnabled && !m.realtimeCfg.VisionEnabled {
			return Preference{}, errorf(ErrorCodeVisionNotEnabled, "vision_enabled is disabled by server configuration")
		}
		pref.VisionEnabled = *req.VisionEnabled
	}
	if req.RealtimeAdapter != nil {
		pref.RealtimeAdapter = *req.RealtimeAdapter
	}
	return m.store.UpsertPreference(ctx, &pref)
}

func (m *Manager) ListSessions(ownerID string) []SessionSummary {
	if m == nil {
		return nil
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	m.mu.Lock()
	out := make([]SessionSummary, 0, len(m.sessions))
	for _, sess := range m.sessions {
		if sess.OwnerID() == ownerID {
			out = append(out, sess.Summary())
		}
	}
	m.mu.Unlock()
	slices.SortFunc(out, func(a, b SessionSummary) int {
		if !a.StartedAt.Equal(b.StartedAt) {
			if a.StartedAt.Before(b.StartedAt) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.TalkID, b.TalkID)
	})
	return out
}

func (m *Manager) StartSession(ctx context.Context, ownerID, deviceID string, req *StartPayload, sink FrameSink) (*TalkSession, error) {
	if m == nil || m.store == nil {
		return nil, errorf(ErrorCodeUnavailable, "talk manager is unavailable")
	}
	if sink == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "talk sink must not be nil")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	if m.haltGate != nil {
		if err := halt.Check(ctx, m.haltGate, ownerID); err != nil {
			return nil, err
		}
	}
	var startReq StartPayload
	if req != nil {
		startReq = *req
	}
	reqMode, err := ValidateMode(startReq.Mode)
	if err != nil {
		return nil, err
	}
	reqTTSMode, err := ValidateTTSMode(startReq.TTSMode)
	if err != nil {
		return nil, err
	}
	reqLang, err := ValidateLanguage(startReq.Language)
	if err != nil {
		return nil, err
	}
	reqVoice, err := ValidateVoice(startReq.Voice)
	if err != nil {
		return nil, err
	}
	reqAdapter, err := ValidateRealtimeAdapter(startReq.Adapter)
	if err != nil {
		return nil, err
	}
	if startReq.VisionEnabled && !m.realtimeCfg.VisionEnabled {
		return nil, errorf(ErrorCodeVisionNotEnabled, "live vision is disabled by server configuration")
	}
	sessionID := strings.TrimSpace(startReq.SessionID)
	if len(sessionID) > MaxSessionIDBytes {
		return nil, validationErr("session_id exceeds %d bytes", MaxSessionIDBytes)
	}
	agentID := cmp.Or(strings.TrimSpace(startReq.AgentID), "main")
	if len(agentID) > MaxAgentIDBytes {
		return nil, validationErr("agent_id exceeds %d bytes", MaxAgentIDBytes)
	}
	projectID := strings.TrimSpace(startReq.ProjectID)
	if len(projectID) > MaxAgentIDBytes {
		return nil, validationErr("project_id exceeds %d bytes", MaxAgentIDBytes)
	}

	pref, err := m.store.GetPreference(ctx, ownerID)
	if err != nil {
		return nil, err
	}

	modeChoice := reqMode
	if modeChoice == ModeAuto && pref.Mode != ModeAuto {
		modeChoice = pref.Mode
	}
	ttsChoice := reqTTSMode
	if ttsChoice == TTSModeAuto && pref.TTSMode != TTSModeAuto {
		ttsChoice = pref.TTSMode
	}
	voiceChoice := cmp.Or(reqVoice, pref.Voice, strings.TrimSpace(m.speechCfg.TTS.Voice))
	langChoice := reqLang
	if langChoice == "auto" && pref.Language != "" && pref.Language != "auto" {
		langChoice = pref.Language
	}
	speedChoice := pref.Speed
	if speedChoice < MinSpeed || speedChoice > MaxSpeed {
		speedChoice = DefaultSpeed
	}

	neg := m.resolveEffective(modeChoice, ttsChoice)
	if sessionID == "" {
		sessionID = "app/" + agentID + "/talk_" + randomHexID(8)
	}
	talkID := "talk_" + randomHexID(8)

	adapterChoice := cmp.Or(reqAdapter, pref.RealtimeAdapter, m.realtimeCfg.Adapter, multimodal.AdapterCascade)
	visionActive := startReq.VisionEnabled && m.realtimeCfg.VisionEnabled

	var selectedPort multimodal.RealtimeMultimodalPort
	if len(m.realtimePorts) > 0 {
		p, ok := m.realtimePorts[adapterChoice]
		switch {
		case ok:
			selectedPort = p
		case reqAdapter != "" || pref.RealtimeAdapter != "":
			return nil, errorf(ErrorCodeUnavailable, "realtime adapter "+adapterChoice+" is not configured")
		case m.realtimePort != nil:
			selectedPort = m.realtimePort
		default:
			return nil, errorf(ErrorCodeUnavailable, "realtime adapter "+adapterChoice+" is not configured")
		}
	} else {
		selectedPort = m.realtimePort
	}

	m.mu.Lock()
	if len(m.sessions) >= MaxActiveSessions {
		m.mu.Unlock()
		return nil, validationErr("maximum active talk sessions reached")
	}
	sess := newTalkSession(&sessionConfig{
		id:             talkID,
		ownerID:        ownerID,
		deviceID:       strings.TrimSpace(deviceID),
		sessionID:      sessionID,
		agentID:        agentID,
		projectID:      projectID,
		mode:           neg.mode,
		effectiveSTT:   neg.stt,
		effectiveTTS:   neg.tts,
		adapter:        adapterChoice,
		visionActive:   visionActive,
		realtimeCfg:    m.realtimeCfg,
		language:       langChoice,
		voice:          voiceChoice,
		speed:          speedChoice,
		bargeInEnabled: pref.BargeInEnabled,
		startedAt:      m.now().UTC(),
		sink:           sink,
		hub:            m.hub,
		activityPub:    m.activityPub,
		stt:            m.stt,
		tts:            m.tts,
		speechCfg:      m.speechCfg,
		realtimePort:   selectedPort,
		toolExecutor:   m.toolExecutor,
		taintRecorder:  m.taintRecorder,
		usageLedger:    m.usageLedger,
		modelDefID:     m.modelDefID,
		turns:          m.turns,
		clock:          m.now,
		logger:         m.logger,
		onBargeIn:      m.onBargeIn,
		onClosed:       m.removeSession,
	})
	m.sessions[talkID] = sess
	m.mu.Unlock()

	sess.start(ctx)
	sess.emitStarted(ctx)
	if neg.errCode != "" {
		sess.emitError(ctx, neg.errCode, neg.errMsg, neg.fallback)
	}
	sess.emitState(ctx, StateListening, sess.GenerationID(), "", false)
	return sess, nil
}

func (m *Manager) GetSession(ownerID, talkID string) (*TalkSession, error) {
	if m == nil {
		return nil, errorf(ErrorCodeUnavailable, "talk manager is unavailable")
	}
	ownerID = cmp.Or(strings.TrimSpace(ownerID), principal.OwnerID)
	talkID = strings.TrimSpace(talkID)
	if talkID == "" {
		return nil, validationErr("talk_id is required")
	}
	m.mu.Lock()
	sess := m.sessions[talkID]
	m.mu.Unlock()
	if sess == nil {
		return nil, notFoundErr("talk session not found")
	}
	if sess.OwnerID() != ownerID {
		return nil, errorf(ErrorCodeForbidden, "talk session belongs to another owner")
	}
	return sess, nil
}

func (m *Manager) EndSession(ctx context.Context, ownerID, talkID string) error {
	sess, err := m.GetSession(ownerID, talkID)
	if err != nil {
		return err
	}
	sess.Close(ctx, true)
	return nil
}

func (m *Manager) removeSession(talkID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	delete(m.sessions, talkID)
	m.mu.Unlock()
}

func (m *Manager) CloseAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	list := make([]*TalkSession, 0, len(m.sessions))
	for _, sess := range m.sessions {
		list = append(list, sess)
	}
	m.sessions = map[string]*TalkSession{}
	m.mu.Unlock()

	for _, sess := range list {
		sess.Stop()
	}
}

func (m *Manager) OpenStream(ctx context.Context, opts *speech.StreamOptions) (speech.SpeechStream, error) {
	if m == nil {
		return nil, errorf(ErrorCodeUnavailable, "talk manager is unavailable")
	}
	if !m.hasServerSTT() {
		return nil, speechUnavailableErr("realtime speech-to-text is not configured")
	}
	var effOpts speech.StreamOptions
	if opts != nil {
		effOpts = *opts
	}
	ownerID := cmp.Or(strings.TrimSpace(effOpts.Budget.PrincipalID), principal.OwnerID)
	agentID := cmp.Or(strings.TrimSpace(effOpts.Budget.AgentID), "main")
	sink := newRealtimeStreamSink()
	sess, err := m.StartSession(ctx, ownerID, "", &StartPayload{
		AgentID:  agentID,
		Mode:     ModeTwoWay,
		TTSMode:  TTSModeAuto,
		Language: effOpts.Language,
		Voice:    effOpts.Voice,
	}, sink)
	if err != nil {
		sink.close()
		return nil, err
	}
	return &realtimeSpeechStream{
		sess: sess,
		sink: sink,
	}, nil
}

type realtimeStreamSink struct {
	transcripts chan *speech.Transcript
	audio       chan speech.AudioFrame
	done        chan struct{}
	closeOnce   sync.Once
}

func newRealtimeStreamSink() *realtimeStreamSink {
	return &realtimeStreamSink{
		transcripts: make(chan *speech.Transcript, 32),
		audio:       make(chan speech.AudioFrame, 64),
		done:        make(chan struct{}),
	}
}

func (s *realtimeStreamSink) SendJSON(ctx context.Context, frame *turn.HubFrame) error {
	if frame == nil || frame.Type != FrameTypeTalkTranscript {
		return nil
	}
	var payload TranscriptPayload
	if err := json.Unmarshal(frame.Payload, &payload); err != nil {
		return err
	}
	tr := &speech.Transcript{
		Text: payload.Text,
	}
	select {
	case s.transcripts <- tr:
		return nil
	case <-s.done:
		return io.EOF
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *realtimeStreamSink) SendAudio(ctx context.Context, chunk AudioChunk) error {
	fr := speech.AudioFrame{
		PCM16:      chunk.PCM16,
		SampleRate: PCM16SampleRate,
		Channels:   PCM16Channels,
		Seq:        chunk.Seq,
		Gap:        chunk.Gap,
	}
	select {
	case s.audio <- fr:
		return nil
	case <-s.done:
		return io.EOF
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *realtimeStreamSink) close() {
	s.closeOnce.Do(func() {
		close(s.done)
	})
}

type realtimeSpeechStream struct {
	sess      *TalkSession
	sink      *realtimeStreamSink
	closeOnce sync.Once
}

func (r *realtimeSpeechStream) SendAudio(ctx context.Context, frame speech.AudioFrame) error {
	return r.sess.PushAudio(ctx, frame.PCM16, frame.Seq, frame.Gap, false)
}

func (r *realtimeSpeechStream) RecvTranscript(ctx context.Context) (*speech.Transcript, error) {
	select {
	case tr := <-r.sink.transcripts:
		return tr, nil
	case <-r.sink.done:
		return nil, io.EOF
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (r *realtimeSpeechStream) RecvAudio(ctx context.Context) (speech.AudioFrame, error) {
	select {
	case fr := <-r.sink.audio:
		return fr, nil
	case <-r.sink.done:
		return speech.AudioFrame{}, io.EOF
	case <-ctx.Done():
		return speech.AudioFrame{}, ctx.Err()
	}
}

func (r *realtimeSpeechStream) Close() error {
	r.closeOnce.Do(func() {
		r.sink.close()
		r.sess.Stop()
	})
	return nil
}

func randomHexID(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(buf)
}
