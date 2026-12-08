package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
)

type elevenLabsAdapter struct {
	id      string
	cfg     ProviderConfig
	baseURL string
	client  *http.Client
}

func newElevenLabsAdapter(id string, cfg *ProviderConfig, override *http.Client) (*elevenLabsAdapter, error) {
	client, baseURL, err := buildProviderHTTPClient(cfg, override)
	if err != nil {
		return nil, err
	}
	return &elevenLabsAdapter{
		id:      id,
		cfg:     *cfg,
		baseURL: baseURL,
		client:  client,
	}, nil
}

func (a *elevenLabsAdapter) Transcribe(ctx context.Context, src *AudioSource, opts *TranscribeOptions) (*Transcript, error) {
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
		if err := mw.WriteField("model_id", a.cfg.STTModel); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		if lang := strings.TrimSpace(opts.Language); lang != "" {
			if err := mw.WriteField("language_code", lang); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		if err := mw.Close(); err != nil {
			_ = pw.CloseWithError(err)
			return
		}
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/v1/speech-to-text", pr)
	if err != nil {
		_ = pr.Close()
		return nil, errorf(ErrorCodeProviderUnavailable, "build elevenlabs stt request")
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
		Text         string `json:"text"`
		LanguageCode string `json:"language_code"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, errorf(ErrorCodeProviderUnavailable, "invalid elevenlabs stt response")
	}
	text, truncated := SanitizeTranscript(parsed.Text)
	return &Transcript{
		Text:         text,
		Language:     strings.TrimSpace(parsed.LanguageCode),
		DurationMS:   src.DurationMS,
		ProviderID:   a.id,
		Model:        a.cfg.STTModel,
		SourceDigest: src.SourceDigest,
		ArtifactID:   src.ArtifactID,
		Truncated:    truncated,
	}, nil
}

func (a *elevenLabsAdapter) Synthesize(ctx context.Context, text string, opts *SynthesizeOptions) (*SynthesisStream, error) {
	if opts == nil {
		opts = &SynthesizeOptions{}
	}
	voiceID := strings.TrimSpace(opts.Voice)
	if !IsValidVoiceID(voiceID) {
		return nil, errorf(ErrorCodeInvalidArgument, "invalid elevenlabs voice id")
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = FormatOggOpus
	}
	var wireFormat string
	switch format {
	case FormatOggOpus:
		wireFormat = "opus_48000_64"
	case FormatMP3:
		wireFormat = "mp3_44100_128"
	case FormatPCM16K:
		wireFormat = "pcm_16000"
	case FormatWAV:
		return nil, errorf(ErrorCodeUnsupportedMedia, "elevenlabs tts does not support raw wav output")
	default:
		return nil, errorf(ErrorCodeInvalidArgument, "unsupported tts output format")
	}

	payload := map[string]any{
		"text":     text,
		"model_id": a.cfg.TTSModel,
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, errorf(ErrorCodeSynthesisFailed, "encode elevenlabs tts request")
	}
	endpoint := a.baseURL + "/v1/text-to-speech/" + url.PathEscape(voiceID) + "?output_format=" + url.QueryEscape(wireFormat)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
	if err != nil {
		return nil, errorf(ErrorCodeSynthesisFailed, "build elevenlabs tts request")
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
		Voice:      voiceID,
		ProviderID: a.id,
		Model:      a.cfg.TTSModel,
	}, nil
}
