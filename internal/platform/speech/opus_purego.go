//go:build !(linux && voice_native && cgo)

package speech

import (
	"sync"

	"github.com/pion/opus"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	pureGoOpusVersion = "pion-opus-purego-v0.2.0"
	pureGoOpusBitrate = 64000
)

var probePureGoOpusOnce = sync.OnceValue(runPureGoOpusProbe)

func ProbeOpus() OpusProbeResult {
	return probePureGoOpusOnce()
}

func runPureGoOpusProbe() OpusProbeResult {
	if err := verifyPureGoOpus(); err != nil {
		return OpusProbeResult{
			Compiled: true,
			Version:  pureGoOpusVersion,
			Reason:   err.Error(),
		}
	}
	return OpusProbeResult{
		Compiled:  true,
		Available: true,
		Version:   pureGoOpusVersion,
	}
}

func verifyPureGoOpus() error {
	enc, err := newPureGoOpusEncoder(OpusSampleRate, OpusChannels)
	if err != nil {
		return err
	}
	defer func() { _ = enc.Close() }()
	dec, err := newPureGoOpusDecoder(OpusSampleRate, OpusChannels)
	if err != nil {
		return err
	}
	defer func() { _ = dec.Close() }()

	pcm := make([]int16, OpusFrameSamples*OpusChannels)
	pkt := make([]byte, OpusMaxPacketBytes)
	n, err := enc.Encode(pcm, pkt)
	if err != nil || n <= 0 {
		return fault.New(ErrorCodeCapabilityUnavailable, "pure-go opus encode self-test failed")
	}
	out := make([]int16, OpusFrameSamples*OpusChannels)
	decoded, err := dec.Decode(pkt[:n], out)
	if err != nil || decoded != OpusFrameSamples {
		return fault.New(ErrorCodeCapabilityUnavailable, "pure-go opus decode self-test failed")
	}
	return nil
}

type pureGoOpusEncoder struct {
	mu       sync.Mutex
	enc      *opus.Encoder
	channels int
	scratch  []float32
	closed   bool
}

type pureGoOpusDecoder struct {
	mu       sync.Mutex
	dec      opus.Decoder
	channels int
	closed   bool
}

func newPureGoOpusEncoder(sampleRate, channels int) (*pureGoOpusEncoder, error) {
	if sampleRate != OpusSampleRate || (channels != 1 && channels != OpusChannels) {
		return nil, fault.New(ErrorCodeInvalidArgument, "opus encoder requires 48000 Hz mono or stereo")
	}
	enc, err := opus.NewEncoder(
		opus.WithSampleRate(sampleRate),
		opus.WithChannels(channels),
		opus.WithApplication(opus.ApplicationVoIP),
		opus.WithBitrate(pureGoOpusBitrate),
	)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCapabilityUnavailable, "create pure-go opus encoder", err)
	}
	return &pureGoOpusEncoder{
		enc:      enc,
		channels: channels,
		scratch:  make([]float32, OpusFrameSamples*channels),
	}, nil
}

func NewOpusEncoder(sampleRate, channels int) (OpusEncoder, error) {
	if sampleRate != OpusSampleRate || (channels != 1 && channels != OpusChannels) {
		return nil, fault.New(ErrorCodeInvalidArgument, "opus encoder requires 48000 Hz mono or stereo")
	}
	if probe := ProbeOpus(); !probe.Available {
		return nil, fault.New(ErrorCodeCapabilityUnavailable, "opus runtime is unavailable")
	}
	return newPureGoOpusEncoder(sampleRate, channels)
}

func (e *pureGoOpusEncoder) Encode(pcm16 []int16, dst []byte) (int, error) {
	if e == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus encoder must not be nil")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.enc == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus encoder is closed")
	}
	expected := OpusFrameSamples * e.channels
	if len(pcm16) != expected {
		return 0, fault.New(ErrorCodeInvalidAudio, "opus encode requires a 20ms PCM16 frame")
	}
	for i, sample := range pcm16 {
		e.scratch[i] = float32(sample) / 32768.0
	}
	n, err := e.enc.EncodeFloat32(e.scratch, dst)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeInvalidAudio, "encode opus frame", err)
	}
	return n, nil
}

func (e *pureGoOpusEncoder) Close() error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	e.closed = true
	e.enc = nil
	e.scratch = nil
	e.mu.Unlock()
	return nil
}

func newPureGoOpusDecoder(sampleRate, channels int) (*pureGoOpusDecoder, error) {
	if sampleRate != OpusSampleRate || (channels != 1 && channels != OpusChannels) {
		return nil, fault.New(ErrorCodeInvalidArgument, "opus decoder requires 48000 Hz mono or stereo")
	}
	dec, err := opus.NewDecoderWithOutput(sampleRate, channels)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCapabilityUnavailable, "create pure-go opus decoder", err)
	}
	return &pureGoOpusDecoder{
		dec:      dec,
		channels: channels,
	}, nil
}

func NewOpusDecoder(sampleRate, channels int) (OpusDecoder, error) {
	if sampleRate != OpusSampleRate || (channels != 1 && channels != OpusChannels) {
		return nil, fault.New(ErrorCodeInvalidArgument, "opus decoder requires 48000 Hz mono or stereo")
	}
	if probe := ProbeOpus(); !probe.Available {
		return nil, fault.New(ErrorCodeCapabilityUnavailable, "opus runtime is unavailable")
	}
	return newPureGoOpusDecoder(sampleRate, channels)
}

func (d *pureGoOpusDecoder) Decode(packet []byte, dst []int16) (int, error) {
	if d == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus decoder must not be nil")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus decoder is closed")
	}
	n, err := d.dec.DecodeToInt16(packet, dst)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeInvalidAudio, "decode opus frame", err)
	}
	return n, nil
}

func (d *pureGoOpusDecoder) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	return nil
}
