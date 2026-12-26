package meetings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/speech"
)

const (
	pcm16SampleRate       = 16000
	pcm16BytesPerSample   = 2
	pcm16BytesPerMS       = pcm16SampleRate * pcm16BytesPerSample / 1000
	maxChunkDurationMS    = 10000
	maxChunkPCMBytes      = pcm16BytesPerMS * maxChunkDurationMS
	minChunkDurationMS    = 2000
	defaultVADThreshold   = 0.015
	defaultSilenceFlushMS = 900
)

type STTResult struct {
	Text       string
	Confidence float64
	Unclear    bool
	ProviderID string
	EgressZone string
	CostMicros int64
}

type STTRouter struct {
	mu                   sync.RWMutex
	localSTT             speech.SpeechToTextPort
	localProviderID      string
	cloudSTT             speech.SpeechToTextPort
	cloudProviderID      string
	allowCloudFallback   bool
	minSegmentConfidence float64
	defaultPrivacyMode   string
}

type STTRouterOptions struct {
	LocalSTT             speech.SpeechToTextPort
	LocalProviderID      string
	CloudSTT             speech.SpeechToTextPort
	CloudProviderID      string
	AllowCloudFallback   bool
	MinSegmentConfidence float64
	DefaultPrivacyMode   string
}

func NewSTTRouter(opts *STTRouterOptions) *STTRouter {
	if opts == nil {
		return &STTRouter{minSegmentConfidence: 0.45}
	}
	minConf := opts.MinSegmentConfidence
	if minConf <= 0 {
		minConf = 0.45
	}
	return &STTRouter{
		localSTT:             opts.LocalSTT,
		localProviderID:      strings.TrimSpace(opts.LocalProviderID),
		cloudSTT:             opts.CloudSTT,
		cloudProviderID:      strings.TrimSpace(opts.CloudProviderID),
		allowCloudFallback:   opts.AllowCloudFallback,
		minSegmentConfidence: minConf,
		defaultPrivacyMode:   strings.TrimSpace(opts.DefaultPrivacyMode),
	}
}

func (r *STTRouter) ApplyRouting(localSTT speech.SpeechToTextPort, localProviderID string, cloudSTT speech.SpeechToTextPort, cloudProviderID string, allowCloudFallback bool, minConfidence float64, defaultPrivacyMode string) {
	if r == nil {
		return
	}
	if minConfidence <= 0 {
		minConfidence = 0.45
	}
	r.mu.Lock()
	r.localSTT = localSTT
	r.localProviderID = strings.TrimSpace(localProviderID)
	r.cloudSTT = cloudSTT
	r.cloudProviderID = strings.TrimSpace(cloudProviderID)
	r.allowCloudFallback = allowCloudFallback
	r.minSegmentConfidence = minConfidence
	r.defaultPrivacyMode = strings.TrimSpace(defaultPrivacyMode)
	r.mu.Unlock()
}

func (r *STTRouter) HasLocalSTT() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.localSTT != nil && r.localProviderID != ""
}

func (r *STTRouter) HasCloudSTT() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.allowCloudFallback && r.cloudSTT != nil && r.cloudProviderID != ""
}

func (r *STTRouter) LocalProviderID() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.localProviderID
}

func (r *STTRouter) CloudProviderID() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.cloudProviderID
}

func (r *STTRouter) DefaultPrivacyMode() string {
	if r == nil {
		return ""
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.defaultPrivacyMode
}

func (r *STTRouter) MinSegmentConfidence() float64 {
	if r == nil {
		return 0.45
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.minSegmentConfidence
}

func (r *STTRouter) TranscribeChunk(ctx context.Context, meeting *Meeting, pcm16 []byte, durationMS int64) (*STTResult, error) {
	if meeting == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "meeting must not be nil")
	}
	if len(pcm16) == 0 {
		return &STTResult{
			Text:       "[unclear — inaudible]",
			Confidence: 0,
			Unclear:    true,
			EgressZone: EgressZoneLocal,
		}, nil
	}

	r.mu.RLock()
	localSTT := r.localSTT
	localProviderID := r.localProviderID
	cloudSTT := r.cloudSTT
	cloudProviderID := r.cloudProviderID
	allowCloudFallback := r.allowCloudFallback
	minConf := r.minSegmentConfidence
	defaultPrivacy := r.defaultPrivacyMode
	r.mu.RUnlock()

	wavBytes := encodePCM16ToWAV(pcm16)
	defer clear(wavBytes)

	sum := sha256.Sum256(wavBytes)
	src := &speech.AudioSource{
		Reader:       bytes.NewReader(wavBytes),
		SourceDigest: hex.EncodeToString(sum[:]),
		MIMEType:     "audio/wav",
		FileName:     "meeting_chunk.wav",
		SizeBytes:    int64(len(wavBytes)),
		DurationMS:   durationMS,
	}

	if localSTT != nil && localProviderID != "" {
		tr, err := localSTT.Transcribe(ctx, src, &speech.TranscribeOptions{
			ProviderID: localProviderID,
			Budget: speech.BudgetContext{
				AgentID:     meeting.AgentID,
				PrincipalID: meeting.OwnerID,
				ScopeKey:    "meetings:" + meeting.ID,
			},
		})
		if err == nil && tr != nil {
			return finalizeTranscriptWithMinConf(tr, localProviderID, EgressZoneLocal, minConf), nil
		}
		if meeting.Confidential {
			return nil, wrapError(ErrorCodeConfidentialLocalOnly, "confidential meeting requires local STT; cloud fallback is blocked", err)
		}
		if !allowCloudFallback {
			return nil, wrapError(ErrorCodeUnavailable, "local STT failed and cloud fallback is disabled", err)
		}
	}

	if meeting.Confidential {
		return nil, newErr(ErrorCodeConfidentialLocalOnly, "confidential meeting requires local STT; cloud fallback is blocked")
	}
	effectivePrivacy := privacy.PrivacyModeFromContext(ctx)
	if effectivePrivacy == "" {
		effectivePrivacy = defaultPrivacy
	}
	if effectivePrivacy == string(privacy.ModeLocalOnly) {
		return nil, newErr(ErrorCodeConfidentialLocalOnly, "local_only privacy mode forbids cloud STT fallback")
	}
	if meeting.DisclosureText != "" && !meetingDisclosedCloudSTT(meeting) {
		return nil, newErr(ErrorCodeConfidentialLocalOnly, "cloud STT fallback refused because meeting disclosure did not name a cloud speech provider")
	}
	if !allowCloudFallback || cloudSTT == nil {
		return nil, newErr(ErrorCodeUnavailable, "no eligible STT provider configured")
	}

	src.Reader = bytes.NewReader(wavBytes)
	tr, err := cloudSTT.Transcribe(ctx, src, &speech.TranscribeOptions{
		ProviderID: cloudProviderID,
		Budget: speech.BudgetContext{
			AgentID:     meeting.AgentID,
			PrincipalID: meeting.OwnerID,
			ScopeKey:    "meetings:" + meeting.ID,
		},
	})
	if err != nil {
		return nil, wrapError(ErrorCodeUnavailable, "cloud STT transcription failed", err)
	}
	if tr == nil {
		return nil, newErr(ErrorCodeUnavailable, "cloud STT returned empty transcript")
	}
	return finalizeTranscriptWithMinConf(tr, cloudProviderID, EgressZoneCloud, minConf), nil
}

func meetingDisclosedCloudSTT(m *Meeting) bool {
	if m == nil {
		return false
	}
	for _, p := range m.EgressProviders {
		if p.Role == "speech" || p.Role == "speech_fallback" {
			return true
		}
	}
	return false
}

func finalizeTranscriptWithMinConf(tr *speech.Transcript, fallbackProvider, zone string, minConf float64) *STTResult {
	text, _ := speech.SanitizeTranscript(tr.Text)
	conf := 1.0
	if tr.Confidence != nil {
		conf = *tr.Confidence
	}
	unclear := false
	if conf < minConf || strings.TrimSpace(text) == "" {
		unclear = true
		if strings.TrimSpace(text) == "" {
			text = "[unclear — inaudible]"
		} else if !strings.HasPrefix(text, "[unclear") {
			text = "[unclear — " + text + "]"
		}
	}
	providerID := strings.TrimSpace(tr.ProviderID)
	if providerID == "" {
		providerID = fallbackProvider
	}
	return &STTResult{
		Text:       text,
		Confidence: conf,
		Unclear:    unclear,
		ProviderID: providerID,
		EgressZone: zone,
		CostMicros: tr.Usage.CostMicros,
	}
}

func encodePCM16ToWAV(pcm16 []byte) []byte {
	const (
		wavChannels   uint16 = 1
		wavSampleRate uint32 = pcm16SampleRate
		wavBlockAlign uint16 = pcm16BytesPerSample
		wavByteRate   uint32 = pcm16SampleRate * pcm16BytesPerSample
	)
	dataLen := len(pcm16)
	if dataLen < 0 {
		dataLen = 0
	}
	if dataLen > maxChunkPCMBytes {
		dataLen = maxChunkPCMBytes
	}
	uDataLen := uint32(dataLen & 0x7fffffff)
	out := make([]byte, 44+dataLen)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], 36+uDataLen)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], wavChannels)
	binary.LittleEndian.PutUint32(out[24:28], wavSampleRate)
	binary.LittleEndian.PutUint32(out[28:32], wavByteRate)
	binary.LittleEndian.PutUint16(out[32:34], wavBlockAlign)
	binary.LittleEndian.PutUint16(out[34:36], 16)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uDataLen)
	copy(out[44:], pcm16[:dataLen])
	return out
}

type AudioChunker struct {
	buf           []byte
	bufferedSince time.Time
	inSpeech      bool
	speechMS      int
	silenceMS     int
	startMS       int64
	elapsedMS     int64
	lastSpeaker   string
	lastIsOwner   bool
	clock         func() time.Time
}

func NewAudioChunker() *AudioChunker {
	return &AudioChunker{
		clock: func() time.Time { return time.Now().UTC() },
	}
}

func NewAudioChunkerWithClock(clock func() time.Time) *AudioChunker {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &AudioChunker{clock: clock}
}

type AudioChunk struct {
	PCM16   []byte
	StartMS int64
	EndMS   int64
	Speaker string
	IsOwner bool
}

func (c *AudioChunker) Push(pcm16 []byte, speaker string, isOwner, forceFlush bool) (AudioChunk, bool) {
	if c == nil {
		return AudioChunk{}, false
	}
	chunkMS := len(pcm16) / pcm16BytesPerMS
	if len(pcm16) > 0 && chunkMS == 0 {
		chunkMS = 1
	}
	rms := computePCM16RMS(pcm16)

	if len(c.buf) > 0 && speaker != "" && c.lastSpeaker != "" && speaker != c.lastSpeaker {
		out := c.flush()
		c.appendFrame(pcm16, speaker, isOwner, chunkMS, rms)
		return out, true
	}

	c.appendFrame(pcm16, speaker, isOwner, chunkMS, rms)

	if len(c.buf) >= maxChunkPCMBytes || forceFlush {
		if len(c.buf) > 0 {
			return c.flush(), true
		}
		return AudioChunk{}, false
	}

	if c.inSpeech && c.silenceMS >= defaultSilenceFlushMS && c.speechMS >= minChunkDurationMS {
		return c.flush(), true
	}

	return AudioChunk{}, false
}

func (c *AudioChunker) SweepStale(now time.Time, maxAge time.Duration) bool {
	if c == nil || len(c.buf) == 0 || c.bufferedSince.IsZero() {
		return false
	}
	if now.Sub(c.bufferedSince) >= maxAge {
		c.ZeroAndReset()
		return true
	}
	return false
}

func (c *AudioChunker) BufferedBytes() int {
	if c == nil {
		return 0
	}
	return len(c.buf)
}

func (c *AudioChunker) ZeroAndReset() {
	if c == nil {
		return
	}
	clear(c.buf)
	c.buf = c.buf[:0]
	c.bufferedSince = time.Time{}
	c.inSpeech = false
	c.speechMS = 0
	c.silenceMS = 0
}

func (c *AudioChunker) appendFrame(pcm16 []byte, speaker string, isOwner bool, chunkMS int, rms float64) {
	if len(pcm16) == 0 {
		return
	}
	if len(c.buf) == 0 {
		c.startMS = c.elapsedMS
		c.lastSpeaker = speaker
		c.lastIsOwner = isOwner
		if c.clock != nil {
			c.bufferedSince = c.clock()
		} else {
			c.bufferedSince = time.Now().UTC()
		}
	}
	remaining := maxChunkPCMBytes - len(c.buf)
	if remaining > 0 {
		if len(pcm16) > remaining {
			c.buf = append(c.buf, pcm16[:remaining]...)
		} else {
			c.buf = append(c.buf, pcm16...)
		}
	}
	c.elapsedMS += int64(chunkMS)
	if rms >= defaultVADThreshold {
		c.inSpeech = true
		c.speechMS += chunkMS
		c.silenceMS = 0
	} else if c.inSpeech {
		c.silenceMS += chunkMS
	}
}

func (c *AudioChunker) flush() AudioChunk {
	out := AudioChunk{
		PCM16:   append([]byte(nil), c.buf...),
		StartMS: c.startMS,
		EndMS:   c.elapsedMS,
		Speaker: c.lastSpeaker,
		IsOwner: c.lastIsOwner,
	}
	clear(c.buf)
	c.buf = c.buf[:0]
	c.bufferedSince = time.Time{}
	c.inSpeech = false
	c.speechMS = 0
	c.silenceMS = 0
	return out
}

func computePCM16RMS(pcm16 []byte) float64 {
	samples := len(pcm16) / 2
	if samples == 0 {
		return 0
	}
	var sumSq float64
	for i := range samples {
		v := float64(decodePCM16Sample(pcm16[i*2], pcm16[i*2+1])) / 32768.0
		sumSq += v * v
	}
	return math.Sqrt(sumSq / float64(samples))
}

func splitInterleavedDualChannelPCM16(pcm16 []byte) (ch0, ch1 []byte) {
	frames := len(pcm16) / 4
	ch0 = make([]byte, frames*2)
	ch1 = make([]byte, frames*2)
	for i := range frames {
		base := i * 4
		ch0[i*2] = pcm16[base]
		ch0[i*2+1] = pcm16[base+1]
		ch1[i*2] = pcm16[base+2]
		ch1[i*2+1] = pcm16[base+3]
	}
	return ch0, ch1
}
