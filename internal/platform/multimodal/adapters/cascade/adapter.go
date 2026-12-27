package cascade

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/usage"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	defaultMaxUtteranceBytes = 16000 * 2 * 30
	defaultAudioChunkBytes   = 3200
	defaultEventQueueSize    = 128
	defaultTurnQueueSize     = 8
	defaultTTSBytesLimit     = 4 * 1024 * 1024
	maxCascadeHistoryEntries = 32
)

type Config struct {
	STT            speech.SpeechToTextPort
	TTS            speech.TextToSpeechPort
	Model          llm.LLM
	MaxVisionBytes int64
	MaxVisionDim   int
	Logger         *slog.Logger
}

type Adapter struct {
	stt            speech.SpeechToTextPort
	tts            speech.TextToSpeechPort
	model          llm.LLM
	maxVisionBytes int64
	maxVisionDim   int
	logger         *slog.Logger
}

var _ multimodal.RealtimeMultimodalPort = (*Adapter)(nil)

func New(cfg *Config) (*Adapter, error) {
	if cfg == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "cascade adapter config must not be nil")
	}
	if cfg.Model == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "cascade adapter requires an llm.LLM model")
	}
	maxBytes := cfg.MaxVisionBytes
	if maxBytes <= 0 {
		maxBytes = vision.DefaultLiveVisionMaxBytes
	}
	maxDim := cfg.MaxVisionDim
	if maxDim <= 0 {
		maxDim = vision.DefaultLiveVisionMaxDimension
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Adapter{
		stt:            cfg.STT,
		tts:            cfg.TTS,
		model:          cfg.Model,
		maxVisionBytes: maxBytes,
		maxVisionDim:   maxDim,
		logger:         logger,
	}, nil
}

func (a *Adapter) Name() string {
	return multimodal.AdapterCascade
}

func (a *Adapter) OpenSession(ctx context.Context, cfg *multimodal.SessionConfig) (multimodal.LiveSession, error) {
	if ctx == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "session config must not be nil")
	}
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s := &cascadeSession{
		adapter:      a,
		cfg:          *cfg,
		runCancel:    cancel,
		done:         make(chan struct{}),
		events:       make(chan multimodal.LiveEvent, defaultEventQueueSize),
		turnQueue:    make(chan turnJob, defaultTurnQueueSize),
		generationID: 1,
		visionRing:   make([]vision.EphemeralJPEG, 0, multimodal.DefaultVisionRingSize),
	}
	s.wg.Add(1)
	go s.runLoop(runCtx)
	return s, nil
}

type turnJob struct {
	audioPCM   []byte
	toolResult *multimodal.ToolResponse
}

type cascadeSession struct {
	adapter   *Adapter
	cfg       multimodal.SessionConfig
	runCancel context.CancelFunc
	done      chan struct{}

	eventsMu     sync.RWMutex
	eventsClosed bool
	events       chan multimodal.LiveEvent
	turnQueue    chan turnJob

	mu           sync.Mutex
	closed       bool
	generationID uint64
	audioSeq     uint32
	pcmBuf       bytes.Buffer
	visionRing   []vision.EphemeralJPEG
	history      []*llm.Content
	turnCancel   context.CancelFunc
	closeOnce    sync.Once
	wg           sync.WaitGroup
}

func (s *cascadeSession) SendAudio(ctx context.Context, frame multimodal.PCM16Frame) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	if len(frame.PCM16) > 0 {
		remaining := defaultMaxUtteranceBytes - s.pcmBuf.Len()
		if remaining > 0 {
			chunk := frame.PCM16
			if len(chunk) > remaining {
				chunk = chunk[:remaining]
			}
			_, _ = s.pcmBuf.Write(chunk)
		}
	}
	shouldFlush := frame.EndOfUtterance || s.pcmBuf.Len() >= defaultMaxUtteranceBytes
	var utterance []byte
	if shouldFlush && s.pcmBuf.Len() > 0 {
		utterance = append([]byte(nil), s.pcmBuf.Bytes()...)
		s.pcmBuf.Reset()
	}
	s.mu.Unlock()

	if len(utterance) == 0 {
		return nil
	}
	select {
	case s.turnQueue <- turnJob{audioPCM: utterance}:
		return nil
	case <-s.done:
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *cascadeSession) SendVideoFrame(ctx context.Context, frame multimodal.BoundedJPEGFrame) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	if !s.cfg.VisionEnabled {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeFrameInvalid, "vision is not enabled for this session")
	}
	s.mu.Unlock()

	var sanitized vision.EphemeralJPEG
	if frame.Sanitized && len(frame.JPEG) > 0 && int64(len(frame.JPEG)) <= s.adapter.maxVisionBytes && frame.Width > 0 && frame.Height > 0 {
		sanitized = vision.EphemeralJPEG{
			JPEG:   append([]byte(nil), frame.JPEG...),
			Width:  frame.Width,
			Height: frame.Height,
		}
	} else {
		validated, err := vision.ValidateEphemeralJPEG(ctx, frame.JPEG, s.adapter.maxVisionBytes, s.adapter.maxVisionDim)
		if err != nil {
			return multimodal.Wrap(multimodal.ErrorCodeFrameInvalid, "invalid live vision frame", err)
		}
		sanitized = validated
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	if len(s.visionRing) >= multimodal.DefaultVisionRingSize {
		copy(s.visionRing, s.visionRing[1:])
		s.visionRing[len(s.visionRing)-1] = sanitized
	} else {
		s.visionRing = append(s.visionRing, sanitized)
	}
	gen := s.generationID
	s.mu.Unlock()

	s.emitEvent(&multimodal.LiveEvent{
		Kind:         multimodal.LiveEventUsageDelta,
		GenerationID: gen,
		Usage:        &multimodal.UsageDeltaEvent{VisionFrames: 1},
	})
	return nil
}

func (s *cascadeSession) SendToolResult(ctx context.Context, resp *multimodal.ToolResponse) error {
	if ctx == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if resp == nil {
		return multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "tool response must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	s.mu.Unlock()

	copied := *resp
	if len(resp.OutputJSON) > 0 {
		copied.OutputJSON = append([]byte(nil), resp.OutputJSON...)
	}
	select {
	case s.turnQueue <- turnJob{toolResult: &copied}:
		return nil
	case <-s.done:
		return multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *cascadeSession) Interrupt(ctx context.Context) (uint64, error) {
	if ctx == nil {
		return 0, multimodal.Errorf(multimodal.ErrorCodeInvalidArgument, "context must not be nil")
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return 0, multimodal.Errorf(multimodal.ErrorCodeSessionClosed, "multimodal session is closed")
	}
	s.generationID++
	gen := s.generationID
	if s.turnCancel != nil {
		s.turnCancel()
		s.turnCancel = nil
	}
	s.mu.Unlock()

	s.drainInterruptibleEvents()
	return gen, nil
}

func (s *cascadeSession) Events() <-chan multimodal.LiveEvent {
	return s.events
}

func (s *cascadeSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		if s.turnCancel != nil {
			s.turnCancel()
			s.turnCancel = nil
		}
		s.mu.Unlock()
		close(s.done)
		s.runCancel()
		s.wg.Wait()
		s.eventsMu.Lock()
		s.eventsClosed = true
		close(s.events)
		s.eventsMu.Unlock()
	})
	return nil
}

func (s *cascadeSession) drainInterruptibleEvents() {
	s.eventsMu.RLock()
	defer s.eventsMu.RUnlock()
	if s.eventsClosed {
		return
	}
	var kept []multimodal.LiveEvent
	for {
		select {
		case ev := <-s.events:
			switch ev.Kind {
			case multimodal.LiveEventAudioOut, multimodal.LiveEventTranscriptDelta, multimodal.LiveEventTurnComplete:
			default:
				kept = append(kept, ev)
			}
		default:
			for i := range kept {
				select {
				case s.events <- kept[i]:
				case <-s.done:
					return
				default:
				}
			}
			return
		}
	}
}

func (s *cascadeSession) currentGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generationID
}

func (s *cascadeSession) emitEvent(ev *multimodal.LiveEvent) {
	if ev == nil {
		return
	}
	s.eventsMu.RLock()
	defer s.eventsMu.RUnlock()
	if s.eventsClosed {
		return
	}
	select {
	case s.events <- *ev:
	case <-s.done:
	}
}

func (s *cascadeSession) appendHistoryLocked(entry *llm.Content) {
	s.history = append(s.history, entry)
	if len(s.history) > maxCascadeHistoryEntries {
		s.history = s.history[len(s.history)-maxCascadeHistoryEntries:]
	}
}

func (s *cascadeSession) runLoop(runCtx context.Context) {
	defer s.wg.Done()
	for {
		select {
		case <-runCtx.Done():
			return
		case job := <-s.turnQueue:
			s.processJob(runCtx, job)
		}
	}
}

func (s *cascadeSession) processJob(runCtx context.Context, job turnJob) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	gen := s.generationID
	turnCtx, cancel := context.WithCancel(runCtx)
	s.turnCancel = cancel
	s.mu.Unlock()

	defer func() {
		cancel()
		s.mu.Lock()
		if s.turnCancel != nil {
			s.turnCancel = nil
		}
		s.mu.Unlock()
	}()

	if job.toolResult != nil {
		s.handleToolResultTurn(turnCtx, gen, job.toolResult)
		return
	}
	s.handleAudioTurn(turnCtx, gen, job.audioPCM)
}

func (s *cascadeSession) handleAudioTurn(ctx context.Context, gen uint64, pcm []byte) {
	if len(pcm) == 0 {
		return
	}
	userText := ""
	var audioSeconds int64
	if s.adapter.stt != nil {
		wav := speech.EncodeWAVPCM16(pcm, multimodal.DefaultSampleRate, multimodal.DefaultChannels)
		durationMS := int64(len(pcm)) * 1000 / (multimodal.DefaultSampleRate * multimodal.DefaultChannels * 2)
		tr, err := s.adapter.stt.Transcribe(ctx, &speech.AudioSource{
			Reader:     bytes.NewReader(wav),
			MIMEType:   "audio/wav",
			FileName:   "utterance.wav",
			SizeBytes:  int64(len(wav)),
			DurationMS: durationMS,
		}, &speech.TranscribeOptions{
			Language: s.cfg.Language,
			Budget: speech.BudgetContext{
				AgentID:        s.cfg.AgentID,
				PrincipalID:    s.cfg.OwnerID,
				PrincipalClass: "owner",
				BudgetPool:     usage.PoolTalk,
				ScopeKey:       "talk_session:" + s.cfg.SessionID,
				SessionID:      s.cfg.SessionID,
			},
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.emitEvent(&multimodal.LiveEvent{
				Kind:         multimodal.LiveEventError,
				GenerationID: gen,
				ErrCode:      string(multimodal.ErrorCodeAdapterUnavailable),
				ErrMessage:   err.Error(),
			})
			return
		}
		if tr != nil {
			userText = strings.TrimSpace(tr.Text)
			audioSeconds = tr.Usage.AudioSeconds
			if audioSeconds <= 0 && durationMS > 0 {
				audioSeconds = (durationMS + 999) / 1000
			}
		}
	}
	if userText == "" {
		return
	}
	if audioSeconds > 0 {
		s.emitEvent(&multimodal.LiveEvent{
			Kind:         multimodal.LiveEventUsageDelta,
			GenerationID: gen,
			Usage:        &multimodal.UsageDeltaEvent{AudioSeconds: audioSeconds},
		})
	}
	s.emitEvent(&multimodal.LiveEvent{
		Kind:         multimodal.LiveEventTranscriptDelta,
		GenerationID: gen,
		Role:         "user",
		Text:         userText,
		Final:        true,
	})

	s.mu.Lock()
	s.appendHistoryLocked(llm.NewContentFromText(userText, llm.RoleUser))
	reqContents := make([]*llm.Content, 0, len(s.history))
	for i := range s.history {
		if i == len(s.history)-1 && len(s.visionRing) > 0 {
			latest := s.visionRing[len(s.visionRing)-1]
			parts := make([]*llm.Part, 0, len(s.history[i].Parts)+1)
			parts = append(parts, s.history[i].Parts...)
			parts = append(parts, &llm.Part{
				InlineData: &llm.Blob{
					MIMEType: vision.MIMEJPEG,
					Data:     append([]byte(nil), latest.JPEG...),
				},
			})
			reqContents = append(reqContents, &llm.Content{Role: s.history[i].Role, Parts: parts})
			continue
		}
		reqContents = append(reqContents, s.history[i])
	}
	s.mu.Unlock()

	s.runModelAndSpeak(ctx, gen, reqContents)
}

func (s *cascadeSession) handleToolResultTurn(ctx context.Context, gen uint64, resp *multimodal.ToolResponse) {
	if resp == nil {
		return
	}
	responseMap := map[string]any{
		"stale": resp.Stale,
	}
	if resp.Error != "" {
		responseMap["error"] = resp.Error
	} else if len(resp.OutputJSON) > 0 {
		var parsed any
		if err := json.Unmarshal(resp.OutputJSON, &parsed); err == nil {
			responseMap["output"] = parsed
		} else {
			responseMap["output"] = string(resp.OutputJSON)
		}
	}
	s.mu.Lock()
	s.appendHistoryLocked(&llm.Content{
		Role: llm.RoleUser,
		Parts: []*llm.Part{
			{
				FunctionResponse: &llm.FunctionResponse{
					ID:       resp.CallID,
					Name:     resp.ToolName,
					Response: responseMap,
				},
			},
		},
	})
	if resp.Stale {
		s.mu.Unlock()
		return
	}
	reqContents := append([]*llm.Content(nil), s.history...)
	s.mu.Unlock()

	s.runModelAndSpeak(ctx, gen, reqContents)
}

func (s *cascadeSession) runModelAndSpeak(ctx context.Context, gen uint64, contents []*llm.Content) {
	req := &llm.LLMRequest{
		Model:    s.cfg.Model,
		Contents: contents,
	}
	if strings.TrimSpace(s.cfg.SystemPrompt) != "" {
		req.Config = &llm.GenerateContentConfig{
			SystemInstruction: llm.NewContentFromText(s.cfg.SystemPrompt, llm.RoleUser),
		}
	}

	callCtx := usage.WithAttribution(ctx, &usage.Attribution{
		AgentID:        s.cfg.AgentID,
		PrincipalID:    s.cfg.OwnerID,
		PrincipalClass: "owner",
		BudgetPool:     usage.PoolTalk,
		ScopeKey:       "talk_session:" + s.cfg.SessionID,
		SessionID:      s.cfg.SessionID,
	})
	callCtx = model.EnsureSessionID(callCtx, "bg:cascade:"+cmp.Or(s.cfg.SessionID, "session"))
	var assistantText strings.Builder
	for resp, err := range s.adapter.model.GenerateContent(callCtx, req, true) {
		if ctx.Err() != nil || s.currentGeneration() != gen {
			return
		}
		if err != nil {
			errCode := string(multimodal.ErrorCodeAdapterUnavailable)
			if fault.HasCode(err, usage.ErrorCodeBudgetExceeded) ||
				fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
				fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
				errCode = string(multimodal.ErrorCodeBudgetExceeded)
			}
			s.emitEvent(&multimodal.LiveEvent{
				Kind:         multimodal.LiveEventError,
				GenerationID: gen,
				ErrCode:      errCode,
				ErrMessage:   err.Error(),
			})
			return
		}
		if resp == nil || resp.Content == nil {
			continue
		}
		for _, part := range resp.Content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionCall != nil {
				argsJSON, mErr := json.Marshal(part.FunctionCall.Args)
				if mErr != nil {
					s.emitEvent(&multimodal.LiveEvent{
						Kind:         multimodal.LiveEventError,
						GenerationID: gen,
						ErrCode:      string(multimodal.ErrorCodeProtocolError),
						ErrMessage:   "failed to serialize tool call arguments",
					})
					return
				}
				callID := cmp.Or(strings.TrimSpace(part.FunctionCall.ID), "call_"+part.FunctionCall.Name)
				s.emitEvent(&multimodal.LiveEvent{
					Kind:         multimodal.LiveEventToolDispatch,
					GenerationID: gen,
					ToolDispatch: &multimodal.ToolDispatchEvent{
						CallID:        callID,
						GenerationID:  gen,
						ToolName:      strings.TrimSpace(part.FunctionCall.Name),
						ArgumentsJSON: argsJSON,
					},
				})
			}
			if part.Text != "" {
				assistantText.WriteString(part.Text)
				s.emitEvent(&multimodal.LiveEvent{
					Kind:         multimodal.LiveEventTranscriptDelta,
					GenerationID: gen,
					Role:         "assistant",
					Text:         part.Text,
					Final:        !resp.Partial,
				})
			}
		}
	}

	if ctx.Err() != nil || s.currentGeneration() != gen {
		return
	}

	fullText := strings.TrimSpace(assistantText.String())
	if fullText != "" {
		s.mu.Lock()
		s.appendHistoryLocked(llm.NewContentFromText(fullText, llm.RoleModel))
		s.mu.Unlock()
		s.synthesizeAudio(ctx, gen, fullText)
	}

	if ctx.Err() == nil && s.currentGeneration() == gen {
		s.emitEvent(&multimodal.LiveEvent{
			Kind:         multimodal.LiveEventTurnComplete,
			GenerationID: gen,
		})
	}
}

func (s *cascadeSession) synthesizeAudio(ctx context.Context, gen uint64, text string) {
	if s.adapter.tts == nil || text == "" {
		return
	}
	speed := s.cfg.Speed
	if speed <= 0 {
		speed = 1.0
	}
	stream, err := s.adapter.tts.Synthesize(ctx, text, &speech.SynthesizeOptions{
		Voice:  s.cfg.Voice,
		Format: speech.FormatPCM16K,
		Speed:  speed,
		Budget: speech.BudgetContext{
			AgentID:        s.cfg.AgentID,
			PrincipalID:    s.cfg.OwnerID,
			PrincipalClass: "owner",
			BudgetPool:     usage.PoolTalk,
			ScopeKey:       "talk_session:" + s.cfg.SessionID,
			SessionID:      s.cfg.SessionID,
		},
	})
	if err != nil {
		if ctx.Err() == nil && s.currentGeneration() == gen {
			s.emitEvent(&multimodal.LiveEvent{
				Kind:         multimodal.LiveEventError,
				GenerationID: gen,
				ErrCode:      string(multimodal.ErrorCodeAdapterUnavailable),
				ErrMessage:   err.Error(),
			})
		}
		return
	}
	if stream == nil || stream.Body == nil {
		return
	}
	defer func() { _ = stream.Body.Close() }()

	if stream.Usage.TTSCharacters > 0 {
		s.emitEvent(&multimodal.LiveEvent{
			Kind:         multimodal.LiveEventUsageDelta,
			GenerationID: gen,
			Usage:        &multimodal.UsageDeltaEvent{TTSCharacters: stream.Usage.TTSCharacters},
		})
	}

	limited := io.LimitReader(stream.Body, defaultTTSBytesLimit)
	buf := make([]byte, defaultAudioChunkBytes)
	for {
		if ctx.Err() != nil || s.currentGeneration() != gen {
			return
		}
		n, rErr := limited.Read(buf)
		if n > 0 {
			if ctx.Err() != nil || s.currentGeneration() != gen {
				return
			}
			s.mu.Lock()
			s.audioSeq++
			seq := s.audioSeq
			s.mu.Unlock()
			chunk := append([]byte(nil), buf[:n]...)
			s.emitEvent(&multimodal.LiveEvent{
				Kind:         multimodal.LiveEventAudioOut,
				GenerationID: gen,
				Audio: &multimodal.PCM16Frame{
					PCM16:      chunk,
					SampleRate: multimodal.DefaultSampleRate,
					Channels:   multimodal.DefaultChannels,
					Seq:        seq,
				},
			})
		}
		if rErr != nil {
			return
		}
	}
}
