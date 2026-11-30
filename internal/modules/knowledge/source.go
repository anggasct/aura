package knowledge

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/fault"
)

const (
	MaxSourceBytes         = 8 << 20
	MaxChunksPerSource     = 8000
	MaxChunksPerCollection = 100000
	MaxChunksTotal         = 500000
	IngestVersion          = 4

	mediaTypePDF  = "application/pdf"
	mediaTypeDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"

	maxLabelRunes         = 120
	maxURIBytes           = 2048
	maxHTTPValidatorBytes = 512
	fetchTimeout          = 30 * time.Second
	acceptHeader          = "text/html, text/markdown, text/plain, text/csv, application/pdf, application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	fallbackLabel         = "source"
	labelSeparator        = '-'
)

type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

type loadedSource struct {
	kind         string
	uri          string
	label        string
	format       Format
	data         []byte
	etag         string
	lastModified string
	notModified  bool
}

type urlConditions struct {
	etag         string
	lastModified string
}

func isBinaryFormat(format Format) bool {
	return format == FormatPDF || format == FormatDOCX
}

func fileFormat(name string) (Format, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return FormatMarkdown, true
	case ".txt":
		return FormatText, true
	case ".html", ".htm":
		return FormatHTML, true
	case ".pdf":
		return FormatPDF, true
	case ".docx":
		return FormatDOCX, true
	case ".csv":
		return FormatCSV, true
	}
	return "", false
}

func loadStream(stream *Stream) (*loadedSource, error) {
	format, err := streamFormat(stream.Name, stream.MediaType)
	if err != nil {
		return nil, err
	}
	if stream.Size > MaxSourceBytes {
		return nil, Errorf(ErrorCodeSourceTooLarge, "source exceeds %d bytes", MaxSourceBytes)
	}
	data, err := readBounded(stream.Reader)
	if err != nil {
		return nil, err
	}
	if !isBinaryFormat(format) {
		if err := requireText(data); err != nil {
			return nil, err
		}
	}
	rawLabel := stream.Label
	if rawLabel == "" {
		rawLabel = path.Base(stream.Name)
	}
	return &loadedSource{
		kind:   SourceKindFile,
		uri:    stream.URI,
		label:  sanitizeLabel(rawLabel),
		format: format,
		data:   data,
	}, nil
}

func streamFormat(name, mediaType string) (Format, error) {
	if mediaType == "" {
		format, ok := fileFormat(name)
		if !ok {
			return "", Errorf(ErrorCodeSourceUnsupported, "only .md, .markdown, .txt, .html, .htm, .pdf, .docx and .csv files are supported")
		}
		return format, nil
	}
	base := mediaType
	if idx := strings.IndexByte(base, ';'); idx >= 0 {
		base = base[:idx]
	}
	base = strings.ToLower(strings.TrimSpace(base))
	switch base {
	case "text/html", "application/xhtml+xml":
		return FormatHTML, nil
	case "text/markdown", "text/x-markdown":
		return FormatMarkdown, nil
	case "text/csv", "application/csv", "text/x-csv":
		return FormatCSV, nil
	case mediaTypePDF:
		return FormatPDF, nil
	case mediaTypeDOCX:
		return FormatDOCX, nil
	case "text/plain":
		switch strings.ToLower(path.Ext(name)) {
		case ".md", ".markdown":
			return FormatMarkdown, nil
		case ".csv":
			return FormatCSV, nil
		}
		return FormatText, nil
	}
	return "", Errorf(ErrorCodeSourceUnsupported, "only Markdown, plain text, HTML, CSV, PDF and DOCX attachments are supported")
}

func readBounded(reader io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxSourceBytes+1))
	if err != nil {
		return nil, Errorf(ErrorCodeFetchFailed, "source could not be read")
	}
	if len(data) > MaxSourceBytes {
		return nil, Errorf(ErrorCodeSourceTooLarge, "source exceeds %d bytes", MaxSourceBytes)
	}
	return data, nil
}

type countingLimitReader struct {
	reader io.Reader
	read   int64
	limit  int64
}

func (r *countingLimitReader) Read(p []byte) (int, error) {
	remaining := r.limit - r.read
	if remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := r.reader.Read(p)
	r.read += int64(n)
	return n, err
}

func (r *countingLimitReader) exceeded() bool {
	return r.read > MaxSourceBytes
}

func readBoundedGzip(body io.Reader) ([]byte, error) {
	wire := &countingLimitReader{reader: body, limit: MaxSourceBytes + 1}
	gz, err := gzip.NewReader(wire)
	if err != nil {
		if wire.exceeded() {
			return nil, Errorf(ErrorCodeSourceTooLarge, "source exceeds %d bytes", MaxSourceBytes)
		}
		return nil, Errorf(ErrorCodeFetchFailed, "compressed response could not be decoded")
	}
	defer func() { _ = gz.Close() }()
	data, err := readBounded(gz)
	if err != nil {
		if wire.exceeded() {
			return nil, Errorf(ErrorCodeSourceTooLarge, "source exceeds %d bytes", MaxSourceBytes)
		}
		return nil, err
	}
	if wire.exceeded() {
		return nil, Errorf(ErrorCodeSourceTooLarge, "source exceeds %d bytes", MaxSourceBytes)
	}
	return data, nil
}

func parseContentEncoding(values []string) (string, error) {
	var tokens []string
	for _, header := range values {
		for part := range strings.SplitSeq(header, ",") {
			token := strings.ToLower(strings.TrimSpace(part))
			if token != "" {
				tokens = append(tokens, token)
			}
		}
	}
	if len(tokens) == 0 {
		return "", nil
	}
	if len(tokens) == 1 && (tokens[0] == "identity" || tokens[0] == "gzip") {
		return tokens[0], nil
	}
	return "", Errorf(ErrorCodeSourceUnsupported, "compressed response encoding is not supported")
}

func sanitizeHTTPValidator(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxHTTPValidatorBytes {
		return ""
	}
	for i := range len(trimmed) {
		b := trimmed[i]
		if b < 0x20 || b > 0x7E {
			return ""
		}
	}
	return trimmed
}

func requireText(data []byte) error {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return Errorf(ErrorCodeSourceNotUTF8, "source is not UTF-8 text")
	}
	return nil
}

func parseSourceURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return nil, Errorf(ErrorCodeURLRefused, "source is not a valid URL")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return nil, Errorf(ErrorCodeURLRefused, "only https URLs are accepted")
	}
	if parsed.User != nil {
		return nil, Errorf(ErrorCodeURLRefused, "URLs with credentials are refused")
	}
	parsed.Scheme = "https"
	parsed.Host = strings.ToLower(parsed.Host)
	parsed.Fragment = ""
	parsed.RawFragment = ""
	if len(parsed.String()) > maxURIBytes {
		return nil, Errorf(ErrorCodeURLRefused, "URL exceeds %d bytes", maxURIBytes)
	}
	return parsed, nil
}

func loadURL(ctx context.Context, doer HTTPDoer, raw string) (*loadedSource, error) {
	return loadURLConditional(ctx, doer, raw, urlConditions{})
}

func loadURLConditional(ctx context.Context, doer HTTPDoer, raw string, cond urlConditions) (*loadedSource, error) {
	parsed, err := parseSourceURL(raw)
	if err != nil {
		return nil, err
	}
	fetchCtx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(fetchCtx, http.MethodGet, parsed.String(), http.NoBody)
	if err != nil {
		return nil, Errorf(ErrorCodeURLRefused, "source is not a valid URL")
	}
	request.Header.Set("Accept", acceptHeader)
	request.Header.Set("Accept-Encoding", "gzip")
	conditional := false
	if etag := sanitizeHTTPValidator(cond.etag); etag != "" {
		request.Header.Set("If-None-Match", etag)
		conditional = true
	}
	if lastModified := sanitizeHTTPValidator(cond.lastModified); lastModified != "" {
		request.Header.Set("If-Modified-Since", lastModified)
		conditional = true
	}
	response, err := doer.Do(request)
	if err != nil {
		return nil, classifyFetchError(ctx, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotModified {
		if !conditional {
			return nil, Errorf(ErrorCodeFetchFailed, "server answered with unexpected status %d", response.StatusCode)
		}
		return &loadedSource{
			kind:         SourceKindURL,
			uri:          parsed.String(),
			label:        sanitizeLabel(parsed.Hostname() + parsed.Path),
			etag:         sanitizeHTTPValidator(response.Header.Get("ETag")),
			lastModified: sanitizeHTTPValidator(response.Header.Get("Last-Modified")),
			notModified:  true,
		}, nil
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, Errorf(ErrorCodeFetchFailed, "server answered with status %d", response.StatusCode)
	}
	if response.ContentLength > MaxSourceBytes {
		return nil, Errorf(ErrorCodeSourceTooLarge, "source exceeds %d bytes", MaxSourceBytes)
	}
	encoding, err := parseContentEncoding(response.Header.Values("Content-Encoding"))
	if err != nil {
		return nil, err
	}
	format, err := urlFormat(response.Header.Get("Content-Type"), parsed.Path)
	if err != nil {
		return nil, err
	}
	var data []byte
	if encoding == "gzip" {
		data, err = readBoundedGzip(response.Body)
	} else {
		data, err = readBounded(response.Body)
	}
	if err != nil {
		return nil, classifyFetchError(ctx, err)
	}
	if !isBinaryFormat(format) {
		if err := requireText(data); err != nil {
			return nil, err
		}
	}
	return &loadedSource{
		kind:         SourceKindURL,
		uri:          parsed.String(),
		label:        sanitizeLabel(parsed.Hostname() + parsed.Path),
		format:       format,
		data:         data,
		etag:         sanitizeHTTPValidator(response.Header.Get("ETag")),
		lastModified: sanitizeHTTPValidator(response.Header.Get("Last-Modified")),
	}, nil
}

func classifyFetchError(ctx context.Context, err error) error {
	var coded *fault.Error[ErrorCode]
	if errors.As(err, &coded) {
		return fault.New(coded.Code, coded.Detail)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return Errorf(ErrorCodeFetchFailed, "request failed")
}

func urlFormat(contentType, urlPath string) (Format, error) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return "", Errorf(ErrorCodeSourceUnsupported, "response content type is missing or invalid")
	}
	var format Format
	switch mediaType {
	case "text/html", "application/xhtml+xml":
		format = FormatHTML
	case "text/markdown", "text/x-markdown":
		format = FormatMarkdown
	case "text/csv", "application/csv", "text/x-csv":
		format = FormatCSV
	case mediaTypePDF:
		format = FormatPDF
	case mediaTypeDOCX:
		format = FormatDOCX
	case "text/plain":
		switch strings.ToLower(path.Ext(urlPath)) {
		case ".md", ".markdown":
			format = FormatMarkdown
		case ".csv":
			format = FormatCSV
		default:
			format = FormatText
		}
	default:
		return "", Errorf(ErrorCodeSourceUnsupported, "response content type %q is not supported", mediaType)
	}
	if !isBinaryFormat(format) {
		if charset := strings.ToLower(params["charset"]); charset != "" && charset != "utf-8" && charset != "us-ascii" {
			return "", Errorf(ErrorCodeSourceNotUTF8, "response is not declared as UTF-8")
		}
	}
	return format, nil
}

func sanitizeLabel(raw string) string {
	raw = Normalize(raw, FormatText)
	var out strings.Builder
	pendingSeparator := false
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '/' || r == labelSeparator {
			if pendingSeparator && out.Len() > 0 {
				out.WriteRune(labelSeparator)
			}
			pendingSeparator = false
			out.WriteRune(r)
			continue
		}
		pendingSeparator = true
	}
	label := out.String()
	if utf8.RuneCountInString(label) > maxLabelRunes {
		label = string([]rune(label)[:maxLabelRunes])
	}
	if label == "" {
		return fallbackLabel
	}
	return label
}
