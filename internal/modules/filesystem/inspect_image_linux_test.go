//go:build linux

package filesystem

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/tools"
	"github.com/anggasct/aura/internal/platform/vision"
	"github.com/anggasct/aura/internal/platform/workspace"
	"golang.org/x/sys/unix"
)

type memoryVisionStore struct {
	mu      sync.Mutex
	blobs   map[string][]byte
	meta    map[string]vision.ArtifactMetadata
	unlinks int
}

func newMemoryVisionStore() *memoryVisionStore {
	return &memoryVisionStore{
		blobs: make(map[string][]byte),
		meta:  make(map[string]vision.ArtifactMetadata),
	}
}

func (s *memoryVisionStore) Put(_ context.Context, r io.Reader, meta *vision.ArtifactMetadata) (vision.ArtifactRef, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return vision.ArtifactRef{}, err
	}
	sum := sha256.Sum256(data)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blobs[meta.ID] = data
	s.meta[meta.ID] = *meta
	return vision.ArtifactRef{
		ID:         meta.ID,
		BlobDigest: hex.EncodeToString(sum[:]),
		SizeBytes:  int64(len(data)),
	}, nil
}

func (s *memoryVisionStore) Unlink(_ context.Context, refID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.blobs, refID)
	delete(s.meta, refID)
	s.unlinks++
	return nil
}

func (s *memoryVisionStore) OpenForSession(_ context.Context, sessionID, refID string) (io.ReadCloser, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.blobs[refID]
	meta, hasMeta := s.meta[refID]
	if !ok || !hasMeta || meta.SessionID != sessionID {
		return nil, "", vision.Errorf(vision.ErrorCodeVisionArtifactUnavailable, "artifact is not available in this session")
	}
	return io.NopCloser(bytes.NewReader(data)), meta.Filename, nil
}

func newTestVisionService(t *testing.T, store *memoryVisionStore, maxEncodedBytes int64) *vision.Service {
	t.Helper()
	limits := vision.Limits{
		MaxEncodedBytes:      maxEncodedBytes,
		MaxPixels:            4_000_000,
		MaxDimension:         4096,
		DecodeTimeout:        5 * time.Second,
		MaxDecodeConcurrency: 2,
		MaxTransformMemory:   64 << 20,
		StripMetadata:        true,
		OrientNormalize:      true,
		TransformVersion:     vision.CurrentTransformVersion,
		Now:                  func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
	}
	svc, err := vision.NewService(&limits, vision.WithStore(store))
	if err != nil {
		t.Fatalf("vision.NewService: %v", err)
	}
	return svc
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 20, G: 120, B: 220, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeTestJPEGWithEXIF(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 12, 8))
	for y := range 8 {
		for x := range 12 {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 80, A: 255})
		}
	}
	var base bytes.Buffer
	if err := jpeg.Encode(&base, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	raw := base.Bytes()
	app1Payload := append([]byte("Exif\x00\x00"), []byte("FAKE_GPS_SECRET_MARKER")...)
	app1Len := len(app1Payload) + 2
	app1 := make([]byte, 0, 4+len(app1Payload))
	app1 = append(app1, 0xFF, 0xE1, byte(app1Len>>8), byte(app1Len))
	app1 = append(app1, app1Payload...)
	out := make([]byte, 0, len(raw)+len(app1))
	out = append(out, raw[:2]...)
	out = append(out, app1...)
	out = append(out, raw[2:]...)
	return out
}

func makeAnimatedGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, &gif.GIF{
		Image: []*image.Paletted{f1, f2},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatalf("gif.EncodeAll: %v", err)
	}
	return buf.Bytes()
}

func inspectToolRequest(t *testing.T, sessionID string, visionSupported bool, args any) *toolbroker.ToolRequest {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return &toolbroker.ToolRequest{
		RequestID:       "req-1",
		TurnID:          "turn-1",
		SessionID:       sessionID,
		ToolName:        InspectImageToolName,
		ToolVersion:     tools.Version,
		Arguments:       raw,
		VisionSupported: visionSupported,
	}
}

func TestInspectImageDefinitionAndValidator(t *testing.T) {
	t.Parallel()
	var def *tools.Definition
	defs := ToolDefinitions()
	for i := range defs {
		if defs[i].Name == InspectImageToolName {
			def = &defs[i]
			break
		}
	}
	if def == nil {
		t.Fatal("inspect_image definition not found")
	}
	if !def.UntrustedOutput {
		t.Fatal("expected UntrustedOutput == true")
	}
	if def.ReadCache != nil {
		t.Fatal("expected ReadCache == nil")
	}
	if def.Effectful || def.StateChanging || def.ExternalSink {
		t.Fatal("expected read-only non-effectful non-external-sink flags")
	}
	if len(def.RequiredCapabilities) != 1 || def.RequiredCapabilities[0] != "workspace-read" {
		t.Fatalf("RequiredCapabilities = %v", def.RequiredCapabilities)
	}

	validCases := []string{
		`{"path":"shot.png"}`,
		`{"path":"dir/shot.png","detail":"high"}`,
		`{"artifact_id":"art-abc_123","detail":"low"}`,
	}
	for _, raw := range validCases {
		if _, err := def.Validator(json.RawMessage(raw)); err != nil {
			t.Fatalf("expected valid %s, got %v", raw, err)
		}
	}

	invalidCases := []string{
		`{}`,
		`{"path":"a.png","artifact_id":"art-1"}`,
		`{"path":""}`,
		`{"artifact_id":"../escape"}`,
		`{"artifact_id":"bad space"}`,
		`{"path":"a.png","detail":"ultra"}`,
		`{"path":"a.png","unknown":true}`,
	}
	for _, raw := range invalidCases {
		if _, err := def.Validator(json.RawMessage(raw)); err == nil {
			t.Fatalf("expected invalid %s to fail", raw)
		}
	}
}

func TestInspectImageFailClosedPreconditions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := newMemoryVisionStore()
	svc := newTestVisionService(t, store, 1<<20)

	t.Run("vision disabled", func(t *testing.T) {
		adapters, err := NewAdapters(&Options{Workspace: dir, Vision: nil})
		if err != nil {
			t.Fatalf("NewAdapters: %v", err)
		}
		_, err = adapters["inspect_image@v1"](t.Context(), inspectToolRequest(t, "sess-1", true, map[string]any{"path": "missing.png"}), approval.Constraints{})
		var np *toolbroker.NotPerformedError
		if !errors.As(err, &np) || np.Code != "vision_disabled" {
			t.Fatalf("err = %v, want NotPerformedError(vision_disabled)", err)
		}
		if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("class = %v, want capability_unavailable", err)
		}
	})

	t.Run("model capability unsupported before touching disk", func(t *testing.T) {
		adapters, err := NewAdapters(&Options{Workspace: dir, Vision: svc})
		if err != nil {
			t.Fatalf("NewAdapters: %v", err)
		}
		_, err = adapters["inspect_image@v1"](t.Context(), inspectToolRequest(t, "sess-1", false, map[string]any{"path": "does-not-exist.png"}), approval.Constraints{})
		var np *toolbroker.NotPerformedError
		if !errors.As(err, &np) || np.Code != string(model.ErrorCodeCapabilityUnsupported) {
			t.Fatalf("err = %v, want NotPerformedError(model_capability_unsupported)", err)
		}
		if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("class = %v, want capability_unavailable", err)
		}
	})

	t.Run("missing session id", func(t *testing.T) {
		adapters, err := NewAdapters(&Options{Workspace: dir, Vision: svc})
		if err != nil {
			t.Fatalf("NewAdapters: %v", err)
		}
		_, err = adapters["inspect_image@v1"](t.Context(), inspectToolRequest(t, "", true, map[string]any{"path": "a.png"}), approval.Constraints{})
		if !fault.HasCode(err, toolbroker.ResultInvalidArgument) {
			t.Fatalf("err = %v, want invalid_argument", err)
		}
	})
}

func TestInspectImageWorkspaceConfinement(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "secret.png")
	if err := os.WriteFile(outsideFile, makeTestPNG(t, 8, 8), 0o600); err != nil {
		t.Fatalf("WriteFile outside: %v", err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(dir, "link.png")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o700); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	fifoPath := filepath.Join(dir, "pipe.png")
	if err := unix.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("Mkfifo: %v", err)
	}

	store := newMemoryVisionStore()
	svc := newTestVisionService(t, store, 1<<20)
	adapters, err := NewAdapters(&Options{Workspace: dir, Vision: svc, Artifacts: store})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	adapter := adapters["inspect_image@v1"]

	cases := []struct {
		name      string
		path      string
		wantClass toolbroker.ResultClass
		wantCode  string
	}{
		{name: "absolute path", path: outsideFile, wantClass: toolbroker.ResultPolicyDenied},
		{name: "dotdot traversal", path: "../secret.png", wantClass: toolbroker.ResultPolicyDenied},
		{name: "symlink refused", path: "link.png", wantClass: toolbroker.ResultPolicyDenied, wantCode: string(ErrorCodeSymlinkRefused)},
		{name: "directory refused", path: "subdir", wantClass: toolbroker.ResultPolicyDenied, wantCode: string(ErrorCodeIsDirectory)},
		{name: "fifo refused", path: "pipe.png", wantClass: toolbroker.ResultPolicyDenied, wantCode: string(ErrorCodeNotRegularFile)},
		{name: "missing file", path: "missing.png", wantClass: toolbroker.ResultExecutionFailed, wantCode: string(ErrorCodeFileNotFound)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := adapter(t.Context(), inspectToolRequest(t, "sess-1", true, map[string]any{"path": tc.path}), approval.Constraints{})
			if err == nil {
				t.Fatalf("expected error for %s", tc.path)
			}
			if !fault.HasCode(err, tc.wantClass) {
				t.Fatalf("err = %v, want class %s", err, tc.wantClass)
			}
			if tc.wantCode != "" {
				var np *toolbroker.NotPerformedError
				if !errors.As(err, &np) || np.Code != tc.wantCode {
					t.Fatalf("reason = %v, want %s", err, tc.wantCode)
				}
			}
		})
	}
}

func TestInspectImageDecoderSecurityAndEXIFStripping(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	jpegBytes := makeTestJPEGWithEXIF(t)
	if !bytes.Contains(jpegBytes, []byte("FAKE_GPS_SECRET_MARKER")) {
		t.Fatal("test fixture missing EXIF marker")
	}
	if err := os.WriteFile(filepath.Join(dir, "photo.jpg"), jpegBytes, 0o600); err != nil {
		t.Fatalf("WriteFile photo.jpg: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "spoof.png"), []byte("<svg><script>alert(1)</script></svg>"), 0o600); err != nil {
		t.Fatalf("WriteFile spoof.png: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "anim.gif"), makeAnimatedGIF(t), 0o600); err != nil {
		t.Fatalf("WriteFile anim.gif: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "huge.png"), bytes.Repeat([]byte("A"), 4096), 0o600); err != nil {
		t.Fatalf("WriteFile huge.png: %v", err)
	}

	store := newMemoryVisionStore()
	svc := newTestVisionService(t, store, 2048)
	adapters, err := NewAdapters(&Options{Workspace: dir, Vision: svc, Artifacts: store})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	adapter := adapters["inspect_image@v1"]

	t.Run("valid jpeg strips EXIF and emits no raw bytes", func(t *testing.T) {
		res, err := adapter(t.Context(), inspectToolRequest(t, "sess-1", true, map[string]any{"path": "photo.jpg", "detail": "high"}), approval.Constraints{})
		if err != nil {
			t.Fatalf("inspect photo.jpg: %v", err)
		}
		if res.Class != toolbroker.ResultOK || !res.Untrusted {
			t.Fatalf("unexpected result flags: %+v", res)
		}
		if len(res.ImageRefs) != 1 {
			t.Fatalf("ImageRefs len = %d, want 1", len(res.ImageRefs))
		}
		part, err := vision.UnmarshalPart(res.ImageRefs[0])
		if err != nil {
			t.Fatalf("UnmarshalPart: %v", err)
		}
		if part.MIME != "image/jpeg" || part.Width != 12 || part.Height != 8 {
			t.Fatalf("unexpected part: %+v", part)
		}
		derived := store.blobs[part.ArtifactID]
		if len(derived) == 0 {
			t.Fatal("derived blob not stored")
		}
		if bytes.Contains(derived, []byte("FAKE_GPS_SECRET_MARKER")) {
			t.Fatal("EXIF marker leaked into derived artifact")
		}
		b64 := base64.StdEncoding.EncodeToString(derived)
		if strings.Contains(string(res.Output), b64) || strings.Contains(string(res.Output), "FAKE_GPS_SECRET_MARKER") {
			t.Fatal("raw bytes or EXIF leaked into tool output")
		}
		var out inspectImageResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal output: %v", err)
		}
		if out.Source != "workspace" || out.Path != "photo.jpg" || out.Detail != "high" || !out.Attached {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("spoofed png fails closed with vision_format_unsupported", func(t *testing.T) {
		_, err := adapter(t.Context(), inspectToolRequest(t, "sess-1", true, map[string]any{"path": "spoof.png"}), approval.Constraints{})
		var np *toolbroker.NotPerformedError
		if !errors.As(err, &np) || np.Code != string(vision.ErrorCodeVisionFormatUnsupported) {
			t.Fatalf("err = %v, want vision_format_unsupported", err)
		}
	})

	t.Run("animated gif fails closed with vision_limit_exceeded", func(t *testing.T) {
		_, err := adapter(t.Context(), inspectToolRequest(t, "sess-1", true, map[string]any{"path": "anim.gif"}), approval.Constraints{})
		var np *toolbroker.NotPerformedError
		if !errors.As(err, &np) || np.Code != string(vision.ErrorCodeVisionLimitExceeded) {
			t.Fatalf("err = %v, want vision_limit_exceeded", err)
		}
	})

	t.Run("oversized file fails fast with vision_limit_exceeded", func(t *testing.T) {
		_, err := adapter(t.Context(), inspectToolRequest(t, "sess-1", true, map[string]any{"path": "huge.png"}), approval.Constraints{})
		var np *toolbroker.NotPerformedError
		if !errors.As(err, &np) || np.Code != string(vision.ErrorCodeVisionLimitExceeded) {
			t.Fatalf("err = %v, want vision_limit_exceeded", err)
		}
	})
}

func TestInspectImageSessionArtifactAndWorkspaceTaint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	pngBytes := makeTestPNG(t, 16, 16)
	if err := os.WriteFile(filepath.Join(dir, "tainted.png"), pngBytes, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	store := newMemoryVisionStore()
	if _, err := store.Put(t.Context(), bytes.NewReader(pngBytes), &vision.ArtifactMetadata{
		ID:        "art-session-a",
		SessionID: "sess-a",
		Filename:  "saved.png",
		MediaType: "image/png",
	}); err != nil {
		t.Fatalf("store.Put: %v", err)
	}

	db := sqlitetest.OpenMigrated(t, workspace.Schema())
	taintStore := workspace.NewTaintStore(db)
	tracker := workspace.NewTracker(dir, taintStore, workspace.DefaultScanEntries, nil, slog.New(slog.DiscardHandler))
	if err := tracker.OnWriteFile(t.Context(), "tainted.png", true, "web_fetch", "sess-a", true); err != nil {
		t.Fatalf("OnWriteFile: %v", err)
	}

	svc := newTestVisionService(t, store, 1<<20)
	adapters, err := NewAdapters(&Options{
		Workspace:    dir,
		Vision:       svc,
		Artifacts:    store,
		TaintTracker: tracker,
	})
	if err != nil {
		t.Fatalf("NewAdapters: %v", err)
	}
	adapter := adapters["inspect_image@v1"]

	t.Run("same session artifact succeeds", func(t *testing.T) {
		res, err := adapter(t.Context(), inspectToolRequest(t, "sess-a", true, map[string]any{"artifact_id": "art-session-a"}), approval.Constraints{})
		if err != nil {
			t.Fatalf("inspect artifact: %v", err)
		}
		if !res.Untrusted || len(res.ImageRefs) != 1 {
			t.Fatalf("unexpected result: %+v", res)
		}
		var out inspectImageResult
		if err := json.Unmarshal(res.Output, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Source != "artifact" || out.RequestedArtifactID != "art-session-a" || out.Path != "" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("cross session artifact denied identically to missing", func(t *testing.T) {
		_, crossErr := adapter(t.Context(), inspectToolRequest(t, "sess-b", true, map[string]any{"artifact_id": "art-session-a"}), approval.Constraints{})
		_, missingErr := adapter(t.Context(), inspectToolRequest(t, "sess-b", true, map[string]any{"artifact_id": "art-does-not-exist"}), approval.Constraints{})
		var npCross, npMissing *toolbroker.NotPerformedError
		if !errors.As(crossErr, &npCross) || npCross.Code != string(vision.ErrorCodeVisionArtifactUnavailable) {
			t.Fatalf("crossErr = %v, want vision_artifact_unavailable", crossErr)
		}
		if !errors.As(missingErr, &npMissing) || npMissing.Code != string(vision.ErrorCodeVisionArtifactUnavailable) {
			t.Fatalf("missingErr = %v, want vision_artifact_unavailable", missingErr)
		}
		if crossErr.Error() != missingErr.Error() {
			t.Fatalf("cross-session error %q differs from missing error %q", crossErr.Error(), missingErr.Error())
		}
	})

	t.Run("workspace tainted image propagates WorkspaceTainted", func(t *testing.T) {
		res, err := adapter(t.Context(), inspectToolRequest(t, "sess-a", true, map[string]any{"path": "tainted.png"}), approval.Constraints{})
		if err != nil {
			t.Fatalf("inspect tainted.png: %v", err)
		}
		if !res.Untrusted || !res.WorkspaceTainted {
			t.Fatalf("expected Untrusted=true and WorkspaceTainted=true, got %+v", res)
		}
	})

	t.Run("nil artifact opener fails closed", func(t *testing.T) {
		noArtAdapters, err := NewAdapters(&Options{Workspace: dir, Vision: svc})
		if err != nil {
			t.Fatalf("NewAdapters: %v", err)
		}
		_, err = noArtAdapters["inspect_image@v1"](t.Context(), inspectToolRequest(t, "sess-a", true, map[string]any{"artifact_id": "art-session-a"}), approval.Constraints{})
		var np *toolbroker.NotPerformedError
		if !errors.As(err, &np) || np.Code != string(vision.ErrorCodeVisionArtifactUnavailable) {
			t.Fatalf("err = %v, want vision_artifact_unavailable", err)
		}
		if !fault.HasCode(err, toolbroker.ResultCapabilityUnavailable) {
			t.Fatalf("class = %v, want capability_unavailable", err)
		}
	})
}
