package telegram

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/channels/kit/approval"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/tools"
)

func TestTelegramFullViewSendsDocumentAndFinalizesWithEditMessageCaption(t *testing.T) {
	var mu sync.Mutex
	var docCaption string
	var docEntities []messageEntity
	var docFileName string
	var docFileBody string
	var approveData string
	var captionEditBody map[string]any
	var editTextCalls int
	postedCh := make(chan string, 1)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendDocument"):
			if err := r.ParseMultipartForm(4 << 20); err != nil {
				t.Errorf("ParseMultipartForm: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var entities []messageEntity
			if raw := r.FormValue("caption_entities"); raw != "" {
				if err := json.Unmarshal([]byte(raw), &entities); err != nil {
					t.Errorf("unmarshal caption_entities: %v", err)
				}
			}
			var markup inlineKeyboard
			if raw := r.FormValue("reply_markup"); raw != "" {
				if err := json.Unmarshal([]byte(raw), &markup); err != nil {
					t.Errorf("unmarshal reply_markup: %v", err)
				}
			}
			file, header, err := r.FormFile("document")
			if err != nil {
				t.Errorf("FormFile(document): %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			raw, _ := io.ReadAll(file)
			_ = file.Close()
			mu.Lock()
			docCaption = r.FormValue("caption")
			docEntities = entities
			docFileName = header.Filename
			docFileBody = string(raw)
			if len(markup.Rows) > 0 && len(markup.Rows[0]) > 0 {
				approveData = markup.Rows[0][0].CallbackData
				select {
				case postedCh <- approveData:
				default:
				}
			}
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":77}}`))
		case strings.HasSuffix(r.URL.Path, "/editMessageCaption"):
			raw, _ := io.ReadAll(r.Body)
			_ = r.Body.Close()
			var body map[string]any
			_ = json.Unmarshal(raw, &body)
			mu.Lock()
			captionEditBody = body
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":77}}`))
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			mu.Lock()
			editTextCalls++
			mu.Unlock()
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":77}}`))
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	rig := newApprovalRig(t, accessOpts{})
	adapter := rig.adapter
	adapter.bot.http = &http.Client{Transport: inProcessTransport{handler: handler}}
	dest := destination{chatID: 9001}
	adapter.rememberTarget("sess-tg-fv", &approvalTarget{
		binding: approval.Binding{
			Principal: principal.OwnerID,
			Class:     principal.ClassOwner,
			Persona:   "main",
			Actor:     "9001",
			Scope:     scopeOf(dest),
		},
		dest: dest,
	})
	if got := adapter.ApprovalFullViewLimit("sess-tg-fv"); got != tools.ApprovalFullViewLimit {
		t.Fatalf("ApprovalFullViewLimit = %d, want %d", got, tools.ApprovalFullViewLimit)
	}

	digest := "0123456789abcdef" + strings.Repeat("a", 48)
	previewDigest := "fedcba9876543210" + strings.Repeat("b", 48)
	fullArgs := "path: notes.txt\ncontent: " + strings.Repeat("🚀text ", 400)
	prompt := &approval.Prompt{
		ToolName:         "write_file",
		ToolVersion:      tools.Version,
		SessionID:        "sess-tg-fv",
		PrincipalID:      principal.OwnerID,
		Arguments:        "path: notes.txt\ncontent: " + strings.Repeat("🚀", 600) + "...[see full view]",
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
		adapter.handleCallback(t.Context(), &callbackQuery{
			ID:      "cb-1",
			From:    &user{ID: 9001},
			Message: &message{MessageID: 77, Chat: chat{ID: 9001, Type: chatTypePrivate}},
			Data:    cb,
		})
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for sendDocument")
	}

	select {
	case err := <-errCh:
		t.Fatalf("Decide error: %v", err)
	case accepted := <-done:
		if !accepted {
			t.Fatal("Decide = false, want true")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Decide")
	}

	mu.Lock()
	defer mu.Unlock()
	if docFileName != "approval-args-0123456789ab.txt" {
		t.Errorf("docFileName = %q", docFileName)
	}
	if !strings.Contains(docFileBody, "arguments_sha256: "+digest) || !strings.Contains(docFileBody, "preview_sha256: "+previewDigest) || !strings.HasSuffix(docFileBody, fullArgs) {
		t.Errorf("docFileBody = %q", docFileBody)
	}
	notice := approval.FullViewNotice(docFileName, digest)
	if !strings.HasSuffix(docCaption, "\n"+notice) {
		t.Errorf("notice not at end of caption: %q", docCaption)
	}
	if utf16Len(docCaption) > captionLimit {
		t.Errorf("caption UTF-16 len = %d > %d", utf16Len(docCaption), captionLimit)
	}
	if len(docEntities) != 1 || docEntities[0].Type != entityExpandableBlockquote {
		t.Fatalf("docEntities = %+v", docEntities)
	}
	if docEntities[0].Offset+docEntities[0].Length > utf16Len(docCaption)-utf16Len("\n"+notice) {
		t.Errorf("expandable_blockquote overlapped notice: %+v captionLen=%d", docEntities[0], utf16Len(docCaption))
	}
	if editTextCalls != 0 {
		t.Errorf("editMessageText called %d times on document card, want 0", editTextCalls)
	}
	if captionEditBody == nil {
		t.Fatal("editMessageCaption was not called")
	}
	for _, forbidden := range []string{"text", "entities", "link_preview_options"} {
		if _, present := captionEditBody[forbidden]; present {
			t.Errorf("editMessageCaption payload contained forbidden field %q", forbidden)
		}
	}
	editedCaption, _ := captionEditBody["caption"].(string)
	if utf16Len(editedCaption) > captionLimit {
		t.Errorf("edited caption UTF-16 len = %d > %d", utf16Len(editedCaption), captionLimit)
	}
	cached, _ := adapter.lookupTarget("sess-tg-fv")
	if cached.binding.ArgumentsDigest != "" {
		t.Fatal("cached target binding was mutated with ArgumentsDigest")
	}
}
