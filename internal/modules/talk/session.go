package talk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/turn"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	ttsQueueCapacity = 64
	sttQueueCapacity = 8
	sttCallTimeout   = 45 * time.Second
	ttsCallTimeout   = 45 * time.Second
)

type ttsJob struct {
	gen   uint64
	seq   uint32
	text  string
	final bool
}

type sessionConfig struct {
	id             string
	ownerID        string
	deviceID       string
	sessionID      string
	agentID        string
	projectID      string
	mode           string
	effectiveSTT   string
	effectiveTTS   string
	adapter        string
	visionActive   bool
	realtimeCfg    RealtimeConfig
	language       string
	voice          string
	speed          float64
	bargeInEnabled bool
	startedAt      time.Time
	sink           FrameSink
	hub            HubSubscriber
	activityPub    ActivityPublisher
	stt            speech.SpeechToTextPort
	tts            speech.TextToSpeechPort
	speechCfg      speech.Config
	realtimePort   multimodal.RealtimeMultimodalPort
	toolExecutor   ToolExecutor
	taintRecorder  SessionTaintRecorder
	usageLedger    *usage.Ledger
	modelDefID     string
	turns          TurnSubmitter
	clock          func() time.Time
	logger         *slog.Logger
	onBargeIn      func(talkID, sessionID string)
	onClosed       func(talkID string)
}

type TalkSession struct {
	id             string
	ownerID        string
	deviceID       string
	agentID        string
	projectID      string
	mode           string
	effectiveSTT   string
	effectiveTTS   string
	adapter        string
	realtimeCfg    RealtimeConfig
	language       string
	voice          string
	speed          float64
	bargeInEnabled bool
	startedAt      time.Time

	sink          FrameSink
	hub           HubSubscriber
	activityPub   ActivityPublisher
	viseme        *avatarVisemeTracker
	stt           speech.SpeechToTextPort
	tts           speech.TextToSpeechPort
	speechCfg     speech.Config
	realtimePort  multimodal.RealtimeMultimodalPort
	toolExecutor  ToolExecutor
	taintRecorder SessionTaintRecorder
	usageLedger   *usage.Ledger
	modelDefID    string
	turns         TurnSubmitter
	clock         func() time.Time
	logger        *slog.Logger
	onBargeIn     func(talkID, sessionID string)
	onClosed      func(talkID string)

	ttsQueue chan ttsJob
	sttQueue chan []byte

	mu                sync.Mutex
	sessionID         string
	state             State
	generationID      uint64
	liveGenerationID  uint64
	activeTurnID      string
	activeTurnGen     uint64
	activeTool        string
	runningTools      int
	workRunning       bool
	sawDelta          bool
	speakSeq          uint32
	audioSeq          uint32
	assistantAccum    strings.Builder
	vad               *VAD
	chunker           *SentenceChunker
	speakCancel       context.CancelFunc
	runCancel         context.CancelFunc
	hubSub            HubEventSubscription
	liveSession       multimodal.LiveSession
	visionActive      bool
	visionTainted     bool
	visionRing        []vision.EphemeralJPEG
	cameraBucket      *visionTokenBucket
	screenShareBucket *visionTokenBucket
	workers           map[string]*activeWorker
	usageSeq          uint64
	spentMicros       int64
	terminated        bool
	closed            bool
	onDetach          func()

	wg        sync.WaitGroup
	closeOnce sync.Once
}

func newTalkSession(cfg *sessionConfig) *TalkSession {
	clock := cfg.clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	logger := cfg.logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &TalkSession{
		id:               cfg.id,
		ownerID:          cfg.ownerID,
		deviceID:         cfg.deviceID,
		sessionID:        cfg.sessionID,
		agentID:          cmp.Or(strings.TrimSpace(cfg.agentID), "main"),
		projectID:        strings.TrimSpace(cfg.projectID),
		mode:             cfg.mode,
		effectiveSTT:     cfg.effectiveSTT,
		effectiveTTS:     cfg.effectiveTTS,
		adapter:          cfg.adapter,
		realtimeCfg:      cfg.realtimeCfg,
		language:         cfg.language,
		voice:            cfg.voice,
		speed:            cfg.speed,
		bargeInEnabled:   cfg.bargeInEnabled,
		startedAt:        cfg.startedAt.UTC(),
		sink:             cfg.sink,
		hub:              cfg.hub,
		activityPub:      cfg.activityPub,
		viseme:           newAvatarVisemeTracker(),
		stt:              cfg.stt,
		tts:              cfg.tts,
		speechCfg:        cfg.speechCfg,
		realtimePort:     cfg.realtimePort,
		toolExecutor:     cfg.toolExecutor,
		taintRecorder:    cfg.taintRecorder,
		usageLedger:      cfg.usageLedger,
		modelDefID:       cfg.modelDefID,
		turns:            cfg.turns,
		clock:            clock,
		logger:           logger,
		onBargeIn:        cfg.onBargeIn,
		onClosed:         cfg.onClosed,
		ttsQueue:         make(chan ttsJob, ttsQueueCapacity),
		sttQueue:         make(chan []byte, sttQueueCapacity),
		state:            StateListening,
		generationID:     1,
		liveGenerationID: 1,
		vad:              NewVAD(DefaultVADConfig()),
		chunker:          NewSentenceChunker(DefaultChunkRunes),
		visionActive:     cfg.visionActive,
		visionRing:       make([]vision.EphemeralJPEG, 0, defaultVisionRingCapacity),
		workers:          map[string]*activeWorker{},
	}
}

func (s *TalkSession) start(parentCtx context.Context) {
	runCtx, cancel := context.WithCancel(parentCtx)
	var sub HubEventSubscription
	if s.hub != nil {
		sub = s.hub.Subscribe(runCtx, s.ownerID)
	}

	s.mu.Lock()
	s.runCancel = cancel
	s.hubSub = sub
	s.mu.Unlock()

	if sub != nil {
		s.wg.Add(1)
		go s.runHubLoop(runCtx, sub)
	}
	s.wg.Add(1)
	go s.runTTSLoop(runCtx)
	s.wg.Add(1)
	go s.runSTTLoop(runCtx)
	s.startRealtime(runCtx)
}

func (s *TalkSession) ID() string {
	return s.id
}

func (s *TalkSession) OwnerID() string {
	return s.ownerID
}

func (s *TalkSession) IsClosed() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed || s.terminated
}

func (s *TalkSession) onSessionClosed(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	if s.closed || s.terminated {
		s.mu.Unlock()
		fn()
		return
	}
	s.onDetach = fn
	s.mu.Unlock()
}

func (s *TalkSession) triggerDetach() {
	if s == nil {
		return
	}
	s.mu.Lock()
	fn := s.onDetach
	s.onDetach = nil
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (s *TalkSession) GenerationID() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generationID
}

func (s *TalkSession) Summary() SessionSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SessionSummary{
		TalkID:       s.id,
		SessionID:    s.sessionID,
		DeviceID:     s.deviceID,
		State:        s.state,
		Mode:         s.mode,
		EffectiveSTT: s.effectiveSTT,
		EffectiveTTS: s.effectiveTTS,
		WorkRunning:  s.workRunning,
		StartedAt:    s.startedAt,
	}
}

func (s *TalkSession) StartedPayload() StartedPayload {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StartedPayload{
		TalkID:       s.id,
		SessionID:    s.sessionID,
		Mode:         s.mode,
		EffectiveSTT: s.effectiveSTT,
		EffectiveTTS: s.effectiveTTS,
		GenerationID: s.generationID,
		Adapter:      s.adapter,
		VisionActive: s.visionActive,
	}
}

func (s *TalkSession) HandleUtterance(ctx context.Context, payload *UtterancePayload) error {
	if payload == nil {
		return validationErr("utterance payload is required")
	}
	if payload.Final != nil && !*payload.Final {
		return nil
	}
	return s.submitUtterance(ctx, payload.Text, payload.Language, payload.DeliveryMode)
}

func (s *TalkSession) submitUtterance(ctx context.Context, rawText, lang, deliveryModeRaw string) error {
	text, _ := speech.SanitizeTranscript(rawText)
	if text == "" {
		return validationErr("utterance text must not be empty")
	}
	var deliveryMode turn.DeliveryMode
	if trimmed := strings.TrimSpace(deliveryModeRaw); trimmed != "" {
		parsed, ok := turn.ParseDeliveryMode(trimmed)
		if !ok {
			return validationErr("invalid delivery_mode %q", deliveryModeRaw)
		}
		deliveryMode = parsed
	} else {
		deliveryMode = turn.DeliveryModeSteer
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	if s.speakCancel != nil {
		s.speakCancel()
		s.speakCancel = nil
	}
	s.drainTTSQueueLocked()
	s.generationID++
	gen := s.generationID
	s.activeTurnGen = gen
	s.activeTurnID = ""
	s.sawDelta = false
	s.speakSeq = 0
	s.assistantAccum.Reset()
	s.chunker.Reset()
	s.state = StateThinking
	s.workRunning = true
	s.runningTools = 0
	s.activeTool = ""
	sessionID := s.sessionID
	agentID := s.agentID
	visionTainted := s.visionTainted
	if trimmedLang := strings.TrimSpace(lang); trimmedLang != "" {
		s.language = trimmedLang
	}
	s.mu.Unlock()

	s.emitTranscript(ctx, "user", text, true, gen)
	s.emitState(ctx, StateThinking, gen, "", true)

	if s.turns == nil {
		s.mu.Lock()
		s.workRunning = false
		s.activeTurnGen = 0
		s.state = StateListening
		s.mu.Unlock()
		s.emitError(ctx, string(ErrorCodeUnavailable), "turn runtime is unavailable", FallbackTextOnly)
		s.emitState(ctx, StateListening, gen, "", false)
		return errorf(ErrorCodeUnavailable, "turn runtime is unavailable")
	}

	turnReq := &TurnRequest{
		OwnerID:      s.ownerID,
		SessionID:    sessionID,
		AgentID:      agentID,
		ProjectID:    s.projectID,
		Text:         text,
		DeliveryMode: deliveryMode,
	}
	if visionTainted {
		turnReq.InputTainted = true
		turnReq.InputTaintSource = turn.TaintSourceLiveVision
		turnReq.InputTaintDetail = "live_vision_session"
	}
	subRes, err := s.turns.Submit(ctx, turnReq)
	if err != nil {
		s.mu.Lock()
		if s.generationID == gen {
			s.workRunning = false
			s.activeTurnGen = 0
			s.state = StateListening
		}
		s.mu.Unlock()
		code := string(ErrorCodeUnavailable)
		if fc, ok := fault.CodeString(err); ok && fc != "" {
			code = fc
		}
		s.emitError(ctx, code, err.Error(), FallbackTextOnly)
		s.emitState(ctx, StateListening, gen, "", false)
		return err
	}

	s.mu.Lock()
	if subRes.SessionID != "" {
		s.sessionID = subRes.SessionID
	}
	if s.activeTurnGen == gen {
		s.activeTurnID = subRes.TurnID
	}
	s.mu.Unlock()
	return nil
}

func (s *TalkSession) HandleBargeIn(ctx context.Context, payload *BargeInPayload) error {
	if payload == nil {
		return validationErr("barge_in payload is required")
	}
	action, err := ValidateBargeInAction(payload.Action)
	if err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	if payload.GenerationID >= s.generationID {
		s.generationID = payload.GenerationID + 1
	} else {
		s.generationID++
	}
	newGen := s.generationID
	if newGen > s.liveGenerationID {
		s.liveGenerationID = newGen
	} else {
		s.liveGenerationID++
	}
	s.activeTurnGen = 0
	s.speakSeq = 0
	s.chunker.Reset()
	if s.speakCancel != nil {
		s.speakCancel()
		s.speakCancel = nil
	}
	s.drainTTSQueueLocked()

	sessionID := s.sessionID
	var cancelledWorkers []struct {
		callID   string
		gen      uint64
		toolName string
		cancel   context.CancelFunc
	}
	for _, w := range s.workers {
		if w == nil || w.cancelled {
			continue
		}
		if action != BargeInCancelTurn && !strings.HasPrefix(w.toolName, "aura_desktop_") {
			continue
		}
		w.cancelled = true
		cancelledWorkers = append(cancelledWorkers, struct {
			callID   string
			gen      uint64
			toolName string
			cancel   context.CancelFunc
		}{
			callID:   w.callID,
			gen:      w.generationID,
			toolName: w.toolName,
			cancel:   w.cancel,
		})
	}
	remainingWorkers := 0
	for _, w := range s.workers {
		if w != nil && !w.cancelled {
			remainingWorkers++
		}
	}
	if action == BargeInCancelTurn {
		s.workRunning = false
		s.runningTools = 0
		s.activeTool = ""
		s.activeTurnID = ""
	} else if remainingWorkers == 0 && len(cancelledWorkers) > 0 {
		s.workRunning = false
		s.runningTools = 0
		s.activeTool = ""
	}
	workRunning := s.workRunning || remainingWorkers > 0
	activeTool := s.activeTool
	live := s.liveSession
	onBargeIn := s.onBargeIn
	s.state = StateListening
	s.mu.Unlock()

	for _, cw := range cancelledWorkers {
		if cw.cancel != nil {
			cw.cancel()
		}
	}
	if onBargeIn != nil {
		onBargeIn(s.id, sessionID)
	}
	for _, cw := range cancelledWorkers {
		s.emitWorkerStatus(ctx, cw.callID, cw.gen, cw.toolName, WorkerStateCancelled, "cancelled by owner barge-in")
	}

	if live != nil {
		if liveGen, intErr := live.Interrupt(ctx); intErr == nil && liveGen > 0 {
			s.mu.Lock()
			if liveGen > s.liveGenerationID {
				s.liveGenerationID = liveGen
			}
			if liveGen > s.generationID {
				s.generationID = liveGen
			}
			newGen = s.generationID
			s.mu.Unlock()
		}
	}
	s.emitAvatarVisemeSilence(ctx, newGen)
	s.emitAudioEnd(ctx, newGen)
	if action == BargeInCancelTurn && s.turns != nil && sessionID != "" {
		if _, cancelErr := s.turns.Cancel(ctx, sessionID); cancelErr != nil {
			s.logger.WarnContext(ctx, "talk cancel turn failed", "talk_id", s.id, "error", cancelErr.Error())
		}
	}
	s.emitState(ctx, StateListening, newGen, activeTool, workRunning)
	return nil
}

func (s *TalkSession) PushAudio(ctx context.Context, pcm16 []byte, seq uint32, gap, endOfUtterance bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return notFoundErr("talk session is closed")
	}
	live := s.liveSession
	if live != nil {
		s.mu.Unlock()
		return live.SendAudio(ctx, multimodal.PCM16Frame{
			PCM16:          pcm16,
			SampleRate:     PCM16SampleRate,
			Channels:       PCM16Channels,
			Seq:            seq,
			Gap:            gap,
			EndOfUtterance: endOfUtterance,
		})
	}
	utterance, triggered, _ := s.vad.Push(pcm16, endOfUtterance)
	effSTT := s.effectiveSTT
	hasSTT := s.stt != nil
	s.mu.Unlock()

	if !triggered || len(utterance) == 0 {
		return nil
	}
	if effSTT != EffectiveServer || !hasSTT {
		s.emitError(ctx, "stt_unavailable", "server speech-to-text is not configured", FallbackOnDevice)
		return speechUnavailableErr("server speech-to-text is not configured")
	}
	select {
	case s.sttQueue <- utterance:
	default:
		select {
		case <-s.sttQueue:
		default:
		}
		select {
		case s.sttQueue <- utterance:
		default:
		}
	}
	return nil
}

func (s *TalkSession) Stop() {
	s.closeOnce.Do(func() {
		s.stopLocked()
	})
}

func (s *TalkSession) Close(ctx context.Context, emitEnded bool) {
	s.closeOnce.Do(func() {
		gen := s.stopLocked()
		if emitEnded && ctx != nil && ctx.Err() == nil {
			s.emitState(ctx, StateEnded, gen, "", false)
		}
	})
}

func (s *TalkSession) stopLocked() uint64 {
	s.mu.Lock()
	s.closed = true
	s.state = StateEnded
	s.workRunning = false
	s.activeTurnGen = 0
	gen := s.generationID
	if s.speakCancel != nil {
		s.speakCancel()
		s.speakCancel = nil
	}
	workerCancels := make([]context.CancelFunc, 0, len(s.workers))
	for _, w := range s.workers {
		w.cancelled = true
		if w.cancel != nil {
			workerCancels = append(workerCancels, w.cancel)
		}
	}
	clear(s.workers)
	cancel := s.runCancel
	sub := s.hubSub
	live := s.liveSession
	s.liveSession = nil
	s.mu.Unlock()

	for _, wc := range workerCancels {
		wc()
	}
	if cancel != nil {
		cancel()
	}
	if live != nil {
		_ = live.Close()
	}
	if sub != nil {
		sub.Close()
	}
	s.wg.Wait()

	s.triggerDetach()
	if s.onClosed != nil {
		s.onClosed(s.id)
	}
	return gen
}

func (s *TalkSession) drainTTSQueueLocked() {
	for {
		select {
		case <-s.ttsQueue:
		default:
			return
		}
	}
}

func (s *TalkSession) currentGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generationID
}

func (s *TalkSession) runSTTLoop(runCtx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-runCtx.Done():
			return
		case pcm := <-s.sttQueue:
			if len(pcm) == 0 {
				continue
			}
			s.transcribeAndSubmit(runCtx, pcm)
		}
	}
}

func (s *TalkSession) transcribeAndSubmit(runCtx context.Context, pcm []byte) {
	if s.stt == nil {
		s.emitError(runCtx, "stt_unavailable", "server speech-to-text is not configured", FallbackOnDevice)
		return
	}
	wavBytes := EncodeWAVPCM16(pcm, PCM16SampleRate, PCM16Channels)
	s.mu.Lock()
	lang := s.language
	s.mu.Unlock()
	if strings.EqualFold(lang, "auto") {
		lang = ""
	}
	sttCtx, cancel := context.WithTimeout(runCtx, sttCallTimeout)
	tr, err := s.stt.Transcribe(sttCtx, &speech.AudioSource{
		Reader:     bytes.NewReader(wavBytes),
		MIMEType:   "audio/wav",
		FileName:   "utterance.wav",
		SizeBytes:  int64(len(wavBytes)),
		DurationMS: PCM16DurationMS(len(pcm)),
	}, &speech.TranscribeOptions{
		Language: lang,
		Budget: speech.BudgetContext{
			AgentID:        s.agentID,
			PrincipalID:    s.ownerID,
			PrincipalClass: "owner",
		},
	})
	cancel()
	if err != nil {
		if runCtx.Err() != nil {
			return
		}
		s.emitError(runCtx, "stt_failed", err.Error(), FallbackOnDevice)
		return
	}
	if tr == nil || strings.TrimSpace(tr.Text) == "" {
		s.mu.Lock()
		gen := s.generationID
		workRunning := s.workRunning
		activeTool := s.activeTool
		if !workRunning {
			s.state = StateListening
		}
		st := s.state
		s.mu.Unlock()
		s.emitState(runCtx, st, gen, activeTool, workRunning)
		return
	}
	_ = s.submitUtterance(runCtx, tr.Text, tr.Language, string(turn.DeliveryModeSteer))
}

func (s *TalkSession) runHubLoop(runCtx context.Context, sub HubEventSubscription) {
	defer s.wg.Done()
	frames := sub.Frames()
	for {
		select {
		case <-runCtx.Done():
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			s.handleHubFrame(runCtx, &frame)
		}
	}
}

func (s *TalkSession) handleHubFrame(ctx context.Context, frame *turn.HubFrame) {
	if frame == nil || frame.Stream != turn.HubStreamChat {
		return
	}
	s.mu.Lock()
	if s.closed || s.sessionID == "" || frame.SessionID != s.sessionID {
		s.mu.Unlock()
		return
	}
	if s.activeTurnID != "" && frame.TurnID != "" && frame.TurnID != s.activeTurnID {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()

	switch frame.Type {
	case turn.EventKindModelDelta, "turn.delta":
		delta, ok := turn.DecodeModelDelta(frame.Payload)
		if !ok || delta.Text == "" {
			return
		}
		s.handleDeltaText(ctx, delta.Text)
	case turn.EventKindToolStarted, turn.EventKindToolRequested:
		toolName := extractToolName(frame.Payload)
		s.handleToolStarted(ctx, toolName)
	case turn.EventKindToolCompleted, "tool.finished":
		s.handleToolCompleted(ctx)
	case "turn.message":
		s.handleTurnMessage(ctx, frame.Payload)
	case turn.EventKindMessageCompleted:
		var parsed struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(frame.Payload, &parsed) == nil && parsed.Text != "" {
			s.handleFallbackAssistantText(ctx, parsed.Text)
		}
	case turn.EventKindTurnCompleted:
		s.handleTurnCompleted(ctx)
	case turn.EventKindTurnFailed:
		msg := extractErrorMessage(frame.Payload, "turn failed")
		s.handleTurnTerminalError(ctx, msg)
	case turn.EventKindTurnCancelled:
		s.handleTurnCancelled(ctx)
	}
}

func (s *TalkSession) handleDeltaText(ctx context.Context, delta string) {
	s.mu.Lock()
	if s.activeTurnGen == 0 || s.activeTurnGen != s.generationID {
		s.mu.Unlock()
		return
	}
	gen := s.activeTurnGen
	s.sawDelta = true
	s.assistantAccum.WriteString(delta)
	chunks := s.chunker.Push(delta)
	jobs := make([]ttsJob, 0, len(chunks))
	for _, ch := range chunks {
		s.speakSeq++
		jobs = append(jobs, ttsJob{gen: gen, seq: s.speakSeq, text: ch})
	}
	s.mu.Unlock()

	for i := range jobs {
		s.emitTranscript(ctx, "assistant", jobs[i].text, false, gen)
		s.enqueueTTS(ctx, jobs[i])
	}
}

func (s *TalkSession) handleFallbackAssistantText(ctx context.Context, text string) {
	s.mu.Lock()
	if s.sawDelta || s.activeTurnGen == 0 || s.activeTurnGen != s.generationID {
		s.mu.Unlock()
		return
	}
	gen := s.activeTurnGen
	s.assistantAccum.WriteString(text)
	chunks := append(s.chunker.Push(text), s.chunker.Flush()...)
	jobs := make([]ttsJob, 0, len(chunks))
	for _, ch := range chunks {
		s.speakSeq++
		jobs = append(jobs, ttsJob{gen: gen, seq: s.speakSeq, text: ch})
	}
	s.mu.Unlock()

	for i := range jobs {
		s.emitTranscript(ctx, "assistant", jobs[i].text, false, gen)
		s.enqueueTTS(ctx, jobs[i])
	}
}

func (s *TalkSession) handleToolStarted(ctx context.Context, toolName string) {
	s.mu.Lock()
	s.runningTools++
	if toolName != "" {
		s.activeTool = toolName
	}
	s.workRunning = true
	s.state = StateWorking
	gen := s.generationID
	activeTool := s.activeTool
	s.mu.Unlock()

	s.emitState(ctx, StateWorking, gen, activeTool, true)
}

func (s *TalkSession) handleToolCompleted(ctx context.Context) {
	s.mu.Lock()
	if s.runningTools > 0 {
		s.runningTools--
	}
	if s.runningTools == 0 {
		s.activeTool = ""
		if s.state == StateWorking {
			if s.workRunning {
				s.state = StateThinking
			} else {
				s.state = StateListening
			}
		}
	}
	st := s.state
	gen := s.generationID
	activeTool := s.activeTool
	workRunning := s.workRunning
	s.mu.Unlock()

	s.emitState(ctx, st, gen, activeTool, workRunning)
}

func (s *TalkSession) handleTurnMessage(ctx context.Context, payload json.RawMessage) {
	var decoded struct {
		Content *struct {
			Role  string `json:"role"`
			Parts []struct {
				Text         *string `json:"text"`
				FunctionCall *struct {
					Name string `json:"name"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					Name string `json:"name"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"content"`
		Partial bool `json:"partial"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil || decoded.Content == nil {
		return
	}
	var textBuf strings.Builder
	for i := range decoded.Content.Parts {
		part := &decoded.Content.Parts[i]
		if part.FunctionCall != nil {
			s.handleToolStarted(ctx, strings.TrimSpace(part.FunctionCall.Name))
		}
		if part.FunctionResponse != nil {
			s.handleToolCompleted(ctx)
		}
		if part.Text != nil && !decoded.Partial && decoded.Content.Role != "user" {
			textBuf.WriteString(*part.Text)
		}
	}
	if textBuf.Len() > 0 {
		s.handleFallbackAssistantText(ctx, textBuf.String())
	}
}

func (s *TalkSession) handleTurnCompleted(ctx context.Context) {
	s.mu.Lock()
	hasWorkers := len(s.workers) > 0
	s.workRunning = hasWorkers
	s.runningTools = 0
	if !hasWorkers {
		s.activeTool = ""
	}
	s.activeTurnID = ""
	gen := s.generationID
	activeGen := s.activeTurnGen
	s.activeTurnGen = 0
	if activeGen == 0 || activeGen != gen {
		s.state = StateListening
		s.mu.Unlock()
		s.emitState(ctx, StateListening, gen, "", false)
		return
	}
	tail := s.chunker.Flush()
	fullText := strings.TrimSpace(s.assistantAccum.String())
	jobs := make([]ttsJob, 0, len(tail)+1)
	for _, ch := range tail {
		s.speakSeq++
		jobs = append(jobs, ttsJob{gen: gen, seq: s.speakSeq, text: ch})
	}
	jobs = append(jobs, ttsJob{gen: gen, final: true})
	s.mu.Unlock()

	for i := range jobs {
		if jobs[i].text != "" {
			s.emitTranscript(ctx, "assistant", jobs[i].text, false, gen)
		}
		s.enqueueTTS(ctx, jobs[i])
	}
	if fullText != "" {
		s.emitTranscript(ctx, "assistant", fullText, true, gen)
	}
}

func (s *TalkSession) handleTurnTerminalError(ctx context.Context, msg string) {
	s.mu.Lock()
	s.workRunning = false
	s.runningTools = 0
	s.activeTool = ""
	s.activeTurnID = ""
	s.activeTurnGen = 0
	s.chunker.Reset()
	s.state = StateListening
	gen := s.generationID
	s.mu.Unlock()

	s.emitError(ctx, "turn_failed", msg, FallbackTextOnly)
	s.emitState(ctx, StateListening, gen, "", false)
}

func (s *TalkSession) handleTurnCancelled(ctx context.Context) {
	s.mu.Lock()
	s.workRunning = false
	s.runningTools = 0
	s.activeTool = ""
	s.activeTurnID = ""
	s.activeTurnGen = 0
	s.chunker.Reset()
	s.state = StateListening
	gen := s.generationID
	s.mu.Unlock()

	s.emitState(ctx, StateListening, gen, "", false)
}

func (s *TalkSession) enqueueTTS(ctx context.Context, job ttsJob) {
	select {
	case s.ttsQueue <- job:
	case <-ctx.Done():
	}
}

func (s *TalkSession) runTTSLoop(runCtx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-runCtx.Done():
			return
		case job := <-s.ttsQueue:
			s.processTTSJob(runCtx, job)
		}
	}
}

func (s *TalkSession) processTTSJob(runCtx context.Context, job ttsJob) {
	if s.currentGeneration() != job.gen {
		return
	}
	if job.text != "" {
		s.mu.Lock()
		if s.generationID != job.gen || s.closed {
			s.mu.Unlock()
			return
		}
		wasSpeaking := s.state == StateSpeaking
		s.state = StateSpeaking
		workRunning := s.workRunning
		activeTool := s.activeTool
		effTTS := s.effectiveTTS
		s.mu.Unlock()

		if !wasSpeaking {
			s.emitState(runCtx, StateSpeaking, job.gen, activeTool, workRunning)
		}

		if effTTS == EffectiveServer && s.tts != nil {
			s.synthesizeAndStream(runCtx, job)
		} else {
			s.emitSpeakText(runCtx, job.gen, job.seq, job.text, false)
		}
	}

	if job.final {
		s.mu.Lock()
		if s.generationID != job.gen || s.closed {
			s.mu.Unlock()
			return
		}
		effTTS := s.effectiveTTS
		if s.workRunning {
			if s.runningTools > 0 {
				s.state = StateWorking
			} else {
				s.state = StateThinking
			}
		} else {
			s.state = StateListening
		}
		nextState := s.state
		activeTool := s.activeTool
		workRunning := s.workRunning
		s.mu.Unlock()

		if effTTS == EffectiveDevice {
			s.emitSpeakText(runCtx, job.gen, job.seq+1, "", true)
		}
		s.emitAudioEnd(runCtx, job.gen)
		s.emitState(runCtx, nextState, job.gen, activeTool, workRunning)
	}
}

func (s *TalkSession) synthesizeAndStream(runCtx context.Context, job ttsJob) {
	synthCtx, synthCancel := context.WithTimeout(runCtx, ttsCallTimeout)
	s.mu.Lock()
	if s.generationID != job.gen || s.closed {
		s.mu.Unlock()
		synthCancel()
		return
	}
	s.speakCancel = synthCancel
	voice := s.voice
	speed := s.speed
	s.mu.Unlock()

	defer func() {
		synthCancel()
		s.mu.Lock()
		s.speakCancel = nil
		s.mu.Unlock()
	}()

	stream, err := s.tts.Synthesize(synthCtx, job.text, &speech.SynthesizeOptions{
		Voice:  voice,
		Format: speech.FormatPCM16K,
		Speed:  speed,
		Budget: speech.BudgetContext{
			AgentID:        s.agentID,
			PrincipalID:    s.ownerID,
			PrincipalClass: "owner",
		},
	})
	if err != nil {
		if synthCtx.Err() != nil || s.currentGeneration() != job.gen {
			return
		}
		s.emitError(runCtx, "tts_failed", err.Error(), FallbackDeviceTTS)
		s.emitSpeakText(runCtx, job.gen, job.seq, job.text, false)
		return
	}
	defer func() {
		if stream.Body != nil {
			_ = stream.Body.Close()
		}
	}()

	raw, readErr := io.ReadAll(io.LimitReader(stream.Body, MaxSentenceTTSBytes+1))
	if readErr != nil || len(raw) > MaxSentenceTTSBytes {
		if synthCtx.Err() != nil || s.currentGeneration() != job.gen {
			return
		}
		detail := "tts audio stream read failed"
		if len(raw) > MaxSentenceTTSBytes {
			detail = "tts audio exceeded size limit"
		}
		s.emitError(runCtx, "tts_failed", detail, FallbackDeviceTTS)
		s.emitSpeakText(runCtx, job.gen, job.seq, job.text, false)
		return
	}

	var proto speech.ProviderProtocol
	if pcfg, ok := s.speechCfg.Providers[stream.ProviderID]; ok {
		proto = pcfg.Protocol
	}
	pcm, decErr := DecodeAudioToPCM16_16K(raw, stream.Format, proto)
	if decErr != nil {
		if s.currentGeneration() != job.gen {
			return
		}
		s.emitError(runCtx, "tts_failed", decErr.Error(), FallbackDeviceTTS)
		s.emitSpeakText(runCtx, job.gen, job.seq, job.text, false)
		return
	}

	for offset := 0; offset < len(pcm); offset += PCM16BytesPer100ms {
		if synthCtx.Err() != nil || s.currentGeneration() != job.gen {
			return
		}
		end := min(offset+PCM16BytesPer100ms, len(pcm))
		s.mu.Lock()
		s.audioSeq++
		seq := s.audioSeq
		s.mu.Unlock()
		chunk := make([]byte, end-offset)
		copy(chunk, pcm[offset:end])
		if err := s.sink.SendAudio(synthCtx, AudioChunk{PCM16: chunk, Seq: seq}); err != nil {
			return
		}
		s.emitAvatarVisemeFromPCM(synthCtx, job.gen, chunk)
	}
}

func (s *TalkSession) emitJSON(ctx context.Context, frameType string, payload any) {
	if s.sink == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	epoch := ""
	if s.hub != nil {
		epoch = s.hub.Epoch()
	}
	s.mu.Lock()
	sessID := s.sessionID
	s.mu.Unlock()
	_ = s.sink.SendJSON(ctx, &turn.HubFrame{
		HubEpoch:  epoch,
		Stream:    turn.HubStreamAudio,
		Type:      frameType,
		SessionID: sessID,
		Payload:   raw,
	})
}

func (s *TalkSession) emitStarted(ctx context.Context) {
	s.emitJSON(ctx, FrameTypeTalkStarted, s.StartedPayload())
}

func (s *TalkSession) emitState(ctx context.Context, state State, gen uint64, activeTool string, workRunning bool) {
	s.emitJSON(ctx, FrameTypeTalkState, StatePayload{
		TalkID:       s.id,
		State:        state,
		GenerationID: gen,
		ActiveTool:   activeTool,
		WorkRunning:  workRunning,
	})
	s.emitAvatarState(ctx, mapTalkStateToAvatarState(state, workRunning), gen, activeTool)
}

func (s *TalkSession) emitTranscript(ctx context.Context, role, text string, final bool, gen uint64) {
	s.emitJSON(ctx, FrameTypeTalkTranscript, TranscriptPayload{
		TalkID:       s.id,
		Role:         role,
		Text:         text,
		Final:        final,
		GenerationID: gen,
	})
}

func (s *TalkSession) emitSpeakText(ctx context.Context, gen uint64, seq uint32, text string, final bool) {
	s.emitJSON(ctx, FrameTypeTalkSpeakText, SpeakTextPayload{
		TalkID:       s.id,
		GenerationID: gen,
		Seq:          seq,
		Text:         text,
		Final:        final,
	})
}

func (s *TalkSession) emitAudioEnd(ctx context.Context, gen uint64) {
	s.emitJSON(ctx, FrameTypeTalkAudioEnd, AudioEndPayload{
		TalkID:       s.id,
		GenerationID: gen,
	})
}

func (s *TalkSession) emitError(ctx context.Context, code, message, fallback string) {
	s.emitJSON(ctx, FrameTypeTalkError, ErrorPayload{
		TalkID:   s.id,
		Code:     code,
		Message:  message,
		Fallback: fallback,
	})
	s.emitAvatarState(ctx, AvatarStateError, s.currentGeneration(), code)
}

func extractToolName(payload json.RawMessage) string {
	var parsed struct {
		ToolName string `json:"tool_name"`
		Tool     string `json:"tool"`
		Name     string `json:"name"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return ""
	}
	return cmp.Or(strings.TrimSpace(parsed.ToolName), strings.TrimSpace(parsed.Tool), strings.TrimSpace(parsed.Name))
}

func extractErrorMessage(payload json.RawMessage, fallback string) string {
	var parsed struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		return fallback
	}
	return cmp.Or(strings.TrimSpace(parsed.Error), strings.TrimSpace(parsed.Message), fallback)
}
