package telephony

import "math"

const (
	ulawBias = 0x84
	ulawClip = 32635
)

var ulawDecodeTable = buildULawDecodeTable()

func readInt16LE(b []byte) int16 {
	return int16(b[0]) | int16(b[1])<<8
}

func writeInt16LE(b []byte, v int16) {
	iv := int(v)
	if iv < 0 {
		iv += 1 << 16
	}
	b[0] = byte(iv & 0xff)
	b[1] = byte((iv >> 8) & 0xff)
}

func clampInt16(v int32) int16 {
	if v > math.MaxInt16 {
		return math.MaxInt16
	}
	if v < math.MinInt16 {
		return math.MinInt16
	}
	return int16(v)
}

func buildULawDecodeTable() [256]int16 {
	var table [256]int16
	for i := range 256 {
		u := ^byte(i)
		sign := u & 0x80
		exponent := (u >> 4) & 0x07
		mantissa := u & 0x0f
		sample := ((int16(mantissa) << 3) + ulawBias) << exponent
		sample -= ulawBias
		if sign != 0 {
			sample = -sample
		}
		table[i] = sample
	}
	return table
}

func EncodeULawSample(sample int16) byte {
	var sign byte
	pcm := int(sample)
	if pcm < 0 {
		sign = 0x80
		pcm = -pcm
	}
	if pcm > ulawClip {
		pcm = ulawClip
	}
	pcm += ulawBias

	exponent := byte(7)
	for expMask := 0x4000; exponent > 0 && (pcm&expMask) == 0; expMask >>= 1 {
		exponent--
	}
	mantissa := byte((pcm >> (exponent + 3)) & 0x0f)
	return ^(sign | (exponent << 4) | mantissa)
}

func DecodeULawSample(u byte) int16 {
	return ulawDecodeTable[u]
}

func PCM16ToPCMU(pcm16 []byte) ([]byte, error) {
	if len(pcm16)%2 != 0 {
		return nil, CodedError(ErrorCodeAudioDecodeFailed, "PCM16 payload length must be even", nil)
	}
	samples := len(pcm16) / 2
	out := make([]byte, samples)
	for i := range samples {
		out[i] = EncodeULawSample(readInt16LE(pcm16[i*2:]))
	}
	return out, nil
}

func PCMUToPCM16(pcmu []byte) []byte {
	out := make([]byte, len(pcmu)*2)
	for i, u := range pcmu {
		writeInt16LE(out[i*2:], DecodeULawSample(u))
	}
	return out
}

func PCMU8KToPCM16K(pcmu8k []byte) []byte {
	n := len(pcmu8k)
	if n == 0 {
		return nil
	}
	out := make([]byte, n*4)
	for i := range n {
		curr := int32(DecodeULawSample(pcmu8k[i]))
		next := curr
		if i+1 < n {
			next = int32(DecodeULawSample(pcmu8k[i+1]))
		}
		mid := clampInt16((curr + next) / 2)
		writeInt16LE(out[i*4:], clampInt16(curr))
		writeInt16LE(out[i*4+2:], mid)
	}
	return out
}

func PCM16KToPCMU8K(pcm16k []byte) ([]byte, error) {
	if len(pcm16k)%2 != 0 {
		return nil, CodedError(ErrorCodeAudioDecodeFailed, "PCM16 payload length must be even", nil)
	}
	samples16k := len(pcm16k) / 2
	if samples16k == 0 {
		return nil, nil
	}
	samples8k := samples16k / 2
	if samples16k%2 != 0 {
		samples8k++
	}
	out := make([]byte, samples8k)
	for i := range samples8k {
		idx0 := i * 2
		s0 := int32(readInt16LE(pcm16k[idx0*2:]))
		if idx0+1 < samples16k {
			s1 := int32(readInt16LE(pcm16k[(idx0+1)*2:]))
			out[i] = EncodeULawSample(clampInt16((s0 + s1) / 2))
		} else {
			out[i] = EncodeULawSample(clampInt16(s0))
		}
	}
	return out, nil
}

func TranscodeFrame(frame MediaFrame, target AudioEncoding) (MediaFrame, error) {
	if frame.Encoding == target {
		return frame, nil
	}
	switch {
	case frame.Encoding == EncodingPCMU8K && target == EncodingPCM16K:
		return MediaFrame{
			Encoding: EncodingPCM16K,
			Payload:  PCMU8KToPCM16K(frame.Payload),
			Seq:      frame.Seq,
			Gap:      frame.Gap,
		}, nil
	case frame.Encoding == EncodingPCM16K && target == EncodingPCMU8K:
		payload, err := PCM16KToPCMU8K(frame.Payload)
		if err != nil {
			return MediaFrame{}, err
		}
		return MediaFrame{
			Encoding: EncodingPCMU8K,
			Payload:  payload,
			Seq:      frame.Seq,
			Gap:      frame.Gap,
		}, nil
	default:
		return MediaFrame{}, CodedErrorf(ErrorCodeAudioDecodeFailed, "unsupported audio encoding conversion %q -> %q", frame.Encoding, target)
	}
}
