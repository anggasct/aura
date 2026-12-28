package imagegen_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/anggasct/aura/internal/platform/imagegen"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/storage"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func erasurePort(t *testing.T) *stubPort {
	t.Helper()
	calls := 0
	next := func() (*imagegen.ProviderResponse, error) {
		calls++
		return &imagegen.ProviderResponse{
			Provider: "openai",
			Protocol: imagegen.ProtocolOpenAIImages,
			ModelID:  "cloud-img",
			Images:   []imagegen.RawGeneratedImage{{Index: 0, Data: makeLargePNG(t, 64+calls, 48), DeclaredMIME: "image/png"}},
		}, nil
	}
	return &stubPort{
		proto:        imagegen.ProtocolOpenAIImages,
		supportsEdit: true,
		genFn: func(_ context.Context, _ *imagegen.GenerateRequest, _ [][]byte) (*imagegen.ProviderResponse, error) {
			return next()
		},
		editFn: func(_ context.Context, _ *imagegen.EditRequest, _ []byte, _ []byte, _ [][]byte) (*imagegen.ProviderResponse, error) {
			return next()
		},
	}
}

func generateOne(t *testing.T, svc *imagegen.DefaultService, prompt string) imagegen.ProvenanceRecord {
	t.Helper()
	results, err := svc.Generate(t.Context(), &imagegen.GenerateRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         prompt,
		Count:          1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return results[0].Record
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func putPlainArtifact(t *testing.T, db *sql.DB, root, id string) string {
	t.Helper()
	ref, err := storage.NewArtifactStore(db, root, 100<<20).Put(t.Context(), strings.NewReader("private notes "+id), &storage.ArtifactMetadata{
		ID:        id,
		SessionID: "sess-1",
		MediaType: "text/plain",
		Filename:  id + ".txt",
	})
	if err != nil {
		t.Fatal(err)
	}
	return ref.ID
}

func TestChatDeleteErasesAttachmentsAndKeepsGalleryPictures(t *testing.T) {
	t.Parallel()
	svc, db, _, _, root := setupSavedViewsImageService(t, erasurePort(t))
	rec := generateOne(t, svc, "a lighthouse")
	attachment := putPlainArtifact(t, db, root, "art-plain")

	if _, err := turnstore.NewTurnStore(db).DeleteOwnerSession(t.Context(), &turnstore.DeleteSessionRequest{OwnerID: "owner-1", SessionID: "sess-1"}); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM artifact_ref WHERE id = ?`, attachment); n != 0 {
		t.Fatalf("attachment of a deleted chat still referenced: %d", n)
	}
	data, got, err := svc.OpenFile(t.Context(), "owner-1", rec.ID)
	if err != nil || len(data) == 0 {
		t.Fatalf("gallery picture unreadable after chat delete: %v", err)
	}
	if got.SessionID != "" {
		t.Fatalf("session id = %q, want empty", got.SessionID)
	}
}

func TestBareSessionDeleteErasesAttachments(t *testing.T) {
	t.Parallel()
	_, db, _, _, root := setupSavedViewsImageService(t, erasurePort(t))
	attachment := putPlainArtifact(t, db, root, "art-retention")
	if _, err := db.ExecContext(t.Context(), `DELETE FROM session WHERE id = 'sess-1'`); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM artifact_ref WHERE id = ?`, attachment); n != 0 {
		t.Fatalf("attachment survived a session delete: %d", n)
	}
}

func TestForgetChatRemovesPicturesAndThumbnails(t *testing.T) {
	t.Parallel()
	svc, db, _, _, root := setupSavedViewsImageService(t, erasurePort(t))
	rec := generateOne(t, svc, "a secret garden")
	digest := strings.TrimPrefix(rec.OutputSHA256, "sha256:")
	thumb := filepath.Join(root, filepath.FromSlash(storage.ThumbnailRelPath(digest)))
	if _, err := os.Stat(thumb); err != nil {
		t.Fatalf("thumbnail missing before forget: %v", err)
	}

	store := storage.NewArtifactArchiveStore(db, root)
	unlinked, err := store.DeleteSessionArtifacts(t.Context(), "owner-1", "sess-1")
	if err != nil {
		t.Fatal(err)
	}
	store.UnlinkBlobs(unlinked)

	if n := countRows(t, db, `SELECT COUNT(*) FROM generated_image`); n != 0 {
		t.Fatalf("forgotten picture still listed: %d", n)
	}
	if _, err := os.Stat(thumb); !os.IsNotExist(err) {
		t.Fatalf("thumbnail survived forget: %v", err)
	}
}

func TestDeletedSourcePictureIsPurgedWithItsLastEdit(t *testing.T) {
	t.Parallel()
	svc, db, _, _, _ := setupSavedViewsImageService(t, erasurePort(t))
	parent := generateOne(t, svc, "a blue door")
	edits, err := svc.Edit(t.Context(), &imagegen.EditRequest{
		OwnerID:        "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		SessionID:      "sess-1",
		Prompt:         "make the door red",
		SourceImage:    imagegen.ImageInput{ArtifactID: parent.ArtifactID, MIME: parent.MIME},
	})
	if err != nil {
		t.Fatal(err)
	}
	child := edits[0].Record

	if _, err := svc.DeleteImage(t.Context(), "owner-1", parent.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM artifact_ref WHERE id = ?`, parent.ArtifactID); n != 1 {
		t.Fatalf("source of a live edit was purged: %d", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM generated_image WHERE id = ? AND prompt_text = ''`, parent.ID); n != 1 {
		t.Fatal("deleted picture kept its prompt")
	}
	if _, err := svc.DeleteImage(t.Context(), "owner-1", child.ID); err != nil {
		t.Fatal(err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM artifact_ref WHERE id IN (?, ?)`, parent.ArtifactID, child.ArtifactID); n != 0 {
		t.Fatalf("source picture left behind: %d", n)
	}
}
