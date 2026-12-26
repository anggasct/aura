package speech

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/metric"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/resilience"
	"github.com/anggasct/aura/internal/platform/usage"
)

type providerAdapter interface {
	Transcribe(ctx context.Context, src *AudioSource, opts *TranscribeOptions) (*Transcript, error)
	Synthesize(ctx context.Context, text string, opts *SynthesizeOptions) (*SynthesisStream, error)
}

type providerEntry struct {
	id      string
	cfg     ProviderConfig
	adapter providerAdapter
	circuit *resilience.Supervisor
}

type HaltGate interface {
	IsHalted(ctx context.Context, ownerID string) (bool, error)
}

type ServiceOptions struct {
	Config      Config
	Ledger      *usage.Ledger
	Circuit     resilience.CircuitConfig
	HTTPClients map[string]*http.Client
	Meter       metric.Meter
	Logger      *slog.Logger
	TempDir     string
	Now         func() time.Time
	HaltGate    HaltGate
}

type Service struct {
	cfg       Config
	providers map[string]*providerEntry
	ledger    *usage.Ledger
	telemetry *telemetryRecorder
	logger    *slog.Logger
	tempDir   string
	now       func() time.Time
	haltGate  HaltGate
}

func NewService(opts *ServiceOptions) (*Service, error) {
	cfg := Default()
	if opts != nil {
		cfg = opts.Config
	}
	if err := cfg.Validate(); err != nil {
		return nil, wrapf(ErrorCodeInvalidArgument, err, "invalid speech configuration")
	}
	now := time.Now
	var (
		ledger      *usage.Ledger
		circuitCfg  resilience.CircuitConfig
		httpClients map[string]*http.Client
		meter       metric.Meter
		logger      *slog.Logger
		tempDir     string
		haltGate    HaltGate
	)
	if opts != nil {
		if opts.Now != nil {
			now = opts.Now
		}
		ledger = opts.Ledger
		circuitCfg = opts.Circuit
		httpClients = opts.HTTPClients
		meter = opts.Meter
		logger = opts.Logger
		tempDir = opts.TempDir
		haltGate = opts.HaltGate
	}
	if circuitCfg.Validate() != nil {
		circuitCfg = resilience.DefaultCircuitConfig()
	}
	if logger == nil {
		logger = slog.Default()
	}

	entries := make(map[string]*providerEntry, len(cfg.Providers))
	for id := range cfg.Providers {
		pcfg := cfg.Providers[id]
		override := httpClients[id]
		var (
			adapter providerAdapter
			err     error
		)
		switch pcfg.Protocol {
		case ProtocolOpenAIAudioCompat:
			adapter, err = newOpenAIAudioAdapter(id, &pcfg, override)
		case ProtocolElevenLabs:
			adapter, err = newElevenLabsAdapter(id, &pcfg, override)
		case ProtocolGeminiAudio:
			adapter, err = newGeminiAudioAdapter(id, &pcfg, override)
		default:
			return nil, errorf(ErrorCodeInvalidArgument, "unsupported speech protocol %q", pcfg.Protocol)
		}
		if err != nil {
			return nil, err
		}
		entries[id] = &providerEntry{
			id:      id,
			cfg:     pcfg,
			adapter: adapter,
			circuit: resilience.NewSupervisor(resilience.DependencySpeech, id, circuitCfg, now, nil),
		}
	}

	return &Service{
		cfg:       cfg,
		providers: entries,
		ledger:    ledger,
		telemetry: newTelemetryRecorder(meter),
		logger:    logger,
		tempDir:   tempDir,
		now:       now,
		haltGate:  haltGate,
	}, nil
}

func PriceModelID(providerID, capability, model string) string {
	return "speech:" + providerID + ":" + capability + ":" + model
}

func RegisterPrices(cfg *Config, reg *usage.PriceRegistry, effectiveFrom time.Time) error {
	if cfg == nil || reg == nil {
		return nil
	}
	if effectiveFrom.IsZero() {
		effectiveFrom = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	ids := make([]string, 0, len(cfg.Providers))
	for id := range cfg.Providers {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		p := cfg.Providers[id]
		if m := strings.TrimSpace(p.STTModel); m != "" {
			if err := reg.Put(&usage.Price{
				ModelDefinitionID:    PriceModelID(id, "stt", m),
				Capability:           "stt",
				Currency:             "USD",
				MicrosPerAudioSecond: p.PriceMicrosPerAudioSecond,
				EffectiveFrom:        effectiveFrom,
				Source:               "speech_config",
				MaxReservationRate:   100,
			}); err != nil {
				return err
			}
		}
		if m := strings.TrimSpace(p.TTSModel); m != "" {
			if err := reg.Put(&usage.Price{
				ModelDefinitionID:  PriceModelID(id, "tts", m),
				Capability:         "tts",
				Currency:           "USD",
				MicrosPerTTSChar:   p.PriceMicrosPerTTSChar,
				EffectiveFrom:      effectiveFrom,
				Source:             "speech_config",
				MaxReservationRate: 100,
			}); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) Config() Config {
	if s == nil {
		return Default()
	}
	return s.cfg
}

func (s *Service) sttCandidates(override string) ([]*providerEntry, error) {
	if strings.TrimSpace(override) != "" {
		e, ok := s.providers[override]
		if !ok || strings.TrimSpace(e.cfg.STTModel) == "" {
			return nil, errorf(ErrorCodeInvalidArgument, "unknown or non-stt provider %q", override)
		}
		return []*providerEntry{e}, nil
	}
	if s.cfg.STTProvider == "" {
		return nil, errorf(ErrorCodeCapabilityUnavailable, "speech-to-text provider is not configured")
	}
	names := append([]string{s.cfg.STTProvider}, s.cfg.STTFallback...)
	out := make([]*providerEntry, 0, len(names))
	for _, name := range names {
		if e, ok := s.providers[name]; ok && strings.TrimSpace(e.cfg.STTModel) != "" {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil, errorf(ErrorCodeCapabilityUnavailable, "no speech-to-text provider available")
	}
	return out, nil
}

func (s *Service) ttsCandidates(override string) ([]*providerEntry, error) {
	if strings.TrimSpace(override) != "" {
		e, ok := s.providers[override]
		if !ok || strings.TrimSpace(e.cfg.TTSModel) == "" || e.cfg.Protocol == ProtocolGeminiAudio {
			return nil, errorf(ErrorCodeInvalidArgument, "unknown or non-tts provider %q", override)
		}
		return []*providerEntry{e}, nil
	}
	if s.cfg.TTSProvider == "" {
		return nil, errorf(ErrorCodeCapabilityUnavailable, "text-to-speech provider is not configured")
	}
	names := append([]string{s.cfg.TTSProvider}, s.cfg.TTSFallback...)
	out := make([]*providerEntry, 0, len(names))
	for _, name := range names {
		if e, ok := s.providers[name]; ok && strings.TrimSpace(e.cfg.TTSModel) != "" && e.cfg.Protocol != ProtocolGeminiAudio {
			out = append(out, e)
		}
	}
	if len(out) == 0 {
		return nil, errorf(ErrorCodeCapabilityUnavailable, "no text-to-speech provider available")
	}
	return out, nil
}

func (s *Service) Transcribe(ctx context.Context, src *AudioSource, opts *TranscribeOptions) (*Transcript, error) {
	if s == nil {
		return nil, errorf(ErrorCodeCapabilityUnavailable, "speech service is not configured")
	}
	if s.haltGate != nil {
		if halted, hErr := s.haltGate.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			return nil, fault.New(ErrorCode("aura_stopped"), "Aura is stopped. Resume it in Settings, Safety")
		}
	}
	if src == nil || src.Reader == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "audio source reader must not be nil")
	}
	var effOpts TranscribeOptions
	if opts != nil {
		effOpts = *opts
	}
	if lang := strings.TrimSpace(effOpts.Language); lang != "" && !IsValidLanguageTag(lang) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid language tag")
	}
	if effOpts.Language == "" {
		effOpts.Language = s.cfg.VoiceNotes.DefaultLanguage
	}
	maxDurMS := time.Duration(s.cfg.VoiceNotes.MaxDuration).Milliseconds()
	if src.DurationMS > 0 && src.DurationMS > maxDurMS {
		return nil, errorf(ErrorCodeDurationExceeded, "audio duration exceeds maximum")
	}

	candidates, err := s.sttCandidates(effOpts.ProviderID)
	if err != nil {
		return nil, err
	}

	estSeconds := estimateAudioSeconds(src.DurationMS, src.SizeBytes)
	invID := speechInvocationID(&effOpts.Budget, "stt")

	srcCopy := *src
	var (
		rewindReader io.ReadSeeker
		cleanupSpool func()
	)
	if rs, ok := srcCopy.Reader.(io.ReadSeeker); ok {
		rewindReader = rs
	} else if len(candidates) > 1 {
		spooled, size, cleanup, spoolErr := s.spoolForFallback(srcCopy.Reader)
		if spoolErr != nil {
			return nil, spoolErr
		}
		rewindReader = spooled
		cleanupSpool = cleanup
		if srcCopy.SizeBytes == 0 {
			srcCopy.SizeBytes = size
		}
	}
	if cleanupSpool != nil {
		defer cleanupSpool()
	}

	var lastErr error
	for idx, entry := range candidates {
		if idx > 0 {
			s.telemetry.recordFallback(ctx, "stt", candidates[idx-1].id, entry.id)
		}
		permit, allowErr := entry.circuit.AllowCall()
		if allowErr != nil {
			lastErr = errorf(ErrorCodeProviderUnavailable, "speech provider circuit is open")
			continue
		}
		modelPriceID := PriceModelID(entry.id, "stt", entry.cfg.STTModel)
		var reservation *usage.Reservation
		if s.ledger != nil {
			reservation, err = s.reserveBudget(ctx, &effOpts.Budget, invID, idx, modelPriceID, estSeconds, 0)
			if err != nil {
				permit.Complete(resilience.ProbeNeutral, "budget_denied")
				s.telemetry.recordRequest(ctx, "stt", entry.id, "budget_denied", 0)
				lastErr = err
				if fault.HasCode(err, ErrorCodeBudgetExceeded) && idx+1 < len(candidates) {
					continue
				}
				return nil, err
			}
		}
		attemptSrc := srcCopy
		if rewindReader != nil {
			if _, seekErr := rewindReader.Seek(0, io.SeekStart); seekErr != nil {
				s.releaseBudget(ctx, reservation)
				permit.Complete(resilience.ProbeNeutral, "rewind_failed")
				return nil, wrapf(ErrorCodeInvalidAudio, seekErr, "rewind audio stream")
			}
			attemptSrc.Reader = rewindReader
		}

		callCtx, cancelCall := context.WithTimeout(ctx, entry.cfg.effectiveTimeout())
		started := s.now()
		res, callErr := entry.adapter.Transcribe(callCtx, &attemptSrc, &effOpts)
		cancelCall()
		elapsed := s.now().Sub(started)
		if callErr != nil {
			s.releaseBudget(ctx, reservation)
			code, _ := fault.CodeOf[ErrorCode](callErr)
			if isTransientCode(code) {
				permit.Complete(resilience.ProbeFailure, string(code))
				s.telemetry.recordRequest(ctx, "stt", entry.id, "fallback", elapsed)
				lastErr = callErr
				continue
			}
			permit.Complete(resilience.ProbeNeutral, string(code))
			s.telemetry.recordRequest(ctx, "stt", entry.id, "error", elapsed)
			return nil, callErr
		}

		permit.Complete(resilience.ProbeSuccess, "ok")
		if res.DurationMS > maxDurMS && maxDurMS > 0 {
			s.releaseBudget(ctx, reservation)
			s.telemetry.recordRequest(ctx, "stt", entry.id, "invalid_media", elapsed)
			return nil, errorf(ErrorCodeDurationExceeded, "transcribed audio duration exceeds maximum")
		}
		billedSec := max(int64(1), (res.DurationMS+999)/1000)
		if res.DurationMS <= 0 {
			billedSec = estSeconds
		}
		costMicros := s.settleBudget(ctx, reservation, modelPriceID, &usage.Usage{AudioSeconds: billedSec}, speechUsageMeta{
			Op:           "stt",
			ProviderID:   entry.id,
			DurationMS:   res.DurationMS,
			AudioSeconds: billedSec,
		})
		res.Usage = SpeechUsage{AudioSeconds: billedSec, CostMicros: costMicros}
		s.telemetry.recordRequest(ctx, "stt", entry.id, "ok", elapsed)
		s.telemetry.recordAudioSeconds(ctx, entry.id, billedSec)
		return res, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errorf(ErrorCodeProviderUnavailable, "all speech-to-text providers failed")
}

func (s *Service) Synthesize(ctx context.Context, text string, opts *SynthesizeOptions) (*SynthesisStream, error) {
	if s == nil {
		return nil, errorf(ErrorCodeCapabilityUnavailable, "speech service is not configured")
	}
	if s.haltGate != nil {
		if halted, hErr := s.haltGate.IsHalted(ctx, principal.OwnerID); hErr != nil || halted {
			return nil, fault.New(ErrorCode("aura_stopped"), "Aura is stopped. Resume it in Settings, Safety")
		}
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, errorf(ErrorCodeInvalidArgument, "tts input text must not be empty")
	}
	chars := int64(utf8.RuneCountInString(trimmed))
	maxChars := int64(s.cfg.TTS.MaxInputChars)
	if maxChars <= 0 {
		maxChars = defaultTTSChars
	}
	if chars > maxChars {
		return nil, errorf(ErrorCodeInvalidArgument, "tts input exceeds %d characters", maxChars)
	}
	var effOpts SynthesizeOptions
	if opts != nil {
		effOpts = *opts
	}
	if effOpts.Voice == "" {
		effOpts.Voice = s.cfg.TTS.Voice
	}
	if !IsValidVoiceID(effOpts.Voice) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid tts voice identifier")
	}
	if effOpts.Format == "" {
		effOpts.Format = s.cfg.TTS.Format
	}
	if effOpts.Speed == 0 {
		effOpts.Speed = s.cfg.TTS.Speed
	}
	if effOpts.Speed < minTTSSpeed || effOpts.Speed > maxTTSSpeed {
		return nil, errorf(ErrorCodeInvalidArgument, "tts speed must be between 0.5 and 2.0")
	}

	candidates, err := s.ttsCandidates(effOpts.ProviderID)
	if err != nil {
		return nil, err
	}

	invID := speechInvocationID(&effOpts.Budget, "tts")

	var lastErr error
	for idx, entry := range candidates {
		if idx > 0 {
			s.telemetry.recordFallback(ctx, "tts", candidates[idx-1].id, entry.id)
		}
		permit, allowErr := entry.circuit.AllowCall()
		if allowErr != nil {
			lastErr = errorf(ErrorCodeProviderUnavailable, "speech provider circuit is open")
			continue
		}
		modelPriceID := PriceModelID(entry.id, "tts", entry.cfg.TTSModel)
		var reservation *usage.Reservation
		if s.ledger != nil {
			reservation, err = s.reserveBudget(ctx, &effOpts.Budget, invID, idx, modelPriceID, 0, chars)
			if err != nil {
				permit.Complete(resilience.ProbeNeutral, "budget_denied")
				s.telemetry.recordRequest(ctx, "tts", entry.id, "budget_denied", 0)
				lastErr = err
				if fault.HasCode(err, ErrorCodeBudgetExceeded) && idx+1 < len(candidates) {
					continue
				}
				return nil, err
			}
		}
		started := s.now()
		stream, callErr := entry.adapter.Synthesize(ctx, trimmed, &effOpts)
		elapsed := s.now().Sub(started)
		if callErr != nil {
			s.releaseBudget(ctx, reservation)
			code, _ := fault.CodeOf[ErrorCode](callErr)
			if isTransientCode(code) {
				permit.Complete(resilience.ProbeFailure, string(code))
				s.telemetry.recordRequest(ctx, "tts", entry.id, "fallback", elapsed)
				lastErr = callErr
				continue
			}
			permit.Complete(resilience.ProbeNeutral, string(code))
			s.telemetry.recordRequest(ctx, "tts", entry.id, "error", elapsed)
			return nil, callErr
		}

		permit.Complete(resilience.ProbeSuccess, "ok")
		costMicros := s.settleBudget(ctx, reservation, modelPriceID, &usage.Usage{TTSCharacters: chars}, speechUsageMeta{
			Op:            "tts",
			ProviderID:    entry.id,
			TTSCharacters: chars,
		})
		stream.Usage = SpeechUsage{TTSCharacters: chars, CostMicros: costMicros}
		s.telemetry.recordRequest(ctx, "tts", entry.id, "ok", elapsed)
		s.telemetry.recordTTSChars(ctx, entry.id, chars)
		return stream, nil
	}

	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errorf(ErrorCodeSynthesisFailed, "all text-to-speech providers failed")
}

type speechUsageMeta struct {
	Op            string `json:"op"`
	ProviderID    string `json:"provider_id"`
	DurationMS    int64  `json:"duration_ms,omitempty"`
	AudioSeconds  int64  `json:"audio_seconds,omitempty"`
	TTSCharacters int64  `json:"tts_characters,omitempty"`
}

func speechInvocationID(budget *BudgetContext, op string) string {
	var base string
	if budget != nil {
		base = strings.TrimSpace(budget.InvocationBaseID)
	}
	if base == "" {
		return "speech:" + op + ":" + randomSuffix()
	}
	return "speech:" + base + ":" + op + ":" + randomSuffix()
}

func (s *Service) reserveBudget(ctx context.Context, budget *BudgetContext, invID string, attempt int, modelDefID string, estAudioSec, estTTSChars int64) (*usage.Reservation, error) {
	var b BudgetContext
	if budget != nil {
		b = *budget
	}
	sessionID := b.SessionID
	if sessionID == "" {
		if attr, ok := usage.AttributionFromContext(ctx); ok {
			sessionID = attr.SessionID
		}
	}
	res, err := s.ledger.Reserve(ctx, &usage.ReserveRequest{
		InvocationID:          invID,
		Attempt:               attempt,
		ModelDefinitionID:     modelDefID,
		AgentID:               b.AgentID,
		PrincipalID:           cmp.Or(b.PrincipalID, "owner"),
		PrincipalClass:        cmp.Or(b.PrincipalClass, "owner"),
		BudgetPool:            b.BudgetPool,
		ScopeKey:              b.ScopeKey,
		SessionID:             sessionID,
		EstimatedAudioSeconds: estAudioSec,
		EstimatedTTSChars:     estTTSChars,
	})
	if err != nil {
		if fault.HasCode(err, usage.ErrorCodeBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodePoolBudgetExceeded) ||
			fault.HasCode(err, usage.ErrorCodeScopeBudgetExceeded) {
			return nil, wrapf(ErrorCodeBudgetExceeded, err, "speech budget exceeded")
		}
		return nil, wrapf(ErrorCodeProviderUnavailable, err, "speech budget reservation failed")
	}
	return res, nil
}

func (s *Service) releaseBudget(ctx context.Context, res *usage.Reservation) {
	if s.ledger == nil || res == nil {
		return
	}
	_ = s.ledger.Release(context.WithoutCancel(ctx), res.ID)
}

func (s *Service) settleBudget(ctx context.Context, res *usage.Reservation, actualModelDefID string, u *usage.Usage, meta speechUsageMeta) int64 {
	if s.ledger == nil || res == nil || u == nil {
		return 0
	}
	rawMeta, err := json.Marshal(meta)
	if err != nil {
		rawMeta = json.RawMessage(`{}`)
	}
	settlement, err := s.ledger.Settle(ctx, &usage.SettleRequest{
		ReservationID:           res.ID,
		ActualModelDefinitionID: actualModelDefID,
		Usage:                   *u,
		UsageJSON:               rawMeta,
	})
	if err != nil {
		if s.logger != nil {
			s.logger.WarnContext(ctx, "speech usage settlement failed", "error_code", "usage_settle_failed")
		}
		return res.ReservedCostMicros
	}
	return settlement.CostMicros
}

func (s *Service) spoolForFallback(r io.Reader) (file *os.File, size int64, cleanup func(), err error) {
	limit := int64(s.cfg.VoiceNotes.MaxEncodedBytes)
	if limit <= 0 {
		limit = defaultEncodedBytes
	}
	tmp, err := os.CreateTemp(s.tempDir, "aura-speech-fb-*.bin")
	if err != nil {
		return nil, 0, nil, wrapf(ErrorCodeInvalidAudio, err, "create fallback spool")
	}
	path := tmp.Name()
	cleanup = func() {
		_ = tmp.Close()
		_ = os.Remove(path)
	}
	n, err := io.Copy(tmp, io.LimitReader(r, limit+1))
	if err != nil {
		cleanup()
		return nil, 0, nil, wrapf(ErrorCodeInvalidAudio, err, "spool audio for fallback")
	}
	if n > limit {
		cleanup()
		return nil, 0, nil, errorf(ErrorCodeAudioTooLarge, "audio payload exceeds %d bytes", limit)
	}
	return tmp, n, cleanup, nil
}

func estimateAudioSeconds(durationMS, sizeBytes int64) int64 {
	if durationMS > 0 {
		return max(int64(1), (durationMS+999)/1000)
	}
	if sizeBytes > 0 {
		return max(int64(1), sizeBytes/16000)
	}
	return 10
}

func randomSuffix() string {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(raw[:])
}
