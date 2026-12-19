package vision

import (
	"bytes"
	"context"
	"image/jpeg"
	"time"
)

const (
	DefaultLiveVisionMaxBytes     int64 = 128 * 1024
	DefaultLiveVisionMaxDimension int   = 1024
	defaultLiveVisionMaxMemory    int64 = 16 * 1024 * 1024
)

type EphemeralJPEG struct {
	JPEG   []byte
	Width  int
	Height int
}

func ValidateEphemeralJPEG(ctx context.Context, raw []byte, maxBytes int64, maxDimension int) (EphemeralJPEG, error) {
	if ctx == nil {
		return EphemeralJPEG{}, errNilArgument("context")
	}
	if err := ctx.Err(); err != nil {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionDecodeFailed, "image decode was cancelled")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultLiveVisionMaxBytes
	}
	if maxDimension <= 0 {
		maxDimension = DefaultLiveVisionMaxDimension
	}
	if len(raw) == 0 {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionInvalid, "image is empty")
	}
	if int64(len(raw)) > maxBytes {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionLimitExceeded, "image exceeds the encoded byte limit")
	}
	prefixLen := clampPrefix(len(raw), sniffPrefixLen)
	mime, ok := sniffFormat(raw[:prefixLen])
	if !ok || mime != MIMEJPEG {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionFormatUnsupported, "live vision frame must be jpeg")
	}
	geometry, err := sniffDimensions(MIMEJPEG, raw)
	if err != nil {
		return EphemeralJPEG{}, err
	}
	if geometry.animated || geometry.frames > 1 {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionLimitExceeded, "animated images are not supported")
	}
	limits := Limits{
		MaxEncodedBytes:      maxBytes,
		MaxPixels:            int64(maxDimension) * int64(maxDimension),
		MaxDimension:         maxDimension,
		DecodeTimeout:        5 * time.Second,
		MaxDecodeConcurrency: 1,
		MaxTransformMemory:   defaultLiveVisionMaxMemory,
		StripMetadata:        true,
		OrientNormalize:      true,
		TransformVersion:     CurrentTransformVersion,
	}
	if err := checkGeometry(geometry.width, geometry.height, &limits); err != nil {
		return EphemeralJPEG{}, err
	}
	img, err := jpeg.Decode(bytes.NewReader(raw))
	if err != nil || img == nil {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionDecodeFailed, "jpeg decode did not complete")
	}
	oriented := applyOrientation(img, orientationOf(MIMEJPEG, raw), true)
	bounds := oriented.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if err := checkGeometry(width, height, &limits); err != nil {
		return EphemeralJPEG{}, err
	}
	encoded, err := encodeNormalized(MIMEJPEG, oriented)
	if err != nil {
		return EphemeralJPEG{}, err
	}
	if int64(len(encoded)) > maxBytes {
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionLimitExceeded, "normalized image exceeds the encoded byte limit")
	}
	return EphemeralJPEG{
		JPEG:   encoded,
		Width:  width,
		Height: height,
	}, nil
}
