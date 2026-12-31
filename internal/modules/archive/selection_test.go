package archive_test

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/modules/archive"
)

func bundleText(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	var source io.Reader = file
	if zipped, err := gzip.NewReader(file); err == nil {
		source = zipped
	} else if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	reader := tar.NewReader(source)
	for {
		_, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return all.String()
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(&all, reader); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExportSelectionHandsOverOnlyTheChosenRecords(t *testing.T) {
	t.Parallel()
	store := openArchiveDB(t)
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	token := "ghp_" + strings.Repeat("a1", 18)
	svc, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(), Store: store, Keys: keys,
		Sessions: &stubSessionPort{
			sessions: []archive.SessionRecord{
				{ID: "house-chat", OwnerID: "owner", Title: "House papers " + token},
				{ID: "private-chat", OwnerID: "owner", Title: "Health worries"},
			},
			events: []archive.EventRecord{
				{ID: "e1", SessionID: "house-chat", PayloadJSON: `{"text":"deed is in the drawer"}`},
				{ID: "e2", SessionID: "private-chat", PayloadJSON: `{"text":"diagnosis"}`},
			},
		},
		Memory: &stubMemoryPort{docs: []archive.MemoryDocumentRecord{
			{ID: "m1", OwnerID: "owner", SessionID: "house-chat", Kind: "event_text", Content: "noted from the house chat"},
			{ID: "m2", OwnerID: "owner", SessionID: "private-chat", Kind: "event_text", Content: "noted from the private chat"},
			{ID: "m3", OwnerID: "owner", Kind: "summary", Content: "noted on its own"},
		}},
		Profile: &stubProfilePort{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Forget(t.Context(), "owner", &archive.ForgetRequest{
		TargetKind: archive.TargetKindProfileFact, TargetID: "forgotten-fact", Reason: "embarrassing",
	}); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "handover.tar")
	if _, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{
		OutputPath: out,
		Selection: &archive.Selection{
			Sessions: map[string]bool{"house-chat": true},
			Memory:   true,
			Extra:    map[string][]json.RawMessage{"projects.jsonl": {json.RawMessage(`{"name":"House","key":"` + token + `"}`)}},
		},
	}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	if _, err := svc.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: out}); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	body := bundleText(t, out)
	for _, want := range []string{"House papers [REDACTED]", "deed is in the drawer", `"name":"House"`, "noted from the house chat", "noted on its own"} {
		if !strings.Contains(body, want) {
			t.Fatalf("export is missing %q", want)
		}
	}
	for _, leak := range []string{token, "Health worries", "diagnosis", "forgotten-fact", "embarrassing", "noted from the private chat"} {
		if strings.Contains(body, leak) {
			t.Fatalf("export holds %q", leak)
		}
	}
}

func TestExportSelectionKeepsOnlyFactsTaughtByChosenChats(t *testing.T) {
	t.Parallel()
	store := openArchiveDB(t)
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	house, private := "house-event", "private-doc"
	ahead, gone := "2999-01-01T00:00:00Z", "2000-01-01T00:00:00Z"
	svc, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(), Store: store, Keys: keys,
		Sessions: &stubSessionPort{
			sessions: []archive.SessionRecord{{ID: "house-chat", OwnerID: "owner"}, {ID: "private-chat", OwnerID: "owner"}},
			events:   []archive.EventRecord{{ID: house, SessionID: "house-chat", PayloadJSON: `{}`}},
		},
		Memory: &stubMemoryPort{docs: []archive.MemoryDocumentRecord{{ID: private, OwnerID: "owner", SessionID: "private-chat"}}},
		Profile: &stubProfilePort{
			facts: []archive.ProfileFactRecord{
				{ID: "f1", OwnerID: "owner", Status: "active", Origin: "derived", FactValue: "taught by the house chat"},
				{ID: "f2", OwnerID: "owner", Status: "active", Origin: "derived", FactValue: "taught by the private chat"},
				{ID: "f3", OwnerID: "owner", Status: "active", Origin: "owner", FactValue: "written down by hand"},
				{ID: "f4", OwnerID: "owner", Status: "active", Origin: "derived", FactValue: "left over from a deleted chat"},
				{ID: "f5", OwnerID: "owner", Status: "deleted", Origin: "owner", OwnerVerified: true, FactValue: "removed by the owner"},
				{ID: "f6", OwnerID: "owner", Status: "active", Origin: "owner", FactValue: "true until the move", ValidUntil: &ahead},
				{ID: "f7", OwnerID: "owner", Status: "active", Origin: "owner", FactValue: "only planned so far", ValidFrom: &ahead},
				{ID: "f8", OwnerID: "owner", Status: "active", Origin: "owner", FactValue: "ended some time ago", ValidUntil: &gone},
				{ID: "f9", OwnerID: "owner", Status: "active", Origin: "owner", FactKey: "home_city", FactValue: "where they used to live"},
				{ID: "f10", OwnerID: "owner", Status: "active", Origin: "owner", FactKey: "home city", FactValue: "where they live by now", ValidFrom: &gone},
			},
			evidence: []archive.ProfileEvidenceRecord{
				{ID: "v1", FactID: "f1", SourceEventID: &house},
				{ID: "v2", FactID: "f2", SourceDocID: &private},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "handover.tar")
	if _, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{
		OutputPath: out,
		Selection:  &archive.Selection{Sessions: map[string]bool{"house-chat": true}, Memory: true},
	}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	body := bundleText(t, out)
	for _, want := range []string{"taught by the house chat", "written down by hand", "true until the move", "where they live by now"} {
		if !strings.Contains(body, want) {
			t.Fatalf("export is missing %q", want)
		}
	}
	for _, leak := range []string{"taught by the private chat", "left over from a deleted chat", "removed by the owner", "only planned so far", "ended some time ago", "where they used to live", private} {
		if strings.Contains(body, leak) {
			t.Fatalf("export holds %q", leak)
		}
	}
}
