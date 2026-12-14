package speech

import (
	"crypto/subtle"
	"encoding/hex"
	"maps"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	OpusSampleRate      = 48000
	OpusChannels        = 2
	OpusFrameSamples    = 960
	OpusFrameDuration   = 20 * time.Millisecond
	OpusMaxPacketBytes  = 4000
	OpusPCM16FrameBytes = OpusFrameSamples * OpusChannels * 2

	opusMinMajorVersion = 1
	opusMinMinorVersion = 3
)

type OpusProbeResult struct {
	Compiled      bool
	Available     bool
	Version       string
	LibrarySHA256 string
	Reason        string
}

type OpusEncoder interface {
	Encode(pcm16 []int16, dst []byte) (int, error)
	Close() error
}

type OpusDecoder interface {
	Decode(packet []byte, dst []int16) (int, error)
	Close() error
}

type OpusCodecFactory interface {
	NewEncoder(sampleRate, channels int) (OpusEncoder, error)
	NewDecoder(sampleRate, channels int) (OpusDecoder, error)
}

type defaultOpusFactory struct{}

func DefaultOpusFactory() OpusCodecFactory {
	return defaultOpusFactory{}
}

func (defaultOpusFactory) NewEncoder(sampleRate, channels int) (OpusEncoder, error) {
	return NewOpusEncoder(sampleRate, channels)
}

func (defaultOpusFactory) NewDecoder(sampleRate, channels int) (OpusDecoder, error) {
	return NewOpusDecoder(sampleRate, channels)
}

func VoiceNativeDependencies(base capability.Dependencies) capability.Dependencies {
	out := make(capability.Dependencies, len(base)+1)
	maps.Copy(out, base)
	if ProbeOpus().Available {
		out[capability.DependencyVoiceNativeRuntime] = true
	}
	return out
}

func ParseOpusVersion(version string) (major, minor int, ok bool) {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		return 0, 0, false
	}
	for field := range strings.FieldsSeq(trimmed) {
		parts := strings.Split(field, ".")
		if len(parts) < 2 {
			continue
		}
		maj, err := strconv.Atoi(parts[0])
		if err != nil || maj < 0 {
			continue
		}
		minToken := parts[1]
		for i := range len(minToken) {
			if minToken[i] < '0' || minToken[i] > '9' {
				minToken = minToken[:i]
				break
			}
		}
		if minToken == "" {
			continue
		}
		minorVal, err := strconv.Atoi(minToken)
		if err != nil || minorVal < 0 {
			continue
		}
		return maj, minorVal, true
	}
	return 0, 0, false
}

func isSupportedOpusVersion(version string) bool {
	major, minor, ok := ParseOpusVersion(version)
	if !ok {
		return false
	}
	return major > opusMinMajorVersion || (major == opusMinMajorVersion && minor >= opusMinMinorVersion)
}

func VerifyOpusChecksum(actual, pinned string) error {
	normActual := strings.ToLower(strings.TrimSpace(actual))
	if len(normActual) != 64 {
		return fault.New(ErrorCodeCapabilityUnavailable, "libopus sha256 digest is invalid")
	}
	if _, err := hex.DecodeString(normActual); err != nil {
		return fault.New(ErrorCodeCapabilityUnavailable, "libopus sha256 digest is not valid hex")
	}
	normPinned := strings.ToLower(strings.TrimSpace(pinned))
	if normPinned == "" {
		return nil
	}
	if len(normPinned) != 64 {
		return fault.New(ErrorCodeCapabilityUnavailable, "pinned libopus sha256 digest is invalid")
	}
	if subtle.ConstantTimeCompare([]byte(normActual), []byte(normPinned)) != 1 {
		return fault.New(ErrorCodeCapabilityUnavailable, "libopus sha256 checksum mismatch")
	}
	return nil
}
