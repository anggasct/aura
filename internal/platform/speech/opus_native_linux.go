//go:build linux && voice_native && cgo

package speech

/*
#cgo pkg-config: opus
#cgo LDFLAGS: -ldl
#define _GNU_SOURCE
#include <dlfcn.h>
#include <opus/opus.h>

static const char* aura_opus_version(void) {
	return opus_get_version_string();
}

static const char* aura_opus_library_path(void) {
	Dl_info info;
	if (dladdr((const void *)opus_get_version_string, &info) == 0 || info.dli_fname == NULL) {
		return "";
	}
	return info.dli_fname;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"

	"gopkg.in/hraban/opus.v2"

	"github.com/anggasct/aura/internal/platform/fault"
)

const maxOpusLibraryBytes = 32 * 1024 * 1024

var (
	opusExpectedSHA256 string
	probeOpusOnce      = sync.OnceValue(runOpusProbe)
)

func ProbeOpus() OpusProbeResult {
	return probeOpusOnce()
}

func runOpusProbe() OpusProbeResult {
	version := C.GoString(C.aura_opus_version())
	if !isSupportedOpusVersion(version) {
		return OpusProbeResult{
			Compiled: true,
			Version:  version,
			Reason:   "unsupported libopus version",
		}
	}
	libPath := C.GoString(C.aura_opus_library_path())
	checksum, err := hashOpusLibrary(libPath)
	if err != nil {
		return OpusProbeResult{
			Compiled: true,
			Version:  version,
			Reason:   "libopus checksum verification failed",
		}
	}
	if err := VerifyOpusChecksum(checksum, opusExpectedSHA256); err != nil {
		return OpusProbeResult{
			Compiled:      true,
			Version:       version,
			LibrarySHA256: checksum,
			Reason:        "libopus pinned checksum mismatch",
		}
	}
	if err := verifyOpusABI(); err != nil {
		return OpusProbeResult{
			Compiled:      true,
			Version:       version,
			LibrarySHA256: checksum,
			Reason:        "libopus ABI verification failed",
		}
	}
	return OpusProbeResult{
		Compiled:      true,
		Available:     true,
		Version:       version,
		LibrarySHA256: checksum,
	}
}

func hashOpusLibrary(rawPath string) (string, error) {
	if rawPath == "" {
		return "", fault.New(ErrorCodeCapabilityUnavailable, "libopus path is unavailable")
	}
	resolved, err := filepath.EvalSymlinks(rawPath)
	if err != nil {
		return "", fault.Wrap(ErrorCodeCapabilityUnavailable, "resolve libopus shared object", err)
	}
	dir := filepath.Dir(resolved)
	base := filepath.Base(resolved)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fault.Wrap(ErrorCodeCapabilityUnavailable, "open libopus directory", err)
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(base)
	if err != nil {
		return "", fault.Wrap(ErrorCodeCapabilityUnavailable, "open libopus shared object", err)
	}
	defer func() { _ = f.Close() }()
	hasher := sha256.New()
	written, err := io.Copy(hasher, io.LimitReader(f, maxOpusLibraryBytes+1))
	if err != nil {
		return "", fault.Wrap(ErrorCodeCapabilityUnavailable, "hash libopus shared object", err)
	}
	if written == 0 || written > maxOpusLibraryBytes {
		return "", fault.New(ErrorCodeCapabilityUnavailable, "libopus shared object size is out of bounds")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func verifyOpusABI() error {
	enc, err := opus.NewEncoder(OpusSampleRate, OpusChannels, opus.AppVoIP)
	if err != nil {
		return err
	}
	dec, err := opus.NewDecoder(OpusSampleRate, OpusChannels)
	if err != nil {
		return err
	}
	pcm := make([]int16, OpusFrameSamples*OpusChannels)
	pkt := make([]byte, OpusMaxPacketBytes)
	n, err := enc.Encode(pcm, pkt)
	if err != nil || n <= 0 {
		return fault.New(ErrorCodeCapabilityUnavailable, "libopus encode self-test failed")
	}
	out := make([]int16, OpusFrameSamples*OpusChannels)
	decoded, err := dec.Decode(pkt[:n], out)
	if err != nil || decoded != OpusFrameSamples {
		return fault.New(ErrorCodeCapabilityUnavailable, "libopus decode self-test failed")
	}
	return nil
}

type nativeOpusEncoder struct {
	mu     sync.Mutex
	enc    *opus.Encoder
	closed bool
}

type nativeOpusDecoder struct {
	mu     sync.Mutex
	dec    *opus.Decoder
	closed bool
}

func NewOpusEncoder(sampleRate, channels int) (OpusEncoder, error) {
	if sampleRate != OpusSampleRate || (channels != 1 && channels != OpusChannels) {
		return nil, fault.New(ErrorCodeInvalidArgument, "opus encoder requires 48000 Hz mono or stereo")
	}
	if probe := ProbeOpus(); !probe.Available {
		return nil, fault.New(ErrorCodeCapabilityUnavailable, "libopus runtime is unavailable")
	}
	enc, err := opus.NewEncoder(sampleRate, channels, opus.AppVoIP)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCapabilityUnavailable, "create opus encoder", err)
	}
	return &nativeOpusEncoder{enc: enc}, nil
}

func (e *nativeOpusEncoder) Encode(pcm16 []int16, dst []byte) (int, error) {
	if e == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus encoder must not be nil")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed || e.enc == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus encoder is closed")
	}
	n, err := e.enc.Encode(pcm16, dst)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeInvalidAudio, "encode opus frame", err)
	}
	return n, nil
}

func (e *nativeOpusEncoder) Close() error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	e.closed = true
	e.enc = nil
	e.mu.Unlock()
	return nil
}

func NewOpusDecoder(sampleRate, channels int) (OpusDecoder, error) {
	if sampleRate != OpusSampleRate || (channels != 1 && channels != OpusChannels) {
		return nil, fault.New(ErrorCodeInvalidArgument, "opus decoder requires 48000 Hz mono or stereo")
	}
	if probe := ProbeOpus(); !probe.Available {
		return nil, fault.New(ErrorCodeCapabilityUnavailable, "libopus runtime is unavailable")
	}
	dec, err := opus.NewDecoder(sampleRate, channels)
	if err != nil {
		return nil, fault.Wrap(ErrorCodeCapabilityUnavailable, "create opus decoder", err)
	}
	return &nativeOpusDecoder{dec: dec}, nil
}

func (d *nativeOpusDecoder) Decode(packet []byte, dst []int16) (int, error) {
	if d == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus decoder must not be nil")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.dec == nil {
		return 0, fault.New(ErrorCodeInvalidArgument, "opus decoder is closed")
	}
	n, err := d.dec.Decode(packet, dst)
	if err != nil {
		return 0, fault.Wrap(ErrorCodeInvalidAudio, "decode opus frame", err)
	}
	return n, nil
}

func (d *nativeOpusDecoder) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	d.closed = true
	d.dec = nil
	d.mu.Unlock()
	return nil
}
