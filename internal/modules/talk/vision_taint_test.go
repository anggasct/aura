package talk_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/talk"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/multimodal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type recordingTaintRecorder struct {
	mu    sync.Mutex
	marks []turn.TaintMark
}

func (r *recordingTaintRecorder) RecordSessionTaint(_ context.Context, _ string, mark turn.TaintMark) error {
	r.mu.Lock()
	r.marks = append(r.marks, mark)
	r.mu.Unlock()
	return nil
}

func (r *recordingTaintRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.marks)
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

func TestTalkLiveVisionBoundsEphemeralityAndMonotonicTaint(t *testing.T) {
	store := openTalkTestStore(t)
	live := newScriptableLiveSession()
	taintRec := &recordingTaintRecorder{}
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
	sess, err := mgr.StartSession(t.Context(), "owner-1", "dev-1", &talk.StartPayload{
		SessionID:     "app/main/vision1",
		VisionEnabled: true,
	}, sink)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer sess.Stop()

	tmpDir := t.TempDir()
	t.Chdir(tmpDir)

	validFrame := makeValidJPEG(t, 32, 32)
	if err := sess.PushVideoFrame(t.Context(), validFrame, 32, 32, 1, false, false); err != nil {
		t.Fatalf("PushVideoFrame #1: %v", err)
	}
	if !sess.VisionTainted() {
		t.Fatal("expected session to be tainted after first admitted live vision frame")
	}
	if taintRec.count() != 1 || taintRec.marks[0].Source != turn.TaintSourceLiveVision {
		t.Fatalf("recorded taint marks = %+v, want 1 live_vision mark", taintRec.marks)
	}

	if err := sess.PushVideoFrame(t.Context(), validFrame, 32, 32, 2, false, false); !fault.HasCode(err, talk.ErrorCodeVisionRateLimited) {
		t.Fatalf("over-rate PushVideoFrame error = %v, want vision_rate_limited", err)
	}

	advance(1100 * time.Millisecond)
	polyglot := []byte("<html>not a jpeg</html>")
	if err := sess.PushVideoFrame(t.Context(), polyglot, 32, 32, 3, false, false); !fault.HasCode(err, talk.ErrorCodeVideoInvalid) {
		t.Fatalf("polyglot PushVideoFrame error = %v, want invalid_video_frame", err)
	}

	oversized := bytes.Repeat([]byte{0xFF}, 131073)
	if err := sess.PushVideoFrame(t.Context(), oversized, 32, 32, 4, false, false); !fault.HasCode(err, talk.ErrorCodeVideoInvalid) {
		t.Fatalf("oversized PushVideoFrame error = %v, want invalid_video_frame", err)
	}

	for seq := uint32(5); seq <= 8; seq++ {
		advance(1100 * time.Millisecond)
		if err := sess.PushVideoFrame(t.Context(), validFrame, 32, 32, seq, false, false); err != nil {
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
