package talk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type sqliteTaintRecorder struct {
	sessions turnstore.SessionService
	events   turnstore.EventStore
}

func (r *sqliteTaintRecorder) RecordSessionTaint(ctx context.Context, sessionID string, mark turn.TaintMark) error {
	now := time.Now().UTC()
	if _, err := r.sessions.Get(ctx, sessionID); err != nil {
		created := turn.Session{
			ID:        sessionID,
			OwnerID:   "owner-1",
			AgentID:   "main",
			Origin:    string(turn.OriginApp),
			Metadata:  json.RawMessage(`{}`),
			CreatedAt: now,
			UpdatedAt: now,
		}
		if cErr := r.sessions.Create(ctx, &created); cErr != nil {
			return cErr
		}
	}
	payload, err := turn.EncodeTaintMark(mark)
	if err != nil {
		return err
	}
	_, err = r.events.AppendSequenced(ctx, sessionID, &turn.Event{
		ID:            "taint-live-vision-1",
		SessionID:     sessionID,
		Kind:          turn.EventKindSessionTainted,
		Author:        "system",
		SchemaVersion: 1,
		Payload:       payload,
		CreatedAt:     now,
	})
	return err
}

type failingTaintRecorder struct{}

func (failingTaintRecorder) RecordSessionTaint(_ context.Context, _ string, _ turn.TaintMark) error {
	return errors.New("taint store unavailable")
}

func makeValidJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: 80, G: 140, B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	return buf.Bytes()
}

func makeJPEGWithEXIF(t *testing.T, w, h int) []byte {
	t.Helper()
	base := makeValidJPEG(t, w, h)
	exifPayload := []byte("Exif\x00\x00MM\x00\x2a\x00\x00\x00\x08\x00\x00\x00\x00\x00\x00SECRET_GPS_TAG")
	segLen := len(exifPayload) + 2
	var out bytes.Buffer
	out.Write(base[:2])
	out.Write([]byte{0xFF, 0xE1, byte(segLen >> 8), byte(segLen & 0xFF)})
	out.Write(exifPayload)
	out.Write(base[2:])
	return out.Bytes()
}

func TestTalkLiveVisionBoundsEphemeralityAndMonotonicTaint(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "talk_vision.db")
	sqlitetest.Seed(t, dbPath, talk.Schema(), turnstore.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := talk.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	events := turnstore.NewEventStore(db)
	taintRec := &sqliteTaintRecorder{
		sessions: turnstore.NewSessionService(db),
		events:   events,
	}

	live := newScriptableLiveSession()
	exec := &blockingToolExecutor{
		started:  make(chan *talk.ToolCallRequest, 4),
		release:  make(chan struct{}),
		response: talk.ToolCallResult{OutputJSON: json.RawMessage(`{"ok":true}`)},
	}
	close(exec.release)

	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}

	cfg := talk.Default()
	cfg.Realtime.VisionEnabled = true
	cfg.Realtime.VisionMaxFPS = 1
	cfg.Realtime.VisionMaxFrameBytes = 131072

	failMgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:         store,
		Config:        cfg,
		TaintRecorder: failingTaintRecorder{},
		Now:           clock,
	})
	if err != nil {
		t.Fatalf("NewManager fail-closed: %v", err)
	}
	defer failMgr.CloseAll()
	failSess, err := failMgr.StartSession(ctx, "owner-1", "dev-1", &talk.StartPayload{
		SessionID:     "app/main/vision-fail",
		VisionEnabled: true,
	}, newRealtimeSink())
	if err != nil {
		t.Fatalf("StartSession fail-closed: %v", err)
	}
	defer failSess.Stop()
	if err := failSess.PushVideoFrame(ctx, makeValidJPEG(t, 16, 16), 16, 16, 1, false, false); !fault.HasCode(err, talk.ErrorCodeStorageFailed) {
		t.Fatalf("expected fail-closed storage_failed when taint persistence fails, got %v", err)
	}
	if failSess.VisionRingLen() != 0 || failSess.VisionTainted() {
		t.Fatalf("expected frame not admitted on taint persistence failure: ring=%d tainted=%v", failSess.VisionRingLen(), failSess.VisionTainted())
	}

	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:         store,
		Config:        cfg,
		RealtimePort:  &scriptablePort{sess: live},
		ToolExecutor:  exec,
		TaintRecorder: taintRec,
		Now:           clock,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sink := newRealtimeSink()
	sess, err := mgr.StartSession(ctx, "owner-1", "dev-1", &talk.StartPayload{
		SessionID:     "app/main/vision1",
		VisionEnabled: true,
	}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	exifFrame := makeJPEGWithEXIF(t, 32, 32)
	if err := sess.PushVideoFrame(ctx, exifFrame, 32, 32, 1, false, false); err != nil {
		t.Fatalf("PushVideoFrame #1 (EXIF JPEG): %v", err)
	}
	if !sess.VisionTainted() {
		t.Fatal("expected session to be tainted after first admitted live vision frame")
	}

	var persistedKind, persistedPayload string
	if err := db.QueryRowContext(ctx, `SELECT kind, payload_json FROM runtime_event WHERE session_id = ?`, "app/main/vision1").Scan(&persistedKind, &persistedPayload); err != nil {
		t.Fatalf("query persisted runtime_event: %v", err)
	}
	if persistedKind != turn.EventKindSessionTainted {
		t.Fatalf("persisted kind = %q, want %q", persistedKind, turn.EventKindSessionTainted)
	}
	mark, ok := turn.DecodeTaintMark(json.RawMessage(persistedPayload))
	if !ok || mark.Source != turn.TaintSourceLiveVision {
		t.Fatalf("decoded persisted taint = (%+v, %v), want live_vision", mark, ok)
	}

	if err := sess.PushVideoFrame(ctx, exifFrame, 32, 32, 2, false, false); !fault.HasCode(err, talk.ErrorCodeVisionRateLimited) {
		t.Fatalf("over-rate PushVideoFrame error = %v, want vision_rate_limited", err)
	}

	advance(1100 * time.Millisecond)
	jpegPolyglot := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("<html><script>alert(1)</script></html>")...)
	if err := sess.PushVideoFrame(ctx, jpegPolyglot, 32, 32, 3, false, false); !fault.HasCode(err, talk.ErrorCodeVideoInvalid) {
		t.Fatalf("polyglot PushVideoFrame error = %v, want invalid_video_frame", err)
	}

	oversized := bytes.Repeat([]byte{0xFF}, 131073)
	if err := sess.PushVideoFrame(ctx, oversized, 32, 32, 4, false, false); !fault.HasCode(err, talk.ErrorCodeVideoInvalid) {
		t.Fatalf("oversized PushVideoFrame error = %v, want invalid_video_frame", err)
	}

	validFrame := makeValidJPEG(t, 32, 32)
	for seq := uint32(5); seq <= 8; seq++ {
		advance(1100 * time.Millisecond)
		if err := sess.PushVideoFrame(ctx, validFrame, 32, 32, seq, false, false); err != nil {
			t.Fatalf("PushVideoFrame seq %d: %v", seq, err)
		}
	}
	if sess.VisionRingLen() != 3 {
		t.Fatalf("VisionRingLen = %d, want 3 (bounded rolling ring buffer)", sess.VisionRingLen())
	}

	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected zero disk writes for ephemeral live vision frames, found %d entries", len(entries))
	}

	if err := sess.SetVisionEnabled(false); err != nil {
		t.Fatalf("SetVisionEnabled(false): %v", err)
	}
	if !sess.VisionTainted() {
		t.Fatal("expected VisionTainted to remain monotonically true after vision toggled off")
	}

	live.events <- multimodal.LiveEvent{
		Kind:         multimodal.LiveEventToolDispatch,
		GenerationID: 1,
		ToolDispatch: &multimodal.ToolDispatchEvent{
			CallID:        "call-after-vision-off",
			GenerationID:  1,
			ToolName:      "web_fetch",
			ArgumentsJSON: json.RawMessage(`{"url":"https://example.com"}`),
		},
	}

	select {
	case req := <-exec.started:
		if !req.InputTainted || req.InputTaintSource != turn.TaintSourceLiveVision {
			t.Fatalf("tool request taint = (%v, %q), want (true, %q)", req.InputTainted, req.InputTaintSource, turn.TaintSourceLiveVision)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tainted tool dispatch")
	}
}

func TestPushVideoFrameSeparateCameraAndScreenShareBuckets(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "talk_buckets.db")
	sqlitetest.Seed(t, dbPath, talk.Schema(), turnstore.Schema())
	db, err := sqlite.Open(ctx, dbPath, sqlite.Options{})
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := talk.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	cfg := talk.Default()
	cfg.Realtime.Adapter = multimodal.AdapterGeminiLive
	cfg.Realtime.VisionEnabled = true
	cfg.Realtime.VisionMaxFPS = 2
	cfg.Realtime.OmniWS.EndpointURL = "wss://example.com/live"

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	live := newScriptableLiveSession()
	mgr, err := talk.NewManager(&talk.ManagerDeps{
		Store:        store,
		Config:       cfg,
		RealtimePort: &scriptablePort{sess: live},
		Now:          clock,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	sess, err := mgr.StartSession(ctx, "owner-1", "dev-1", &talk.StartPayload{
		SessionID:     "app/main/vision-buckets",
		VisionEnabled: true,
	}, newRealtimeSink())
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	frame := makeValidJPEG(t, 32, 32)
	for seq := uint32(1); seq <= 2; seq++ {
		if err := sess.PushVideoFrame(ctx, frame, 32, 32, seq, false, false); err != nil {
			t.Fatalf("camera frame %d failed: %v", seq, err)
		}
	}
	if err := sess.PushVideoFrame(ctx, frame, 32, 32, 3, false, false); !fault.HasCode(err, talk.ErrorCodeVisionRateLimited) {
		t.Fatalf("3rd immediate camera frame error = %v, want vision_rate_limited", err)
	}

	for seq := uint32(4); seq <= 8; seq++ {
		if err := sess.PushVideoFrame(ctx, frame, 32, 32, seq, false, true); err != nil {
			t.Fatalf("screenShare frame %d failed despite 5 FPS ceiling: %v", seq, err)
		}
	}
	if err := sess.PushVideoFrame(ctx, frame, 32, 32, 9, false, true); !fault.HasCode(err, talk.ErrorCodeVisionRateLimited) {
		t.Fatalf("6th immediate screenShare frame error = %v, want vision_rate_limited", err)
	}
}
