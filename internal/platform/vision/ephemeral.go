package vision

import (
	"context"
	"image"
	"time"
)

const (
	DefaultLiveVisionMaxBytes     int64 = 128 * 1024
	DefaultLiveVisionMaxDimension int   = 1024
	defaultLiveVisionMaxMemory    int64 = 16 * 1024 * 1024
	defaultLiveVisionConcurrency  int   = 4
	defaultLiveVisionTimeout            = 5 * time.Second
)

var ephemeralDecodeSem = make(chan struct{}, defaultLiveVisionConcurrency)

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
	prefixLen := min(len(raw), sniffPrefixLen)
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
		DecodeTimeout:        defaultLiveVisionTimeout,
		MaxDecodeConcurrency: defaultLiveVisionConcurrency,
		MaxTransformMemory:   defaultLiveVisionMaxMemory,
		StripMetadata:        true,
		OrientNormalize:      true,
		TransformVersion:     CurrentTransformVersion,
	}
	if err := checkGeometry(geometry.width, geometry.height, &limits); err != nil {
		return EphemeralJPEG{}, err
	}

	select {
	case ephemeralDecodeSem <- struct{}{}:
	case <-ctx.Done():
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionDecodeFailed, "image decode was cancelled")
	default:
		return EphemeralJPEG{}, Errorf(ErrorCodeVisionLimitExceeded, "decode concurrency is exhausted")
	}
	transferred := false
	defer func() {
		if !transferred {
			<-ephemeralDecodeSem
		}
	}()

	svc := &Service{
		limits: limits,
		sem:    ephemeralDecodeSem,
	}
	decoded, trans, err := svc.decodeBounded(ctx, MIMEJPEG, raw)
	transferred = trans
	if err != nil {
		return EphemeralJPEG{}, err
	}
	oriented := applyOrientation(decoded.pixels, orientationOf(MIMEJPEG, raw), true)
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

type EphemeralImage struct {
	MIME   string
	Width  int
	Height int
	Pixels image.Image
}

func DecodeEphemeralImage(ctx context.Context, raw []byte, declaredMIME string, maxBytes int64, maxDimension int) (EphemeralImage, error) {
	if ctx == nil {
		return EphemeralImage{}, errNilArgument("context")
	}
	if err := ctx.Err(); err != nil {
		return EphemeralImage{}, Errorf(ErrorCodeVisionDecodeFailed, "image decode was cancelled")
	}
	if maxBytes <= 0 {
		maxBytes = DefaultLiveVisionMaxBytes
	}
	if maxDimension <= 0 {
		maxDimension = DefaultLiveVisionMaxDimension
	}
	if len(raw) == 0 {
		return EphemeralImage{}, Errorf(ErrorCodeVisionInvalid, "image is empty")
	}
	if int64(len(raw)) > maxBytes {
		return EphemeralImage{}, Errorf(ErrorCodeVisionLimitExceeded, "image exceeds the encoded byte limit")
	}
	prefixLen := min(len(raw), sniffPrefixLen)
	mime, ok := sniffFormat(raw[:prefixLen])
	if !ok {
		return EphemeralImage{}, Errorf(ErrorCodeVisionFormatUnsupported, "image format is not supported")
	}
	if declared := normalizeDeclaredMIME(declaredMIME); declared != "" && declared != mime {
		return EphemeralImage{}, Errorf(ErrorCodeVisionInvalid, "declared media type does not match sniffed bytes")
	}
	geometry, err := sniffDimensions(mime, raw)
	if err != nil {
		return EphemeralImage{}, err
	}
	if geometry.animated || geometry.frames > 1 {
		return EphemeralImage{}, Errorf(ErrorCodeVisionLimitExceeded, "animated images are not supported")
	}
	limits := Limits{
		MaxEncodedBytes:      maxBytes,
		MaxPixels:            int64(maxDimension) * int64(maxDimension),
		MaxDimension:         maxDimension,
		DecodeTimeout:        defaultLiveVisionTimeout,
		MaxDecodeConcurrency: defaultLiveVisionConcurrency,
		MaxTransformMemory:   defaultLiveVisionMaxMemory,
		StripMetadata:        true,
		OrientNormalize:      true,
		TransformVersion:     CurrentTransformVersion,
	}
	if err := checkGeometry(geometry.width, geometry.height, &limits); err != nil {
		return EphemeralImage{}, err
	}

	select {
	case ephemeralDecodeSem <- struct{}{}:
	case <-ctx.Done():
		return EphemeralImage{}, Errorf(ErrorCodeVisionDecodeFailed, "image decode was cancelled")
	default:
		return EphemeralImage{}, Errorf(ErrorCodeVisionLimitExceeded, "decode concurrency is exhausted")
	}
	transferred := false
	defer func() {
		if !transferred {
			<-ephemeralDecodeSem
		}
	}()

	svc := &Service{
		limits: limits,
		sem:    ephemeralDecodeSem,
	}
	decoded, trans, err := svc.decodeBounded(ctx, mime, raw)
	transferred = trans
	if err != nil {
		return EphemeralImage{}, err
	}
	oriented := applyOrientation(decoded.pixels, orientationOf(mime, raw), true)
	bounds := oriented.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if err := checkGeometry(width, height, &limits); err != nil {
		return EphemeralImage{}, err
	}
	return EphemeralImage{
		MIME:   mime,
		Width:  width,
		Height: height,
		Pixels: oriented,
	}, nil
}
