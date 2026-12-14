//go:build !(linux && voice_native && cgo)

package speech

import "github.com/anggasct/aura/internal/platform/fault"

func ProbeOpus() OpusProbeResult {
	return OpusProbeResult{
		Compiled:  false,
		Available: false,
		Reason:    "voice-native capability is not compiled in this build",
	}
}

func NewOpusEncoder(sampleRate, channels int) (OpusEncoder, error) {
	_ = sampleRate
	_ = channels
	return nil, fault.New(ErrorCodeCapabilityUnavailable, "opus encoder requires a Linux voice-native build")
}

func NewOpusDecoder(sampleRate, channels int) (OpusDecoder, error) {
	_ = sampleRate
	_ = channels
	return nil, fault.New(ErrorCodeCapabilityUnavailable, "opus decoder requires a Linux voice-native build")
}
