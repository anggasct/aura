package speech

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/fault"
)

func TestParseOpusVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		in        string
		wantMaj   int
		wantMin   int
		wantOK    bool
		supported bool
	}{
		{name: "standard 1.4", in: "libopus 1.4", wantMaj: 1, wantMin: 4, wantOK: true, supported: true},
		{name: "patch 1.5.2", in: "libopus 1.5.2-rc1", wantMaj: 1, wantMin: 5, wantOK: true, supported: true},
		{name: "minimum 1.3.1", in: "libopus 1.3.1", wantMaj: 1, wantMin: 3, wantOK: true, supported: true},
		{name: "too old 1.2.1", in: "libopus 1.2.1", wantMaj: 1, wantMin: 2, wantOK: true, supported: false},
		{name: "empty", in: "", wantOK: false, supported: false},
		{name: "garbage", in: "not-a-version", wantOK: false, supported: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			maj, minorVal, ok := ParseOpusVersion(tc.in)
			if ok != tc.wantOK || maj != tc.wantMaj || minorVal != tc.wantMin {
				t.Fatalf("ParseOpusVersion(%q) = (%d, %d, %v), want (%d, %d, %v)", tc.in, maj, minorVal, ok, tc.wantMaj, tc.wantMin, tc.wantOK)
			}
			if got := isSupportedOpusVersion(tc.in); got != tc.supported {
				t.Fatalf("isSupportedOpusVersion(%q) = %v, want %v", tc.in, got, tc.supported)
			}
		})
	}
}

func TestVoiceNativeDependenciesMatchesProbe(t *testing.T) {
	t.Parallel()
	probe := ProbeOpus()
	deps := VoiceNativeDependencies(capability.Dependencies{
		capability.DependencyProcessContainment: true,
	})
	if !deps[capability.DependencyProcessContainment] {
		t.Fatalf("base dependency dropped: %+v", deps)
	}
	if deps[capability.DependencyVoiceNativeRuntime] != probe.Available {
		t.Fatalf("DependencyVoiceNativeRuntime = %v, want %v", deps[capability.DependencyVoiceNativeRuntime], probe.Available)
	}
	if !probe.Compiled {
		if _, err := NewOpusEncoder(OpusSampleRate, OpusChannels); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
			t.Fatalf("NewOpusEncoder err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
		}
		if _, err := NewOpusDecoder(OpusSampleRate, OpusChannels); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
			t.Fatalf("NewOpusDecoder err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
		}
	}
}

func TestOpusCodecRoundtripMonoAndStereo(t *testing.T) {
	t.Parallel()
	probe := ProbeOpus()
	if !probe.Compiled || !probe.Available {
		t.Fatalf("ProbeOpus() = %+v, want compiled and available", probe)
	}
	for _, tc := range []struct {
		name     string
		channels int
	}{
		{name: "mono", channels: 1},
		{name: "stereo", channels: OpusChannels},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			enc, err := NewOpusEncoder(OpusSampleRate, tc.channels)
			if err != nil {
				t.Fatalf("NewOpusEncoder(%d): %v", tc.channels, err)
			}
			t.Cleanup(func() { _ = enc.Close() })
			dec, err := NewOpusDecoder(OpusSampleRate, tc.channels)
			if err != nil {
				t.Fatalf("NewOpusDecoder(%d): %v", tc.channels, err)
			}
			t.Cleanup(func() { _ = dec.Close() })

			pcm := make([]int16, OpusFrameSamples*tc.channels)
			for i := range pcm {
				pcm[i] = int16((i * 73) % 6000)
			}
			pkt := make([]byte, OpusMaxPacketBytes)
			n, err := enc.Encode(pcm, pkt)
			if err != nil || n <= 0 {
				t.Fatalf("Encode = (%d, %v), want positive packet", n, err)
			}
			out := make([]int16, OpusFrameSamples*tc.channels)
			decoded, err := dec.Decode(pkt[:n], out)
			if err != nil || decoded != OpusFrameSamples {
				t.Fatalf("Decode = (%d, %v), want %d", decoded, err, OpusFrameSamples)
			}

			if err := enc.Close(); err != nil {
				t.Fatalf("enc.Close: %v", err)
			}
			if _, err := enc.Encode(pcm, pkt); !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Fatalf("closed Encode err = %v, want %s", err, ErrorCodeInvalidArgument)
			}
			if err := dec.Close(); err != nil {
				t.Fatalf("dec.Close: %v", err)
			}
			if _, err := dec.Decode(pkt[:n], out); !fault.HasCode(err, ErrorCodeInvalidArgument) {
				t.Fatalf("closed Decode err = %v, want %s", err, ErrorCodeInvalidArgument)
			}
		})
	}

	if _, err := NewOpusEncoder(16000, 1); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid sampleRate err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if _, err := NewOpusDecoder(OpusSampleRate, 3); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("invalid channels err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
}

func TestVerifyOpusChecksum(t *testing.T) {
	t.Parallel()
	valid := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	other := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	if err := VerifyOpusChecksum(valid, ""); err != nil {
		t.Fatalf("unpinned valid checksum failed: %v", err)
	}
	if err := VerifyOpusChecksum(valid, valid); err != nil {
		t.Fatalf("matching pinned checksum failed: %v", err)
	}
	if err := VerifyOpusChecksum(valid, other); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("mismatched checksum err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
	}
	if err := VerifyOpusChecksum("not-hex", ""); !fault.HasCode(err, ErrorCodeCapabilityUnavailable) {
		t.Fatalf("invalid checksum err = %v, want %s", err, ErrorCodeCapabilityUnavailable)
	}
}
