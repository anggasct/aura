//go:build linux && voice_native && cgo

package speech

import (
	"math"
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestOpusNativeProbeAndRoundTrip(t *testing.T) {
	t.Parallel()
	probe := ProbeOpus()
	if !probe.Compiled || !probe.Available {
		t.Fatalf("ProbeOpus() = %+v, want compiled and available", probe)
	}
	if !isSupportedOpusVersion(probe.Version) {
		t.Fatalf("ProbeOpus().Version = %q, want >= 1.3", probe.Version)
	}
	if len(probe.LibrarySHA256) != 64 {
		t.Fatalf("ProbeOpus().LibrarySHA256 len = %d, want 64", len(probe.LibrarySHA256))
	}

	enc, err := NewOpusEncoder(OpusSampleRate, OpusChannels)
	if err != nil {
		t.Fatalf("NewOpusEncoder: %v", err)
	}
	dec, err := NewOpusDecoder(OpusSampleRate, OpusChannels)
	if err != nil {
		t.Fatalf("NewOpusDecoder: %v", err)
	}

	pcm := make([]int16, OpusFrameSamples*OpusChannels)
	for i := range OpusFrameSamples {
		v := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/float64(OpusSampleRate)))
		pcm[i*2] = v
		pcm[i*2+1] = v
	}
	encoded := make([]byte, OpusMaxPacketBytes)
	n, err := enc.Encode(pcm, encoded)
	if err != nil || n <= 0 {
		t.Fatalf("Encode = (%d, %v), want positive bytes", n, err)
	}
	decoded := make([]int16, OpusFrameSamples*OpusChannels)
	samples, err := dec.Decode(encoded[:n], decoded)
	if err != nil || samples != OpusFrameSamples {
		t.Fatalf("Decode = (%d, %v), want %d samples", samples, err, OpusFrameSamples)
	}

	if err := enc.Close(); err != nil {
		t.Fatalf("enc.Close: %v", err)
	}
	if err := dec.Close(); err != nil {
		t.Fatalf("dec.Close: %v", err)
	}
	if _, err := enc.Encode(pcm, encoded); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Encode after Close err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
	if _, err := dec.Decode(encoded[:n], decoded); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("Decode after Close err = %v, want %s", err, ErrorCodeInvalidArgument)
	}
}
