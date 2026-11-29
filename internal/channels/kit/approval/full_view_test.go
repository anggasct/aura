package approval

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/tools"
)

func TestRegistryMACBindsArgumentsAndPreviewDigests(t *testing.T) {
	reg, err := NewRegistry()
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	digestA := strings.Repeat("a", 64)
	digestB := strings.Repeat("b", 64)
	previewA := strings.Repeat("c", 64)
	previewB := strings.Repeat("d", 64)

	binding := &Binding{
		Actor:           "owner-1",
		Scope:           [2]string{"chat-1", "msg-1"},
		ArgumentsDigest: digestA,
		PreviewDigest:   previewA,
	}
	expires := time.Now().Add(time.Minute)
	tokenID, pending, err := reg.Issue(binding, expires)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	cb := reg.Callback(tokenID, ActionApprove, binding, expires)
	if len(cb) != 40 {
		t.Fatalf("callback len = %d, want 40 (%q)", len(cb), cb)
	}

	tamperedArgs := *binding
	tamperedArgs.ArgumentsDigest = digestB
	if got := reg.Callback(tokenID, ActionApprove, &tamperedArgs, expires); got == cb {
		t.Fatal("MAC did not change when ArgumentsDigest changed")
	}

	tamperedPreview := *binding
	tamperedPreview.PreviewDigest = previewB
	if got := reg.Callback(tokenID, ActionApprove, &tamperedPreview, expires); got == cb {
		t.Fatal("MAC did not change when PreviewDigest changed")
	}

	if reg.Resolve(reg.Callback(tokenID, ActionApprove, &tamperedArgs, expires), &Presser{Actor: "owner-1", Scope: [2]string{"chat-1", "msg-1"}}) {
		t.Fatal("Resolve accepted callback signed for a different ArgumentsDigest")
	}
	if !reg.Resolve(cb, &Presser{Actor: "owner-1", Scope: [2]string{"chat-1", "msg-1"}}) {
		t.Fatal("Resolve rejected valid callback")
	}
	reg.Drop(tokenID, pending)
}

func TestFullArgumentsAttachmentAndDigestValidation(t *testing.T) {
	validDigest := "0123456789abcdef" + strings.Repeat("a", 48)
	validPreview := "fedcba9876543210" + strings.Repeat("b", 48)

	for _, bad := range []string{"", "short", strings.Repeat("A", 64), strings.Repeat("g", 64), "../" + strings.Repeat("a", 61), "a\r\n" + strings.Repeat("a", 61)} {
		if IsValidDigest(bad) {
			t.Errorf("IsValidDigest(%q) = true, want false", bad)
		}
		if _, _, ok := FullArgumentsAttachment("write_file", "v1", bad, "", "path: a.txt"); ok {
			t.Errorf("FullArgumentsAttachment accepted bad digest %q", bad)
		}
	}
	if _, _, ok := FullArgumentsAttachment("write_file", "v1", validDigest, "not-a-digest", "path: a.txt"); ok {
		t.Fatal("FullArgumentsAttachment accepted invalid preview digest")
	}
	if _, _, ok := FullArgumentsAttachment("write_file", "v1", validDigest, "", ""); ok {
		t.Fatal("FullArgumentsAttachment accepted empty full arguments")
	}

	name, body, ok := FullArgumentsAttachment("write_file", "v1", validDigest, validPreview, "path: notes.txt\ncontent: hello")
	if !ok {
		t.Fatal("FullArgumentsAttachment returned ok=false for valid inputs")
	}
	if name != "approval-args-0123456789ab.txt" {
		t.Fatalf("filename = %q", name)
	}
	wantBody := "tool: write_file@v1\narguments_sha256: " + validDigest + "\npreview_sha256: " + validPreview + "\n---\npath: notes.txt\ncontent: hello"
	if string(body) != wantBody {
		t.Fatalf("body = %q, want %q", string(body), wantBody)
	}
	if notice := FullViewNotice(name, validDigest); notice != "Full arguments attached: approval-args-0123456789ab.txt (sha256:0123456789ab)" {
		t.Fatalf("notice = %q", notice)
	}
}

func TestFullViewCapAndRouting(t *testing.T) {
	if got := FullViewCap(int64(tools.ApprovalDisplayLimit + AttachmentHeaderReserve)); got != 0 {
		t.Fatalf("FullViewCap at threshold = %d, want 0", got)
	}
	if got := FullViewCap(int64(tools.ApprovalDisplayLimit + AttachmentHeaderReserve + 100)); got != tools.ApprovalDisplayLimit+100 {
		t.Fatalf("FullViewCap just above threshold = %d, want %d", got, tools.ApprovalDisplayLimit+100)
	}
	if got := FullViewCap(20 << 20); got != tools.ApprovalFullViewLimit {
		t.Fatalf("FullViewCap(20MiB) = %d, want %d", got, tools.ApprovalFullViewLimit)
	}

	plain := &stubPlainChannel{held: map[string]bool{"s1": true}}
	fv := &stubFullViewChannel{held: map[string]bool{"s1": true, "s2": true}, limit: 65536}
	limitFn := FullViewLimit([]Channel{plain, fv})
	if got := limitFn("s1"); got != 0 {
		t.Fatalf("first-match plain channel returned %d, want 0 (must not fall through)", got)
	}
	if got := limitFn("s2"); got != 65536 {
		t.Fatalf("second channel for s2 returned %d, want 65536", got)
	}
	if got := limitFn("unknown"); got != 0 {
		t.Fatalf("unknown session returned %d, want 0", got)
	}

	if got := NewOwnerRouter(nil, nil).OwnerFullViewLimit(); got != 0 {
		t.Fatalf("empty OwnerRouter limit = %d, want 0", got)
	}
	a1 := &stubOwnerApprover{limit: 65536}
	a2 := &stubOwnerApprover{limit: 32768}
	router := NewOwnerRouter([]PersonaOwnerApprover{a1, a2}, nil)
	if got := router.OwnerFullViewLimit(); got != 32768 {
		t.Fatalf("OwnerRouter min limit = %d, want 32768", got)
	}
	wf := NewWorkflowApprover(router, time.Now)
	if got := wf.OwnerFullViewLimit(); got != 32768 {
		t.Fatalf("WorkflowApprover limit = %d, want 32768", got)
	}
	route, err := NewOwnerRoute(wf)
	if err != nil {
		t.Fatalf("NewOwnerRoute: %v", err)
	}
	release := route.Hold("wf-1", &Requester{Principal: "owner", Persona: "main"})
	defer release()
	if got := route.ApprovalFullViewLimit("wf-1"); got != 32768 {
		t.Fatalf("OwnerRoute limit = %d, want 32768", got)
	}
}

type stubPlainChannel struct {
	held map[string]bool
}

func (s *stubPlainChannel) HoldsApprovalTarget(sessionID string) bool { return s.held[sessionID] }
func (s *stubPlainChannel) Decide(context.Context, *Prompt) (bool, error) {
	return false, nil
}

type stubFullViewChannel struct {
	held  map[string]bool
	limit int
}

func (s *stubFullViewChannel) HoldsApprovalTarget(sessionID string) bool { return s.held[sessionID] }
func (s *stubFullViewChannel) Decide(context.Context, *Prompt) (bool, error) {
	return false, nil
}
func (s *stubFullViewChannel) ApprovalFullViewLimit(string) int { return s.limit }

type stubOwnerApprover struct {
	limit int
}

func (s *stubOwnerApprover) ServesPersona(string) bool { return true }
func (s *stubOwnerApprover) DecideForOwner(context.Context, *Prompt, *Requester) (bool, error) {
	return false, nil
}
func (s *stubOwnerApprover) OwnerFullViewLimit() int { return s.limit }
