package telephony_test

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/anggasct/aura/internal/platform/telephony"
)

func TestTelephonyG711AndResampleRoundTrip(t *testing.T) {
	t.Parallel()

	const samples16k = 320
	pcm16k := make([]byte, samples16k*2)
	for i := range samples16k {
		val := int16(12000 * math.Sin(2*math.Pi*440*float64(i)/16000.0))
		binary.LittleEndian.PutUint16(pcm16k[i*2:], uint16(val))
	}

	pcmu8k, err := telephony.PCM16KToPCMU8K(pcm16k)
	if err != nil {
		t.Fatalf("PCM16KToPCMU8K: %v", err)
	}
	if len(pcmu8k) != samples16k/2 {
		t.Fatalf("len(pcmu8k) = %d, want %d", len(pcmu8k), samples16k/2)
	}

	restored := telephony.PCMU8KToPCM16K(pcmu8k)
	if len(restored) != len(pcm16k) {
		t.Fatalf("len(restored) = %d, want %d", len(restored), len(pcm16k))
	}

	var maxDiff float64
	for i := range samples16k - 2 {
		orig := float64(int16(binary.LittleEndian.Uint16(pcm16k[i*2:])))
		got := float64(int16(binary.LittleEndian.Uint16(restored[i*2:])))
		diff := math.Abs(orig - got)
		if diff > maxDiff {
			maxDiff = diff
		}
	}
	if maxDiff > 2500 {
		t.Fatalf("round-trip max sample error = %.1f, too high", maxDiff)
	}

	frame, err := telephony.TranscodeFrame(telephony.MediaFrame{
		Encoding: telephony.EncodingPCM16K,
		Payload:  pcm16k,
		Seq:      7,
	}, telephony.EncodingPCMU8K)
	if err != nil {
		t.Fatalf("TranscodeFrame PCM16K->PCMU8K: %v", err)
	}
	if frame.Encoding != telephony.EncodingPCMU8K || frame.Seq != 7 {
		t.Fatalf("unexpected transcoded frame metadata: %+v", frame)
	}
}
