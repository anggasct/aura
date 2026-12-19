package avatar_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

func openAvatarTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sqlite.Open(t.Context(), t.TempDir()+"/avatar.db", sqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := sqlite.History(avatar.Schema())
	if err != nil {
		t.Fatalf("schema history: %v", err)
	}
	if err := sqlite.Migrate(t.Context(), db, migrations); err != nil {
		t.Fatalf("migrate avatar schema: %v", err)
	}
	return db
}

func TestAvatarSchemaMigrationAndProfileStore(t *testing.T) {
	ctx := t.Context()
	db := openAvatarTestDB(t)

	fixedNow := time.Date(2026, 12, 19, 18, 30, 0, 0, time.UTC)
	store, err := avatar.NewSQLiteStore(db, func() time.Time { return fixedNow })
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}

	def, found, err := store.GetProfile(ctx, "owner", "main")
	if err != nil {
		t.Fatalf("GetProfile default: %v", err)
	}
	if found {
		t.Fatalf("expected found=false for unconfigured persona")
	}
	if def.PresetID != avatar.PresetObsidianOrb || def.DisplayScope != avatar.DisplayScopeTalkAndHome {
		t.Fatalf("unexpected default profile: %+v", def)
	}

	saved, err := store.UpsertProfile(ctx, &avatar.Profile{
		OwnerID:       "owner",
		AgentID:       "main",
		PresetID:      avatar.PresetCyanPrism,
		DisplayScope:  avatar.DisplayScopeTalkOnly,
		RenderQuality: avatar.RenderQualityStandard,
		AccentToken:   avatar.AccentEmeraldPulse,
		LikenessClass: avatar.LikenessSyntheticAI,
		ConsentID:     "",
		RigManifest:   avatar.DefaultRigManifest(avatar.PresetCyanPrism, avatar.AccentEmeraldPulse),
	})
	if err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	if saved.Version != 1 {
		t.Fatalf("expected version 1, got %d", saved.Version)
	}

	loaded, found, err := store.GetProfile(ctx, "owner", "main")
	if err != nil {
		t.Fatalf("GetProfile saved: %v", err)
	}
	if !found {
		t.Fatalf("expected found=true")
	}
	if loaded.PresetID != avatar.PresetCyanPrism || loaded.AccentToken != avatar.AccentEmeraldPulse || loaded.RigManifest.Geometry != avatar.PresetCyanPrism {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}

	updated, err := store.UpsertProfile(ctx, &avatar.Profile{
		OwnerID:       "owner",
		AgentID:       "main",
		PresetID:      avatar.PresetGeometricGlyph,
		DisplayScope:  avatar.DisplayScopeTalkAndHome,
		RenderQuality: avatar.RenderQualityAuto,
		AccentToken:   avatar.AccentVioletPrism,
		LikenessClass: avatar.LikenessSyntheticAI,
		RigManifest:   avatar.DefaultRigManifest(avatar.PresetGeometricGlyph, avatar.AccentVioletPrism),
	})
	if err != nil {
		t.Fatalf("UpsertProfile update: %v", err)
	}
	if updated.Version != 2 {
		t.Fatalf("expected version 2, got %d", updated.Version)
	}

	list, err := store.ListProfiles(ctx, "owner")
	if err != nil {
		t.Fatalf("ListProfiles: %v", err)
	}
	if len(list) != 1 || list[0].AgentID != "main" || list[0].Version != 2 {
		t.Fatalf("unexpected profile list: %+v", list)
	}

	rec, err := store.CreateConsent(ctx, &avatar.ConsentRecord{
		ID:                     "avc_test_001",
		OwnerID:                "owner",
		SubjectType:            avatar.SubjectSelfOwner,
		SubjectLabel:           "Owner Portrait",
		ConsentStatementSHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		OwnerDeviceID:          "dev-1",
		OwnerSignatureAlg:      avatar.SigAlgEd25519,
		OwnerSignatureB64:      "c2lnbmF0dXJl",
		BiometricVerified:      true,
		GrantedAt:              fixedNow,
	})
	if err != nil {
		t.Fatalf("CreateConsent: %v", err)
	}
	gotConsent, err := store.GetConsent(ctx, "owner", rec.ID)
	if err != nil {
		t.Fatalf("GetConsent: %v", err)
	}
	if !gotConsent.BiometricVerified || gotConsent.SubjectType != avatar.SubjectSelfOwner {
		t.Fatalf("unexpected consent record: %+v", gotConsent)
	}
}
