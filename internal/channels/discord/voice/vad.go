package voice

import (
	"encoding/binary"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/anggasct/aura/internal/platform/speech"
)

const (
	defaultVADEnergyThreshold = 500.0
	defaultVADMinSpeechFrames = 3
	defaultMaxUtteranceDur    = 60 * time.Second
	wavHeaderBytes            = 44
)

type VADConfig struct {
	SampleRate           int
	Channels             int
	EnergyThresholdRMS   float64
	UtteranceSilence     time.Duration
	MaxUtteranceDuration time.Duration
	MinSpeechFrames      int
}

type UtteranceDetector struct {
	mu                sync.Mutex
	sampleRate        int
	channels          int
	thresholdRMS      float64
	utteranceSilence  time.Duration
	maxUtteranceBytes int
	minSpeechFrames   int

	inSpeech     bool
	speechFrames int
	silenceAccum time.Duration
	pcmBuf       []byte
}

func NewUtteranceDetector(cfg *VADConfig) *UtteranceDetector {
	var c VADConfig
	if cfg != nil {
		c = *cfg
	}
	sr := c.SampleRate
	if sr <= 0 {
		sr = speech.OpusSampleRate
	}
	ch := c.Channels
	if ch <= 0 {
		ch = speech.OpusChannels
	}
	threshold := c.EnergyThresholdRMS
	if threshold <= 0 {
		threshold = defaultVADEnergyThreshold
	}
	silence := c.UtteranceSilence
	if silence <= 0 {
		silence = 1200 * time.Millisecond
	}
	maxDur := c.MaxUtteranceDuration
	if maxDur <= 0 || maxDur > defaultMaxUtteranceDur {
		maxDur = defaultMaxUtteranceDur
	}
	minFrames := c.MinSpeechFrames
	if minFrames <= 0 {
		minFrames = defaultVADMinSpeechFrames
	}
	bytesPerSec := sr * ch * 2
	maxBytes := int(maxDur/time.Millisecond) * bytesPerSec / 1000
	if maxBytes < speech.OpusPCM16FrameBytes {
		maxBytes = speech.OpusPCM16FrameBytes
	}
	return &UtteranceDetector{
		sampleRate:        sr,
		channels:          ch,
		thresholdRMS:      threshold,
		utteranceSilence:  silence,
		maxUtteranceBytes: maxBytes,
		minSpeechFrames:   minFrames,
	}
}

func (d *UtteranceDetector) ProcessFrame(frame speech.AudioFrame) (speechActive bool, finalizedPCM16 []byte, finalized bool) {
	if d == nil || len(frame.PCM16) == 0 {
		return false, nil, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rms := pcm16RMS(frame.PCM16)
	if rms >= d.thresholdRMS {
		d.inSpeech = true
		d.speechFrames++
		d.silenceAccum = 0
		d.appendBounded(frame.PCM16)
		if len(d.pcmBuf) >= d.maxUtteranceBytes {
			out := slices.Clone(d.pcmBuf)
			d.resetLocked()
			return true, out, true
		}
		return true, nil, false
	}
	if !d.inSpeech {
		return false, nil, false
	}
	d.silenceAccum += speech.OpusFrameDuration
	d.appendBounded(frame.PCM16)
	if d.silenceAccum >= d.utteranceSilence {
		if d.speechFrames >= d.minSpeechFrames && len(d.pcmBuf) > 0 {
			out := slices.Clone(d.pcmBuf)
			d.resetLocked()
			return false, out, true
		}
		d.resetLocked()
		return false, nil, false
	}
	return false, nil, false
}

func (d *UtteranceDetector) Reset() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.resetLocked()
	d.mu.Unlock()
}

func (d *UtteranceDetector) resetLocked() {
	d.inSpeech = false
	d.speechFrames = 0
	d.silenceAccum = 0
	d.pcmBuf = d.pcmBuf[:0]
}

func (d *UtteranceDetector) appendBounded(pcm []byte) {
	remaining := d.maxUtteranceBytes - len(d.pcmBuf)
	if remaining <= 0 {
		return
	}
	if len(pcm) > remaining {
		pcm = pcm[:remaining]
	}
	d.pcmBuf = append(d.pcmBuf, pcm...)
}

func pcm16RMS(pcm []byte) float64 {
	samples := len(pcm) / 2
	if samples == 0 {
		return 0
	}
	var sumSq float64
	for i := range samples {
		lo := int(pcm[i*2])
		hi := int(pcm[i*2+1])
		if hi >= 128 {
			hi -= 256
		}
		s := float64(hi*256 + lo)
		sumSq += s * s
	}
	return math.Sqrt(sumSq / float64(samples))
}

func int16SliceToLEBytes(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	_, _ = binary.Encode(out, binary.LittleEndian, samples)
	return out
}

func putLE32Int(dst []byte, v int) {
	dst[0] = byte(v & 0xFF)
	dst[1] = byte((v >> 8) & 0xFF)
	dst[2] = byte((v >> 16) & 0xFF)
	dst[3] = byte((v >> 24) & 0xFF)
}

func putLE16Int(dst []byte, v int) {
	dst[0] = byte(v & 0xFF)
	dst[1] = byte((v >> 8) & 0xFF)
}

func EncodePCM16ToWAV(pcm16 []byte, sampleRate, channels int) ([]byte, error) {
	if sampleRate <= 0 || sampleRate > 96000 || channels <= 0 || channels > 2 || len(pcm16) == 0 || len(pcm16)%2 != 0 {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid pcm16 wav parameters")
	}
	if len(pcm16) > math.MaxInt32-wavHeaderBytes {
		return nil, errorf(ErrorCodeInvalidArgument, "pcm16 payload exceeds wav size limit")
	}
	dataSize := len(pcm16)
	byteRate := sampleRate * channels * 2
	blockAlign := channels * 2

	out := make([]byte, wavHeaderBytes+dataSize)
	copy(out[0:4], "RIFF")
	putLE32Int(out[4:8], 36+dataSize)
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	putLE32Int(out[16:20], 16)
	putLE16Int(out[20:22], 1)
	putLE16Int(out[22:24], channels)
	putLE32Int(out[24:28], sampleRate)
	putLE32Int(out[28:32], byteRate)
	putLE16Int(out[32:34], blockAlign)
	putLE16Int(out[34:36], 16)
	copy(out[36:40], "data")
	putLE32Int(out[40:44], dataSize)
	copy(out[44:], pcm16)
	return out, nil
}

func DecodeWAVToPCM16(wav []byte) (samples []int16, sampleRate, channels int, err error) {
	if len(wav) < wavHeaderBytes || string(wav[0:4]) != "RIFF" || string(wav[8:12]) != "WAVE" {
		return nil, 0, 0, errorf(ErrorCodeTransportFailed, "invalid wav container header")
	}
	var bitsPerSample uint16
	var fmtFound bool
	var dataChunk []byte
	pos := 12
	for pos+8 <= len(wav) {
		chunkID := string(wav[pos : pos+4])
		chunkSize := int(binary.LittleEndian.Uint32(wav[pos+4 : pos+8]))
		pos += 8
		if chunkSize < 0 || pos+chunkSize > len(wav) {
			return nil, 0, 0, errorf(ErrorCodeTransportFailed, "truncated wav chunk")
		}
		chunk := wav[pos : pos+chunkSize]
		switch chunkID {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, 0, 0, errorf(ErrorCodeTransportFailed, "truncated wav fmt chunk")
			}
			audioFormat := binary.LittleEndian.Uint16(chunk[0:2])
			channels = int(binary.LittleEndian.Uint16(chunk[2:4]))
			sampleRate = int(binary.LittleEndian.Uint32(chunk[4:8]))
			bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			if audioFormat != 1 || (channels != 1 && channels != 2) || sampleRate < 8000 || sampleRate > 96000 || bitsPerSample != 16 {
				return nil, 0, 0, errorf(ErrorCodeTransportFailed, "unsupported wav format for playback")
			}
			fmtFound = true
		case "data":
			dataChunk = chunk
		}
		pos += chunkSize
		if chunkSize%2 == 1 && pos < len(wav) {
			pos++
		}
	}
	if !fmtFound || len(dataChunk) < 2 {
		return nil, 0, 0, errorf(ErrorCodeTransportFailed, "wav missing fmt or data chunk")
	}
	sampleCount := len(dataChunk) / 2
	samples = make([]int16, sampleCount)
	if _, err := binary.Decode(dataChunk[:sampleCount*2], binary.LittleEndian, samples); err != nil {
		return nil, 0, 0, wrapf(ErrorCodeTransportFailed, err, "decode wav pcm16 samples")
	}
	return samples, sampleRate, channels, nil
}

func ResamplePCM16To48kStereo(in []int16, srcRate, srcChannels int) []int16 {
	if len(in) == 0 || srcRate <= 0 || (srcChannels != 1 && srcChannels != 2) {
		return nil
	}
	inFrames := len(in) / srcChannels
	if inFrames == 0 {
		return nil
	}
	if srcRate == speech.OpusSampleRate && srcChannels == speech.OpusChannels {
		return slices.Clone(in[:inFrames*2])
	}
	outFrames := int(int64(inFrames) * int64(speech.OpusSampleRate) / int64(srcRate))
	if outFrames <= 0 {
		outFrames = 1
	}
	out := make([]int16, outFrames*speech.OpusChannels)
	ratio := float64(srcRate) / float64(speech.OpusSampleRate)
	for i := range outFrames {
		srcPos := float64(i) * ratio
		idx0 := int(srcPos)
		if idx0 >= inFrames {
			idx0 = inFrames - 1
		}
		idx1 := min(idx0+1, inFrames-1)
		frac := srcPos - float64(idx0)
		var l0, r0, l1, r1 float64
		if srcChannels == 1 {
			l0, r0 = float64(in[idx0]), float64(in[idx0])
			l1, r1 = float64(in[idx1]), float64(in[idx1])
		} else {
			l0, r0 = float64(in[idx0*2]), float64(in[idx0*2+1])
			l1, r1 = float64(in[idx1*2]), float64(in[idx1*2+1])
		}
		out[i*2] = int16(l0 + (l1-l0)*frac)
		out[i*2+1] = int16(r0 + (r1-r0)*frac)
	}
	return out
}
