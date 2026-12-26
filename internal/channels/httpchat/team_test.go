package httpchat

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type fakeHTTPTeamSvc struct {
	mu           sync.Mutex
	groups       map[string]json.RawMessage
	subs         map[string][]func(json.RawMessage, bool)
	lastFilter   *TeamGroupFilter
	lastMessages []TeamMessageRequest
	cancelledIDs []string
}

func newFakeHTTPTeamSvc() *fakeHTTPTeamSvc {
	return &fakeHTTPTeamSvc{
		groups: make(map[string]json.RawMessage),
		subs:   make(map[string][]func(json.RawMessage, bool)),
	}
}

func (f *fakeHTTPTeamSvc) ListGroups(_ context.Context, filter *TeamGroupFilter) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if filter != nil {
		cp := *filter
		f.lastFilter = &cp
	}
	if filter != nil && filter.OwnerID != principal.OwnerID {
		return []json.RawMessage{}, nil
	}
	keys := make([]string, 0, len(f.groups))
	for k := range f.groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]json.RawMessage, 0, len(keys))
	for _, k := range keys {
		out = append(out, f.groups[k])
		if filter != nil && filter.Limit > 0 && len(out) >= filter.Limit {
			break
		}
	}
	return out, nil
}

func (f *fakeHTTPTeamSvc) GetGroup(_ context.Context, ownerID, groupID string) (json.RawMessage, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if ownerID != principal.OwnerID {
		return nil, false, nil
	}
	raw, ok := f.groups[groupID]
	return raw, ok, nil
}

func (f *fakeHTTPTeamSvc) SubscribeGroup(groupID string, fn func(payload json.RawMessage, settled bool)) func() {
	f.mu.Lock()
	f.subs[groupID] = append(f.subs[groupID], fn)
	idx := len(f.subs[groupID]) - 1
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		if idx < len(f.subs[groupID]) {
			f.subs[groupID][idx] = nil
		}
		f.mu.Unlock()
	}
}

func (f *fakeHTTPTeamSvc) publish(groupID string, payload json.RawMessage, settled bool) {
	f.mu.Lock()
	f.groups[groupID] = payload
	subs := slices.Clone(f.subs[groupID])
	f.mu.Unlock()
	for _, fn := range subs {
		if fn != nil {
			fn(payload, settled)
		}
	}
}

func (f *fakeHTTPTeamSvc) MessageTask(_ context.Context, req *TeamMessageRequest) (TeamMessageResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[req.GroupID]; !ok {
		return TeamMessageResult{}, fault.New("staff_group_not_found", "not found")
	}
	f.lastMessages = append(f.lastMessages, *req)
	return TeamMessageResult{
		GroupID:       req.GroupID,
		Round:         1,
		ChildID:       req.ChildID,
		State:         "working",
		DeliveredMode: "queued",
	}, nil
}

func (f *fakeHTTPTeamSvc) CancelGroup(_ context.Context, _, groupID string) (TeamCancelResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.groups[groupID]; !ok {
		return TeamCancelResult{}, fault.New("staff_group_not_found", "not found")
	}
	f.cancelledIDs = append(f.cancelledIDs, groupID)
	return TeamCancelResult{
		GroupID:      groupID,
		CancelledIDs: []string{"ch-1"},
		State:        "cancelled",
	}, nil
}

func TestTeamHTTPAuthSkipSlotsValidationAndSSE(t *testing.T) {
	keys := &memoryKeys{}
	ownerToken := keys.add(t, principal.ClassOwner, "main").Plaintext
	trustedToken := keys.add(t, principal.ClassTrusted, "main").Plaintext

	team := newFakeHTTPTeamSvc()
	team.groups["sg-1"] = json.RawMessage(`{"id":"sg-1","session_id":"sess-1","state":"working","round":1}`)
	team.groups["child:ch-solo"] = json.RawMessage(`{"id":"child:ch-solo","session_id":"sess-1","state":"working","round":1}`)

	blocker := &ccBlockingChatHandler{entered: make(chan struct{}), release: make(chan struct{})}
	h, err := NewHandler(&Options{
		Keys:                keys,
		Chat:                blocker,
		Team:                team,
		TeamKeepalive:       25 * time.Millisecond,
		MaxBodyBytes:        64 * 1024,
		RequestsPerMinute:   120,
		MaxConcurrentPerKey: 1,
		Logger:              slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	ts := httptest.NewServer(h)
	defer ts.Close()

	doReq := func(method, path, token, body string) *http.Response {
		t.Helper()
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, reqErr := http.NewRequestWithContext(t.Context(), method, ts.URL+path, rdr)
		if reqErr != nil {
			t.Fatalf("NewRequest: %v", reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("Do(%s %s): %v", method, path, doErr)
		}
		return resp
	}

	probe := doReq(http.MethodGet, "/v1/team/groups/missing", trustedToken, "")
	_ = probe.Body.Close()
	if probe.StatusCode != http.StatusForbidden {
		t.Fatalf("non-owner probe status = %d, want 403", probe.StatusCode)
	}

	badView := doReq(http.MethodGet, "/v1/team/groups?view=bogus", ownerToken, "")
	_ = badView.Body.Close()
	if badView.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid view = %d, want 400", badView.StatusCode)
	}
	badLimit := doReq(http.MethodGet, "/v1/team/groups?limit=51", ownerToken, "")
	_ = badLimit.Body.Close()
	if badLimit.StatusCode != http.StatusBadRequest {
		t.Fatalf("limit=51 = %d, want 400", badLimit.StatusCode)
	}

	chatDone := make(chan struct{})
	go func() {
		defer close(chatDone)
		resp := doReq(http.MethodPost, "/v1/chat/completions", ownerToken, `{"model":"main","messages":[{"role":"user","content":"hi"}]}`)
		_ = resp.Body.Close()
	}()
	<-blocker.entered

	listResp := doReq(http.MethodGet, "/v1/team/groups?view=active&session_id=sess-1&limit=10", ownerToken, "")
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/team/groups while chat slot held = %d, want 200", listResp.StatusCode)
	}
	var listBody struct {
		Groups []json.RawMessage `json:"groups"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listBody); err != nil {
		t.Fatalf("decode listBody: %v", err)
	}
	_ = listResp.Body.Close()
	if len(listBody.Groups) != 2 {
		t.Fatalf("groups len = %d, want 2", len(listBody.Groups))
	}

	getResp := doReq(http.MethodGet, "/v1/team/groups/sg-1", ownerToken, "")
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/team/groups/sg-1 = %d, want 200", getResp.StatusCode)
	}
	notFoundResp := doReq(http.MethodGet, "/v1/team/groups/foreign", ownerToken, "")
	_ = notFoundResp.Body.Close()
	if notFoundResp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET foreign = %d, want 404", notFoundResp.StatusCode)
	}

	msgResp := doReq(http.MethodPost, "/v1/team/groups/sg-1/message", ownerToken, `{"child_id":"ch-1","message":"keep it brief","interrupt":true}`)
	_ = msgResp.Body.Close()
	if msgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /message = %d, want 202", msgResp.StatusCode)
	}
	soloMsgResp := doReq(http.MethodPost, "/v1/team/groups/child:ch-solo/message", ownerToken, `{"message":"focus on config"}`)
	_ = soloMsgResp.Body.Close()
	if soloMsgResp.StatusCode != http.StatusAccepted {
		t.Fatalf("POST child:ch-solo /message = %d, want 202", soloMsgResp.StatusCode)
	}

	close(blocker.release)
	<-chatDone

	sseResp := doReq(http.MethodGet, "/v1/team/groups/sg-1/events", ownerToken, "")
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /events = %d, want 200", sseResp.StatusCode)
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		team.publish("sg-1", json.RawMessage(`{"id":"sg-1","session_id":"sess-1","state":"done","round":1}`), true)
	}()
	scanner := bufio.NewScanner(sseResp.Body)
	var frames strings.Builder
	for scanner.Scan() {
		frames.WriteString(scanner.Text())
		frames.WriteByte('\n')
	}
	sseText := frames.String()
	for _, want := range []string{"event: group", `"state":"working"`, `: keepalive`, `"state":"done"`} {
		if !strings.Contains(sseText, want) {
			t.Fatalf("SSE stream missing %q in:\n%s", want, sseText)
		}
	}

	team.groups["sg-open"] = json.RawMessage(`{"id":"sg-open","session_id":"sess-1","state":"working","round":1}`)
	cancels := make([]context.CancelFunc, 0, maxSSEStreamsPerKey)
	for range maxSSEStreamsPerKey {
		sctx, cancel := context.WithCancel(t.Context())
		cancels = append(cancels, cancel)
		req, reqErr := http.NewRequestWithContext(sctx, http.MethodGet, ts.URL+"/v1/team/groups/sg-open/events", http.NoBody)
		if reqErr != nil {
			t.Fatalf("NewRequest SSE: %v", reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+ownerToken)
		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("Do SSE: %v", doErr)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("SSE stream status = %d, want 200", resp.StatusCode)
		}
	}
	fifth := doReq(http.MethodGet, "/v1/team/groups/sg-open/events", ownerToken, "")
	_ = fifth.Body.Close()
	if fifth.StatusCode != http.StatusTooManyRequests || fifth.Header.Get("Retry-After") != "1" {
		t.Fatalf("5th SSE stream = (%d, Retry-After=%q), want (429, 1)", fifth.StatusCode, fifth.Header.Get("Retry-After"))
	}
	for _, cancel := range cancels {
		cancel()
	}

	cancelResp := doReq(http.MethodPost, "/v1/team/groups/sg-1/cancel", ownerToken, "")
	_ = cancelResp.Body.Close()
	if cancelResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /cancel = %d, want 200", cancelResp.StatusCode)
	}
}
