package configcontrol

import (
	"path/filepath"
	"testing"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func TestAppConfigChallengeHealthActionKindsAndDigests(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	migrations, err := sqlite.History(appdevice.Schema(), Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(ctx, filepath.Join(t.TempDir(), "cc.db"), sqlite.Options{MaxOpenConnections: 1}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	defer func() { _ = db.Close() }()

	store, err := NewStore(db, StoreOptions{})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	cases := []struct {
		kind   string
		rev    int64
		digest string
	}{
		{ActionBackupGoBack, 3, BuildBackupGoBackPayloadSHA256("in_place", "backup-1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")},
		{ActionBackupPlace, 5, BuildBackupPlacePayloadSHA256("set", "folder", "/mnt/backup")},
		{ActionBackupSave, 3, BuildBackupSavePayloadSHA256("backup-1", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")},
		{ActionUpdateAuto, 5, BuildUpdateAutoPayloadSHA256("daily", "at_night")},
		{ActionImproveLevel, 5, BuildImproveLevelPayloadSHA256("small_alone")},
	}
	for _, tc := range cases {
		ch, err := store.IssueChallenge(ctx, "dev-1", "owner-1", tc.kind, tc.rev, tc.digest)
		if err != nil {
			t.Fatalf("IssueChallenge(%s): %v", tc.kind, err)
		}
		if ch.ActionKind != tc.kind || ch.BaseRevision != tc.rev || ch.PayloadSHA256 != tc.digest {
			t.Fatalf("unexpected challenge for %s: %+v", tc.kind, ch)
		}
	}
}
