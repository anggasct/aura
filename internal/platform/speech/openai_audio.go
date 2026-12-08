package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
)

const (
	maxSTTResponseBytes = 2 * 1024 * 1024
	maxTTSResponseBytes = 25 * 1024 * 1024
)

type openAIAudioAdapter struct {
	id      string
	cfg     ProviderConfig
	baseURL string
	client  *http.Client
}

func newOpenAIAudioAdapter(id string, cfg *ProviderConfig, override *http.Client) (*openAIAudioAdapter, error) {
	client, baseURL, err := buildProviderHTTPClient(cfg, override)
	if err != nil {
		return nil, err
	}
	return &openAIAudioAdapter{
		id:      id,
		cfg:     *cfg,
		baseURL: baseURL,
		client:  client,
	}, nil
}

func (a *openAIAudioAdapter) Transcribe(ctx context.Context, src *AudioSource, opts *TranscribeOptions) (*Transcript, error) {
	if src == nil || src.Reader == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "audio reader must not be nil")
	}
	if opts == nil {
		opts = &TranscribeOptions{}
	}
	fileName := sanitizeAudioFileName(src.FileName, src.MIMEType)
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)

	go func() {
		defer func() {
			_ = pw.Close()
		}()
		part, err := mw.CreateFormFile("file", fileName)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if _, err := io.Copy(part, src.Reader); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if err := mw.WriteField("model", a.cfg.STTModel); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if err := mw.WriteField("response_format", "verbose_json"); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if lang := strings.TrimSpace(opts.Language); lang != "" {
			if err := mw.WriteField("language", lang); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		if hint := SanitizePromptHint(opts.PromptHint); hint != "" {
			if err := mw.WriteField("prompt", hint); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		if err := mw.Close(); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/audio/transcriptions", pr)
	if err != nil {
		_ = pr.Close()
		return nil, errorf(ErrorCodeProviderUnavailable, "build stt request")
	}
	defer func() { _ = pr.Close() }()
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if err := applyProviderAuth(req, &a.cfg); err != nil {
		return nil, err
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, mapTransportError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, mapHTTPStatusError(resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSTTResponseBytes+1))
	if err != nil {
		return nil, mapTransportError(ctx, err)
	}
	if len(body) > maxSTTResponseBytes {
		return nil, errorf(ErrorCodeProviderUnavailable, "stt response exceeded size bound")
	}

	var parsed struct {
		Text     string  `json:"text"`
		Language string  `json:"language"`
		Duration float64 `json:"duration"`
		Segments []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Text  string  `json:"text"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errorf(ErrorCodeProviderUnavailable, "invalid stt json response")
	}
	text, truncated := SanitizeTranscript(parsed.Text)
	durationMS := src.DurationMS
	if parsed.Duration > 0 {
		durationMS = int64(parsed.Duration * 1000)
	}
	segments := make([]TranscriptSegment, 0, len(parsed.Segments))
	for i := range parsed.Segments {
		segText, _ := SanitizeTranscript(parsed.Segments[i].Text)
		if segText == "" {
			continue
		}
		segments = append(segments, TranscriptSegment{
			StartMS: int64(parsed.Segments[i].Start * 1000),
			EndMS:   int64(parsed.Segments[i].End * 1000),
			Text:    segText,
		})
	}
	return &Transcript{
		Text:         text,
		Language:     strings.TrimSpace(parsed.Language),
		DurationMS:   durationMS,
		Segments:     segments,
		ProviderID:   a.id,
		Model:        a.cfg.STTModel,
		SourceDigest: src.SourceDigest,
		ArtifactID:   src.ArtifactID,
		Truncated:    truncated,
	}, nil
}

func (a *openAIAudioAdapter) Synthesize(ctx context.Context, text string, opts *SynthesizeOptions) (*SynthesisStream, error) {
	if opts == nil {
		opts = &SynthesizeOptions{}
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = FormatOggOpus
	}
	var wireFormat string
	switch format {
	case FormatOggOpus:
		wireFormat = "opus"
	case FormatMP3:
		wireFormat = "mp3"
	case FormatWAV:
		wireFormat = "wav"
	case FormatPCM16K:
		wireFormat = "pcm"
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported tts output format")
	}
	payload := map[string]any{
		"model":           a.cfg.TTSModel,
		"input":           text,
		"voice":           opts.Voice,
		"response_format": wireFormat,
	}
	if opts.Speed > 0 {
		payload["speed"] = opts.Speed
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, errorf(ErrorCodeSynthesisFailed, "encode tts request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/audio/speech", bytes.NewReader(rawBody))
	if err != nil {
		return nil, errorf(ErrorCodeSynthesisFailed, "build tts request")
	}
	req.Header.Set("Content-Type", "application/json")
	if err := applyProviderAuth(req, &a.cfg); err != nil {
		return nil, err
	}

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, mapTransportError(ctx, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, mapHTTPStatusError(resp.StatusCode)
	}
	return &SynthesisStream{
		Body:       &limitedReadCloser{r: io.LimitReader(resp.Body, maxTTSResponseBytes), c: resp.Body},
		MIMEType:   FormatMIME(format),
		Format:     format,
		Voice:      opts.Voice,
		ProviderID: a.id,
		Model:      a.cfg.TTSModel,
	}, nil
}

type limitedReadCloser struct {
	r io.Reader
	c io.Closer
}

func (l *limitedReadCloser) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l *limitedReadCloser) Close() error               { return l.c.Close() }
