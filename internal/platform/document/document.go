package document

import (
	"bytes"
	"context"
	"mime"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	MaxSourceBytes  = 8 << 20
	maxHeadingLevel = 6

	mediaTypePDF  = "application/pdf"
	mediaTypeDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	mediaTypeXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
)

type Format string

const (
	FormatPDF  Format = "pdf"
	FormatDOCX Format = "docx"
	FormatXLSX Format = "xlsx"
	FormatCSV  Format = "csv"
	FormatHTML Format = "html"
	FormatText Format = "text"
)

type Extracted struct {
	Format Format
	Text   string
}

var opaqueBinaryExts = map[string]bool{
	".zip": true, ".tar": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true,
	".7z": true, ".rar": true, ".apk": true, ".aab": true, ".ipa": true, ".jar": true,
	".war": true, ".exe": true, ".dll": true, ".so": true, ".dylib": true, ".wasm": true,
	".bin": true, ".dat": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true,
	".webp": true, ".bmp": true, ".ico": true, ".heic": true, ".heif": true, ".tiff": true,
	".tif": true, ".mp3": true, ".wav": true, ".ogg": true, ".opus": true, ".flac": true,
	".m4a": true, ".aac": true, ".mp4": true, ".mov": true, ".mkv": true, ".avi": true,
	".webm": true, ".ttf": true, ".otf": true, ".woff": true, ".woff2": true, ".class": true,
	".o": true, ".a": true, ".pyc": true, ".sqlite": true, ".db": true, ".dmg": true,
	".iso": true, ".deb": true, ".rpm": true, ".msi": true,
}

var textExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".json": true, ".yaml": true, ".yml": true,
	".toml": true, ".xml": true, ".log": true, ".go": true, ".kt": true, ".kts": true,
	".java": true, ".py": true, ".js": true, ".mjs": true, ".cjs": true, ".ts": true,
	".tsx": true, ".jsx": true, ".sql": true, ".sh": true, ".bash": true, ".zsh": true,
	".css": true, ".scss": true, ".less": true, ".ini": true, ".cfg": true, ".conf": true,
	".env": true, ".properties": true, ".gradle": true, ".rs": true, ".c": true, ".h": true,
	".cc": true, ".cpp": true, ".hpp": true, ".rb": true, ".php": true, ".swift": true,
	".dart": true, ".scala": true, ".lua": true, ".r": true, ".tf": true, ".hcl": true,
	".proto": true, ".graphql": true, ".gql": true, ".dockerfile": true, ".gitignore": true,
	".editorconfig": true,
}

var textMediaTypes = map[string]bool{
	"application/json":                  true,
	"application/ld+json":               true,
	"application/xml":                   true,
	"application/yaml":                  true,
	"application/x-yaml":                true,
	"application/toml":                  true,
	"application/javascript":            true,
	"application/x-javascript":          true,
	"application/ecmascript":            true,
	"application/x-sh":                  true,
	"application/x-shellscript":         true,
	"application/sql":                   true,
	"application/graphql":               true,
	"application/x-www-form-urlencoded": true,
}

func ExtractText(ctx context.Context, filename, mediaType string, raw []byte) (Extracted, bool, error) {
	if err := ctx.Err(); err != nil {
		return Extracted{}, false, err
	}
	if len(raw) == 0 {
		return Extracted{}, false, nil
	}
	mt := normalizeMediaType(mediaType)
	base := strings.ToLower(path.Base(strings.ReplaceAll(strings.TrimSpace(filename), "\\", "/")))
	ext := strings.ToLower(path.Ext(base))

	switch {
	case mt == mediaTypePDF || ext == ".pdf":
		text, err := ExtractPDF(ctx, raw)
		if err != nil {
			return Extracted{}, false, err
		}
		return Extracted{Format: FormatPDF, Text: text}, true, nil
	case mt == mediaTypeDOCX || ext == ".docx":
		text, err := ExtractDOCX(ctx, raw)
		if err != nil {
			return Extracted{}, false, err
		}
		return Extracted{Format: FormatDOCX, Text: text}, true, nil
	case mt == mediaTypeXLSX || ext == ".xlsx":
		text, err := ExtractXLSX(ctx, raw)
		if err != nil {
			return Extracted{}, false, err
		}
		return Extracted{Format: FormatXLSX, Text: text}, true, nil
	case mt == "text/csv" || mt == "application/csv" || mt == "text/x-csv" || ext == ".csv":
		text, err := ExtractCSV(ctx, raw)
		if err != nil {
			return Extracted{}, false, err
		}
		return Extracted{Format: FormatCSV, Text: text}, true, nil
	case mt == "text/html" || mt == "application/xhtml+xml" || ext == ".html" || ext == ".htm":
		text := ExtractHTML(raw)
		if text == "" {
			return Extracted{}, false, nil
		}
		return Extracted{Format: FormatHTML, Text: text}, true, nil
	}

	if isOpaqueBinary(mt, ext) {
		return Extracted{}, false, nil
	}

	if isExplicitText(mt, base, ext) || isValidUTF8Text(raw) {
		if len(raw) > MaxSourceBytes {
			return Extracted{}, false, errorf(ErrorCodeTooLarge, "text source exceeds %d bytes", MaxSourceBytes)
		}
		if !isValidUTF8Text(raw) {
			return Extracted{}, false, nil
		}
		trimmed := bytes.TrimPrefix(raw, utf8BOM)
		normalized := strings.ReplaceAll(string(trimmed), "\r\n", "\n")
		normalized = strings.ReplaceAll(normalized, "\r", "\n")
		return Extracted{Format: FormatText, Text: normalized}, true, nil
	}

	return Extracted{}, false, nil
}

func normalizeMediaType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(trimmed)
	if err == nil && mt != "" {
		return strings.ToLower(mt)
	}
	if semi := strings.IndexByte(trimmed, ';'); semi >= 0 {
		trimmed = trimmed[:semi]
	}
	return strings.ToLower(strings.TrimSpace(trimmed))
}

func isOpaqueBinary(mt, ext string) bool {
	if opaqueBinaryExts[ext] {
		return true
	}
	if strings.HasPrefix(mt, "image/") || strings.HasPrefix(mt, "audio/") || strings.HasPrefix(mt, "video/") || strings.HasPrefix(mt, "font/") {
		return true
	}
	switch mt {
	case "application/zip",
		"application/x-zip-compressed",
		"application/gzip",
		"application/x-gzip",
		"application/x-tar",
		"application/x-7z-compressed",
		"application/vnd.rar",
		"application/vnd.android.package-archive",
		"application/java-archive",
		"application/wasm",
		"application/x-executable",
		"application/x-mach-binary",
		"application/x-elf",
		"application/x-sqlite3",
		"application/vnd.sqlite3":
		return true
	}
	return false
}

func isExplicitText(mt, base, ext string) bool {
	if strings.HasPrefix(mt, "text/") || textMediaTypes[mt] {
		return true
	}
	if textExts[ext] {
		return true
	}
	if base == ".env.example" || strings.HasPrefix(base, ".env.") || base == "dockerfile" || base == "makefile" {
		return true
	}
	return false
}

func isValidUTF8Text(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return false
	}
	return utf8.Valid(raw)
}
