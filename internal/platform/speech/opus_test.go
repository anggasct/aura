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
