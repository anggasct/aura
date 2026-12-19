package avatar

import (
	"context"
	"fmt"
	"image"

	"github.com/anggasct/aura/internal/platform/vision"
)

func DistillStylizedRigFromImage(ctx context.Context, raw []byte, declaredMIME string) (RigManifest, error) {
	if len(raw) == 0 {
		return RigManifest{}, errorf(ErrorCodeImageRejected, "image payload must not be empty")
	}
	if int64(len(raw)) > MaxStylizeImageBytes {
		return RigManifest{}, errorf(ErrorCodeImageRejected, "image exceeds 2 MiB limit")
	}
	sanitized, err := vision.DecodeEphemeralImage(ctx, raw, declaredMIME, MaxStylizeImageBytes, MaxStylizeDimension)
	if err != nil {
		return RigManifest{}, wrapErr(ErrorCodeImageRejected, "untrusted image failed sanitization", err)
	}
	palette := extractQuantizedPalette(sanitized.Pixels)
	manifest := RigManifest{
		Schema:      RigSchemaV1,
		Geometry:    PresetCustomStylized,
		Palette:     palette,
		MotionScale: 1.0,
		VisemeGain:  1.0,
	}
	if err := ValidateManifest(&manifest); err != nil {
		return RigManifest{}, err
	}
	return manifest, nil
}

func extractQuantizedPalette(img image.Image) RigPalette {
	if img == nil {
		return AccentPalette(AccentElectricCyan)
	}
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return AccentPalette(AccentElectricCyan)
	}

	stepX := max(1, w/32)
	stepY := max(1, h/32)

	var (
		darkSumR, darkSumG, darkSumB, darkCount       uint64
		midSumR, midSumG, midSumB, midCount           uint64
		brightSumR, brightSumG, brightSumB, brightCnt uint64
	)

	for y := bounds.Min.Y; y < bounds.Max.Y; y += stepY {
		for x := bounds.Min.X; x < bounds.Max.X; x += stepX {
			r16, g16, b16, a16 := img.At(x, y).RGBA()
			if a16 < 0x4000 {
				continue
			}
			r := uint64(r16 >> 8)
			g := uint64(g16 >> 8)
			b := uint64(b16 >> 8)
			luma := (299*r + 587*g + 114*b) / 1000
			switch {
			case luma < 72:
				darkSumR += r
				darkSumG += g
				darkSumB += b
				darkCount++
			case luma > 168:
				brightSumR += r
				brightSumG += g
				brightSumB += b
				brightCnt++
			default:
				midSumR += r
				midSumG += g
				midSumB += b
				midCount++
			}
		}
	}

	shell := "#0A0A0B"
	if darkCount > 0 {
		shell = formatQuantizedHex(darkSumR/darkCount, darkSumG/darkCount, darkSumB/darkCount)
	}
	core := "#22D3EE"
	if brightCnt > 0 {
		core = formatQuantizedHex(brightSumR/brightCnt, brightSumG/brightCnt, brightSumB/brightCnt)
	} else if midCount > 0 {
		core = formatQuantizedHex(midSumR/midCount, midSumG/midCount, midSumB/midCount)
	}
	rim := "#38BDF8"
	if midCount > 0 {
		rim = formatQuantizedHex(midSumR/midCount, midSumG/midCount, midSumB/midCount)
	} else if brightCnt > 0 {
		rim = core
	}

	return RigPalette{
		Core:  core,
		Shell: shell,
		Rim:   rim,
	}
}

func formatQuantizedHex(r, g, b uint64) string {
	qr := min(uint64(255), (r/16)*16+8)
	qg := min(uint64(255), (g/16)*16+8)
	qb := min(uint64(255), (b/16)*16+8)
	return fmt.Sprintf("#%02X%02X%02X", qr, qg, qb)
}
