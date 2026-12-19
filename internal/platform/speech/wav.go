package speech

import "encoding/binary"

const (
	defaultWAVSampleRate    = 16000
	defaultWAVChannels      = 1
	wavBitsPerSample        = 16
	wavBytesPerSample       = 2
	maxWAVPCMBytes          = 16000 * 2 * 60
	maxSupportedSampleRate  = 192000
	maxSupportedWAVChannels = 8
)

func EncodeWAVPCM16(pcm16 []byte, sampleRate, channels int) []byte {
	if sampleRate <= 0 || sampleRate > maxSupportedSampleRate {
		sampleRate = defaultWAVSampleRate
	}
	if channels <= 0 || channels > maxSupportedWAVChannels {
		channels = defaultWAVChannels
	}
	evenLen := min(len(pcm16)-(len(pcm16)%wavBytesPerSample), maxWAVPCMBytes)
	var dataLen uint32
	if evenLen > 0 && evenLen <= maxWAVPCMBytes {
		dataLen = uint32(evenLen)
	}
	riffSize := uint32(36) + dataLen
	sr := uint32(sampleRate)
	ch := uint16(channels)
	byteRate := sr * uint32(ch) * wavBytesPerSample
	blockAlign := ch * wavBytesPerSample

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
	binary.LittleEndian.PutUint16(out[34:36], wavBitsPerSample)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], dataLen)
	copy(out[44:], pcm16[:evenLen])
	return out
}
