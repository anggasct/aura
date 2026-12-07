package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/modules/browser/cdp"
	"github.com/anggasct/aura/internal/platform/storage"
)

type DownloadedArtifact struct {
	ArtifactID string `json:"artifact_id"`
	Digest     string `json:"digest"`
	MediaType  string `json:"media_type"`
	SizeBytes  int64  `json:"size_bytes"`
	Filename   string `json:"filename"`
}

type downloadTracker struct {
	client     *cdp.Client
	contextID  string
	stagingDir string
	maxBytes   int64
	cfg        *Config
	artifacts  storage.ArtifactStore
	telemetry  *telemetryRecorder

	beginCh    <-chan cdp.Event
	unsubBegin func()
	progCh     <-chan cdp.Event
	unsubProg  func()

	seen       map[string]cdp.DownloadBeginEvent
	active     map[string]struct{}
	completed  []string
	doneSet    map[string]struct{}
	oversized  bool
	cancelSent map[string]bool
}

func startDownloadTracker(ctx context.Context, client *cdp.Client, contextID, parentTempDir string, cfg *Config, artifacts storage.ArtifactStore, tel *telemetryRecorder) (*downloadTracker, error) {
	stagingDir, err := os.MkdirTemp(parentTempDir, "dl-*")
	if err != nil {
		return nil, Wrapf(ErrorCodeProcessFailed, err, "create download staging directory")
	}
	beginCh, unsubBegin := client.Subscribe("Browser.downloadWillBegin")
	progCh, unsubProg := client.Subscribe("Browser.downloadProgress")
	if err := client.SetDownloadBehavior(ctx, contextID, "allowAndName", stagingDir); err != nil {
		unsubBegin()
		unsubProg()
		_ = os.RemoveAll(stagingDir)
		return nil, translateError(err)
	}
	return &downloadTracker{
		client:     client,
		contextID:  contextID,
		stagingDir: stagingDir,
		maxBytes:   int64(cfg.MaxDownloadBytes),
		cfg:        cfg,
		artifacts:  artifacts,
		telemetry:  tel,
		beginCh:    beginCh,
		unsubBegin: unsubBegin,
		progCh:     progCh,
		unsubProg:  unsubProg,
		seen:       make(map[string]cdp.DownloadBeginEvent),
		active:     make(map[string]struct{}),
		doneSet:    make(map[string]struct{}),
		cancelSent: make(map[string]bool),
	}, nil
}

func (d *downloadTracker) handleBegin(evt cdp.Event) {
	var begin cdp.DownloadBeginEvent
	if json.Unmarshal(evt.Params, &begin) != nil || begin.GUID == "" {
		return
	}
	d.seen[begin.GUID] = begin
	if _, finished := d.doneSet[begin.GUID]; !finished {
		d.active[begin.GUID] = struct{}{}
	}
}

func (d *downloadTracker) handleProgress(ctx context.Context, evt cdp.Event) {
	var prog cdp.DownloadProgressEvent
	if json.Unmarshal(evt.Params, &prog) != nil || prog.GUID == "" {
		return
	}
	if prog.TotalBytes > float64(d.maxBytes) || prog.ReceivedBytes > float64(d.maxBytes) {
		d.oversized = true
		delete(d.active, prog.GUID)
		d.doneSet[prog.GUID] = struct{}{}
		if !d.cancelSent[prog.GUID] {
			d.cancelSent[prog.GUID] = true
			_ = d.client.CancelDownload(ctx, d.contextID, prog.GUID)
		}
		return
	}
	switch prog.State {
	case "completed":
		delete(d.active, prog.GUID)
		if _, already := d.doneSet[prog.GUID]; !already {
			d.doneSet[prog.GUID] = struct{}{}
			d.completed = append(d.completed, prog.GUID)
		}
	case "canceled":
		delete(d.active, prog.GUID)
		d.doneSet[prog.GUID] = struct{}{}
	default:
		if _, finished := d.doneSet[prog.GUID]; !finished {
			d.active[prog.GUID] = struct{}{}
		}
	}
}

func (d *downloadTracker) drain(ctx context.Context) {
	for {
		select {
		case evt := <-d.beginCh:
			d.handleBegin(evt)
		case evt := <-d.progCh:
			d.handleProgress(ctx, evt)
		default:
			return
		}
	}
}

func (d *downloadTracker) collect(ctx context.Context, sessionID string, expectDownload bool) ([]DownloadedArtifact, error) {
	d.drain(ctx)
	for !d.oversized && (len(d.active) > 0 || (expectDownload && len(d.seen) == 0 && len(d.completed) == 0)) {
		select {
		case evt := <-d.beginCh:
			d.handleBegin(evt)
		case evt := <-d.progCh:
			d.handleProgress(ctx, evt)
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, Wrapf(ErrorCodeTimeout, ctx.Err(), "browser download timed out")
			}
			return nil, Wrapf(ErrorCodeProcessFailed, ctx.Err(), "browser download canceled")
		}
		d.drain(ctx)
	}
	if d.oversized {
		return nil, Errorf(ErrorCodeResourceExhausted, "browser download exceeds maximum size")
	}
	if len(d.completed) == 0 {
		return nil, nil
	}
	if d.artifacts == nil {
		return nil, Errorf(ErrorCodeProcessFailed, "artifact store is unavailable for browser downloads")
	}
	root, err := os.OpenRoot(d.stagingDir)
	if err != nil {
		return nil, Wrapf(ErrorCodeProcessFailed, err, "open download staging root")
	}
	defer func() { _ = root.Close() }()

	results := make([]DownloadedArtifact, 0, len(d.completed))
	for _, guid := range d.completed {
		if strings.ContainsAny(guid, "/\\\x00") || guid == "." || guid == ".." {
			return nil, Errorf(ErrorCodePolicyDenied, "unsafe download identifier")
		}
		artifact, err := d.storeOne(ctx, root, guid, sessionID)
		if err != nil {
			return nil, err
		}
		results = append(results, artifact)
	}
	return results, nil
}

func (d *downloadTracker) storeOne(ctx context.Context, root *os.Root, guid, sessionID string) (DownloadedArtifact, error) {
	info, err := root.Lstat(guid)
	if err != nil {
		return DownloadedArtifact{}, Wrapf(ErrorCodeProcessFailed, err, "stat downloaded file")
	}
	if !info.Mode().IsRegular() {
		return DownloadedArtifact{}, Errorf(ErrorCodePolicyDenied, "downloaded item is not a regular file")
	}
	if info.Size() > d.maxBytes {
		return DownloadedArtifact{}, Errorf(ErrorCodeResourceExhausted, "browser download exceeds maximum size")
	}
	f, err := root.Open(guid)
	if err != nil {
		return DownloadedArtifact{}, Wrapf(ErrorCodeProcessFailed, err, "open downloaded file")
	}
	defer func() { _ = f.Close() }()

	sniffBuf := make([]byte, 512)
	n, readErr := io.ReadFull(f, sniffBuf)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		return DownloadedArtifact{}, Wrapf(ErrorCodeProcessFailed, readErr, "sniff downloaded file")
	}
	sniffed := normalizeSniffedMIME(http.DetectContentType(sniffBuf[:n]))
	if !d.cfg.AllowsDownloadMIME(sniffed) {
		return DownloadedArtifact{}, Errorf(ErrorCodePolicyDenied, "download media type %q is not permitted", sniffed)
	}

	filename := safeDownloadFilename(d.seen[guid].SuggestedFilename, guid)
	reader := io.LimitReader(io.MultiReader(bytes.NewReader(sniffBuf[:n]), f), d.maxBytes+1)
	ref, err := d.artifacts.Put(ctx, reader, &storage.ArtifactMetadata{
		ID:        newArtifactID("browser-dl"),
		SessionID: sessionID,
		MediaType: sniffed,
		Filename:  filename,
	})
	if err != nil {
		return DownloadedArtifact{}, translateError(err)
	}
	d.telemetry.recordArtifactBytes(ctx, "download", ref.SizeBytes)
	return DownloadedArtifact{
		ArtifactID: ref.ID,
		Digest:     ref.BlobDigest,
		MediaType:  ref.MediaType,
		SizeBytes:  ref.SizeBytes,
		Filename:   ref.Filename,
	}, nil
}

func (d *downloadTracker) cleanup(ctx context.Context) {
	if d == nil {
		return
	}
	if ctx == nil || ctx.Err() == nil {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		_ = d.client.SetDownloadBehavior(cleanCtx, d.contextID, "deny", "")
		cancel()
	}
	d.unsubBegin()
	d.unsubProg()
	_ = os.RemoveAll(d.stagingDir)
}

func normalizeSniffedMIME(raw string) string {
	mt, _, err := mime.ParseMediaType(strings.TrimSpace(raw))
	if err != nil {
		return strings.ToLower(strings.TrimSpace(raw))
	}
	return strings.ToLower(mt)
}

func newArtifactID(prefix string) string {
	return prefix + "-" + strings.ToLower(rand.Text()[:20])
}

func safeDownloadFilename(suggested, fallback string) string {
	base := filepath.Base(strings.TrimSpace(suggested))
	if base == "" || base == "." || base == ".." || strings.ContainsAny(base, "/\\\x00") {
		return fallback
	}
	return base
}
