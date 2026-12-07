package cdp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

type pipeCDPServer struct {
	handler func(method, sessionID string, params json.RawMessage, sendEvent func(Event)) (any, *rpcError)
	outW    *io.PipeWriter
	inR     *io.PipeReader
	mu      sync.Mutex
	done    chan struct{}
}

func startPipeCDPServer(t *testing.T, handler func(method, sessionID string, params json.RawMessage, sendEvent func(Event)) (any, *rpcError)) (*Client, *pipeCDPServer) {
	t.Helper()
	toServerR, toServerW := io.Pipe()
	toClientR, toClientW := io.Pipe()
	client, err := NewClient(toServerW, toClientR)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	srv := &pipeCDPServer{handler: handler, outW: toClientW, inR: toServerR, done: make(chan struct{})}
	go srv.loop()
	t.Cleanup(func() {
		_ = client.Close()
		_ = toServerR.Close()
		_ = toClientW.Close()
		<-srv.done
	})
	return client, srv
}

func (s *pipeCDPServer) sendRaw(frame []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.outW.Write(append(frame, 0))
}

func (s *pipeCDPServer) sendEvent(evt Event) {
	raw, err := json.Marshal(evt)
	if err == nil {
		s.sendRaw(raw)
	}
}

func (s *pipeCDPServer) loop() {
	defer close(s.done)
	br := bufio.NewReader(s.inR)
	for {
		line, err := br.ReadBytes(0)
		if err != nil {
			return
		}
		if len(line) > 0 && line[len(line)-1] == 0 {
			line = line[:len(line)-1]
		}
		var req struct {
			ID        int64           `json:"id"`
			SessionID string          `json:"sessionId"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &req) != nil {
			return
		}
		res, rpcErr := s.handler(req.Method, req.SessionID, req.Params, s.sendEvent)
		resp := map[string]any{"id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			if res == nil {
				res = map[string]any{}
			}
			resp["result"] = res
		}
		raw, marshalErr := json.Marshal(resp)
		if marshalErr != nil {
			return
		}
		s.sendRaw(raw)
	}
}

func TestNormalizeComparableURL(t *testing.T) {
	t.Parallel()
	good, err := NormalizeComparableURL("HTTPS://Example.COM:443/pay?amount=10#section")
	if err != nil || good != "https://example.com/pay?amount=10" {
		t.Fatalf("NormalizeComparableURL = (%q, %v)", good, err)
	}
	for _, bad := range []string{
		"file:///etc/passwd",
		"javascript:alert(1)",
		"chrome://settings",
		"data:text/html,hi",
		"blob:https://example.com/123",
		"https://user:pass@example.com/",
		"",
	} {
		if _, err := NormalizeComparableURL(bad); !fault.HasCode(err, ErrorCodeInvalidArgument) {
			t.Fatalf("URL %q err = %v, want %s", bad, err, ErrorCodeInvalidArgument)
		}
	}
}

func TestCDPNavigateExtractScreenshotClickFillAndBounds(t *testing.T) {
	t.Parallel()
	var clicked bool
	var filledValue string
	client, srv := startPipeCDPServer(t, func(method, sessionID string, params json.RawMessage, sendEvent func(Event)) (any, *rpcError) {
		switch method {
		case "Page.navigate":
			var p struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(params, &p)
			if strings.HasSuffix(p.URL, "/report.pdf") {
				go sendEvent(Event{Method: "Browser.downloadWillBegin", Params: json.RawMessage(`{"guid":"g1","url":"https://example.com/report.pdf","suggestedFilename":"report.pdf"}`)})
				return map[string]any{"frameId": "f1", "errorText": directDownloadErr}, nil
			}
			go sendEvent(Event{SessionID: sessionID, Method: "Page.loadEventFired", Params: json.RawMessage(`{}`)})
			return map[string]any{"frameId": "f1"}, nil
		case "Runtime.evaluate":
			var p struct {
				Expression string `json:"expression"`
			}
			_ = json.Unmarshal(params, &p)
			switch {
			case strings.Contains(p.Expression, "innerText"):
				return map[string]any{"result": map[string]any{"value": map[string]any{
					"url":       "https://example.com/form?step=1",
					"title":     "Demo",
					"text":      "hello world",
					"truncated": false,
				}}}, nil
			case strings.Contains(p.Expression, "elementFromPoint"):
				if strings.Contains(p.Expression, "#file") {
					return map[string]any{"result": map[string]any{"value": map[string]any{
						"ok": false, "reason": "file_input", "current_url": "https://example.com/form?step=1", "count": 1,
					}}}, nil
				}
				return map[string]any{"result": map[string]any{"value": map[string]any{
					"ok": true, "current_url": "https://example.com/form?step=1", "count": 1, "x": 10, "y": 20,
				}}}, nil
			case strings.Contains(p.Expression, "isContentEditable") && strings.Contains(p.Expression, "current_url"):
				return map[string]any{"result": map[string]any{"value": map[string]any{
					"ok": true, "current_url": "https://example.com/form?step=1", "count": 1, "x": 10, "y": 20,
				}}}, nil
			case strings.Contains(p.Expression, "dispatchEvent"):
				filledValue = p.Expression
				return map[string]any{"result": map[string]any{"value": map[string]any{"ok": true}}}, nil
			case strings.Contains(p.Expression, "getBoundingClientRect"):
				if strings.Contains(p.Expression, ".multi") {
					return map[string]any{"result": map[string]any{"value": map[string]any{"found": false, "count": 3}}}, nil
				}
				return map[string]any{"result": map[string]any{"value": map[string]any{"found": true, "count": 1, "x": 1, "y": 2, "width": 10, "height": 10}}}, nil
			}
		case "Input.dispatchMouseEvent":
			clicked = true
			return map[string]any{}, nil
		case "Page.captureScreenshot":
			return map[string]any{"data": base64.StdEncoding.EncodeToString([]byte("png-data"))}, nil
		}
		return map[string]any{}, nil
	})

	out, err := client.Navigate(t.Context(), "s1", "https://example.com/form?step=1", WaitUntilLoad)
	if err != nil || out.DirectDownload {
		t.Fatalf("Navigate = (%+v, %v)", out, err)
	}
	dlOut, err := client.Navigate(t.Context(), "s1", "https://example.com/report.pdf", WaitUntilLoad)
	if err != nil || !dlOut.DirectDownload {
		t.Fatalf("DirectDownload Navigate = (%+v, %v)", dlOut, err)
	}
	snap, err := client.ExtractDOM(t.Context(), "s1", 5)
	if err != nil || snap.Text != "hello" || !snap.Truncated {
		t.Fatalf("ExtractDOM = (%+v, %v)", snap, err)
	}
	if _, err := client.CaptureScreenshot(t.Context(), "s1", ".multi", false, 1024); !fault.HasCode(err, ErrorCodeSelectorAmbiguous) {
		t.Fatalf("ambiguous screenshot err = %v, want %s", err, ErrorCodeSelectorAmbiguous)
	}
	raw, err := client.CaptureScreenshot(t.Context(), "s1", "#box", false, 1024)
	if err != nil || string(raw) != "png-data" {
		t.Fatalf("CaptureScreenshot = (%q, %v)", string(raw), err)
	}

	if err := client.AtomicClick(t.Context(), "s1", "#btn", "https://example.com/form?step=2"); err == nil {
		t.Fatal("expected query mismatch precheck error")
	} else if pe, ok := IsPrecheckError(err); !ok || pe.Code != ErrorCodeURLMismatch {
		t.Fatalf("query mismatch err = %v, want PrecheckError(%s)", err, ErrorCodeURLMismatch)
	}
	if err := client.AtomicClick(t.Context(), "s1", "#file", "https://example.com/form?step=1"); err == nil {
		t.Fatal("expected file input precheck error")
	} else if pe, ok := IsPrecheckError(err); !ok || pe.Code != ErrorCodePolicyDenied {
		t.Fatalf("file input err = %v, want PrecheckError(%s)", err, ErrorCodePolicyDenied)
	}
	if err := client.AtomicClick(t.Context(), "s1", "#btn", "https://example.com/form?step=1"); err != nil || !clicked {
		t.Fatalf("AtomicClick err=%v clicked=%v", err, clicked)
	}
	if err := client.AtomicFill(t.Context(), "s1", "#name", "https://example.com/form?step=1", "Alice"); err != nil || !strings.Contains(filledValue, "Alice") {
		t.Fatalf("AtomicFill err=%v filled=%q", err, filledValue)
	}

	sub, unsub := client.Subscribe("Test.Flood")
	defer unsub()
	for range eventSubscriberCap + 20 {
		srv.sendEvent(Event{Method: "Test.Flood", Params: json.RawMessage(`{}`)})
	}
	if err := client.Call(t.Context(), "", "Browser.getVersion", nil, nil); err != nil {
		t.Fatalf("sync RPC after flood: %v", err)
	}
	if client.DroppedEvents() == 0 {
		t.Fatal("expected bounded event channel to drop excess flood events without deadlocking")
	}
	_ = sub
}

func TestCDPOversizedFrameAndPipeEOFWakePendingWaiters(t *testing.T) {
	t.Parallel()
	t.Run("oversized frame fails closed", func(t *testing.T) {
		t.Parallel()
		toServerR, toServerW := io.Pipe()
		toClientR, toClientW := io.Pipe()
		client, err := NewClient(toServerW, toClientR)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		defer func() {
			_ = client.Close()
			_ = toServerR.Close()
			_ = toClientW.Close()
		}()
		client.maxFrameBytes.Store(64)
		go func() {
			buf := make([]byte, 256)
			_, _ = toServerR.Read(buf)
			_, _ = toClientW.Write([]byte(strings.Repeat("x", 128) + "\x00"))
		}()
		err = client.Call(t.Context(), "", "Browser.getVersion", nil, nil)
		if !fault.HasCode(err, ErrorCodeResourceExhausted) {
			t.Fatalf("oversized frame err = %v, want %s", err, ErrorCodeResourceExhausted)
		}
	})

	t.Run("pipe EOF wakes pending caller immediately", func(t *testing.T) {
		t.Parallel()
		toServerR, toServerW := io.Pipe()
		toClientR, toClientW := io.Pipe()
		client, err := NewClient(toServerW, toClientR)
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}
		defer func() {
			_ = client.Close()
			_ = toServerR.Close()
		}()
		go func() {
			buf := make([]byte, 256)
			_, _ = toServerR.Read(buf)
			_ = toClientW.Close()
		}()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err = client.Call(ctx, "", "Browser.getVersion", nil, nil)
		if !fault.HasCode(err, ErrorCodeProcessFailed) {
			t.Fatalf("EOF err = %v, want %s", err, ErrorCodeProcessFailed)
		}
	})
}
