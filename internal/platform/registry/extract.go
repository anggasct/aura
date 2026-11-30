package registry

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

const tarHeaderAllowanceBytes = 16 << 20

type ExtractLimits struct {
	MaxCompressedBytes int64
	MaxExpandedBytes   int64
	MaxFileBytes       int64
	MaxEntries         int
	MaxDepth           int
	MaxPathBytes       int
}

func PluginExtractLimits() ExtractLimits {
	return ExtractLimits{
		MaxCompressedBytes: 64 << 20,
		MaxExpandedBytes:   128 << 20,
		MaxFileBytes:       64 << 20,
		MaxEntries:         4096,
		MaxDepth:           16,
		MaxPathBytes:       512,
	}
}

func SkillExtractLimits() ExtractLimits {
	return ExtractLimits{
		MaxCompressedBytes: 8 << 20,
		MaxExpandedBytes:   8 << 20,
		MaxFileBytes:       8 << 20,
		MaxEntries:         256,
		MaxDepth:           8,
		MaxPathBytes:       512,
	}
}

type boundedReader struct {
	checkCtx  func() error
	r         io.Reader
	remaining int64
	code      ErrorCode
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.checkCtx != nil {
		if err := b.checkCtx(); err != nil {
			return 0, err
		}
	}
	if b.remaining <= 0 {
		var probe [1]byte
		n, err := b.r.Read(probe[:])
		if n > 0 {
			return 0, errorf(b.code, "archive stream exceeds configured size limit")
		}
		if err != nil {
			return 0, err
		}
		return 0, errorf(b.code, "archive stream exceeds configured size limit")
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.r.Read(p)
	b.remaining -= int64(n)
	return n, err
}

type extractedEntry struct {
	exact    string
	kind     byte
	implicit bool
}

func wrapExtractError(err error, msg string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if _, ok := fault.CodeOf[ErrorCode](err); ok {
		return err
	}
	return errorf(ErrorCodeExtractInvalid, "%s: %v", msg, err)
}

func ExtractTarGz(ctx context.Context, archive io.Reader, dst *os.Root, limits ExtractLimits) error {
	if ctx == nil {
		return errorf(ErrorCodeExtractInvalid, "context is required")
	}
	if archive == nil || dst == nil {
		return errorf(ErrorCodeExtractInvalid, "archive reader and destination root are required")
	}
	if limits.MaxCompressedBytes <= 0 || limits.MaxExpandedBytes <= 0 || limits.MaxFileBytes <= 0 || limits.MaxEntries <= 0 || limits.MaxDepth <= 0 || limits.MaxPathBytes <= 0 {
		return errorf(ErrorCodeExtractInvalid, "invalid extraction limits")
	}

	compReader := &boundedReader{
		checkCtx:  ctx.Err,
		r:         archive,
		remaining: limits.MaxCompressedBytes,
		code:      ErrorCodeArchiveTooLarge,
	}
	gz, err := gzip.NewReader(compReader)
	if err != nil {
		return wrapExtractError(err, "invalid gzip archive")
	}
	defer func() { _ = gz.Close() }()

	decompReader := &boundedReader{
		checkCtx:  ctx.Err,
		r:         gz,
		remaining: limits.MaxExpandedBytes + tarHeaderAllowanceBytes,
		code:      ErrorCodeExtractInvalid,
	}
	tr := tar.NewReader(decompReader)

	seenLower := make(map[string]extractedEntry)
	entries := 0
	var expanded int64

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return wrapExtractError(err, "read tar header")
		}
		if hdr.Typeflag == tar.TypeXHeader || hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeGNULongName || hdr.Typeflag == tar.TypeGNULongLink {
			continue
		}
		if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
			return errorf(ErrorCodeExtractInvalid, "unsupported tar entry type %q for %q", hdr.Typeflag, hdr.Name)
		}
		if hdr.Mode&0o7000 != 0 {
			return errorf(ErrorCodeExtractInvalid, "privilege mode bits are forbidden on %q", hdr.Name)
		}
		entries++
		if entries > limits.MaxEntries {
			return errorf(ErrorCodeExtractInvalid, "archive exceeds maximum entry count %d", limits.MaxEntries)
		}

		rel, err := sanitizeTarPath(hdr.Name, hdr.Typeflag == tar.TypeDir, limits.MaxPathBytes, limits.MaxDepth)
		if err != nil {
			return err
		}
		if rel == "" {
			continue
		}

		lower := strings.ToLower(rel)
		if existing, exists := seenLower[lower]; exists {
			if existing.kind == tar.TypeDir && hdr.Typeflag == tar.TypeDir && existing.implicit && existing.exact == rel {
				seenLower[lower] = extractedEntry{exact: rel, kind: tar.TypeDir, implicit: false}
				continue
			}
			return errorf(ErrorCodeExtractInvalid, "duplicate or case-colliding archive entry %q", rel)
		}
		seenLower[lower] = extractedEntry{exact: rel, kind: hdr.Typeflag, implicit: false}

		if hdr.Typeflag == tar.TypeDir {
			parent := path.Dir(rel)
			if parent != "." {
				if err := ensureParentDirs(dst, parent, seenLower); err != nil {
					return err
				}
			}
			if err := mkdirIfAbsent(dst, rel); err != nil {
				return err
			}
			continue
		}

		if hdr.Size < 0 || hdr.Size > limits.MaxFileBytes {
			return errorf(ErrorCodeExtractInvalid, "archive entry %q exceeds max file size", rel)
		}
		if expanded+hdr.Size > limits.MaxExpandedBytes {
			return errorf(ErrorCodeExtractInvalid, "archive exceeds max expanded size")
		}

		parent := path.Dir(rel)
		if parent != "." {
			if err := ensureParentDirs(dst, parent, seenLower); err != nil {
				return err
			}
		}

		mode := fs.FileMode(0o600)
		if hdr.Mode&0o111 != 0 {
			mode = 0o700
		}
		file, err := dst.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return errorf(ErrorCodeExtractInvalid, "create extracted file %q: %v", rel, err)
		}
		fileLimit := min(hdr.Size, limits.MaxFileBytes)
		written, copyErr := io.Copy(file, io.LimitReader(tr, fileLimit+1))
		if copyErr != nil {
			_ = file.Close()
			return wrapExtractError(copyErr, "write extracted file")
		}
		if written > fileLimit || written != hdr.Size {
			_ = file.Close()
			return errorf(ErrorCodeExtractInvalid, "extracted file %q size mismatch", rel)
		}
		expanded += written
		if expanded > limits.MaxExpandedBytes {
			_ = file.Close()
			return errorf(ErrorCodeExtractInvalid, "archive exceeds max expanded size")
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			return errorf(ErrorCodeExtractInvalid, "sync extracted file %q: %v", rel, err)
		}
		if err := file.Close(); err != nil {
			return errorf(ErrorCodeExtractInvalid, "close extracted file %q: %v", rel, err)
		}
	}

	if _, err := io.Copy(io.Discard, decompReader); err != nil {
		return wrapExtractError(err, "drain gzip stream")
	}
	if err := gz.Close(); err != nil {
		return wrapExtractError(err, "close gzip stream")
	}
	return nil
}

func sanitizeTarPath(raw string, isDir bool, maxBytes, maxDepth int) (string, error) {
	if raw == "" {
		return "", errorf(ErrorCodeExtractInvalid, "archive contains empty entry name")
	}
	if len(raw) > maxBytes {
		return "", errorf(ErrorCodeExtractInvalid, "archive entry path exceeds %d bytes", maxBytes)
	}
	if !utf8.ValidString(raw) {
		return "", errorf(ErrorCodeExtractInvalid, "archive entry path is not valid UTF-8")
	}
	for _, r := range raw {
		if r == 0 || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return "", errorf(ErrorCodeExtractInvalid, "archive entry path contains forbidden character")
		}
	}
	if strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", errorf(ErrorCodeExtractInvalid, "archive entry path must be relative")
	}

	trimmed := raw
	for strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
	}
	if isDir {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "" || trimmed == "." {
		if isDir {
			return "", nil
		}
		return "", errorf(ErrorCodeExtractInvalid, "archive regular file has empty path")
	}
	if strings.HasSuffix(trimmed, "/") {
		return "", errorf(ErrorCodeExtractInvalid, "archive regular file path ends with slash")
	}

	segments := strings.Split(trimmed, "/")
	if len(segments) > maxDepth {
		return "", errorf(ErrorCodeExtractInvalid, "archive entry path exceeds maximum depth %d", maxDepth)
	}
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || (len(seg) >= 2 && seg[1] == ':') {
			return "", errorf(ErrorCodeExtractInvalid, "archive entry path contains invalid segment %q", seg)
		}
	}
	return strings.Join(segments, "/"), nil
}

func ensureParentDirs(dst *os.Root, dirPath string, seenLower map[string]extractedEntry) error {
	segments := strings.Split(dirPath, "/")
	cur := ""
	for _, seg := range segments {
		if cur == "" {
			cur = seg
		} else {
			cur += "/" + seg
		}
		lower := strings.ToLower(cur)
		if existing, exists := seenLower[lower]; exists {
			if existing.kind != tar.TypeDir || existing.exact != cur {
				return errorf(ErrorCodeExtractInvalid, "path or case collision on directory %q", cur)
			}
		} else {
			seenLower[lower] = extractedEntry{exact: cur, kind: tar.TypeDir, implicit: true}
		}
		if err := mkdirIfAbsent(dst, cur); err != nil {
			return err
		}
	}
	return nil
}

func mkdirIfAbsent(dst *os.Root, rel string) error {
	err := dst.Mkdir(rel, 0o700)
	if err == nil || errors.Is(err, fs.ErrExist) {
		info, statErr := dst.Lstat(rel)
		if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return errorf(ErrorCodeExtractInvalid, "extracted directory path %q is not a directory", rel)
		}
		return nil
	}
	return errorf(ErrorCodeExtractInvalid, "create extracted directory %q: %v", rel, err)
}
