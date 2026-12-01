package httpchat

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	cc "github.com/anggasct/aura/internal/platform/commandcenter"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type fakeCCControl struct {
	mu        sync.Mutex
	runs      map[string]cc.CommandCenterSnapshot
	messages  map[string][]cc.BoardMessage
	observers map[int]cc.HubObserver
	nextObs   int
	steers    []string
}

func newFakeCCControl() *fakeCCControl {
	return &fakeCCControl{
		runs:      make(map[string]cc.CommandCenterSnapshot),
		messages:  make(map[string][]cc.BoardMessage),
		observers: make(map[int]cc.HubObserver),
	}
}

func (f *fakeCCControl) ListRuns(_ context.Context, _ cc.RunState, limit int) ([]cc.CommandCenterSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]cc.CommandCenterSnapshot, 0, len(f.runs))
	for id := range f.runs {
		out = append(out, f.runs[id])
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (f *fakeCCControl) GetSnapshot(_ context.Context, runID string, includePanel bool) (*cc.CommandCenterSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.runs[runID]
	if !ok {
		return nil, fault.New("cc_run_not_found", "not found")
	}
	cp := r
	if includePanel {
		cp.Panel = &cc.PanelPayload{SchemaVersion: cc.PanelSchemaVersion, Kind: "command_center.dashboard", RunID: runID, TextFallback: r.Title}
	}
	return &cp, nil
}

func (f *fakeCCControl) ListMessages(_ context.Context, runID string, sinceSeq int64, limit int) ([]cc.BoardMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit <= 0 {
		limit = 20
	} else if limit > 100 {
		limit = 100
	}
	var out []cc.BoardMessage
	msgs := f.messages[runID]
	for i := range msgs {
		if msgs[i].Seq > sinceSeq {
			out = append(out, msgs[i])
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeCCControl) SteerRun(_ context.Context, runID, message, _ string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.runs[runID]; !ok {
		return 0, fault.New("cc_run_not_found", "not found")
	}
	seq := int64(len(f.messages[runID]) + 1)
	f.messages[runID] = append(f.messages[runID], cc.BoardMessage{RunID: runID, Seq: seq, SenderRole: "operator", SenderName: "owner", Body: message})
	f.steers = append(f.steers, message)
	return seq, nil
}

func (f *fakeCCControl) CancelRun(_ context.Context, runID string) (cc.RunState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.runs[runID]
	if !ok {
		return "", fault.New("cc_run_not_found", "not found")
	}
	r.State = cc.RunStateCancelled
	f.runs[runID] = r
	return cc.RunStateCancelled, nil
}

func (f *fakeCCControl) Subscribe(_ string, obs cc.HubObserver) func() {
	f.mu.Lock()
	id := f.nextObs
	f.nextObs++
	f.observers[id] = obs
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		delete(f.observers, id)
		f.mu.Unlock()
	}
}

func (f *fakeCCControl) publishSnapshot(ctx context.Context, snap cc.CommandCenterSnapshot) {
	f.mu.Lock()
	f.runs[snap.RunID] = snap
	obs := make([]cc.HubObserver, 0, len(f.observers))
	for _, o := range f.observers {
		obs = append(obs, o)
	}
	f.mu.Unlock()
	for _, o := range obs {
		o.OnSnapshot(ctx, &snap)
	}
}

func (f *fakeCCControl) publishMessage(ctx context.Context, msg cc.BoardMessage) {
	f.mu.Lock()
	f.messages[msg.RunID] = append(f.messages[msg.RunID], msg)
	obs := make([]cc.HubObserver, 0, len(f.observers))
	for _, o := range f.observers {
		obs = append(obs, o)
	}
	f.mu.Unlock()
	for _, o := range obs {
		o.OnBoardMessage(ctx, &msg)
	}
}

type ccBlockingChatHandler struct {
	entered chan struct{}
	release chan struct{}
}

func (b *ccBlockingChatHandler) ServeChat(w http.ResponseWriter, _ *http.Request, _ *Call) {
	close(b.entered)
	<-b.release
	w.WriteHeader(http.StatusOK)
}

func TestCommandCenterHTTPAuthSkipSlotsCRUDAndSSE(t *testing.T) {
	keys := &memoryKeys{}
	ownerToken := keys.add(t, principal.ClassOwner, "main").Plaintext
	trustedToken := keys.add(t, principal.ClassTrusted, "main").Plaintext

	ctrl := newFakeCCControl()
	ctrl.runs["cc-1"] = cc.CommandCenterSnapshot{
		SchemaVersion: cc.SnapshotSchemaVersion,
		RunID:         "cc-1",
		SessionID:     "sess-1",
		Title:         "Mission One",
		Focus:         "Working",
		State:         cc.RunStateRunning,
	}
	ctrl.messages["cc-1"] = []cc.BoardMessage{
		{RunID: "cc-1", Seq: 1, SenderRole: "worker", SenderName: "spec-1", Body: "first"},
		{RunID: "cc-1", Seq: 2, SenderRole: "worker", SenderName: "spec-1", Body: "second"},
	}

	blocker := &ccBlockingChatHandler{entered: make(chan struct{}), release: make(chan struct{})}
	h, err := NewHandler(&Options{
		Keys:                   keys,
		Chat:                   blocker,
		CommandCenter:          ctrl,
		CommandCenterKeepalive: 25 * time.Millisecond,
		MaxBodyBytes:           1024 * 64,
		RequestsPerMinute:      120,
		MaxConcurrentPerKey:    1,
		Logger:                 slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	doReq := func(method, path, token, body string, headers map[string]string) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	nonOwnerProbe := doReq(http.MethodGet, "/v1/command-center/runs/does-not-exist", trustedToken, "", nil)
	_ = nonOwnerProbe.Body.Close()
	if nonOwnerProbe.StatusCode != http.StatusForbidden {
		t.Fatalf("non-owner probe status = %d, want 403 before 404", nonOwnerProbe.StatusCode)
	}

	chatDone := make(chan struct{})
	go func() {
		defer close(chatDone)
		resp := doReq(http.MethodPost, "/v1/chat/completions", ownerToken, `{"model":"main","messages":[{"role":"user","content":"hi"}]}`, nil)
		_ = resp.Body.Close()
	}()
	<-blocker.entered

	listResp := doReq(http.MethodGet, "/v1/command-center/runs", ownerToken, "", nil)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /runs while chat slot held = %d, want 200", listResp.StatusCode)
	}
	_ = listResp.Body.Close()

	getResp := doReq(http.MethodGet, "/v1/command-center/runs/cc-1?include_panel=true", ownerToken, "", nil)
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /runs/cc-1 = %d, want 200", getResp.StatusCode)
	}
	var snap cc.CommandCenterSnapshot
	if err := json.NewDecoder(getResp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	_ = getResp.Body.Close()
	if snap.Panel == nil || snap.Panel.RunID != "cc-1" {
		t.Fatalf("expected panel payload in snapshot: %+v", snap)
	}

	steerResp := doReq(http.MethodPost, "/v1/command-center/runs/cc-1/steer", ownerToken, `{"message":"focus on tests","target":"coordinator"}`, nil)
	_ = steerResp.Body.Close()
	if steerResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /steer = %d, want 202", steerResp.StatusCode)
	}

	close(blocker.release)
	<-chatDone

	sseResp := doReq(http.MethodGet, "/v1/command-center/runs/cc-1/events", ownerToken, "", map[string]string{"Last-Event-ID": "1"})
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events = %d, want 200", sseResp.StatusCode)
	}
	go func() {
		ctrl.publishMessage(t.Context(), cc.BoardMessage{RunID: "cc-1", Seq: 4, SenderRole: "worker", SenderName: "spec-1", Body: "live"})
		ctrl.publishSnapshot(t.Context(), cc.CommandCenterSnapshot{RunID: "cc-1", State: cc.RunStateSucceeded})
	}()
	scanner := bufio.NewScanner(sseResp.Body)
	var frames strings.Builder
	for scanner.Scan() {
		frames.WriteString(scanner.Text())
		frames.WriteByte('\n')
	}
	bodyText := frames.String()
	if strings.Contains(bodyText, `"body":"first"`) {
		t.Fatalf("Last-Event-ID: 1 should not replay seq 1:\n%s", bodyText)
	}
	for _, want := range []string{"event: snapshot", "event: board_message", `"body":"second"`, `"body":"live"`, "event: done"} {
		if !strings.Contains(bodyText, want) {
			t.Fatalf("SSE stream missing %q in:\n%s", want, bodyText)
		}
	}

	ctrl.runs["cc-stream-cap"] = cc.CommandCenterSnapshot{RunID: "cc-stream-cap", State: cc.RunStateRunning}
	cancels := make([]context.CancelFunc, 0, maxSSEStreamsPerKey)
	for range maxSSEStreamsPerKey {
		sctx, cancel := context.WithCancel(t.Context())
		cancels = append(cancels, cancel)
		req, err := http.NewRequestWithContext(sctx, http.MethodGet, ts.URL+"/v1/command-center/runs/cc-stream-cap/events", http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest SSE: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do SSE: %v", err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("SSE stream status = %d, want 200", resp.StatusCode)
		}
	}
	fifth := doReq(http.MethodGet, "/v1/command-center/runs/cc-stream-cap/events", ownerToken, "", nil)
	_ = fifth.Body.Close()
	if fifth.StatusCode != http.StatusTooManyRequests || fifth.Header.Get("Retry-After") != "1" {
		t.Fatalf("5th SSE stream = (%d, Retry-After=%q), want (429, 1)", fifth.StatusCode, fifth.Header.Get("Retry-After"))
	}
	for _, cancel := range cancels {
		cancel()
	}

	cancelResp := doReq(http.MethodPost, "/v1/command-center/runs/cc-1/cancel", ownerToken, "", nil)
	_ = cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /cancel = %d, want 200", cancelResp.StatusCode)
	}

	ctrl.runs["cc-paginated"] = cc.CommandCenterSnapshot{RunID: "cc-paginated", State: cc.RunStateSucceeded}
	many := make([]cc.BoardMessage, 0, 135)
	for seq := int64(1); seq <= 135; seq++ {
		many = append(many, cc.BoardMessage{RunID: "cc-paginated", Seq: seq, SenderRole: "worker", SenderName: "spec-1", Body: "msg"})
	}
	ctrl.messages["cc-paginated"] = many
	replayResp := doReq(http.MethodGet, "/v1/command-center/runs/cc-paginated/events?since=5", ownerToken, "", nil)
	defer func() { _ = replayResp.Body.Close() }()
	if replayResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events paginated = %d, want 200", replayResp.StatusCode)
	}
	replayScanner := bufio.NewScanner(replayResp.Body)
	msgEvents := 0
	for replayScanner.Scan() {
		if replayScanner.Text() == "event: board_message" {
			msgEvents++
		}
	}
	if msgEvents != 130 {
		t.Fatalf("paginated SSE replay board_message count = %d, want 130", msgEvents)
	}
}

func TestCommandCenterHTTPValidationAndBodyCaps(t *testing.T) {
	keys := &memoryKeys{}
	ownerToken := keys.add(t, principal.ClassOwner, "main").Plaintext

	ctrl := newFakeCCControl()
	ctrl.runs["cc-1"] = cc.CommandCenterSnapshot{
		SchemaVersion: cc.SnapshotSchemaVersion,
		RunID:         "cc-1",
		SessionID:     "sess-1",
		Title:         "Mission One",
		State:         cc.RunStateRunning,
	}

	h, err := NewHandler(&Options{
		Keys:                   keys,
		CommandCenter:          ctrl,
		CommandCenterKeepalive: 25 * time.Millisecond,
		MaxBodyBytes:           128,
		RequestsPerMinute:      120,
		MaxConcurrentPerKey:    1,
		Logger:                 slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	send := func(method, path, contentType, body string) int {
		t.Helper()
		var rdr io.Reader = http.NoBody
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, err := http.NewRequestWithContext(t.Context(), method, ts.URL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	if got := send(http.MethodGet, "/v1/command-center/runs?state=bogus", "", ""); got != http.StatusBadRequest {
		t.Fatalf("invalid state filter status = %d, want 400", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/steer", "text/plain", `{"message":"hi"}`); got != http.StatusUnsupportedMediaType {
		t.Fatalf("steer wrong content-type status = %d, want 415", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/steer", "application/json", `{"message":"hi","extra":1}`); got != http.StatusBadRequest {
		t.Fatalf("steer unknown field status = %d, want 400", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/steer", "application/json", `{"message":"hi"}{}`); got != http.StatusBadRequest {
		t.Fatalf("steer trailing json status = %d, want 400", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/steer", "application/json", `{"message":"`+strings.Repeat("a", 200)+`"}`); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("steer oversized body status = %d, want 413", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/cancel", "text/plain", `{}`); got != http.StatusUnsupportedMediaType {
		t.Fatalf("cancel wrong content-type status = %d, want 415", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/cancel", "application/json", `{"unexpected":true}`); got != http.StatusBadRequest {
		t.Fatalf("cancel unknown field status = %d, want 400", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/cancel", "application/json", strings.Repeat(" ", 200)); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("cancel oversized body status = %d, want 413", got)
	}
	if got := send(http.MethodPost, "/v1/command-center/runs/cc-1/cancel", "application/json", `{}`); got != http.StatusOK {
		t.Fatalf("cancel empty json object status = %d, want 200", got)
	}
}
