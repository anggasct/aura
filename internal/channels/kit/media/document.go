package media

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

const docxMediaType = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

var textDocumentTypes = []string{"text/markdown", "text/plain", "text/html", "text/csv"}

func IsTextDocument(contentType string) bool {
	mediaType := storage.BaseMediaType(contentType)
	for _, candidate := range textDocumentTypes {
		if mediaType == candidate {
			return true
		}
	}
	return false
}

func isBinaryKnowledgeDocument(contentType string) bool {
	mediaType := storage.BaseMediaType(contentType)
	return mediaType == pdfMediaType || mediaType == docxMediaType
}

func IsKnowledgeDocument(contentType string) bool {
	return IsTextDocument(contentType) || isBinaryKnowledgeDocument(contentType)
}

func Attachable(contentType string) bool {
	return Eligible(contentType) || IsKnowledgeDocument(contentType)
}

const (
	genericMediaType = "application/octet-stream"
	textChunkBytes   = 32 << 10
)

var (
	textAliases   = []string{"text/x-markdown", "application/csv", "text/x-csv"}
	pdfMagicBytes = []byte("%PDF-")
	zipMagicBytes = []byte{'P', 'K', 0x03, 0x04}
)

var textExtensions = map[string]string{
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".txt":      "text/plain",
	".html":     "text/html",
	".htm":      "text/html",
	".csv":      "text/csv",
}

var binaryDocumentExtensions = map[string]string{
	".pdf":  pdfMediaType,
	".docx": docxMediaType,
}

type Intake struct {
	MediaType string
	Sniff     bool
}

func NewIntake(filename, declared string) (Intake, bool) {
	base := storage.BaseMediaType(declared)
	ext := strings.ToLower(path.Ext(SanitizeFilename(filename)))
	canonical, textName := textExtensions[ext]
	if Attachable(base) {
		return Intake{MediaType: base, Sniff: IsTextDocument(base) && textName}, true
	}
	if base != "" && base != genericMediaType && !slices.Contains(textAliases, base) {
		return Intake{}, false
	}
	if textName {
		return Intake{MediaType: canonical, Sniff: true}, true
	}
	if base == "" || base == genericMediaType {
		if binaryType, ok := binaryDocumentExtensions[ext]; ok {
			return Intake{MediaType: binaryType, Sniff: true}, true
		}
	}
	return Intake{}, false
}

func (i Intake) Served(contentType string, genericForAny bool) bool {
	served := storage.BaseMediaType(contentType)
	switch {
	case served == "":
		return true
	case served == genericMediaType:
		return i.Sniff || genericForAny
	case IsTextDocument(i.MediaType):
		return IsTextDocument(served) || slices.Contains(textAliases, served)
	case i.MediaType == docxMediaType:
		return served == docxMediaType
	}
	return Eligible(served)
}

func (i Intake) Verify(content *os.File) error {
	if !i.Sniff {
		return nil
	}
	switch i.MediaType {
	case pdfMediaType:
		return requireMagic(content, pdfMagicBytes)
	case docxMediaType:
		return requireMagic(content, zipMagicBytes)
	default:
		return requireText(content)
	}
}

func requireMagic(content *os.File, magic []byte) error {
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return fault.Wrap(ErrorCodeIncomplete, "content is not rewindable", err)
	}
	header := make([]byte, len(magic))
	if _, err := io.ReadFull(content, header); err != nil {
		return fault.New(ErrorCodeContentMismatch, "content does not match expected document header")
	}
	if !bytes.Equal(header, magic) {
		return fault.New(ErrorCodeContentMismatch, "content does not match expected document header")
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return fault.Wrap(ErrorCodeIncomplete, "content is not rewindable", err)
	}
	return nil
}

func requireText(content *os.File) error {
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return fault.Wrap(ErrorCodeIncomplete, "content is not rewindable", err)
	}
	buffer := make([]byte, textChunkBytes+utf8.UTFMax)
	carried := 0
	for {
		read, err := content.Read(buffer[carried:])
		window := buffer[:carried+read]
		if bytes.IndexByte(window[carried:], 0) >= 0 {
			return fault.New(ErrorCodeNotText, "content holds a NUL byte")
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return fault.Wrap(ErrorCodeIncomplete, "content did not arrive completely", err)
		}
		valid := len(window)
		if !errors.Is(err, io.EOF) {
			valid = completeRunes(window)
		}
		if !utf8.Valid(window[:valid]) {
			return fault.New(ErrorCodeNotText, "content is not UTF-8")
		}
		carried = copy(buffer, window[valid:])
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return fault.Wrap(ErrorCodeIncomplete, "content is not rewindable", err)
	}
	return nil
}

func completeRunes(window []byte) int {
	end := len(window)
	for back := 1; back < utf8.UTFMax && back <= end; back++ {
		if utf8.RuneStart(window[end-back]) {
			if !utf8.FullRune(window[end-back:]) {
				return end - back
			}
			break
		}
	}
	return end
}

func ReferencePart(summary *ArtifactSummary, contentType string) string {
	var builder strings.Builder
	builder.WriteString("[attachment ")
	builder.WriteString(turn.QuoteUntrustedName(SanitizeFilename(summary.Filename)))
	builder.WriteByte(' ')
	builder.WriteString(storage.BaseMediaType(contentType))
	builder.WriteByte(' ')
	builder.WriteString(strconv.FormatInt(summary.SizeBytes, 10))
	builder.WriteString(" bytes artifact:")
	builder.WriteString(summary.RefID)
	builder.WriteByte(']')
	return builder.String()
}
