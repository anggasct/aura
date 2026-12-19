package appdevice_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
)

func insertOperationTestDevice(t *testing.T, db *sql.DB, id, alg, pubB64 string, now time.Time) {
	t.Helper()
	stamp := now.UTC().Format(time.RFC3339Nano)
	idle := now.Add(24 * time.Hour).UTC().Format(time.RFC3339Nano)
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO app_device (id, owner_id, principal_id, principal_class, name, platform, public_key_alg, public_key_b64,
			capabilities_json, secret_sha256, paired_at, last_seen_at, idle_expires_at)
		VALUES (?, 'local-owner', 'local-owner', 'owner', 'Pixel', 'android', ?, ?, '["chat","approvals"]', ?, ?, ?, ?)`,
		id, alg, pubB64, strings.Repeat("a", 64), stamp, stamp, idle,
	); err != nil {
		t.Fatalf("insert device: %v", err)
	}
}

func TestOperationUnlockMessageIsDomainSeparatedFromApprovalUnlock(t *testing.T) {
	t.Parallel()
	digest := strings.Repeat("b", 64)
	nonce := strings.Repeat("c", 64)
	op, err := appdevice.BuildOperationUnlockMessage("mcp.trust.approve", "dev000000001", digest, digest, nonce)
	if err != nil {
		t.Fatalf("BuildOperationUnlockMessage: %v", err)
	}
	want := "aura-operation-unlock-v1\x00mcp.trust.approve\x00dev000000001\x00" + digest + "\x00" + digest + "\x00" + nonce
	if string(op) != want {
		t.Fatalf("message = %q, want %q", op, want)
	}
	approval, err := appdevice.BuildUnlockMessage("mcp.trust.approve", "dev000000001", digest, digest, nonce, durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	if bytes.Equal(approval, op) || strings.HasPrefix(string(approval), "aura-operation-unlock-v1") {
		t.Fatal("operation and approval unlock messages must not collide")
	}
	cases := map[string][]string{
		"empty operation":  {"", "dev000000001", digest, "", nonce},
		"short digest":     {"x.y", "dev000000001", "abc", "", nonce},
		"short nonce":      {"x.y", "dev000000001", digest, "", "short"},
		"bad preview":      {"x.y", "dev000000001", digest, "abc", nonce},
		"null byte inside": {"x\x00y", "dev000000001", digest, "", nonce},
	}
	for name, fields := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := appdevice.BuildOperationUnlockMessage(fields[0], fields[1], fields[2], fields[3], fields[4])
			if !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
				t.Fatalf("err = %v, want unlock_proof_invalid", err)
			}
		})
	}
}

func TestOperationChallengeIsSingleUseAndBoundToItsRequest(t *testing.T) {
	t.Parallel()
	db := openAppDeviceDB(t)
	clock := &stepClock{now: time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)}
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: clock.Now})
	ctx := t.Context()

	edPub, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	insertOperationTestDevice(t, db, "devop0000001", appdevice.KeyAlgEd25519, base64.StdEncoding.EncodeToString(edPub), clock.Now())

	requestDigest := strings.Repeat("1", 64)
	previewDigest := strings.Repeat("2", 64)
	chal, err := store.IssueOperationChallenge(ctx, "plugin.approve", "devop0000001", requestDigest, previewDigest)
	if err != nil {
		t.Fatalf("IssueOperationChallenge: %v", err)
	}
	if !chal.ExpiresAt.Equal(clock.Now().Add(60 * time.Second)) {
		t.Fatalf("expires_at = %v", chal.ExpiresAt)
	}
	sign := func(operationID, preview string) *durable.ApprovalUnlockProof {
		msg, mErr := appdevice.BuildOperationUnlockMessage(operationID, "devop0000001", requestDigest, preview, chal.Nonce)
		if mErr != nil {
			t.Fatalf("BuildOperationUnlockMessage: %v", mErr)
		}
		return &durable.ApprovalUnlockProof{Nonce: chal.Nonce, SigFormat: appdevice.SigFormatEd25519, SignatureB64: base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, msg))}
	}
	approvalMsg, err := appdevice.BuildUnlockMessage("plugin.approve", "devop0000001", requestDigest, previewDigest, chal.Nonce, durable.ApprovalActionApprove)
	if err != nil {
		t.Fatalf("BuildUnlockMessage: %v", err)
	}
	rejected := map[string]*appdevice.OperationUnlockRequest{
		"approval domain signature": {OperationID: "plugin.approve", DeviceID: "devop0000001", RequestDigest: requestDigest, PreviewDigest: previewDigest,
			Proof: &durable.ApprovalUnlockProof{Nonce: chal.Nonce, SigFormat: appdevice.SigFormatEd25519, SignatureB64: base64.StdEncoding.EncodeToString(ed25519.Sign(edPriv, approvalMsg))}},
		"other operation":   {OperationID: "plugin.remove", DeviceID: "devop0000001", RequestDigest: requestDigest, PreviewDigest: previewDigest, Proof: sign("plugin.remove", previewDigest)},
		"other preview":     {OperationID: "plugin.approve", DeviceID: "devop0000001", RequestDigest: requestDigest, PreviewDigest: strings.Repeat("3", 64), Proof: sign("plugin.approve", strings.Repeat("3", 64))},
		"missing proof":     {OperationID: "plugin.approve", DeviceID: "devop0000001", RequestDigest: requestDigest, PreviewDigest: previewDigest},
		"unknown device id": {OperationID: "plugin.approve", DeviceID: "devop0000009", RequestDigest: requestDigest, PreviewDigest: previewDigest, Proof: sign("plugin.approve", previewDigest)},
	}
	for name, req := range rejected {
		if err := store.VerifyAndConsumeOperationUnlock(ctx, req); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
			t.Fatalf("%s: err = %v, want unlock_proof_invalid", name, err)
		}
	}
	valid := &appdevice.OperationUnlockRequest{OperationID: "plugin.approve", DeviceID: "devop0000001", RequestDigest: requestDigest, PreviewDigest: previewDigest, Proof: sign("plugin.approve", previewDigest)}
	if err := store.VerifyAndConsumeOperationUnlock(ctx, valid); err != nil {
		t.Fatalf("valid proof rejected: %v", err)
	}
	if err := store.VerifyAndConsumeOperationUnlock(ctx, valid); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("replay err = %v, want unlock_proof_invalid", err)
	}
}

func TestOperationChallengeAcceptsP256AndRejectsExpiredOrRevoked(t *testing.T) {
	t.Parallel()
	db := openAppDeviceDB(t)
	clock := &stepClock{now: time.Date(2026, 12, 19, 7, 0, 0, 0, time.UTC)}
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db, Clock: clock.Now})
	ctx := t.Context()

	ecPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	ecdhPub, err := ecPriv.PublicKey.ECDH()
	if err != nil {
		t.Fatalf("ECDH: %v", err)
	}
	insertOperationTestDevice(t, db, "devop0000002", appdevice.KeyAlgECDSAP256, base64.StdEncoding.EncodeToString(ecdhPub.Bytes()), clock.Now())
	requestDigest := strings.Repeat("4", 64)

	proofFor := func(chal *appdevice.OperationChallenge) *durable.ApprovalUnlockProof {
		msg, mErr := appdevice.BuildOperationUnlockMessage(chal.OperationID, chal.DeviceID, chal.RequestDigest, chal.PreviewDigest, chal.Nonce)
		if mErr != nil {
			t.Fatalf("BuildOperationUnlockMessage: %v", mErr)
		}
		digest := sha256.Sum256(msg)
		sig, sErr := ecdsa.SignASN1(rand.Reader, ecPriv, digest[:])
		if sErr != nil {
			t.Fatalf("SignASN1: %v", sErr)
		}
		return &durable.ApprovalUnlockProof{Nonce: chal.Nonce, SigFormat: appdevice.SigFormatASN1DER, SignatureB64: base64.StdEncoding.EncodeToString(sig)}
	}

	fresh, err := store.IssueOperationChallenge(ctx, "workflow.proposal.approve", "devop0000002", requestDigest, "")
	if err != nil {
		t.Fatalf("IssueOperationChallenge: %v", err)
	}
	if err := store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
		OperationID: fresh.OperationID, DeviceID: fresh.DeviceID, RequestDigest: requestDigest, Proof: proofFor(fresh),
	}); err != nil {
		t.Fatalf("p256 proof rejected: %v", err)
	}

	expiring, err := store.IssueOperationChallenge(ctx, "workflow.proposal.approve", "devop0000002", requestDigest, "")
	if err != nil {
		t.Fatalf("IssueOperationChallenge: %v", err)
	}
	clock.Advance(61 * time.Second)
	if err := store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
		OperationID: expiring.OperationID, DeviceID: expiring.DeviceID, RequestDigest: requestDigest, Proof: proofFor(expiring),
	}); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("expired err = %v, want unlock_proof_invalid", err)
	}

	revoked, err := store.IssueOperationChallenge(ctx, "workflow.proposal.approve", "devop0000002", requestDigest, "")
	if err != nil {
		t.Fatalf("IssueOperationChallenge: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET revoked_at = ? WHERE id = 'devop0000002'`, clock.Now().Format(time.RFC3339Nano)); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if err := store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
		OperationID: revoked.OperationID, DeviceID: revoked.DeviceID, RequestDigest: requestDigest, Proof: proofFor(revoked),
	}); !fault.HasCode(err, appdevice.ErrorCodeUnlockProofInvalid) {
		t.Fatalf("revoked err = %v, want unlock_proof_invalid", err)
	}
	if _, err := store.IssueOperationChallenge(ctx, "", "devop0000002", requestDigest, ""); !fault.HasCode(err, appdevice.ErrorCodeInvalidArgument) {
		t.Fatalf("empty operation err = %v, want invalid_argument", err)
	}
}
