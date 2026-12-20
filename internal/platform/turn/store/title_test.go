package turnstore

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
)

func TestSanitizeAndFallbackSessionTitle(t *testing.T) {
	if got := SanitizeSessionTitle("  \"# Fix Android Crash!\"\nsecond line  "); got != "Fix Android Crash" {
		t.Errorf("SanitizeSessionTitle = %q, want %q", got, "Fix Android Crash")
	}
	if got := SanitizeSessionTitle("   "); got != "" {
		t.Errorf("SanitizeSessionTitle blank = %q, want empty", got)
	}
	long := "Tolong bantu debug kenapa aplikasi android aura langsung crash saat membuka percakapan pertama kali"
	got := FallbackSessionTitle(long)
	if len([]rune(got)) > fallbackSessionTitleRunes || got == "" {
		t.Errorf("FallbackSessionTitle = %q (runes=%d)", got, len([]rune(got)))
	}
}

func TestSetSessionTitleAutoAndManualLockSemantics(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	store := NewTurnStore(db)
	sessions := NewSessionService(db)
	seedPersonaSession(t, db, "main/app/titletest1234567890123456", "local-owner", "main")

	updated, saved, err := store.SetSessionTitle(ctx, "main/app/titletest1234567890123456", "Android Crash Debugging", false)
	if err != nil || !updated || saved != "Android Crash Debugging" {
		t.Fatalf("auto SetSessionTitle = (%v, %q, %v), want (true, Android Crash Debugging, nil)", updated, saved, err)
	}

	updated, _, err = store.SetSessionTitle(ctx, "main/app/titletest1234567890123456", "Should Not Overwrite", false)
	if err != nil || updated {
		t.Fatalf("second auto SetSessionTitle = (%v, %v), want (false, nil)", updated, err)
	}

	updated, saved, err = store.SetSessionTitle(ctx, "main/app/titletest1234567890123456", "Custom Owner Title", true)
	if err != nil || !updated || saved != "Custom Owner Title" {
		t.Fatalf("manual SetSessionTitle = (%v, %q, %v), want (true, Custom Owner Title, nil)", updated, saved, err)
	}

	got, err := sessions.Get(ctx, "main/app/titletest1234567890123456")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Title != "Custom Owner Title" || !got.TitleLocked {
		t.Errorf("session = (%q, locked=%v), want (Custom Owner Title, locked=true)", got.Title, got.TitleLocked)
	}

	page, err := store.ListOwnerSessions(ctx, &ListSessionsFilter{OwnerID: "local-owner", Limit: 10})
	if err != nil {
		t.Fatalf("ListOwnerSessions: %v", err)
	}
	if len(page.Sessions) != 1 || page.Sessions[0].Title != "Custom Owner Title" || !page.Sessions[0].TitleLocked {
		t.Errorf("ListOwnerSessions = %+v", page.Sessions)
	}

	if _, _, err := store.SetSessionTitle(ctx, "wf-123", "Nope", true); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("reserved session err = %v, want invalid_argument", err)
	}
	if _, _, err := store.SetSessionTitle(ctx, "main/app/titletest1234567890123456", "   ", true); !fault.HasCode(err, ErrorCodeInvalidArgument) {
		t.Errorf("empty title err = %v, want invalid_argument", err)
	}
}
