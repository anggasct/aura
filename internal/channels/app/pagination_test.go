package appchannel_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type sessionsPageResp struct {
	Sessions []struct {
		ID string `json:"id"`
	} `json:"sessions"`
	NextCursor string `json:"next_cursor"`
	HasMore    bool   `json:"has_more"`
}

type eventsPageResp struct {
	SessionID     string       `json:"session_id"`
	Events        []turn.Event `json:"events"`
	HasMoreBefore bool         `json:"has_more_before"`
	OldestSeq     uint64       `json:"oldest_seq"`
	LatestSeq     uint64       `json:"latest_seq"`
}

type apiErrResp struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestAppAPI_SessionsKeysetPaginationAndChildFiltering(t *testing.T) {
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	ctx := t.Context()
	ts := turnstore.NewTurnStore(rig.db)

	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	const totalVisible = 65
	expectedOrder := make([]string, 0, totalVisible)

	for i := range totalVisible {
		id := fmt.Sprintf("main/app/sess-%03d", i)
		// Deliberately share timestamps in groups of 3 to exercise deterministic (updated_at, id) tie-breaking.
		updatedAt := base.Add(time.Duration(i/3) * time.Minute)
		if err := ts.CreateSession(ctx, &turn.Session{
			ID:        id,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Origin:    "app",
			CreatedAt: base,
			UpdatedAt: updatedAt,
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", id, err)
		}
		expectedOrder = append(expectedOrder, id)
	}

	internalIDs := []string{
		"child:sub-1",
		"child/sub-2",
		"wf-run-99",
		"cron:nightly",
		"broadcast:all",
	}
	for i, id := range internalIDs {
		if err := ts.CreateSession(ctx, &turn.Session{
			ID:        id,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Origin:    "app",
			CreatedAt: base,
			UpdatedAt: base.Add(time.Duration(100+i) * time.Minute),
		}); err != nil {
			t.Fatalf("CreateSession(%s): %v", id, err)
		}
	}

	// Build expected descending order: (updated_at DESC, id DESC)
	slices.SortFunc(expectedOrder, func(a, b string) int {
		var ai, bi int
		_, _ = fmt.Sscanf(a, "main/app/sess-%03d", &ai)
		_, _ = fmt.Sscanf(b, "main/app/sess-%03d", &bi)
		at, bt := ai/3, bi/3
		if at != bt {
			if at > bt {
				return -1
			}
			return 1
		}
		if a > b {
			return -1
		}
		if a < b {
			return 1
		}
		return 0
	})

	seen := make(map[string]bool, totalVisible)
	gotOrder := make([]string, 0, totalVisible)
	cursor := ""
	pageCount := 0
	for {
		pageCount++
		if pageCount > 10 {
			t.Fatalf("pagination did not terminate after %d pages", pageCount)
		}
		endpoint := rig.server.URL + "/v1/app/sessions?limit=25"
		if cursor != "" {
			endpoint += "&cursor=" + url.QueryEscape(cursor)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET sessions: %v", err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET sessions status=%d body=%s", resp.StatusCode, string(raw))
		}
		var body sessionsPageResp
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatalf("unmarshal sessions: %v", err)
		}
		for _, item := range body.Sessions {
			if seen[item.ID] {
				t.Fatalf("duplicate session id across pages: %s", item.ID)
			}
			seen[item.ID] = true
			gotOrder = append(gotOrder, item.ID)
		}
		if !body.HasMore {
			if body.NextCursor != "" {
				t.Fatalf("expected empty next_cursor when has_more=false, got %q", body.NextCursor)
			}
			break
		}
		if body.NextCursor == "" {
			t.Fatalf("expected non-empty next_cursor when has_more=true")
		}
		cursor = body.NextCursor
	}

	if pageCount != 3 {
		t.Fatalf("pageCount = %d, want 3 (25+25+15)", pageCount)
	}
	if !slices.Equal(gotOrder, expectedOrder) {
		t.Fatalf("paginated order mismatch: got %d items, want %d items", len(gotOrder), len(expectedOrder))
	}
	for _, internalID := range internalIDs {
		if seen[internalID] {
			t.Fatalf("internal session %s leaked into paginated list", internalID)
		}
	}
}

func TestAppAPI_SessionEventsTailBeforeAndForwardCompatibility(t *testing.T) {
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	ctx := t.Context()
	ts := turnstore.NewTurnStore(rig.db)

	sessionID := "main/app/history-session-1"
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := ts.CreateSession(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: base,
		UpdatedAt: base,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	const totalEvents = 250
	for seq := uint64(1); seq <= totalEvents; seq++ {
		if err := ts.AppendEvent(ctx, &turn.Event{
			ID:            fmt.Sprintf("ev-%03d", seq),
			SessionID:     sessionID,
			Sequence:      seq,
			TurnID:        fmt.Sprintf("turn-%03d", seq),
			InvocationID:  fmt.Sprintf("inv-%03d", seq),
			Author:        principal.OwnerID,
			Kind:          turnstore.EventKindMessage,
			SchemaVersion: 1,
			Payload:       json.RawMessage(fmt.Sprintf(`{"text":"msg %d"}`, seq)),
			CreatedAt:     base.Add(time.Duration(seq) * time.Second),
		}); err != nil {
			t.Fatalf("AppendEvent(%d): %v", seq, err)
		}
	}

	getEvents := func(query string) eventsPageResp {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/sessions/"+sessionID+"/events?"+query, http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET events(%s): %v", query, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET events(%s) status=%d body=%s", query, resp.StatusCode, string(raw))
		}
		var out eventsPageResp
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal events: %v", err)
		}
		return out
	}

	// 1. Tail-first instant latest page
	tailPage := getEvents("tail=1&limit=100")
	if len(tailPage.Events) != 100 {
		t.Fatalf("tail len = %d, want 100", len(tailPage.Events))
	}
	if tailPage.Events[0].Sequence != 151 || tailPage.Events[99].Sequence != 250 {
		t.Fatalf("tail seq range = [%d..%d], want [151..250]", tailPage.Events[0].Sequence, tailPage.Events[99].Sequence)
	}
	if !tailPage.HasMoreBefore || tailPage.OldestSeq != 151 || tailPage.LatestSeq != 250 {
		t.Fatalf("tail meta = (has_more_before=%v oldest=%d latest=%d), want (true, 151, 250)",
			tailPage.HasMoreBefore, tailPage.OldestSeq, tailPage.LatestSeq)
	}
	for i := 1; i < len(tailPage.Events); i++ {
		if tailPage.Events[i].Sequence != tailPage.Events[i-1].Sequence+1 {
			t.Fatalf("tail events not strictly ascending at index %d", i)
		}
	}

	// 2. Walk backward using before_seq all the way to seq 1
	collected := make([]turn.Event, 0, totalEvents)
	collected = append(collected, tailPage.Events...)
	oldest := tailPage.OldestSeq
	hasMore := tailPage.HasMoreBefore
	backwardPages := 0
	for hasMore {
		backwardPages++
		page := getEvents(fmt.Sprintf("before_seq=%d&limit=100", oldest))
		if len(page.Events) == 0 {
			t.Fatalf("before_seq=%d returned empty page while hasMore=true", oldest)
		}
		for i := 1; i < len(page.Events); i++ {
			if page.Events[i].Sequence != page.Events[i-1].Sequence+1 {
				t.Fatalf("backward page not strictly ascending at index %d", i)
			}
		}
		if page.Events[len(page.Events)-1].Sequence >= oldest {
			t.Fatalf("before_seq=%d returned event seq=%d >= bound", oldest, page.Events[len(page.Events)-1].Sequence)
		}
		if page.LatestSeq != totalEvents {
			t.Fatalf("latest_seq = %d, want %d", page.LatestSeq, totalEvents)
		}
		collected = append(page.Events, collected...)
		oldest = page.OldestSeq
		hasMore = page.HasMoreBefore
	}
	if backwardPages != 2 {
		t.Fatalf("backwardPages = %d, want 2 (100 + 50)", backwardPages)
	}
	if len(collected) != totalEvents || collected[0].Sequence != 1 || collected[totalEvents-1].Sequence != totalEvents {
		t.Fatalf("collected len=%d range=[%d..%d], want len=%d [1..%d]",
			len(collected), collected[0].Sequence, collected[len(collected)-1].Sequence, totalEvents, totalEvents)
	}

	// 3. Forward after_seq backward compatibility
	fwd := getEvents("after_seq=240&limit=50")
	if len(fwd.Events) != 10 {
		t.Fatalf("forward len = %d, want 10", len(fwd.Events))
	}
	if fwd.Events[0].Sequence != 241 || fwd.Events[9].Sequence != 250 {
		t.Fatalf("forward range = [%d..%d], want [241..250]", fwd.Events[0].Sequence, fwd.Events[9].Sequence)
	}
	if !fwd.HasMoreBefore || fwd.OldestSeq != 241 || fwd.LatestSeq != 250 {
		t.Fatalf("forward meta = (has_more_before=%v oldest=%d latest=%d), want (true, 241, 250)",
			fwd.HasMoreBefore, fwd.OldestSeq, fwd.LatestSeq)
	}

	// 4. Forked session lineage works with tail=1 and before_seq
	forkRes, err := turnstore.ForkSession(ctx, rig.db, &turnstore.ForkRequest{
		SourceSessionID: sessionID,
		SourceSequence:  5,
		CallerOwnerID:   principal.OwnerID,
		ChildOrigin:     string(turn.OriginApp),
		Now:             base.Add(10 * time.Minute),
	})
	if err != nil {
		t.Fatalf("ForkSession: %v", err)
	}
	childID := forkRes.ChildSessionID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/sessions/"+childID+"/events?tail=1&limit=3", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest child: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET child tail: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET child tail status=%d body=%s", resp.StatusCode, string(raw))
	}
	var childTail eventsPageResp
	if err := json.Unmarshal(raw, &childTail); err != nil {
		t.Fatalf("unmarshal child tail: %v", err)
	}
	if len(childTail.Events) != 3 || !childTail.HasMoreBefore || childTail.OldestSeq != 4 || childTail.LatestSeq != 6 {
		t.Fatalf("childTail = len:%d hasMore:%v oldest:%d latest:%d, want len:3 hasMore:true oldest:4 latest:6",
			len(childTail.Events), childTail.HasMoreBefore, childTail.OldestSeq, childTail.LatestSeq)
	}

	// 5. Forked session before_seq crossing parentCutoff into ancestor events
	reqBefore, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/sessions/"+childID+"/events?before_seq=6&limit=4", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest child before_seq: %v", err)
	}
	reqBefore.Header.Set("Authorization", "Bearer "+cred)
	respBefore, err := http.DefaultClient.Do(reqBefore)
	if err != nil {
		t.Fatalf("GET child before_seq: %v", err)
	}
	rawBefore, _ := io.ReadAll(respBefore.Body)
	_ = respBefore.Body.Close()
	if respBefore.StatusCode != http.StatusOK {
		t.Fatalf("GET child before_seq status=%d body=%s", respBefore.StatusCode, string(rawBefore))
	}
	var childBefore eventsPageResp
	if err := json.Unmarshal(rawBefore, &childBefore); err != nil {
		t.Fatalf("unmarshal child before_seq: %v", err)
	}
	if len(childBefore.Events) != 4 || !childBefore.HasMoreBefore || childBefore.OldestSeq != 2 || childBefore.LatestSeq != 6 {
		t.Fatalf("childBefore = len:%d hasMore:%v oldest:%d latest:%d, want len:4 hasMore:true oldest:2 latest:6",
			len(childBefore.Events), childBefore.HasMoreBefore, childBefore.OldestSeq, childBefore.LatestSeq)
	}

	// 6. Exact-boundary tail=1 (len == limit) reports has_more_before=false
	exact := getEvents("tail=1&limit=250")
	if len(exact.Events) != totalEvents || exact.HasMoreBefore || exact.OldestSeq != 1 || exact.LatestSeq != totalEvents {
		t.Fatalf("exact tail = len:%d hasMore:%v oldest:%d latest:%d, want len:%d hasMore:false oldest:1 latest:%d",
			len(exact.Events), exact.HasMoreBefore, exact.OldestSeq, exact.LatestSeq, totalEvents, totalEvents)
	}

	// 7. Empty session tail=1 returns empty list and zero bounds
	emptySessionID := "main/app/empty-session"
	if err := ts.CreateSession(ctx, &turn.Session{
		ID:        emptySessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: base,
		UpdatedAt: base,
	}); err != nil {
		t.Fatalf("CreateSession(empty): %v", err)
	}
	reqEmpty, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+"/v1/app/sessions/"+emptySessionID+"/events?tail=1&limit=100", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest empty: %v", err)
	}
	reqEmpty.Header.Set("Authorization", "Bearer "+cred)
	respEmpty, err := http.DefaultClient.Do(reqEmpty)
	if err != nil {
		t.Fatalf("GET empty tail: %v", err)
	}
	rawEmpty, _ := io.ReadAll(respEmpty.Body)
	_ = respEmpty.Body.Close()
	if respEmpty.StatusCode != http.StatusOK {
		t.Fatalf("GET empty tail status=%d body=%s", respEmpty.StatusCode, string(rawEmpty))
	}
	var emptyTail eventsPageResp
	if err := json.Unmarshal(rawEmpty, &emptyTail); err != nil {
		t.Fatalf("unmarshal empty tail: %v", err)
	}
	if len(emptyTail.Events) != 0 || emptyTail.HasMoreBefore || emptyTail.OldestSeq != 0 || emptyTail.LatestSeq != 0 {
		t.Fatalf("emptyTail = %+v, want empty with has_more_before=false oldest=0 latest=0", emptyTail)
	}
}

func TestAppAPI_PaginationValidationErrors(t *testing.T) {
	rig := newTestRig(t)
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	ctx := t.Context()
	ts := turnstore.NewTurnStore(rig.db)

	sessionID := "main/app/validation-session"
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := ts.CreateSession(ctx, &turn.Session{
		ID:        sessionID,
		OwnerID:   principal.OwnerID,
		AgentID:   "main",
		Origin:    "app",
		CreatedAt: base,
		UpdatedAt: base,
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	assertBadRequest := func(path, wantCode string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rig.server.URL+path, http.NoBody)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+cred)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s status=%d want 400 body=%s", path, resp.StatusCode, string(raw))
		}
		var errBody apiErrResp
		if err := json.Unmarshal(raw, &errBody); err != nil {
			t.Fatalf("unmarshal error: %v", err)
		}
		if errBody.Error.Code != wantCode {
			t.Fatalf("GET %s code=%q want %q", path, errBody.Error.Code, wantCode)
		}
	}

	badTimestampCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"u":"not-a-timestamp","i":"abc"}`))
	malformedJSONCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"u":`))
	blankIDCursor := base64.RawURLEncoding.EncodeToString([]byte(`{"u":"2026-12-10T12:00:00Z","i":"   "}`))
	assertBadRequest("/v1/app/sessions?cursor=!!!not-base64!!!", "invalid_cursor")
	assertBadRequest("/v1/app/sessions?cursor="+badTimestampCursor, "invalid_cursor")
	assertBadRequest("/v1/app/sessions?cursor="+malformedJSONCursor, "invalid_cursor")
	assertBadRequest("/v1/app/sessions?cursor="+blankIDCursor, "invalid_cursor")

	assertBadRequest("/v1/app/sessions/"+sessionID+"/events?after_seq=10&before_seq=20", "invalid_argument")
	assertBadRequest("/v1/app/sessions/"+sessionID+"/events?after_seq=10&tail=1", "invalid_argument")
	assertBadRequest("/v1/app/sessions/"+sessionID+"/events?before_seq=20&tail=1", "invalid_argument")
	assertBadRequest("/v1/app/sessions/"+sessionID+"/events?before_seq=abc", "invalid_argument")
	assertBadRequest("/v1/app/sessions/"+sessionID+"/events?tail=maybe", "invalid_argument")
}
