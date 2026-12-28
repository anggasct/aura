package imagegen

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/platform/storage"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	ThumbnailMaxEdge  = 384
	ThumbnailJPEGQual = 82
)

func RenderThumbnailJPEG(raw []byte) ([]byte, error) {
	if len(raw) == 0 {
		return nil, errorf(ErrorCodeOutputInvalid, "image payload is empty")
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, wrapError(ErrorCodeOutputInvalid, "decode image for thumbnail", err)
	}
	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, errorf(ErrorCodeOutputInvalid, "image has invalid dimensions")
	}
	dstW, dstH := fitThumbnailBounds(srcW, srcH, ThumbnailMaxEdge)
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)

	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: ThumbnailJPEGQual}); err != nil {
		return nil, wrapError(ErrorCodeOutputInvalid, "encode thumbnail jpeg", err)
	}
	return out.Bytes(), nil
}

func fitThumbnailBounds(w, h, maxEdge int) (dstW, dstH int) {
	if w <= maxEdge && h <= maxEdge {
		return w, h
	}
	if w >= h {
		scale := float64(maxEdge) / float64(w)
		nh := max(1, int(math.Round(float64(h)*scale)))
		return maxEdge, nh
	}
	scale := float64(maxEdge) / float64(h)
	nw := max(1, int(math.Round(float64(w)*scale)))
	return nw, maxEdge
}

func normalizeDigestHex(digest string) (string, error) {
	d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(digest)), "sha256:")
	if len(d) != 64 {
		return "", errorf(ErrorCodeInvalidArgument, "invalid digest length")
	}
	if _, err := hex.DecodeString(d); err != nil {
		return "", errorf(ErrorCodeInvalidArgument, "invalid digest hex")
	}
	return d, nil
}

func thumbnailRelPath(digestHex string) string {
	return storage.ThumbnailRelPath(digestHex)
}

func WriteThumbnailAtomic(storageRoot, digest string, jpegBytes []byte) error {
	if strings.TrimSpace(storageRoot) == "" || len(jpegBytes) == 0 {
		return nil
	}
	digestHex, err := normalizeDigestHex(digest)
	if err != nil {
		return err
	}
	rel := thumbnailRelPath(digestHex)
	subDir := filepath.Join(storageRoot, "thumbnails", digestHex[:2])
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		return fmt.Errorf("imagegen: create thumbnail directory: %w", err)
	}
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		return fmt.Errorf("imagegen: open storage root for thumbnail: %w", err)
	}
	defer func() { _ = root.Close() }()

	tmpName := path.Join("thumbnails", digestHex[:2], digestHex+"_384.jpg.tmp-"+newRandomID(""))
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("imagegen: create thumbnail temp file: %w", err)
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = root.Remove(tmpName)
		}
	}()
	if _, err := f.Write(jpegBytes); err != nil {
		_ = f.Close()
		return fmt.Errorf("imagegen: write thumbnail temp file: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("imagegen: sync thumbnail temp file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("imagegen: close thumbnail temp file: %w", err)
	}
	if err := root.Rename(tmpName, rel); err != nil {
		return fmt.Errorf("imagegen: rename thumbnail into place: %w", err)
	}
	removeTmp = false
	if dirF, dErr := root.Open(path.Join("thumbnails", digestHex[:2])); dErr == nil {
		_ = dirF.Sync()
		_ = dirF.Close()
	}
	return nil
}

func ReadThumbnail(storageRoot, digest string) (thumbData []byte, found bool, retErr error) {
	if strings.TrimSpace(storageRoot) == "" {
		return nil, false, nil
	}
	digestHex, err := normalizeDigestHex(digest)
	if err != nil {
		return nil, false, err
	}
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("imagegen: open storage root for thumbnail read: %w", err)
	}
	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(thumbnailRelPath(digestHex))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("imagegen: read thumbnail: %w", err)
	}
	return data, true, nil
}

func DeleteThumbnail(storageRoot, digest string) error {
	if strings.TrimSpace(storageRoot) == "" {
		return nil
	}
	digestHex, err := normalizeDigestHex(digest)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(storageRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("imagegen: open storage root for thumbnail delete: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := root.Remove(thumbnailRelPath(digestHex)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("imagegen: remove thumbnail: %w", err)
	}
	return nil
}
