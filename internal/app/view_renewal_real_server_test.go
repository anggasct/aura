package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/canvas"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

type viewRenewalStub struct {
	mu      sync.Mutex
	viewID  string
	total   string
	offered [][]string
	results []string
}

func (s *viewRenewalStub) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(w, "read failed", http.StatusBadRequest)
		return
	}
	var req struct {
		Stream bool `json:"stream"`
		Tools  []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Function.Name)
	}
	answered := false
	s.mu.Lock()
	for _, message := range req.Messages {
		if message["role"] == "tool" {
			answered = true
			s.results = append(s.results, fmt.Sprint(message["content"]))
		}
	}
	viewID, total := s.viewID, s.total
	if len(names) > 0 {
		s.offered = append(s.offered, names)
	}
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	if !answered && slices.Contains(names, viewCommitTool) {
		args := fmt.Sprintf(`{"view_id":%q,"blueprint":{"schema_version":"a2ui.v1","root":{"type":"text","id":"total","text":%q}}}`, viewID, total)
		writeSSEToolCall(w, "call_commit", viewCommitTool, args)
		return
	}
	writeSSETextReply(w, "Done.")
}

func TestSavedViewRenewalCommitsThroughTheRealServer(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Build(SurfaceServer) requires Linux")
	}
	restoreDefaultLogger(t)
	ctx := t.Context()

	stub := &viewRenewalStub{}
	llm := httptest.NewServer(http.HandlerFunc(stub.serve))
	t.Cleanup(func() {
		llm.CloseClientConnections()
		llm.Close()
	})

	home := t.TempDir()
	dataDir := filepath.Join(home, "data")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("AURA_CONFIG", "")
	t.Setenv("AURA_STORAGE_PATH", dataDir)
	t.Setenv("AURA_BOOTSTRAP_LISTEN", reserveLoopbackAddr(t))
	t.Setenv("AURA_HEALTH_LISTEN", reserveLoopbackAddr(t))
	t.Setenv("AURA_TEST_VIEW_KEY", "placeholder-key")
	seedStorageIfAbsent(t, dataDir)

	loaded, err := appconfig.Load("")
	if err != nil {
		t.Fatal(err)
	}
	keyRef, err := secret.ParseRef("env://AURA_TEST_VIEW_KEY")
	if err != nil {
		t.Fatal(err)
	}
	loaded.Config.Skills = nil
	loaded.Config.Models.Definitions["primary"] = model.Definition{
		Protocol:  model.ProtocolOpenAIChatCompat,
		Model:     "stub-model",
		BaseURL:   llm.URL,
		APIKeyRef: keyRef,
		Capabilities: model.Capabilities{
			Streaming: true, Tools: true, ContextTokens: 128000, Tokenizer: "o200k_base", EgressZone: model.EgressZoneLocal,
		},
	}
	built, _, _ := startLifecycleServer(t, &loaded)
	views := built.views

	kept, err := views.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:   principal.OwnerID,
		Title:     "Spending",
		Blueprint: json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","id":"total","text":"100"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	stub.mu.Lock()
	stub.viewID, stub.total = kept.View.ID, "250"
	stub.mu.Unlock()

	if _, err := views.TriggerManualRenewal(ctx, principal.OwnerID, kept.View.ID); err != nil {
		t.Fatal(err)
	}
	var detail canvas.SavedViewDetail
	for deadline := time.Now().Add(30 * time.Second); ; {
		detail, err = views.GetView(ctx, principal.OwnerID, kept.View.ID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.View.State != canvas.SavedViewStateUpdating || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	stub.mu.Lock()
	first, results := slices.Clone(stub.offered), slices.Clone(stub.results)
	stub.total = "300"
	stub.mu.Unlock()
	if len(first) == 0 {
		t.Fatalf("the model was never offered a tool: state=%q error=%q", detail.View.State, detail.View.LastErrorCode)
	}
	if got := first[0]; !slices.Equal(got, []string{viewCommitTool}) {
		t.Fatalf("tools offered to a view without pinned tools = %v, want only %s", got, viewCommitTool)
	}
	if detail.View.State != canvas.SavedViewStateActive || detail.View.CurrentVersion != 2 || !strings.Contains(string(detail.Blueprint), "250") {
		t.Fatalf("after renewal: state=%q version=%d error=%q blueprint=%s tool results=%v",
			detail.View.State, detail.View.CurrentVersion, detail.View.LastErrorCode, detail.Blueprint, results)
	}

	// The owner taps "Change it": the chat it opens may write one new version.
	if _, err := views.ChangeView(ctx, principal.OwnerID, kept.View.ID, &canvas.ChangeViewInput{Instruction: "show 300"}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; {
		detail, err = views.GetView(ctx, principal.OwnerID, kept.View.ID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.View.CurrentVersion >= 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if detail.View.CurrentVersion != 3 || !strings.Contains(string(detail.Blueprint), "300") {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		t.Fatalf("after change: version=%d blueprint=%s tool results=%v", detail.View.CurrentVersion, detail.Blueprint, stub.results)
	}

	// A view made from outside text renews after the owner confirmed it, although nobody can be asked.
	outside, err := views.KeepView(ctx, &canvas.KeepSavedViewInput{
		OwnerID:     principal.OwnerID,
		Title:       "Prices",
		Blueprint:   json.RawMessage(`{"schema_version":"a2ui.v1","root":{"type":"text","id":"total","text":"1"}}`),
		Tainted:     true,
		TaintSource: "web page",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := views.ConfirmView(ctx, principal.OwnerID, outside.View.ID); err != nil {
		t.Fatal(err)
	}
	stub.mu.Lock()
	stub.viewID, stub.total = outside.View.ID, "2"
	stub.mu.Unlock()
	if _, err := views.TriggerManualRenewal(ctx, principal.OwnerID, outside.View.ID); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(30 * time.Second); ; {
		detail, err = views.GetView(ctx, principal.OwnerID, outside.View.ID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.View.State != canvas.SavedViewStateUpdating || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if detail.View.CurrentVersion != 2 {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		t.Fatalf("tainted view after renewal: state=%q version=%d error=%q tool results=%v",
			detail.View.State, detail.View.CurrentVersion, detail.View.LastErrorCode, stub.results)
	}
}
