package discord

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestDiscordFullViewPostsAtomicMultipartAndFinalizesWithPatch(t *testing.T) {
	var mu sync.Mutex
	var postedContent string
	var postedFileName string
	var postedFileBody string
	var postedApproveID string
	var patchedContent string
	var patchCount int
	postedCh := make(chan string, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.Trim(r.URL.Path, "/")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/messages"):
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
				t.Errorf("Content-Type = %q, want multipart/form-data", r.Header.Get("Content-Type"))
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Errorf("ParseMultipartForm: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var payload struct {
				Content    string `json:"content"`
				Components []struct {
					Components []struct {
						CustomID string `json:"custom_id"`
					} `json:"components"`
				} `json:"components"`
			}
			if err := json.Unmarshal([]byte(r.FormValue("payload_json")), &payload); err != nil {
				t.Errorf("unmarshal payload_json: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			file, header, err := r.FormFile("files[0]")
			if err != nil {
				t.Errorf("FormFile(files[0]): %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := io.ReadAll(file)
			_ = file.Close()
			mu.Lock()
			postedContent = payload.Content
			postedFileName = header.Filename
			postedFileBody = string(raw)
			if len(payload.Components) > 0 && len(payload.Components[0].Components) > 0 {
				postedApproveID = payload.Components[0].Components[0].CustomID
				select {
				case postedCh <- postedApproveID:
				default:
				}
			}
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg-99"}`))
		case r.Method == http.MethodPatch && strings.HasSuffix(path, "/messages/msg-99"):
			body, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			var patch map[string]any
			_ = json.Unmarshal(body, &patch)
			mu.Lock()
			patchCount++
			patchedContent, _ = patch["content"].(string)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && strings.Contains(path, "/interactions/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	adapter := newApprovalAdapter(t, &approvalStub{srv: srv}, nil)
	adapter.rememberTarget("sess-fv", &approvalBinding{
		principal: principal.OwnerID,
		class:     principal.ClassOwner,
		persona:   "main",
		actor:     "owner-1",
		guildID:   "g-1",
		channelID: "c-1",
	})
	if got := adapter.ApprovalFullViewLimit("sess-fv"); got != tools.ApprovalFullViewLimit {
		t.Fatalf("ApprovalFullViewLimit = %d, want %d", got, tools.ApprovalFullViewLimit)
	}
	if got := adapter.ApprovalFullViewLimit("other"); got != 0 {
		t.Fatalf("ApprovalFullViewLimit(other) = %d, want 0", got)
	}

	digest := "0123456789abcdef" + strings.Repeat("a", 48)
	previewDigest := "fedcba9876543210" + strings.Repeat("b", 48)
	fullArgs := "path: notes.txt\ncontent: " + strings.Repeat("```backticks``` ", 200)
	prompt := &ApprovalPrompt{
		ToolName:         "write_file",
		ToolVersion:      tools.Version,
		SessionID:        "sess-fv",
		PrincipalID:      principal.OwnerID,
		Arguments:        "path: notes.txt\ncontent: " + strings.Repeat("```", 300) + "...[see full view]",
		ArgumentsDigest:  digest,
		PreviewDigest:    previewDigest,
		FullArguments:    fullArgs,
		FullViewRequired: true,
		ExpiresAt:        time.Now().Add(time.Minute),
	}

	done := make(chan bool, 1)
	errCh := make(chan error, 1)
	go func() {
		ok, err := adapter.Decide(t.Context(), prompt)
		if err != nil {
			errCh <- err
			return
		}
		done <- ok
	}()

	select {
	case cb := <-postedCh:
		adapter.resolveComponentClick(t.Context(), &interactionPayload{
			ID:        "int-1",
			Type:      interactionMessageComponent,
			Token:     "tok",
			GuildID:   "g-1",
			ChannelID: "c-1",
			Member:    &interactionMember{User: userPayload{ID: "owner-1"}},
			Data:      interactionData{CustomID: cb},
		})
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for multipart approval post")
	}

	select {
	case err := <-errCh:
		t.Fatalf("Decide error: %v", err)
	case accepted := <-done:
		if !accepted {
			t.Fatal("Decide returned false, want true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Decide")
	}

	mu.Lock()
	defer mu.Unlock()
	if postedFileName != "approval-args-0123456789ab.txt" {
		t.Errorf("filename = %q", postedFileName)
	}
	if !strings.Contains(postedFileBody, "arguments_sha256: "+digest) || !strings.Contains(postedFileBody, "preview_sha256: "+previewDigest) || !strings.HasSuffix(postedFileBody, fullArgs) {
		t.Errorf("file body = %q", postedFileBody)
	}
	notice := approval.FullViewNotice(postedFileName, digest)
	if !strings.HasSuffix(postedContent, "\n"+notice) {
		t.Errorf("notice not outside fenceBlock: %q", postedContent)
	}
	if utf8.RuneCountInString(postedContent) > discordMessageLimit {
		t.Errorf("postedContent runes = %d > %d", utf8.RuneCountInString(postedContent), discordMessageLimit)
	}
	if patchCount != 1 || utf8.RuneCountInString(patchedContent) > discordMessageLimit {
		t.Errorf("patchCount = %d, patched runes = %d", patchCount, utf8.RuneCountInString(patchedContent))
	}
	cached, _ := adapter.lookupTarget("sess-fv")
	if cached.shared().ArgumentsDigest != "" {
		t.Fatal("cached target was mutated with ArgumentsDigest")
	}
}

func TestDiscordFullViewFailsClosedOnInvalidDigestOrSmallAttachmentCap(t *testing.T) {
	stub := newApprovalStub(t)
	adapter := newApprovalAdapter(t, stub, nil)
	adapter.rememberTarget("sess-fail", &approvalBinding{
		principal: principal.OwnerID,
		class:     principal.ClassOwner,
		persona:   "main",
		actor:     "owner-1",
		guildID:   "g-1",
		channelID: "c-1",
	})

	_, err := adapter.Decide(t.Context(), &ApprovalPrompt{
		ToolName:         "write_file",
		ToolVersion:      tools.Version,
		SessionID:        "sess-fail",
		PrincipalID:      principal.OwnerID,
		Arguments:        "path: a",
		ArgumentsDigest:  "not-64-hex",
		FullArguments:    "path: a\ncontent: b",
		FullViewRequired: true,
		ExpiresAt:        time.Now().Add(time.Minute),
	})
	if err == nil || len(stub.posts) != 0 || adapter.approvals.Len() != 0 {
		t.Fatalf("bad digest: err=%v posts=%d pending=%d", err, len(stub.posts), adapter.approvals.Len())
	}

	adapter.cfg.MaxAttachmentBytes = 1024
	if got := adapter.ApprovalFullViewLimit("sess-fail"); got != 0 {
		t.Fatalf("small MaxAttachmentBytes limit = %d, want 0", got)
	}
	_, err = adapter.Decide(t.Context(), &ApprovalPrompt{
		ToolName:         "write_file",
		ToolVersion:      tools.Version,
		SessionID:        "sess-fail",
		PrincipalID:      principal.OwnerID,
		Arguments:        "path: a",
		ArgumentsDigest:  strings.Repeat("a", 64),
		FullArguments:    "path: a\ncontent: " + strings.Repeat("x", 2000),
		FullViewRequired: true,
		ExpiresAt:        time.Now().Add(time.Minute),
	})
	if err == nil || len(stub.posts) != 0 || adapter.approvals.Len() != 0 {
		t.Fatalf("small cap: err=%v posts=%d pending=%d", err, len(stub.posts), adapter.approvals.Len())
	}
}
