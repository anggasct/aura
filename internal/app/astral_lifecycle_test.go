//go:build unix

package app

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/desktop"
	nodeclientdesktop "github.com/anggasct/aura/internal/nodeclient/desktop"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type lifecycleAstralIPCServer struct {
	token      string
	ln         net.Listener
	pngData    []byte
	mu         sync.Mutex
	conn       net.Conn
	lastScroll [2]int
	writeMu    sync.Mutex
	wg         sync.WaitGroup
}

func makeHiDPIMaskedPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 120, 80))
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	for y := range 80 {
		for x := range 120 {
			if x >= 20 && x < 60 && y >= 20 && y < 40 {
				img.SetNRGBA(x, y, black)
			} else {
				img.SetNRGBA(x, y, white)
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test png: %v", err)
	}
	return buf.Bytes()
}

func startLifecycleAstralIPCServer(t *testing.T, token string) (srv *lifecycleAstralIPCServer, sockPath string) {
	t.Helper()
	sockPath = filepath.Join(os.TempDir(), "aura-life-"+rand.Text()+".sock")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	srv = &lifecycleAstralIPCServer{
		token:   token,
		ln:      ln,
		pngData: makeHiDPIMaskedPNG(t),
	}
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			srv.wg.Add(1)
			go srv.handleConn(conn)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		srv.wg.Wait()
		_ = os.Remove(sockPath)
	})
	return srv, sockPath
}

func (s *lifecycleAstralIPCServer) writeResp(conn net.Conn, kind byte, id uint64, msgType string, payload any, bin []byte) error {
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	rawEnv, err := json.Marshal(struct {
		V       string          `json:"v"`
		ID      uint64          `json:"id"`
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}{
		V:       nodeclientdesktop.AstralIPCVersion,
		ID:      id,
		Type:    msgType,
		Payload: rawPayload,
	})
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return nodeclientdesktop.WriteIPCFrame(conn, kind, rawEnv, bin)
}

func (s *lifecycleAstralIPCServer) pushPhysicalOverride(sessionID string) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return
	}
	_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, 0, "physical_override", map[string]any{
		"session_id":          sessionID,
		"reason":              "owner_physical_override",
		"detected_latency_ms": 2,
		"timestamp_unix_ms":   time.Now().UnixMilli(),
	}, nil)
}

func (s *lifecycleAstralIPCServer) pushOverlayAction(sessionID, action string) {
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn == nil {
		return
	}
	_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, 0, "overlay_user_action", map[string]any{
		"session_id": sessionID,
		"action":     action,
	}, nil)
}

func (s *lifecycleAstralIPCServer) handleConn(conn net.Conn) {
	defer s.wg.Done()
	defer func() { _ = conn.Close() }()

	_, authJSON, _, err := nodeclientdesktop.ReadIPCFrame(conn)
	if err != nil {
		return
	}
	var authEnv struct {
		ID      uint64          `json:"id"`
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(authJSON, &authEnv); err != nil {
		return
	}
	var authBody struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(authEnv.Payload, &authBody)
	if authEnv.Type != "auth" || subtle.ConstantTimeCompare([]byte(authBody.Token), []byte(s.token)) != 1 {
		_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, authEnv.ID, "error", map[string]any{
			"code":    "astral_ipc_unauthorized",
			"message": "unauthorized",
		}, nil)
		return
	}
	if err := s.writeResp(conn, nodeclientdesktop.FrameKindJSON, authEnv.ID, "auth_ok", map[string]any{"ok": true}, nil); err != nil {
		return
	}
	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()

	for {
		_, reqJSON, _, err := nodeclientdesktop.ReadIPCFrame(conn)
		if err != nil {
			return
		}
		var req struct {
			ID      uint64          `json:"id"`
			Type    string          `json:"type"`
			Payload json.RawMessage `json:"payload"`
		}
		if err := json.Unmarshal(reqJSON, &req); err != nil {
			return
		}
		switch req.Type {
		case "os_status":
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, req.ID, "os_status_ok", nodeclientdesktop.OSStatus{
				OS:                         "linux_x11",
				AccessibilityGranted:       true,
				ScreenRecordingGranted:     true,
				InputMonitoringGranted:     true,
				ScreenUnlocked:             true,
				OverlayExclusionSupported:  true,
				PhysicalMouseHookSupported: true,
			}, nil)
		case "session_start":
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, req.ID, "session_start_ok", map[string]any{"ok": true}, nil)
		case "session_stop":
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, req.ID, "session_stop_ok", map[string]any{"ok": true}, nil)
		case "overlay_update":
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, req.ID, "overlay_update_ok", map[string]any{"ok": true}, nil)
		case "snapshot":
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, req.ID, "snapshot_ok", map[string]any{
				"focused_app": "com.example.browser",
				"focused_ref": "n_pwd",
				"elements": []map[string]any{{
					"ref_id":         "n_pwd",
					"role":           "password",
					"name":           "Password",
					"app_id":         "com.example.browser",
					"window_title":   "Sign in",
					"bounds":         map[string]int{"x": 10, "y": 10, "width": 20, "height": 10},
					"depth":          1,
					"editable":       true,
					"password_field": true,
				}, {
					"ref_id":         "n_list",
					"role":           "list",
					"name":           "Results",
					"app_id":         "com.example.browser",
					"window_title":   "Sign in",
					"bounds":         map[string]int{"x": 10, "y": 40, "width": 80, "height": 30},
					"depth":          1,
					"editable":       false,
					"password_field": false,
				}},
				"truncated": false,
			}, nil)
		case "capture":
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSONBin, req.ID, "capture_ok", map[string]any{
				"seq":              1,
				"width":            120,
				"height":           80,
				"scale_factor":     2.0,
				"downscale_ratio":  1.0,
				"changed":          true,
				"dirty_rects":      []map[string]int{{"x": 0, "y": 0, "width": 60, "height": 40}},
				"masked_rects":     []map[string]int{{"x": 10, "y": 10, "width": 20, "height": 10}},
				"masked_count":     1,
				"perceptual_hash":  "0123456789abcdef",
				"overlay_excluded": true,
				"format":           "png",
			}, s.pngData)
		case "perform_action":
			var params nodeclientdesktop.ActionParams
			_ = json.Unmarshal(req.Payload, &params)
			s.mu.Lock()
			s.lastScroll = [2]int{params.ScrollDX, params.ScrollDY}
			s.mu.Unlock()
			_ = s.writeResp(conn, nodeclientdesktop.FrameKindJSON, req.ID, "perform_action_ok", map[string]any{"ok": true}, nil)
		}
	}
}

func makeBootstrapPipeFD(t *testing.T, sockPath, token string) int64 {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	raw, err := json.Marshal(nodeclientdesktop.IPCBootstrap{IPCAddr: sockPath, Token: token})
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatalf("marshal bootstrap: %v", err)
	}
	if _, err := pw.Write(raw); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		t.Fatalf("write bootstrap: %v", err)
	}
	_ = pw.Close()
	dupFD, err := syscall.Dup(int(pr.Fd()))
	_ = pr.Close()
	if err != nil {
		t.Fatalf("dup bootstrap fd: %v", err)
	}
	return int64(dupFD)
}

func TestLocalAstralPipeBootstrapRestartCaptureAndPhysicalOverrideLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "aura.db")
	token := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	srv, sockPath := startLifecycleAstralIPCServer(t, token)

	buildApp := func(t *testing.T) *App {
		t.Helper()
		skillsDir := filepath.Join(dataDir, "skills")
		if err := os.MkdirAll(skillsDir, 0o700); err != nil {
			t.Fatalf("mkdir skillsDir: %v", err)
		}
		cfg := appconfig.Default()
		cfg.Storage.Path = dbPath
		cfg.Broadcast.Timezone = "UTC"
		cfg.Skills.Roots = []string{skillsDir}
		cfg.Desktop.Enabled = true
		cfg.Desktop.DefaultTarget = desktop.TargetNode
		cfg.Desktop.LiveNode.Enabled = true
		cfg.Channels.App.Enabled = true
		cfg.Channels.App.ListenAddress = "127.0.0.1:0"

		fd := makeBootstrapPipeFD(t, sockPath, token)
		built, err := Build(t.Context(), &Options{
			Surface:   SurfaceServer,
			Config:    &appconfig.LoadResult{Config: &cfg},
			LogLevel:  "error",
			LogFormat: "text",
			LogOutput: io.Discard,
			Server: ServerOptions{
				AstralIPCFD: fd,
			},
		})
		if err != nil {
			t.Fatalf("Build: %v", err)
		}
		return built
	}

	app1 := buildApp(t)
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	devRec, _, err := app1.appDevices.CreateBootstrapOwnerDevice(t.Context(), &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Local Desktop",
		Platform:     appdevice.PlatformLinux,
		PublicKeyAlg: appdevice.KeyAlgEd25519,
		PublicKeyB64: base64.StdEncoding.EncodeToString(pub),
		Capabilities: []string{appdevice.CapabilityDesktopUse, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}
	key1, err := loadOrCreateLocalAstralKeypair(dataDir)
	if err != nil {
		t.Fatalf("loadOrCreateLocalAstralKeypair boot 1: %v", err)
	}
	if err := app1.Close(t.Context()); err != nil {
		t.Fatalf("Close boot 1: %v", err)
	}

	app2 := buildApp(t)
	runCtx, cancelRun := context.WithCancel(t.Context())
	runDone := make(chan error, 1)
	go func() {
		runDone <- app2.Run(runCtx)
	}()
	t.Cleanup(func() {
		cancelRun()
		<-runDone
		_ = app2.Close(context.Background())
	})

	key2, err := loadOrCreateLocalAstralKeypair(dataDir)
	if err != nil {
		t.Fatalf("loadOrCreateLocalAstralKeypair boot 2: %v", err)
	}
	if !bytes.Equal(key1.PublicKey().Bytes(), key2.PublicKey().Bytes()) {
		t.Fatal("persisted local astral X25519 keypair did not survive daemon restart")
	}

	pending, err := app2.desktopSvc.RequestNodePolicyUpdate(t.Context(), &desktop.NodePolicy{
		DeviceID:              devRec.ID,
		OwnerID:               devRec.OwnerID,
		OwnerEnabled:          true,
		AllowedApps:           []string{"com.example.browser"},
		RequireScreenUnlocked: true,
		ApprovedBy:            devRec.PrincipalID,
	})
	if err != nil {
		t.Fatalf("RequestNodePolicyUpdate: %v", err)
	}
	if err := app2.desktopSvc.OnResolved(t.Context(), &durable.ApprovalCard{
		Kind:       durable.ApprovalKindDeviceGrant,
		ApprovalID: pending.ApprovalID,
		TokenID:    pending.TokenID,
		ResolvedBy: devRec.PrincipalID,
	}, "approved"); err != nil {
		t.Fatalf("OnResolved policy approval: %v", err)
	}

	if err := app2.turns.CreateSession(t.Context(), &turn.Session{
		ID:      "main/app/astral-smoke",
		OwnerID: devRec.OwnerID,
		AgentID: "main",
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	sess, err := app2.desktopSvc.StartSession(t.Context(), &desktop.StartSessionInput{
		OwnerID:               devRec.OwnerID,
		IsOwnerPersona:        true,
		FreshApproved:         true,
		ConversationSessionID: "main/app/astral-smoke",
		Target:                desktop.TargetNode,
		Mode:                  desktop.ModeCopilot,
		DeviceID:              devRec.ID,
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	shot, err := app2.desktopSvc.Screenshot(t.Context(), sess.ID)
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if shot.Width != 120 || shot.Height != 80 || shot.MaskedCount != 1 {
		t.Fatalf("unexpected HiDPI masked screenshot result: %+v", shot)
	}

	if err := app2.desktopSvc.Navigate(t.Context(), &desktop.ActionRequest{
		SessionID:    sess.ID,
		ActionKind:   "scroll",
		NodeRefID:    "n_list",
		ScrollDeltaX: -12,
		ScrollDeltaY: 48,
	}); err != nil {
		t.Fatalf("Navigate scroll: %v", err)
	}
	srv.mu.Lock()
	gotScroll := srv.lastScroll
	srv.mu.Unlock()
	if gotScroll != [2]int{-12, 48} {
		t.Fatalf("unexpected scroll deltas over IPC: %v", gotScroll)
	}

	waitState := func(want desktop.SessionState) {
		t.Helper()
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		deadline := time.After(3 * time.Second)
		for {
			rec, found, getErr := app2.desktopSvc.GetSession(t.Context(), sess.ID)
			if getErr == nil && found && rec.State == want {
				return
			}
			select {
			case <-deadline:
				t.Fatalf("timed out waiting for desktop_session.state = %s (last=%+v found=%v err=%v)", want, rec, found, getErr)
			case <-ticker.C:
			}
		}
	}

	srv.pushOverlayAction(sess.ID, "pause")
	waitState(desktop.StatePausedOwner)

	srv.pushOverlayAction(sess.ID, "resume")
	waitState(desktop.StateActive)

	srv.pushPhysicalOverride(sess.ID)
	waitState(desktop.StateAbortedPanic)
}
