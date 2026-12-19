package cascade

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"

	"github.com/anggasct/aura/internal/platform/llm"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/vision"
)

const (
	defaultMaxUtteranceBytes = 16000 * 2 * 30
	defaultAudioChunkBytes   = 3200
	defaultEventQueueSize    = 128
	defaultTurnQueueSize     = 8
	defaultTTSBytesLimit     = 4 * 1024 * 1024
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

	events    chan multimodal.LiveEvent
	turnQueue chan turnJob

	mu            sync.Mutex
	closed        bool
	generationID  uint64
	audioSeq      uint32
	pcmBuf        bytes.Buffer
	visionRing    []vision.EphemeralJPEG
	history       []*llm.Content
	turnCancel    context.CancelFunc
	closeOnce     sync.Once
	wg            sync.WaitGroup
	visionTainted bool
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

	sanitized, err := vision.ValidateEphemeralJPEG(ctx, frame.JPEG, s.adapter.maxVisionBytes, s.adapter.maxVisionDim)
	if err != nil {
		return multimodal.Wrap(multimodal.ErrorCodeFrameInvalid, "invalid live vision frame", err)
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
	s.visionTainted = true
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
	s.drainEventsLocked()
	s.mu.Unlock()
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
		close(s.events)
	})
	return nil
}

func (s *cascadeSession) drainEventsLocked() {
	for {
		select {
		case <-s.events:
		default:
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
	select {
	case s.events <- *ev:
	case <-s.done:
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
		wav := encodeWAVPCM16(pcm, multimodal.DefaultSampleRate, multimodal.DefaultChannels)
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
				ScopeKey:       "talk_session:" + s.cfg.SessionID,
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

	parts := []*llm.Part{llm.NewPartFromText(userText)}
	s.mu.Lock()
	if len(s.visionRing) > 0 {
		latest := s.visionRing[len(s.visionRing)-1]
		parts = append(parts, &llm.Part{
			InlineData: &llm.Blob{
				MIMEType: vision.MIMEJPEG,
				Data:     append([]byte(nil), latest.JPEG...),
			},
		})
	}
	s.history = append(s.history, &llm.Content{Role: llm.RoleUser, Parts: parts})
	reqContents := append([]*llm.Content(nil), s.history...)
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
	s.history = append(s.history, &llm.Content{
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

	var assistantText strings.Builder
	var inTokens, outTokens int64
	for resp, err := range s.adapter.model.GenerateContent(ctx, req, true) {
		if ctx.Err() != nil || s.currentGeneration() != gen {
			return
		}
		if err != nil {
			s.emitEvent(&multimodal.LiveEvent{
				Kind:         multimodal.LiveEventError,
				GenerationID: gen,
				ErrCode:      string(multimodal.ErrorCodeAdapterUnavailable),
				ErrMessage:   err.Error(),
			})
			return
		}
		if resp == nil {
			continue
		}
		if resp.UsageMetadata != nil {
			inTokens = int64(resp.UsageMetadata.PromptTokenCount)
			outTokens = int64(resp.UsageMetadata.CandidatesTokenCount)
		}
		if resp.Content == nil {
			continue
		}
		for _, part := range resp.Content.Parts {
			if part == nil {
				continue
			}
			if part.FunctionCall != nil {
				argsJSON, mErr := json.Marshal(part.FunctionCall.Args)
				if mErr != nil {
					argsJSON = []byte(`{}`)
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
		s.history = append(s.history, llm.NewContentFromText(fullText, llm.RoleModel))
		s.mu.Unlock()
		s.synthesizeAudio(ctx, gen, fullText)
	}

	if inTokens > 0 || outTokens > 0 {
		s.emitEvent(&multimodal.LiveEvent{
			Kind:         multimodal.LiveEventUsageDelta,
			GenerationID: gen,
			Usage: &multimodal.UsageDeltaEvent{
				InputTokens:  inTokens,
				OutputTokens: outTokens,
			},
		})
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
			ScopeKey:       "talk_session:" + s.cfg.SessionID,
		},
	})
	if err != nil || stream == nil || stream.Body == nil {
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

func encodeWAVPCM16(pcm []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 {
		sampleRate = multimodal.DefaultSampleRate
	}
	if channels <= 0 {
		channels = multimodal.DefaultChannels
	}
	const bitsPerSample uint16 = 16
	ch16 := clampUint16(channels)
	sr32 := clampUint32(sampleRate)
	blockAlign := ch16 * (bitsPerSample / 8)
	byteRate := sr32 * uint32(blockAlign)
	dataLen := min(len(pcm), defaultMaxUtteranceBytes)
	dataLen32 := clampUint32(dataLen)
	buf := make([]byte, 44+dataLen)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], 36+dataLen32)
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], ch16)
	binary.LittleEndian.PutUint32(buf[24:28], sr32)
	binary.LittleEndian.PutUint32(buf[28:32], byteRate)
	binary.LittleEndian.PutUint16(buf[32:34], blockAlign)
	binary.LittleEndian.PutUint16(buf[34:36], bitsPerSample)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], dataLen32)
	copy(buf[44:], pcm[:dataLen])
	return buf
}

func clampUint16(v int) uint16 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(v)
}

func clampUint32(v int) uint32 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxUint32 {
		return math.MaxUint32
	}
	return uint32(v)
}
