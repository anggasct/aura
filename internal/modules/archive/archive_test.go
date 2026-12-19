package archive_test

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/secret"
	"github.com/anggasct/aura/internal/platform/sqlite"
)

type stubSessionPort struct {
	sessions []archive.SessionRecord
	events   []archive.EventRecord
	deleted  map[string]bool
}

func (p *stubSessionPort) ListOwnerSessions(_ context.Context, ownerID string) ([]archive.SessionRecord, error) {
	out := make([]archive.SessionRecord, 0, len(p.sessions))
	for i := range p.sessions {
		if p.sessions[i].OwnerID == ownerID && !p.deleted[p.sessions[i].ID] {
			out = append(out, p.sessions[i])
		}
	}
	return out, nil
}

func (p *stubSessionPort) ListOwnerEvents(_ context.Context, _ string) ([]archive.EventRecord, error) {
	out := make([]archive.EventRecord, 0, len(p.events))
	for i := range p.events {
		if !p.deleted[p.events[i].SessionID] {
			out = append(out, p.events[i])
		}
	}
	return out, nil
}

func (p *stubSessionPort) ImportSession(_ context.Context, rec *archive.SessionRecord) (bool, error) {
	p.sessions = append(p.sessions, *rec)
	return true, nil
}

func (p *stubSessionPort) ImportEvent(_ context.Context, rec *archive.EventRecord) (bool, error) {
	p.events = append(p.events, *rec)
	return true, nil
}

func (p *stubSessionPort) DeleteOwnerSession(_ context.Context, _, sessionID string) (bool, error) {
	if p.deleted == nil {
		p.deleted = make(map[string]bool)
	}
	p.deleted[sessionID] = true
	return true, nil
}

type stubMemoryPort struct {
	docs    []archive.MemoryDocumentRecord
	deleted map[string]bool
}

func (p *stubMemoryPort) ListOwnerDocuments(_ context.Context, ownerID string) ([]archive.MemoryDocumentRecord, error) {
	out := make([]archive.MemoryDocumentRecord, 0, len(p.docs))
	for i := range p.docs {
		if p.docs[i].OwnerID == ownerID && !p.deleted[p.docs[i].ID] {
			out = append(out, p.docs[i])
		}
	}
	return out, nil
}

func (p *stubMemoryPort) ImportDocument(_ context.Context, rec *archive.MemoryDocumentRecord) (bool, error) {
	p.docs = append(p.docs, *rec)
	return true, nil
}

func (p *stubMemoryPort) DeleteOwnerDocument(_ context.Context, _, docID string) (bool, error) {
	if p.deleted == nil {
		p.deleted = make(map[string]bool)
	}
	p.deleted[docID] = true
	return true, nil
}

func (p *stubMemoryPort) RebuildFTS(_ context.Context) error                           { return nil }
func (p *stubMemoryPort) BackfillEmbeddingsOnce(_ context.Context, _ int) (int, error) { return 0, nil }

type stubProfilePort struct {
	facts   []archive.ProfileFactRecord
	deleted map[string]bool
}

func (p *stubProfilePort) ListOwnerFacts(_ context.Context, ownerID string) ([]archive.ProfileFactRecord, error) {
	out := make([]archive.ProfileFactRecord, 0, len(p.facts))
	for i := range p.facts {
		if p.facts[i].OwnerID == ownerID && !p.deleted[p.facts[i].ID] {
			out = append(out, p.facts[i])
		}
	}
	return out, nil
}

func (p *stubProfilePort) ImportFact(_ context.Context, rec *archive.ProfileFactRecord) (bool, error) {
	p.facts = append(p.facts, *rec)
	return true, nil
}

func (p *stubProfilePort) DeleteOwnerFact(_ context.Context, _, factID string) (bool, error) {
	if p.deleted == nil {
		p.deleted = make(map[string]bool)
	}
	p.deleted[factID] = true
	return true, nil
}

func (p *stubProfilePort) DeleteOwnerEntity(_ context.Context, _, _ string) (bool, error) {
	return true, nil
}
func (p *stubProfilePort) ListOwnerEvidence(_ context.Context, _ string) ([]archive.ProfileEvidenceRecord, error) {
	return []archive.ProfileEvidenceRecord{}, nil
}
func (p *stubProfilePort) ImportEvidence(_ context.Context, _ *archive.ProfileEvidenceRecord) (bool, error) {
	return true, nil
}
func (p *stubProfilePort) DeleteSessionEvidence(_ context.Context, _, _ string) error { return nil }
func (p *stubProfilePort) RebuildFTS(_ context.Context) error                         { return nil }
func (p *stubProfilePort) BackfillEmbeddingsOnce(_ context.Context, _ int) (int, error) {
	return 0, nil
}

type stubArtifactPort struct {
	artifacts []archive.ArtifactRecord
	blobs     map[string][]byte
	deleted   map[string]bool
}

func (p *stubArtifactPort) ListOwnerArtifacts(_ context.Context, _ string) ([]archive.ArtifactRecord, error) {
	out := make([]archive.ArtifactRecord, 0, len(p.artifacts))
	for i := range p.artifacts {
		if !p.deleted[p.artifacts[i].ID] {
			out = append(out, p.artifacts[i])
		}
	}
	return out, nil
}

func (p *stubArtifactPort) ReadBlob(_ context.Context, digest string) ([]byte, error) {
	return p.blobs[digest], nil
}

func (p *stubArtifactPort) ImportArtifact(_ context.Context, rec *archive.ArtifactRecord, content []byte) (bool, error) {
	p.artifacts = append(p.artifacts, *rec)
	if p.blobs == nil {
		p.blobs = make(map[string][]byte)
	}
	p.blobs[rec.BlobDigest] = append([]byte(nil), content...)
	return true, nil
}

func (p *stubArtifactPort) DeleteOwnerArtifact(_ context.Context, _, artifactID string) (deleted bool, unlinked []string, err error) {
	if p.deleted == nil {
		p.deleted = make(map[string]bool)
	}
	p.deleted[artifactID] = true
	return true, nil, nil
}

func (p *stubArtifactPort) DeleteSessionArtifacts(_ context.Context, _, _ string) ([]string, error) {
	return nil, nil
}

func (p *stubArtifactPort) UnlinkBlobs(_ []string) {}

func openArchiveDB(t *testing.T) *archive.SQLiteStore {
	t.Helper()
	migrations, err := sqlite.History(archive.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(t.Context(), filepath.Join(t.TempDir(), "archive.db"), sqlite.Options{}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := archive.NewSQLiteStore(db, nil)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	return store
}

func TestArchiveSchemaConstraintsAndHashChainedTombstones(t *testing.T) {
	t.Parallel()

	migrations, err := sqlite.History(archive.Schema())
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	dbPath := filepath.Join(t.TempDir(), "archive-constraints.db")
	db, err := sqlite.OpenAndMigrate(t.Context(), dbPath, sqlite.Options{}, migrations)
	if err != nil {
		t.Fatalf("OpenAndMigrate archive: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO archive_tombstone (
			id, owner_id, seq, target_kind, target_id, reason,
			prev_tombstone_sha256, entry_sha256, sig_alg, signer_key_id, signature_b64, created_at
		) VALUES ('t_bad', 'owner', 1, 'invalid_kind', 'x', '', '00', 'aa', 'ed25519', 'k1', 'sig', '2026-12-19T00:00:00Z')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid target_kind")
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO archive_audit_log (
			id, owner_id, action, created_at
		) VALUES ('a_bad', 'owner', 'invalid_action', '2026-12-19T00:00:00Z')
	`); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid audit action")
	}

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		now = now.Add(time.Second)
		return now
	}
	store, err := archive.NewSQLiteStore(db, clock)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), nil, clock)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	svc, err := archive.NewService(&archive.ServiceDeps{
		Config:   archive.Default(),
		Store:    store,
		Keys:     keys,
		Sessions: &stubSessionPort{},
		Memory:   &stubMemoryPort{},
		Profile:  &stubProfilePort{},
		Now:      clock,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	r1, err := svc.Forget(t.Context(), "owner", &archive.ForgetRequest{TargetKind: archive.TargetKindSession, TargetID: "sess-1", Reason: "privacy"})
	if err != nil {
		t.Fatalf("Forget 1: %v", err)
	}
	r2, err := svc.Forget(t.Context(), "owner", &archive.ForgetRequest{TargetKind: archive.TargetKindMemoryDocument, TargetID: "doc-1", Reason: "redact"})
	if err != nil {
		t.Fatalf("Forget 2: %v", err)
	}
	r3, err := svc.Forget(t.Context(), "owner", &archive.ForgetRequest{TargetKind: archive.TargetKindProfileFact, TargetID: "fact-1"})
	if err != nil {
		t.Fatalf("Forget 3: %v", err)
	}

	if r1.Seq != 1 || r2.Seq != 2 || r3.Seq != 3 {
		t.Fatalf("unexpected tombstone seqs: %d, %d, %d", r1.Seq, r2.Seq, r3.Seq)
	}
	if r1.PrevTombstoneSHA256 != strings.Repeat("0", 64) {
		t.Fatalf("r1 prev = %q, want genesis", r1.PrevTombstoneSHA256)
	}
	if r2.PrevTombstoneSHA256 != r1.EntrySHA256 {
		t.Fatalf("r2 prev = %q, want %q", r2.PrevTombstoneSHA256, r1.EntrySHA256)
	}
	if r3.PrevTombstoneSHA256 != r2.EntrySHA256 {
		t.Fatalf("r3 prev = %q, want %q", r3.PrevTombstoneSHA256, r2.EntrySHA256)
	}

	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO archive_tombstone (
			id, owner_id, seq, target_kind, target_id, reason,
			prev_tombstone_sha256, entry_sha256, sig_alg, signer_key_id, signature_b64, created_at
		) VALUES ('t_dup', 'owner', 4, 'session', 'sess-2', '', ?, ?, 'ed25519', 'k1', 'sig', '2026-12-19T00:00:00Z')
	`, r3.EntrySHA256, r1.EntrySHA256); err == nil {
		t.Fatal("expected UNIQUE constraint failure on duplicate entry_sha256")
	}
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO archive_tombstone (
			id, owner_id, seq, target_kind, target_id, reason,
			prev_tombstone_sha256, entry_sha256, sig_alg, signer_key_id, signature_b64, created_at
		) VALUES ('t_dup_seq', 'owner', 3, 'session', 'sess-3', '', 'unique_prev', 'unique_entry', 'ed25519', 'k1', 'sig', '2026-12-19T00:00:00Z')
	`); err == nil {
		t.Fatal("expected UNIQUE constraint failure on duplicate (owner_id, seq)")
	}

	tombstones, err := store.ListTombstones(t.Context(), "owner")
	if err != nil {
		t.Fatalf("ListTombstones: %v", err)
	}
	if len(tombstones) != 3 {
		t.Fatalf("tombstones len = %d, want 3", len(tombstones))
	}
	logs, err := store.ListAuditLogs(t.Context(), "owner")
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	if len(logs) != 3 {
		t.Fatalf("audit logs len = %d, want 3", len(logs))
	}
}

func TestDeterministicExportExcludesDerivedTablesAndDetectsTamper(t *testing.T) {
	t.Parallel()

	fixedNow := func() time.Time { return time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC) }
	store := openArchiveDB(t)
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), nil, fixedNow)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}

	blobData := []byte("hello sovereign blob bytes")
	blobSum := sha256.Sum256(blobData)
	blobDigest := hex.EncodeToString(blobSum[:])

	svc, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(),
		Store:  store,
		Keys:   keys,
		Sessions: &stubSessionPort{
			sessions: []archive.SessionRecord{
				{ID: "s-2", OwnerID: "owner", AgentID: "main", MetadataJSON: "{}", CreatedAt: "2026-12-19T02:00:00Z", UpdatedAt: "2026-12-19T02:00:00Z"},
				{ID: "s-1", OwnerID: "owner", AgentID: "main", MetadataJSON: "{}", CreatedAt: "2026-12-19T01:00:00Z", UpdatedAt: "2026-12-19T01:00:00Z"},
			},
			events: []archive.EventRecord{
				{ID: "e-1", SessionID: "s-1", Sequence: 1, TurnID: "t-1", InvocationID: "i-1", Author: "user", Kind: "turn.message", SchemaVersion: 1, PayloadJSON: `{"text":"hi"}`, CreatedAt: "2026-12-19T01:00:01Z"},
			},
		},
		Memory: &stubMemoryPort{
			docs: []archive.MemoryDocumentRecord{
				{ID: "m-1", OwnerID: "owner", AgentID: "main", SessionID: "s-1", Kind: "event_text", SourceFromSequence: 1, SourceToSequence: 1, Content: "remember alpine coffee", TrustLabel: "owner_input", CreatedAt: "2026-12-19T01:00:02Z"},
			},
		},
		Profile: &stubProfilePort{
			facts: []archive.ProfileFactRecord{
				{ID: "f-1", OwnerID: "owner", AgentID: "main", Category: "preference", FactKey: "drink", FactValue: "espresso", ValueDigest: "d1", Status: "active", Origin: "owner", OwnerVerified: true, Confidence: 1.0, ConfidencePolicyVersion: "v1", CreatedAt: "2026-12-19T01:00:03Z", UpdatedAt: "2026-12-19T01:00:03Z"},
			},
		},
		Artifacts: &stubArtifactPort{
			artifacts: []archive.ArtifactRecord{
				{ID: "art-1", BlobDigest: blobDigest, MediaType: "text/plain", ByteSize: int64(len(blobData)), SessionID: "s-1", Filename: "note.txt", MetadataJSON: "{}", CreatedAt: "2026-12-19T01:00:04Z"},
			},
			blobs: map[string][]byte{blobDigest: blobData},
		},
		Now: fixedNow,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, err := svc.Forget(t.Context(), "owner", &archive.ForgetRequest{TargetKind: archive.TargetKindMemoryDocument, TargetID: "m-gone"}); err != nil {
		t.Fatalf("Forget: %v", err)
	}

	plain := false
	dirA := filepath.Join(t.TempDir(), "bundle-a")
	dirB := filepath.Join(t.TempDir(), "bundle-b")
	resA, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: dirA, Encrypted: &plain, ArchiveID: "arc_det"})
	if err != nil {
		t.Fatalf("Export A: %v", err)
	}
	resB, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: dirB, Encrypted: &plain, ArchiveID: "arc_det"})
	if err != nil {
		t.Fatalf("Export B: %v", err)
	}

	if resA.ManifestSHA256 != resB.ManifestSHA256 {
		t.Fatalf("non-deterministic manifest SHA: %q vs %q", resA.ManifestSHA256, resB.ManifestSHA256)
	}
	for _, streamName := range []string{
		archive.StreamSessions,
		archive.StreamEvents,
		archive.StreamMemoryDocuments,
		archive.StreamProfileFacts,
		archive.StreamGoals,
		archive.StreamTombstones,
	} {
		rawA, err := os.ReadFile(filepath.Join(dirA, streamName))
		if err != nil {
			t.Fatalf("read %s A: %v", streamName, err)
		}
		rawB, err := os.ReadFile(filepath.Join(dirB, streamName))
		if err != nil {
			t.Fatalf("read %s B: %v", streamName, err)
		}
		if !bytes.Equal(rawA, rawB) {
			t.Fatalf("stream %s differs across deterministic exports", streamName)
		}
	}

	entries, err := os.ReadDir(dirA)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.Contains(name, "embedding") || strings.Contains(name, "fts") || strings.Contains(name, "cache") {
			t.Fatalf("derived table artifact %q leaked into canonical bundle", name)
		}
	}

	verRes, err := svc.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: dirA})
	if err != nil || !verRes.Valid {
		t.Fatalf("Verify clean bundle: res=%+v err=%v", verRes, err)
	}

	tamperTargets := []struct {
		name    string
		relPath string
	}{
		{name: "manifest", relPath: archive.ManifestFileName},
		{name: "memory_stream", relPath: archive.StreamMemoryDocuments},
		{name: "blob", relPath: filepath.Join(archive.BlobsDirName, blobDigest)},
		{name: "tombstone_stream", relPath: archive.StreamTombstones},
	}
	for _, tc := range tamperTargets {
		t.Run("tamper_"+tc.name, func(t *testing.T) {
			copyDir := filepath.Join(t.TempDir(), "tamper-"+tc.name)
			if _, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: copyDir, Encrypted: &plain}); err != nil {
				t.Fatalf("Export for tamper %s: %v", tc.name, err)
			}
			target := filepath.Join(copyDir, tc.relPath)
			raw, err := os.ReadFile(target)
			if err != nil {
				t.Fatalf("read %s: %v", tc.relPath, err)
			}
			raw[len(raw)/2] ^= 0x01
			if err := os.WriteFile(target, raw, 0o600); err != nil {
				t.Fatalf("write tampered %s: %v", tc.relPath, err)
			}
			if _, err := svc.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: copyDir}); err == nil {
				t.Fatalf("expected verify failure after 1-byte tamper in %s", tc.name)
			} else if !fault.HasCode(err, archive.ErrorCodeVerificationFailed) {
				t.Fatalf("expected archive_verification_failed for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestPlaintextExportFailClosedOnSecretWhileEncryptedSucceeds(t *testing.T) {
	t.Parallel()

	vault := secret.New()
	secretVal := "vault-super-secret-value-9988776655"
	vault.Set("api_token", secretVal)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	store := openArchiveDB(t)
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), nil, nil)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	svc, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(),
		Store:  store,
		Keys:   keys,
		Memory: &stubMemoryPort{
			docs: []archive.MemoryDocumentRecord{
				{ID: "doc-secret-1", OwnerID: "owner", AgentID: "main", SessionID: "s-1", Kind: "event_text", SourceFromSequence: 1, SourceToSequence: 1, Content: "my token is " + secretVal, TrustLabel: "owner_input", CreatedAt: "2026-12-19T01:00:00Z"},
			},
		},
		Secrets: vault,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	plain := false
	plainOut := filepath.Join(t.TempDir(), "plain.tar")
	_, err = svc.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: plainOut, Encrypted: &plain})
	if err == nil {
		t.Fatal("expected plaintext export containing vault secret to fail closed")
	}
	if !fault.HasCode(err, archive.ErrorCodeSecretDetected) {
		t.Fatalf("expected archive_secret_detected, got %v", err)
	}
	if strings.Contains(err.Error(), secretVal) {
		t.Fatalf("error message leaked secret bytes: %q", err.Error())
	}
	if strings.Contains(logBuf.String(), secretVal) {
		t.Fatalf("log output leaked secret bytes: %q", logBuf.String())
	}
	if !strings.Contains(err.Error(), "doc-secret-1") {
		t.Fatalf("expected error to name offending record_id, got %q", err.Error())
	}
	if _, statErr := os.Stat(plainOut); !os.IsNotExist(statErr) {
		t.Fatalf("expected failed plaintext export to leave no output file")
	}

	credPattern := "ghp_0123456789abcdefghijklmnopqrstuvwxyzABCD"
	credBlob := []byte("token=" + credPattern)
	credSum := sha256.Sum256(credBlob)
	credDigest := hex.EncodeToString(credSum[:])
	svcCred, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(),
		Store:  store,
		Keys:   keys,
		Artifacts: &stubArtifactPort{
			artifacts: []archive.ArtifactRecord{
				{ID: "art-cred-1", BlobDigest: credDigest, MediaType: "text/plain", ByteSize: int64(len(credBlob)), SessionID: "s-1", Filename: "env.txt", MetadataJSON: "{}", CreatedAt: "2026-12-19T01:00:00Z"},
			},
			blobs: map[string][]byte{credDigest: credBlob},
		},
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("NewService cred: %v", err)
	}
	_, err = svcCred.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: filepath.Join(t.TempDir(), "cred.tar"), Encrypted: &plain})
	if err == nil || !fault.HasCode(err, archive.ErrorCodeSecretDetected) {
		t.Fatalf("expected archive_secret_detected on credential-pattern text blob, got %v", err)
	}
	if strings.Contains(err.Error(), credPattern) {
		t.Fatalf("credential pattern leaked into error: %q", err.Error())
	}

	enc := true
	encOut := filepath.Join(t.TempDir(), "encrypted.tar")
	res, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: encOut, Encrypted: &enc})
	if err != nil {
		t.Fatalf("encrypted export failed: %v", err)
	}
	if !res.Encrypted {
		t.Fatal("expected encrypted=true")
	}
	ver, err := svc.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: encOut})
	if err != nil || !ver.Valid || !ver.Encrypted {
		t.Fatalf("verify encrypted export: ver=%+v err=%v", ver, err)
	}
}

type mockHybridSignSuite struct{}

func (mockHybridSignSuite) Algorithm() string { return "ed25519+ml-dsa-65" }

func (mockHybridSignSuite) GenerateKey() (pub, priv []byte, err error) {
	pub, priv, err = ed25519.GenerateKey(rand.Reader)
	return pub, priv, err
}

func (mockHybridSignSuite) Sign(priv, message []byte) ([]byte, error) {
	prefixed := append([]byte("hybrid-mldsa65:"), message...)
	return ed25519.Sign(ed25519.PrivateKey(priv), prefixed), nil
}

func (mockHybridSignSuite) Verify(pub, message, sig []byte) error {
	prefixed := append([]byte("hybrid-mldsa65:"), message...)
	if !ed25519.Verify(ed25519.PublicKey(pub), prefixed, sig) {
		return fault.New(archive.ErrorCodeVerificationFailed, "hybrid signature verification failed")
	}
	return nil
}

type mockHybridEncSuite struct{}

func (mockHybridEncSuite) Algorithm() string    { return "x25519+ml-kem-768-hkdf-sha256-aes256gcm" }
func (mockHybridEncSuite) KDFAlgorithm() string { return "hkdf-sha256+ml-kem-768" }

func (mockHybridEncSuite) GenerateKey() (pub, priv []byte, err error) {
	key := make([]byte, 32)
	if _, err = io.ReadFull(rand.Reader, key); err != nil {
		return nil, nil, err
	}
	return key, key, nil
}

func (mockHybridEncSuite) WrapDEK(recipientPub, dek []byte) (archive.WrappedDEK, error) {
	block, err := aes.NewCipher(recipientPub)
	if err != nil {
		return archive.WrappedDEK{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return archive.WrappedDEK{}, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return archive.WrappedDEK{}, err
	}
	salt := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return archive.WrappedDEK{}, err
	}
	return archive.WrappedDEK{
		KEMCiphertext: []byte("ml-kem-768-ct"),
		KDFSalt:       salt,
		WrapNonce:     nonce,
		Ciphertext:    gcm.Seal(nil, nonce, dek, []byte("ml-kem-768")),
	}, nil
}

func (mockHybridEncSuite) UnwrapDEK(recipientPriv []byte, wrapped *archive.WrappedDEK) ([]byte, error) {
	block, err := aes.NewCipher(recipientPriv)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return gcm.Open(nil, wrapped.WrapNonce, wrapped.Ciphertext, []byte("ml-kem-768"))
}

func (mockHybridEncSuite) SealChunks(dek, headerAAD, baseNonce []byte, chunkSize int, plaintext []byte) ([]byte, error) {
	return archive.SealAESGCMChunks(dek, headerAAD, baseNonce, chunkSize, plaintext)
}

func (mockHybridEncSuite) OpenChunks(dek, headerAAD, baseNonce []byte, chunkSize int, ciphertext []byte) ([]byte, error) {
	return archive.OpenAESGCMChunks(dek, headerAAD, baseNonce, chunkSize, ciphertext)
}

func TestCryptoAgileRewrapRotatesKeysAndHybridSuitePreservingManifestSHA(t *testing.T) {
	t.Parallel()

	reg := archive.NewDefaultCryptoRegistry()
	if err := reg.RegisterSigningSuite(mockHybridSignSuite{}); err != nil {
		t.Fatalf("RegisterSigningSuite: %v", err)
	}
	if err := reg.RegisterEncryptionSuite(mockHybridEncSuite{}); err != nil {
		t.Fatalf("RegisterEncryptionSuite: %v", err)
	}

	store := openArchiveDB(t)
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), reg, nil)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	svc, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(),
		Store:  store,
		Keys:   keys,
		Crypto: reg,
		Memory: &stubMemoryPort{
			docs: []archive.MemoryDocumentRecord{
				{ID: "doc-pq-1", OwnerID: "owner", AgentID: "main", SessionID: "s-1", Kind: "event_text", SourceFromSequence: 1, SourceToSequence: 1, Content: "long horizon memory", TrustLabel: "owner_input", CreatedAt: "2026-12-19T01:00:00Z"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	enc := true
	bundlePath := filepath.Join(t.TempDir(), "sovereign.tar")
	expRes, err := svc.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: bundlePath, Encrypted: &enc})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}

	rotatedPath := filepath.Join(t.TempDir(), "rotated.tar")
	rw1, err := svc.Rewrap(t.Context(), "owner", &archive.RewrapRequest{
		InputPath:  bundlePath,
		OutputPath: rotatedPath,
	})
	if err != nil {
		t.Fatalf("Rewrap rotate key: %v", err)
	}
	if rw1.InnerManifestSHA256 != expRes.ManifestSHA256 {
		t.Fatalf("inner_manifest_sha256 changed on key rotation: %q vs %q", rw1.InnerManifestSHA256, expRes.ManifestSHA256)
	}
	if rw1.NewKeyID == rw1.OldKeyID {
		t.Fatalf("expected rotated key id, got same %q", rw1.NewKeyID)
	}
	ver1, err := svc.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: rotatedPath})
	if err != nil || !ver1.Valid || ver1.SignerKeyID != rw1.NewKeyID {
		t.Fatalf("Verify after key rotation: ver=%+v err=%v", ver1, err)
	}

	pqPath := filepath.Join(t.TempDir(), "pq-hybrid.tar")
	rw2, err := svc.Rewrap(t.Context(), "owner", &archive.RewrapRequest{
		InputPath:  rotatedPath,
		OutputPath: pqPath,
		NewSigAlg:  "ed25519+ml-dsa-65",
		NewEncAlg:  "x25519+ml-kem-768-hkdf-sha256-aes256gcm",
	})
	if err != nil {
		t.Fatalf("Rewrap hybrid PQ suite: %v", err)
	}
	if rw2.InnerManifestSHA256 != expRes.ManifestSHA256 {
		t.Fatalf("inner_manifest_sha256 changed on PQ suite upgrade: %q vs %q", rw2.InnerManifestSHA256, expRes.ManifestSHA256)
	}
	ver2, err := svc.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: pqPath})
	if err != nil || !ver2.Valid {
		t.Fatalf("Verify after PQ suite upgrade: ver=%+v err=%v", ver2, err)
	}
	if ver2.SigAlg != "ed25519+ml-dsa-65" || ver2.EncAlg != "x25519+ml-kem-768-hkdf-sha256-aes256gcm" {
		t.Fatalf("unexpected verified suite: %s / %s", ver2.SigAlg, ver2.EncAlg)
	}
}

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	cfg := archive.Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Default().Validate(): %v", err)
	}
	bad := cfg
	bad.RebuildBatchSize = 0
	if err := bad.Validate(); err == nil {
		t.Fatal("expected error for RebuildBatchSize=0")
	}
	bad2 := cfg
	bad2.DefaultSigAlg = ""
	if err := bad2.Validate(); err == nil {
		t.Fatal("expected error for empty DefaultSigAlg")
	}
	bad3 := cfg
	bad3.ChunkSize = 1024
	if err := bad3.Validate(); err == nil {
		t.Fatal("expected error for out-of-range ChunkSize")
	}
}

func TestTombstoneHashChainConcurrentNoFork(t *testing.T) {
	t.Parallel()

	store := openArchiveDB(t)
	keys, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys"), nil, nil)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	svc, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(),
		Store:  store,
		Keys:   keys,
		Memory: &stubMemoryPort{},
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	const workers = 12
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, fErr := svc.Forget(t.Context(), "owner", &archive.ForgetRequest{
				TargetKind: archive.TargetKindMemoryDocument,
				TargetID:   fmt.Sprintf("doc-concurrent-%d", idx),
			})
			if fErr != nil {
				errs <- fErr
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Forget failed: %v", err)
	}

	tombstones, err := store.ListTombstones(t.Context(), "owner")
	if err != nil {
		t.Fatalf("ListTombstones: %v", err)
	}
	if len(tombstones) != workers {
		t.Fatalf("expected %d tombstones, got %d", workers, len(tombstones))
	}
	prev := strings.Repeat("0", 64)
	for i, tm := range tombstones {
		if tm.Seq != int64(i+1) {
			t.Fatalf("tombstone[%d].Seq = %d, want %d", i, tm.Seq, i+1)
		}
		if tm.PrevTombstoneSHA256 != prev {
			t.Fatalf("tombstone[%d] chain broken: prev=%q want %q", i, tm.PrevTombstoneSHA256, prev)
		}
		prev = tm.EntrySHA256
	}
}

func TestArchiveVerifyRetiredAndRevokedKeys(t *testing.T) {
	t.Parallel()

	store := openArchiveDB(t)
	keys1, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys-1"), nil, nil)
	if err != nil {
		t.Fatalf("NewKeyStore 1: %v", err)
	}
	svc1, err := archive.NewService(&archive.ServiceDeps{
		Config: archive.Default(),
		Store:  store,
		Keys:   keys1,
		Memory: &stubMemoryPort{
			docs: []archive.MemoryDocumentRecord{
				{ID: "doc-ret-1", OwnerID: "owner", AgentID: "main", SessionID: "s-1", Kind: "event_text", SourceFromSequence: 1, SourceToSequence: 1, Content: "historical truth", TrustLabel: "owner_input", CreatedAt: "2026-12-19T01:00:00Z"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewService 1: %v", err)
	}

	plain := false
	bundlePath := filepath.Join(t.TempDir(), "hist.tar")
	exp, err := svc1.Export(t.Context(), "owner", &archive.ExportRequest{OutputPath: bundlePath, Encrypted: &plain})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	origKey, err := keys1.Load(exp.SignerKeyID)
	if err != nil {
		t.Fatalf("Load orig key: %v", err)
	}

	keys2, err := archive.NewKeyStore(filepath.Join(t.TempDir(), "keys-2"), nil, nil)
	if err != nil {
		t.Fatalf("NewKeyStore 2: %v", err)
	}

	retiredCfg := archive.Default()
	retiredCfg.RetiredPublicKeys = []archive.RetiredPublicKey{
		{
			KeyID:        origKey.KeyID,
			SigAlg:       origKey.SigAlg,
			PublicKeyB64: base64.StdEncoding.EncodeToString(origKey.SignPublic),
			Status:       archive.KeyStatusRetired,
		},
	}
	svcRetired, err := archive.NewService(&archive.ServiceDeps{Config: retiredCfg, Store: store, Keys: keys2})
	if err != nil {
		t.Fatalf("NewService retired: %v", err)
	}
	if ver, err := svcRetired.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: bundlePath}); err != nil || !ver.Valid {
		t.Fatalf("expected verify with retired public key to succeed: ver=%+v err=%v", ver, err)
	}

	revokedCfg := archive.Default()
	revokedCfg.RetiredPublicKeys = []archive.RetiredPublicKey{
		{
			KeyID:        origKey.KeyID,
			SigAlg:       origKey.SigAlg,
			PublicKeyB64: base64.StdEncoding.EncodeToString(origKey.SignPublic),
			Status:       archive.KeyStatusRevoked,
		},
	}
	svcRevoked, err := archive.NewService(&archive.ServiceDeps{Config: revokedCfg, Store: store, Keys: keys2})
	if err != nil {
		t.Fatalf("NewService revoked: %v", err)
	}
	if _, err := svcRevoked.Verify(t.Context(), "owner", &archive.VerifyRequest{InputPath: bundlePath}); err == nil || !fault.HasCode(err, archive.ErrorCodeVerificationFailed) {
		t.Fatalf("expected revoked key to fail closed with archive_verification_failed, got %v", err)
	}
}

func TestArchiveOperationCatalogContracts(t *testing.T) {
	t.Parallel()

	cat := archive.Catalog()
	if cat.Group.Name != archive.GroupName {
		t.Fatalf("group name = %q, want %q", cat.Group.Name, archive.GroupName)
	}
	want := map[string]struct {
		exposure operation.Exposure
		risk     operation.Risk
		preview  bool
	}{
		"archive.export":          {operation.ExposureHost, operation.RiskChange, false},
		"archive.verify":          {operation.ExposureHost, operation.RiskRead, false},
		"archive.import":          {operation.ExposureHost, operation.RiskDestructive, true},
		"archive.rewrap":          {operation.ExposureHost, operation.RiskTrustGrant, true},
		"archive.forget":          {operation.ExposureOwner, operation.RiskDestructive, true},
		"archive.rebuild-indices": {operation.ExposureOwner, operation.RiskChange, false},
	}
	if len(cat.Descriptors) != len(want) {
		t.Fatalf("descriptor count = %d, want %d", len(cat.Descriptors), len(want))
	}
	for _, d := range cat.Descriptors {
		w, ok := want[d.ID]
		if !ok {
			t.Fatalf("unexpected operation %q", d.ID)
		}
		if d.Exposure != w.exposure || d.Risk != w.risk || d.Preview != w.preview {
			t.Fatalf("op %s = (%s,%s,preview=%v), want (%s,%s,preview=%v)", d.ID, d.Exposure, d.Risk, d.Preview, w.exposure, w.risk, w.preview)
		}
	}
}
