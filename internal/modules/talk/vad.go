package talk

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"

	"github.com/anggasct/aura/internal/platform/speech"
)

const (
	PCM16SampleRate      = 16000
	PCM16Channels        = 1
	PCM16BitsPerSample   = 16
	PCM16BytesPerSample  = 2
	PCM16BytesPerMS      = PCM16SampleRate * PCM16BytesPerSample / 1000
	PCM16BytesPer100ms   = PCM16BytesPerMS * 100
	MaxUtterancePCMBytes = PCM16SampleRate * PCM16BytesPerSample * 60

	DefaultVADEnergyThreshold   = 0.015
	DefaultVADSpeechOnsetMS     = 180
	DefaultVADSilenceEndpointMS = 900
	DefaultVADPreRollMS         = 200

	openAIPCMSampleRate = 24000
)

type VADConfig struct {
	EnergyThreshold   float64
	SpeechOnsetMS     int
	SilenceEndpointMS int
	PreRollMS         int
	MaxUtteranceBytes int
}

func DefaultVADConfig() VADConfig {
	return VADConfig{
		EnergyThreshold:   DefaultVADEnergyThreshold,
		SpeechOnsetMS:     DefaultVADSpeechOnsetMS,
		SilenceEndpointMS: DefaultVADSilenceEndpointMS,
		PreRollMS:         DefaultVADPreRollMS,
		MaxUtteranceBytes: MaxUtterancePCMBytes,
	}
}

type VAD struct {
	cfg       VADConfig
	inSpeech  bool
	speechMS  int
	silenceMS int
	preRoll   []byte
	buf       []byte
}

func NewVAD(cfg VADConfig) *VAD {
	def := DefaultVADConfig()
	if cfg.EnergyThreshold <= 0 {
		cfg.EnergyThreshold = def.EnergyThreshold
	}
	if cfg.SpeechOnsetMS <= 0 {
		cfg.SpeechOnsetMS = def.SpeechOnsetMS
	}
	if cfg.SilenceEndpointMS <= 0 {
		cfg.SilenceEndpointMS = def.SilenceEndpointMS
	}
	if cfg.PreRollMS <= 0 {
		cfg.PreRollMS = def.PreRollMS
	}
	if cfg.MaxUtteranceBytes <= 0 {
		cfg.MaxUtteranceBytes = def.MaxUtteranceBytes
	}
	return &VAD{cfg: cfg}
}

func (v *VAD) Reset() {
	if v == nil {
		return
	}
	v.inSpeech = false
	v.speechMS = 0
	v.silenceMS = 0
	v.preRoll = v.preRoll[:0]
	v.buf = v.buf[:0]
}

func (v *VAD) InSpeech() bool {
	if v == nil {
		return false
	}
	return v.inSpeech
}

func (v *VAD) Push(pcm16 []byte, explicitEOU bool) (utterance []byte, triggered bool, rms float64) {
	if v == nil {
		return nil, false, 0
	}
	rms = ComputePCM16RMS(pcm16)
	chunkMS := len(pcm16) / PCM16BytesPerMS
	if len(pcm16) > 0 && chunkMS == 0 {
		chunkMS = 1
	}

	if len(pcm16) > 0 {
		if rms >= v.cfg.EnergyThreshold {
			if !v.inSpeech && v.speechMS == 0 && len(v.preRoll) > 0 {
				v.buf = append(v.buf[:0], v.preRoll...)
			}
			v.speechMS += chunkMS
			v.silenceMS = 0
			v.appendBounded(pcm16)
			if !v.inSpeech && v.speechMS >= v.cfg.SpeechOnsetMS {
				v.inSpeech = true
			}
		} else {
			if v.inSpeech {
				v.silenceMS += chunkMS
				v.appendBounded(pcm16)
				if v.silenceMS >= v.cfg.SilenceEndpointMS {
					return v.takeUtterance(), true, rms
				}
			} else {
				v.speechMS = 0
				v.buf = v.buf[:0]
				v.appendPreRoll(pcm16)
			}
		}
	}

	if len(v.buf) >= v.cfg.MaxUtteranceBytes {
		return v.takeUtterance(), true, rms
	}
	if explicitEOU {
		if len(v.buf) > 0 {
			return v.takeUtterance(), true, rms
		}
		if len(v.preRoll) > 0 && len(pcm16) > 0 {
			out := append([]byte(nil), v.preRoll...)
			v.Reset()
			return out, true, rms
		}
		v.Reset()
	}
	return nil, false, rms
}

func (v *VAD) appendBounded(pcm []byte) {
	remaining := v.cfg.MaxUtteranceBytes - len(v.buf)
	if remaining <= 0 {
		return
	}
	if len(pcm) > remaining {
		pcm = pcm[:remaining]
	}
	v.buf = append(v.buf, pcm...)
}

func (v *VAD) appendPreRoll(pcm []byte) {
	maxBytes := v.cfg.PreRollMS * PCM16BytesPerMS
	if maxBytes <= 0 {
		return
	}
	v.preRoll = append(v.preRoll, pcm...)
	if len(v.preRoll) > maxBytes {
		drop := len(v.preRoll) - maxBytes
		copy(v.preRoll, v.preRoll[drop:])
		v.preRoll = v.preRoll[:maxBytes]
	}
}

func (v *VAD) takeUtterance() []byte {
	out := append([]byte(nil), v.buf...)
	v.Reset()
	return out
}

func pcm16SampleAt(pcm []byte, offset int) int32 {
	v := int32(binary.LittleEndian.Uint16(pcm[offset : offset+2]))
	if v >= 0x8000 {
		v -= 0x10000
	}
	return v
}

func putPCM16SampleAt(dst []byte, offset int, sample int32) {
	clamped := max(int32(math.MinInt16), min(int32(math.MaxInt16), sample))
	dst[offset] = byte(clamped & 0xff)
	dst[offset+1] = byte((clamped >> 8) & 0xff)
}

func ComputePCM16RMS(pcm16 []byte) float64 {
	samples := len(pcm16) / PCM16BytesPerSample
	if samples == 0 {
		return 0
	}
	var sumSq float64
	for i := range samples {
		norm := float64(pcm16SampleAt(pcm16, i*2)) / 32768.0
		sumSq += norm * norm
	}
	rms := math.Sqrt(sumSq / float64(samples))
	if rms > 1.0 {
		return 1.0
	}
	return rms
}

func PCM16DurationMS(byteLen int) int64 {
	if byteLen <= 0 {
		return 0
	}
	return max(int64(1), int64(byteLen)/int64(PCM16BytesPerMS))
}

func EncodeWAVPCM16(pcm16 []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 || sampleRate > 192000 {
		sampleRate = PCM16SampleRate
	}
	if channels <= 0 || channels > 8 {
		channels = PCM16Channels
	}
	evenLen := min(len(pcm16)-(len(pcm16)%PCM16BytesPerSample), MaxUtterancePCMBytes)
	var dataLen uint32
	if evenLen > 0 && evenLen <= MaxUtterancePCMBytes {
		dataLen = uint32(evenLen)
	}
	riffSize := uint32(36) + dataLen
	sr := uint32(sampleRate)
	ch := uint16(channels)
	byteRate := sr * uint32(ch) * PCM16BytesPerSample
	blockAlign := ch * PCM16BytesPerSample

	out := make([]byte, 44+evenLen)
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], riffSize)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], ch)
	binary.LittleEndian.PutUint32(out[24:28], sr)
	binary.LittleEndian.PutUint32(out[28:32], byteRate)
	binary.LittleEndian.PutUint16(out[32:34], blockAlign)
	binary.LittleEndian.PutUint16(out[34:36], PCM16BitsPerSample)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], dataLen)
	copy(out[44:], pcm16[:evenLen])
	return out
}

func DecodeAudioToPCM16_16K(raw []byte, format string, protocol speech.ProviderProtocol) ([]byte, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if len(raw) >= 12 && bytes.Equal(raw[0:4], []byte("RIFF")) && bytes.Equal(raw[8:12], []byte("WAVE")) {
		return decodeWAVToPCM16_16K(raw)
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", speech.FormatPCM16K:
		evenLen := len(raw) - (len(raw) % PCM16BytesPerSample)
		pcm := raw[:evenLen]
		if protocol == speech.ProtocolOpenAIAudioCompat {
			return resamplePCM16Mono(pcm, openAIPCMSampleRate, PCM16SampleRate), nil
		}
		return append([]byte(nil), pcm...), nil
	default:
		return nil, validationErr("unsupported server tts audio format %q for pcm streaming", format)
	}
}

func decodeWAVToPCM16_16K(raw []byte) ([]byte, error) {
	var (
		audioFormat   uint16
		numChannels   uint16
		sampleRate    uint32
		bitsPerSample uint16
		hasFmt        bool
		dataBytes     []byte
	)
	offset := 12
	for offset+8 <= len(raw) {
		chunkID := string(raw[offset : offset+4])
		chunkSize := int(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		offset += 8
		if chunkSize < 0 || offset+chunkSize > len(raw) {
			if chunkID == "data" && offset < len(raw) {
				dataBytes = raw[offset:]
				break
			}
			return nil, validationErr("malformed wav chunk bounds")
		}
		chunk := raw[offset : offset+chunkSize]
		switch chunkID {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, validationErr("wav fmt chunk too short")
			}
			audioFormat = binary.LittleEndian.Uint16(chunk[0:2])
			numChannels = binary.LittleEndian.Uint16(chunk[2:4])
			sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			hasFmt = true
		case "data":
			dataBytes = chunk
		}
		offset += chunkSize
		if chunkSize%2 == 1 && offset < len(raw) {
			offset++
		}
	}
	if !hasFmt || audioFormat != 1 || bitsPerSample != PCM16BitsPerSample || numChannels == 0 || sampleRate == 0 {
		return nil, validationErr("unsupported wav format; expected 16-bit pcm")
	}
	mono := downmixPCM16ToMono(dataBytes, int(numChannels))
	return resamplePCM16Mono(mono, int(sampleRate), PCM16SampleRate), nil
}

func downmixPCM16ToMono(pcm []byte, channels int) []byte {
	if channels <= 1 || channels > 64 {
		evenLen := len(pcm) - (len(pcm) % PCM16BytesPerSample)
		return append([]byte(nil), pcm[:evenLen]...)
	}
	frameBytes := channels * PCM16BytesPerSample
	frames := len(pcm) / frameBytes
	out := make([]byte, frames*PCM16BytesPerSample)
	chDiv := int32(channels)
	for f := range frames {
		var sum int32
		base := f * frameBytes
		for ch := range channels {
			sum += pcm16SampleAt(pcm, base+ch*PCM16BytesPerSample)
		}
		putPCM16SampleAt(out, f*2, sum/chDiv)
	}
	return out
}

func resamplePCM16Mono(pcm []byte, srcRate, dstRate int) []byte {
	inSamples := len(pcm) / PCM16BytesPerSample
	if inSamples == 0 {
		return nil
	}
	if srcRate <= 0 || dstRate <= 0 || srcRate == dstRate {
		return append([]byte(nil), pcm[:inSamples*PCM16BytesPerSample]...)
	}
	outSamples := int(math.Round(float64(inSamples) * float64(dstRate) / float64(srcRate)))
	if outSamples <= 0 {
		return nil
	}
	out := make([]byte, outSamples*PCM16BytesPerSample)
	ratio := float64(srcRate) / float64(dstRate)
	for i := range outSamples {
		pos := float64(i) * ratio
		idx0 := int(pos)
		if idx0 >= inSamples-1 {
			copy(out[i*2:i*2+2], pcm[(inSamples-1)*2:inSamples*2])
			continue
		}
		frac := pos - float64(idx0)
		s0 := float64(pcm16SampleAt(pcm, idx0*2))
		s1 := float64(pcm16SampleAt(pcm, (idx0+1)*2))
		interp := int32(math.Round(s0 + (s1-s0)*frac))
		putPCM16SampleAt(out, i*2, interp)
	}
	return out
}
