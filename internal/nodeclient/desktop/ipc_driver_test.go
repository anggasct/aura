//go:build unix

package desktop

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"image"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type testIPCServer struct {
	token      string
	listener   net.Listener
	mu         sync.Mutex
	lastScroll [2]int
	lastSecret []byte
	conn       net.Conn
	writeMu    sync.Mutex
	wg         sync.WaitGroup
}

func startTestIPCServer(t *testing.T, token string) (srv *testIPCServer, sockPath string) {
	t.Helper()
	sockPath = filepath.Join(os.TempDir(), "aura-ipc-"+rand.Text()+".sock")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv = &testIPCServer{token: token, listener: ln}
	srv.wg.Add(1)
	go srv.acceptLoop()
	t.Cleanup(func() {
		_ = ln.Close()
		srv.wg.Wait()
		_ = os.Remove(sockPath)
	})
	return srv, sockPath
}

func (s *testIPCServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.serveConn(conn)
	}
}

func (s *testIPCServer) send(conn net.Conn, kind byte, id uint64, msgType string, payload any, bin []byte) error {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	rawEnv, err := json.Marshal(wireEnvelope{
		Version: AstralIPCVersion,
		ID:      id,
		Type:    msgType,
		Payload: rawPayload,
	})
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return WriteIPCFrame(conn, kind, rawEnv, bin)
}

func (s *testIPCServer) pushPhysicalOverride(sessionID, reason string) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return
	}
	_ = s.send(conn, FrameKindJSON, 0, "physical_override", map[string]any{
		"session_id":          sessionID,
		"reason":              reason,
		"detected_latency_ms": 2,
		"timestamp_unix_ms":   time.Now().UnixMilli(),
	}, nil)
}

func (s *testIPCServer) serveConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() { _ = conn.Close() }()

	_, authJSON, _, err := ReadIPCFrame(conn)
	if err != nil {
		return
	}
	var authEnv wireEnvelope
	if err := json.Unmarshal(authJSON, &authEnv); err != nil {
		return
	}
	var authPayload struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(authEnv.Payload, &authPayload)
	if authEnv.Type != "auth" || subtle.ConstantTimeCompare([]byte(authPayload.Token), []byte(s.token)) != 1 {
		_ = s.send(conn, FrameKindJSON, authEnv.ID, "error", wireErrorPayload{
			Code:    "astral_ipc_unauthorized",
			Message: "invalid token",
		}, nil)
		return
	}
	if err := s.send(conn, FrameKindJSON, authEnv.ID, "auth_ok", map[string]any{"ok": true}, nil); err != nil {
		return
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()

	for {
		_, jsonBytes, binBytes, err := ReadIPCFrame(conn)
		if err != nil {
			return
		}
		var env wireEnvelope
		if err := json.Unmarshal(jsonBytes, &env); err != nil {
			return
		}
		switch env.Type {
		case "os_status":
			_ = s.send(conn, FrameKindJSON, env.ID, "os_status_ok", OSStatus{
				OS:                         "linux_x11",
				AccessibilityGranted:       true,
				ScreenRecordingGranted:     true,
				InputMonitoringGranted:     true,
				ScreenUnlocked:             true,
				OverlayExclusionSupported:  true,
				PhysicalMouseHookSupported: true,
			}, nil)
		case "list_running_apps":
			_ = s.send(conn, FrameKindJSON, env.ID, "list_running_apps_ok", map[string]any{
				"apps": []RunningApp{{AppID: "com.example.browser", DisplayName: "Browser"}},
			}, nil)
		case "session_start":
			_ = s.send(conn, FrameKindJSON, env.ID, "session_start_ok", map[string]any{"ok": true}, nil)
		case "session_stop":
			_ = s.send(conn, FrameKindJSON, env.ID, "session_stop_ok", map[string]any{"ok": true}, nil)
		case "snapshot":
			_ = s.send(conn, FrameKindJSON, env.ID, "snapshot_ok", wireSnapshot{
				FocusedApp: "com.example.browser",
				FocusedRef: "n_pwd",
				Elements: []wireNode{{
					RefID:         "n_pwd",
					Role:          "password",
					Name:          "Password",
					AppID:         "com.example.browser",
					Bounds:        wireRect{X: 10, Y: 20, Width: 80, Height: 24},
					Editable:      true,
					PasswordField: true,
				}},
			}, nil)
		case "capture":
			_ = s.send(conn, FrameKindJSONBin, env.ID, "capture_ok", wireCapturedFrame{
				Seq:             1,
				Width:           1280,
				Height:          720,
				ScaleFactor:     2.0,
				DownscaleRatio:  0.5,
				Changed:         true,
				DirtyRects:      []wireRect{{X: 0, Y: 0, Width: 64, Height: 64}},
				MaskedRects:     []wireRect{{X: 10, Y: 20, Width: 80, Height: 24}},
				MaskedCount:     1,
				PerceptualHash:  "0123456789abcdef",
				OverlayExcluded: true,
				Format:          "png",
			}, []byte{0x89, 0x50, 0x4e, 0x47})
		case "perform_action":
			var params ActionParams
			_ = json.Unmarshal(env.Payload, &params)
			s.mu.Lock()
			s.lastScroll = [2]int{params.ScrollDX, params.ScrollDY}
			s.mu.Unlock()
			_ = s.send(conn, FrameKindJSON, env.ID, "perform_action_ok", map[string]any{"ok": true}, nil)
		case "inject_secret":
			s.mu.Lock()
			s.lastSecret = append([]byte(nil), binBytes...)
			s.mu.Unlock()
			_ = s.send(conn, FrameKindJSON, env.ID, "inject_secret_ok", map[string]any{"ok": true}, nil)
		case "overlay_update":
			_ = s.send(conn, FrameKindJSON, env.ID, "overlay_update_ok", map[string]any{"ok": true}, nil)
		}
	}
}

func TestIPCBootstrapPipeAndDriverRoundTrip(t *testing.T) {
	t.Parallel()
	token := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	srv, sockPath := startTestIPCServer(t, token)

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	rawBoot, err := json.Marshal(IPCBootstrap{IPCAddr: sockPath, Token: token})
	if err != nil {
		t.Fatalf("marshal bootstrap: %v", err)
	}
	if _, err := pw.Write(rawBoot); err != nil {
		t.Fatalf("write bootstrap pipe: %v", err)
	}
	_ = pw.Close()

	boot, err := ReadIPCBootstrap(pr)
	_ = pr.Close()
	if err != nil {
		t.Fatalf("ReadIPCBootstrap: %v", err)
	}
	if boot.IPCAddr != sockPath || boot.Token != token {
		t.Fatalf("unexpected bootstrap payload: %+v", boot)
	}

	if _, err := DialIPCDriver(t.Context(), IPCBootstrap{
		IPCAddr: sockPath,
		Token:   "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
	}); !fault.HasCode(err, ErrorCodeIPCUnauthorized) {
		t.Fatalf("bad token must fail with astral_ipc_unauthorized, got %v", err)
	}

	drv, err := DialIPCDriver(t.Context(), boot)
	if err != nil {
		t.Fatalf("DialIPCDriver: %v", err)
	}
	defer func() { _ = drv.Close() }()

	status, err := drv.OSStatus(t.Context())
	if err != nil || !status.ScreenRecordingGranted || !status.OverlayExclusionSupported {
		t.Fatalf("OSStatus failed: status=%+v err=%v", status, err)
	}

	apps, err := drv.ListRunningApps(t.Context())
	if err != nil || len(apps) != 1 || apps[0].DisplayName != "Browser" {
		t.Fatalf("ListRunningApps failed: apps=%+v err=%v", apps, err)
	}

	if err := drv.StartSession(t.Context(), &DriverSessionConfig{
		SessionID:              "dsess_ipc",
		Mode:                   SessionModeCopilot,
		AllowedApps:            []string{"com.example.browser"},
		BuiltinDenylistEnabled: true,
		MaskPaddingPx:          4,
		PanicHotkey:            "Ctrl+Alt+Esc",
		PhysicalOverridePx:     16,
	}); err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	frame, err := drv.CaptureMaskedFrame(t.Context(), "dsess_ipc", CaptureOptions{
		ForceKeyframe: true,
		Format:        "png",
		MaxWidth:      1280,
	})
	if err != nil {
		t.Fatalf("CaptureMaskedFrame: %v", err)
	}
	if frame.ScaleFactor != 2.0 || frame.MaskedCount != 1 || !bytes.Equal(frame.ImageBytes, []byte{0x89, 0x50, 0x4e, 0x47}) {
		t.Fatalf("unexpected captured frame: %+v", frame)
	}

	if err := drv.PerformAction(t.Context(), &ActionParams{
		SessionID:  "dsess_ipc",
		ActionKind: "scroll",
		NodeRefID:  "n_pwd",
		ScrollDX:   -15,
		ScrollDY:   42,
	}); err != nil {
		t.Fatalf("PerformAction: %v", err)
	}
	srv.mu.Lock()
	scroll := srv.lastScroll
	srv.mu.Unlock()
	if scroll != [2]int{-15, 42} {
		t.Fatalf("unexpected scroll deltas: %v", scroll)
	}

	if err := drv.InjectSyntheticSecret(t.Context(), "dsess_ipc", "n_pwd", []byte("top-secret")); err != nil {
		t.Fatalf("InjectSyntheticSecret: %v", err)
	}
	srv.mu.Lock()
	gotSecret := string(srv.lastSecret)
	srv.mu.Unlock()
	if gotSecret != "top-secret" {
		t.Fatalf("unexpected injected secret: %q", gotSecret)
	}

	rect := image.Rect(10, 20, 90, 44)
	if err := drv.UpdateOverlay(t.Context(), &OverlayState{
		SessionID:         "dsess_ipc",
		Mode:              SessionModeCopilot,
		Visible:           true,
		BannerText:        "Active",
		PendingTargetRect: &rect,
	}); err != nil {
		t.Fatalf("UpdateOverlay: %v", err)
	}

	srv.pushPhysicalOverride("dsess_ipc", "owner_physical_override")
	select {
	case ev := <-drv.Events():
		if ev.Kind != DriverEventPhysicalOverride || ev.SessionID != "dsess_ipc" || ev.Reason != "owner_physical_override" {
			t.Fatalf("unexpected override event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for physical_override push event")
	}

	if err := drv.StopSession(t.Context(), "dsess_ipc", "done"); err != nil {
		t.Fatalf("StopSession: %v", err)
	}

	if err := mapWireError("invalid_argument", "bad field"); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("expected ErrorCodeInvalidArgument for invalid_argument, got %v", err)
	}
	var sink bytes.Buffer
	if err := WriteIPCFrame(&sink, FrameKindJSON, []byte(`{}`), []byte{1}); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Fatalf("expected ErrorCodeInvalidArgument for JSON frame with binary payload, got %v", err)
	}
}
