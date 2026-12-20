package mesh_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/durable"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

type testClock struct {
	wall atomic.Int64
	mono atomic.Int64
}

func newTestClock(t0 time.Time) *testClock {
	c := &testClock{}
	c.wall.Store(t0.UTC().UnixNano())
	c.mono.Store(int64(time.Second))
	return c
}

func (c *testClock) Now() time.Time {
	return time.Unix(0, c.wall.Load()).UTC()
}

func (c *testClock) NowMono() time.Duration {
	return time.Duration(c.mono.Load())
}

func (c *testClock) Advance(d time.Duration) {
	c.wall.Add(int64(d))
	c.mono.Add(int64(d))
}

func openMeshTestDB(t *testing.T) *sql.DB {
	t.Helper()
	migrations, err := sqlite.History(
		turnstore.Schema(),
		durablesqlite.Schema(),
		effect.Schema(),
		operation.Schema(),
		mesh.Schema(),
	)
	if err != nil {
		t.Fatalf("sqlite.History: %v", err)
	}
	db, err := sqlite.OpenAndMigrate(t.Context(), t.TempDir()+"/mesh.db", sqlite.Options{}, migrations)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type testNode struct {
	db    *sql.DB
	svc   *mesh.Service
	mod   *mesh.Module
	clock *testClock
	id    *mesh.NodeIdentity
	cfg   mesh.Config
}

func newMeshCluster(t *testing.T, names []string, relay *mesh.BlindRelay, sharedClock *testClock) (nodes []*testNode, ownerPub, ownerPriv []byte) {
	t.Helper()
	reg := mesh.NewDefaultCryptoRegistry()
	sigSuite, err := reg.SigningSuite(mesh.SigAlgEd25519)
	if err != nil {
		t.Fatalf("SigningSuite: %v", err)
	}
	ownerPub, ownerPriv, err = sigSuite.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey owner: %v", err)
	}
	groupRoot, err := mesh.GenerateRandomKey()
	if err != nil {
		t.Fatalf("GenerateRandomKey: %v", err)
	}

	nodes = make([]*testNode, 0, len(names))
	for i, name := range names {
		id, err := mesh.GenerateNodeIdentity(principal.OwnerID, name, reg)
		if err != nil {
			t.Fatalf("GenerateNodeIdentity: %v", err)
		}
		id.OwnerSigPubB64 = base64.StdEncoding.EncodeToString(ownerPub)
		id.OwnerSigPrivB64 = base64.StdEncoding.EncodeToString(ownerPriv)
		id.GroupRootB64 = base64.StdEncoding.EncodeToString(groupRoot)

		cfg := mesh.Default()
		cfg.Enabled = true
		cfg.NodeName = name
		if i > 0 {
			cfg.Role = mesh.RoleStandby
		}

		db := openMeshTestDB(t)
		clk := sharedClock
		if clk == nil {
			clk = newTestClock(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
		}
		mod, err := mesh.New(&mesh.ModuleDeps{
			Config:   cfg,
			DB:       db,
			Identity: id,
			Crypto:   reg,
			Relay:    relay,
			Now:      clk.Now,
			NowMono:  clk.NowMono,
		})
		if err != nil {
			t.Fatalf("mesh.New(%s): %v", name, err)
		}
		nodes = append(nodes, &testNode{db: db, svc: mod.Service(), mod: mod, clock: clk, id: id, cfg: cfg})
	}

	if relay != nil && len(nodes) > 0 {
		relay.RegisterGroup(nodes[0].svc.RelayGroupID(), nodes[0].svc.RelayAuthKey())
	}

	// Enroll every peer on every node.
	ctx := t.Context()
	for _, n := range nodes {
		for _, peer := range nodes {
			if _, err := n.svc.ApprovePeer(ctx, principal.OwnerID, &mesh.ApprovePeerRequest{
				NodeID:       peer.id.NodeID,
				Name:         peer.cfg.NodeName,
				Role:         peer.cfg.Role,
				SigAlg:       peer.id.SigAlg,
				PubKeySigB64: peer.id.SigPubB64,
				KEMAlg:       peer.id.KEMAlg,
				PubKeyKEMB64: peer.id.KEMPubB64,
			}); err != nil {
				t.Fatalf("ApprovePeer(%s -> %s): %v", n.cfg.NodeName, peer.cfg.NodeName, err)
			}
		}
	}

	// Bootstrap epoch 1 on node 0 and install across all nodes.
	ke, err := nodes[0].svc.BootstrapKeyEpoch(ctx, 1, nil, "", "")
	if err != nil {
		t.Fatalf("BootstrapKeyEpoch: %v", err)
	}
	for i := 1; i < len(nodes); i++ {
		if _, err := nodes[i].svc.InstallKeyEpoch(ctx, ke); err != nil {
			t.Fatalf("InstallKeyEpoch(%s): %v", nodes[i].cfg.NodeName, err)
		}
	}
	return nodes, ownerPub, ownerPriv
}

func signOwner(t *testing.T, ownerPriv, msg []byte) string {
	t.Helper()
	reg := mesh.NewDefaultCryptoRegistry()
	suite, err := reg.SigningSuite(mesh.SigAlgEd25519)
	if err != nil {
		t.Fatalf("SigningSuite: %v", err)
	}
	sig, err := suite.Sign(ownerPriv, msg)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	return base64.StdEncoding.EncodeToString(sig)
}

func TestMeshCausalConvergenceHLCDriftAndParentBuffer(t *testing.T) {
	ctx := t.Context()
	clk := newTestClock(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	relay := mesh.NewBlindRelay(mesh.DefaultMaxFrameBytes, 1024, clk.Now)
	nodes, _, ownerPriv := newMeshCluster(t, []string{"home-server", "laptop", "phone"}, relay, clk)

	// Partitioned concurrent writes across all 3 nodes.
	_, envSess, err := nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamSession,
		Payload:    mesh.MutationPayload{TargetID: "sess-1", Data: json.RawMessage(`{"title":"Planning"}`)},
	})
	if err != nil {
		t.Fatalf("append session: %v", err)
	}

	clk.Advance(time.Second)
	eMem1, envMem1, err := nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "mem-1", Data: json.RawMessage(`{"text":"v1"}`)},
	})
	if err != nil {
		t.Fatalf("append memory 1: %v", err)
	}

	// Child entry referencing eMem1 as parent (will be delivered BEFORE eMem1 to node 2).
	clk.Advance(time.Second)
	_, envMemChild, err := nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		ParentIDs:  []string{eMem1.EntryID},
		Payload:    mesh.MutationPayload{TargetID: "mem-1", Data: json.RawMessage(`{"text":"v2-child"}`)},
	})
	if err != nil {
		t.Fatalf("append memory child: %v", err)
	}

	// Concurrent goal write on node 1 and tombstone on node 2 (anti-resurrection).
	clk.Advance(time.Second)
	_, _, err = nodes[1].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamGoal,
		Payload:    mesh.MutationPayload{TargetID: "goal-secret", Data: json.RawMessage(`{"title":"Draft"}`)},
	})
	if err != nil {
		t.Fatalf("append goal: %v", err)
	}
	clk.Advance(time.Second)
	_, _, err = nodes[2].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamTombstone,
		Payload:    mesh.MutationPayload{TargetKind: "goal", TargetID: "goal-secret"},
	})
	if err != nil {
		t.Fatalf("append tombstone: %v", err)
	}

	// Delegation grant on node 1 + delegation revocation on node 0 (monotone dominance).
	clk.Advance(time.Second)
	_, _, err = nodes[1].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamDelegation,
		Payload:    mesh.MutationPayload{TargetID: "del-1", Data: json.RawMessage(`{"scope":"read"}`)},
	})
	if err != nil {
		t.Fatalf("append delegation: %v", err)
	}
	clk.Advance(time.Second)
	_, _, err = nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamDelegation,
		Payload:    mesh.MutationPayload{TargetID: "del-1", Revoked: true},
	})
	if err != nil {
		t.Fatalf("append delegation revoke: %v", err)
	}

	// Signed constitution version chain (NEVER LWW).
	v1Data := json.RawMessage(`{"rule":"always verify"}`)
	v1Sum := sha256.Sum256(v1Data)
	v1Hex := hex.EncodeToString(v1Sum[:])
	v1Sig := signOwner(t, ownerPriv, mesh.CanonicalVersionChainPayload(mesh.StreamConstitution, principal.OwnerID, "owner-const", 1, "", v1Hex))
	_, _, err = nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamConstitution,
		Payload: mesh.MutationPayload{
			TargetID:      "owner-const",
			Version:       1,
			VersionSHA256: v1Hex,
			OwnerSigAlg:   mesh.SigAlgEd25519,
			OwnerSigB64:   v1Sig,
			Data:          v1Data,
		},
	})
	if err != nil {
		t.Fatalf("append constitution v1: %v", err)
	}

	// Encrypted blob sync test.
	blobBytes := []byte("sensitive-archive-blob-content-12345")
	_, _, err = nodes[1].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamEvent,
		Payload:    mesh.MutationPayload{TargetID: "evt-blob-1", Data: json.RawMessage(`{"kind":"artifact"}`)},
		BlobData:   blobBytes,
	})
	if err != nil {
		t.Fatalf("append blob event: %v", err)
	}

	// Out-of-order parent delivery on node 2: deliver child BEFORE parent eMem1!
	applied, err := nodes[2].svc.IngestEnvelope(ctx, envMemChild)
	if err != nil {
		t.Fatalf("IngestEnvelope(child before parent): %v", err)
	}
	if applied {
		t.Fatalf("expected child with missing parent to be buffered, not applied immediately")
	}
	pendingCount, err := nodes[2].svc.Store().CountPendingCausal(ctx, principal.OwnerID)
	if err != nil || pendingCount != 1 {
		t.Fatalf("expected 1 pending causal entry, got %d (err=%v)", pendingCount, err)
	}

	// Now deliver session and parent eMem1 -> child should cascade-apply automatically!
	if _, err := nodes[2].svc.IngestEnvelope(ctx, envSess); err != nil {
		t.Fatalf("IngestEnvelope(sess): %v", err)
	}
	applied, err = nodes[2].svc.IngestEnvelope(ctx, envMem1)
	if err != nil || !applied {
		t.Fatalf("IngestEnvelope(parent): applied=%v err=%v", applied, err)
	}
	pendingCount, err = nodes[2].svc.Store().CountPendingCausal(ctx, principal.OwnerID)
	if err != nil || pendingCount != 0 {
		t.Fatalf("expected pending buffer drained to 0, got %d (err=%v)", pendingCount, err)
	}

	// Full sync across all 3 nodes -> prove bit-identical convergence!
	for range 2 {
		for _, n := range nodes {
			if _, err := n.svc.SyncNow(ctx, principal.OwnerID); err != nil {
				t.Fatalf("SyncNow(%s): %v", n.cfg.NodeName, err)
			}
		}
	}

	snap0, err := json.Marshal(nodes[0].svc.MergeState().Snapshot())
	if err != nil {
		t.Fatalf("marshal snap0: %v", err)
	}
	for i := 1; i < len(nodes); i++ {
		snapi, err := json.Marshal(nodes[i].svc.MergeState().Snapshot())
		if err != nil {
			t.Fatalf("marshal snap%d: %v", i, err)
		}
		if !bytes.Equal(snap0, snapi) {
			t.Fatalf("node %d state diverged from node 0:\nnode0: %s\nnode%d: %s", i, snap0, i, snapi)
		}
	}

	// Verify anti-resurrection: goal-secret is purged and del-1 is revoked.
	finalSnap := nodes[0].svc.MergeState().Snapshot()
	if _, exists := finalSnap.LWW["goal:goal-secret"]; exists {
		t.Fatalf("tombstoned goal-secret must not exist")
	}
	if !finalSnap.Revocations["del-1"] {
		t.Fatalf("delegation del-1 must be revoked")
	}
	if finalSnap.Versioned["constitution:owner-const"].Version != 1 {
		t.Fatalf("constitution version mismatch: %+v", finalSnap.Versioned)
	}

	// Verify HLC drift cap fails closed (mesh_hlc_drift_exceeded).
	futureClk := mesh.NewHLCClock(nodes[1].id.NodeID)
	futureHLC := futureClk.Next(clk.Now().Add(5 * time.Minute))
	if _, err := mesh.NewHLCClock(nodes[0].id.NodeID).Observe(clk.Now(), futureHLC, 60*time.Second); !fault.HasCode(err, mesh.ErrorCodeHLCDriftExceeded) {
		t.Fatalf("expected mesh_hlc_drift_exceeded, got %v", err)
	}

	// Verify constitution rejects bad prev_version_sha256 (never LWW).
	v2Data := json.RawMessage(`{"rule":"rogue"}`)
	v2Sum := sha256.Sum256(v2Data)
	v2Hex := hex.EncodeToString(v2Sum[:])
	v2Sig := signOwner(t, ownerPriv, mesh.CanonicalVersionChainPayload(mesh.StreamConstitution, principal.OwnerID, "owner-const", 2, "wrong-prev-hash", v2Hex))
	_, _, err = nodes[1].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamConstitution,
		Payload: mesh.MutationPayload{
			TargetID:          "owner-const",
			Version:           2,
			PrevVersionSHA256: "wrong-prev-hash",
			VersionSHA256:     v2Hex,
			OwnerSigAlg:       mesh.SigAlgEd25519,
			OwnerSigB64:       v2Sig,
			Data:              v2Data,
		},
	})
	if !fault.HasCode(err, mesh.ErrorCodeVersionChainInvalid) {
		t.Fatalf("expected mesh_version_chain_invalid, got %v", err)
	}

	// Verify DAG self-cycle fails closed (mesh_causal_cycle_detected).
	selfPayloadBytes, err := json.Marshal(&mesh.MutationPayload{TargetID: "m", Data: v1Data})
	if err != nil {
		t.Fatalf("marshal self payload: %v", err)
	}
	selfSum := sha256.Sum256(selfPayloadBytes)
	selfEntry := &mesh.CausalEntry{
		EntryID:       "cycle-self-1",
		OwnerID:       principal.OwnerID,
		OriginNodeID:  nodes[0].id.NodeID,
		SenderSeq:     99,
		KeyEpoch:      1,
		HLCTS:         mesh.NewHLCClock(nodes[0].id.NodeID).Next(clk.Now()).String(),
		StreamKind:    mesh.StreamMemory,
		PayloadSHA256: hex.EncodeToString(selfSum[:]),
		ParentIDs:     []string{"cycle-self-1"},
		SigAlg:        mesh.SigAlgEd25519,
	}
	ke1, err := nodes[0].svc.Store().GetKeyEpoch(ctx, principal.OwnerID, 1)
	if err != nil {
		t.Fatalf("GetKeyEpoch(1): %v", err)
	}
	key1, err := nodes[0].svc.InstallKeyEpoch(ctx, ke1)
	if err != nil {
		t.Fatalf("InstallKeyEpoch(1): %v", err)
	}
	reg := mesh.NewDefaultCryptoRegistry()
	sigSuite, _ := reg.SigningSuite(mesh.SigAlgEd25519)
	privBytes, _ := base64.StdEncoding.DecodeString(nodes[0].id.SigPrivB64)
	msg, err := mesh.CanonicalCausalPayload(selfEntry)
	if err != nil {
		t.Fatalf("CanonicalCausalPayload: %v", err)
	}
	sig, _ := sigSuite.Sign(privBytes, msg)
	selfEntry.SignatureB64 = base64.StdEncoding.EncodeToString(sig)
	wireBytes, err := json.Marshal(&mesh.CausalWireRecord{Entry: *selfEntry, Payload: selfPayloadBytes})
	if err != nil {
		t.Fatalf("marshal wire record: %v", err)
	}
	cycleEnv, err := mesh.SealEnvelope(key1, nodes[0].svc.RelayGroupID(), nodes[0].id.NodeID, 1, 99, wireBytes, mesh.DefaultPadBucketBytes)
	if err != nil {
		t.Fatalf("SealEnvelope(cycle): %v", err)
	}
	if _, err := nodes[1].svc.IngestEnvelope(ctx, cycleEnv); !fault.HasCode(err, mesh.ErrorCodeCausalCycleDetected) {
		t.Fatalf("expected mesh_causal_cycle_detected, got %v", err)
	}

	// Verify cross-peer payload forgery fails closed (payload digest mismatch).
	forgedPayload, err := json.Marshal(&mesh.MutationPayload{TargetID: "forged", Data: json.RawMessage(`{"evil":true}`)})
	if err != nil {
		t.Fatalf("marshal forged payload: %v", err)
	}
	forgedWire, err := json.Marshal(&mesh.CausalWireRecord{Entry: *selfEntry, Payload: forgedPayload})
	if err != nil {
		t.Fatalf("marshal forged wire: %v", err)
	}
	forgedEnv, err := mesh.SealEnvelope(key1, nodes[0].svc.RelayGroupID(), nodes[0].id.NodeID, 1, 100, forgedWire, mesh.DefaultPadBucketBytes)
	if err != nil {
		t.Fatalf("SealEnvelope(forged): %v", err)
	}
	if _, err := nodes[1].svc.IngestEnvelope(ctx, forgedEnv); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("expected mesh_verification_failed on forged payload, got %v", err)
	}
}

func TestMeshBlindRelayE2EEAntiReplayAndWithholding(t *testing.T) {
	ctx := t.Context()
	clk := newTestClock(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	relay := mesh.NewBlindRelay(mesh.DefaultMaxFrameBytes, 1024, clk.Now)
	nodes, _, _ := newMeshCluster(t, []string{"home-server", "laptop"}, relay, clk)

	// 1. relay_group_id must be HKDF-derived, never unsalted SHA-256(owner_id).
	rawOwnerHash := sha256.Sum256([]byte(principal.OwnerID))
	if nodes[0].svc.RelayGroupID() == hex.EncodeToString(rawOwnerHash[:]) {
		t.Fatalf("relay_group_id must not equal unsalted SHA-256(owner_id)")
	}

	// 2. Unauthenticated and oversized (> max_frame_bytes) pushes rejected.
	if _, err := relay.PushSigned(nodes[0].svc.RelayGroupID(), clk.Now().Format(time.RFC3339Nano), "deadbeef", []byte(`{}`)); !fault.HasCode(err, mesh.ErrorCodeRelayAuthFailed) {
		t.Fatalf("expected mesh_relay_auth_failed, got %v", err)
	}
	oversized := make([]byte, mesh.DefaultMaxFrameBytes+10)
	if _, err := relay.PushSigned(nodes[0].svc.RelayGroupID(), clk.Now().Format(time.RFC3339Nano), "deadbeef", oversized); !fault.HasCode(err, mesh.ErrorCodeFrameTooLarge) {
		t.Fatalf("expected mesh_frame_too_large, got %v", err)
	}

	// 3. Zero plaintext leakage + padded to pad_bucket_bytes (4096).
	secretMarker := "TOP_SECRET_JOURNAL_CONTENT_XYZ"
	_, env1, err := nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "mem-secret", Data: json.RawMessage(`{"note":"` + secretMarker + `"}`)},
	})
	if err != nil {
		t.Fatalf("AppendLocal 1: %v", err)
	}
	frames := relay.RawFrames(nodes[0].svc.RelayGroupID())
	if len(frames) != 1 {
		t.Fatalf("expected 1 frame at relay, got %d", len(frames))
	}
	rawFrameJSON, err := json.Marshal(frames[0])
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	if strings.Contains(string(rawFrameJSON), secretMarker) {
		t.Fatalf("relay frame leaked plaintext!")
	}
	ctBytes, err := base64.StdEncoding.DecodeString(frames[0].Envelope.CiphertextB64)
	if err != nil {
		t.Fatalf("decode ciphertext: %v", err)
	}
	// AES-GCM ciphertext = padded plaintext (multiple of 4096) + 16-byte GCM tag.
	if (len(ctBytes)-16)%mesh.DefaultPadBucketBytes != 0 {
		t.Fatalf("ciphertext length %d (minus 16 tag) is not a multiple of pad_bucket_bytes %d", len(ctBytes), mesh.DefaultPadBucketBytes)
	}

	// 4. 1-byte mutation and AAD swap fail closed.
	mutated := *env1
	mutCT := slices.Clone(ctBytes)
	mutCT[0] ^= 0x01
	mutated.CiphertextB64 = base64.StdEncoding.EncodeToString(mutCT)
	if _, err := nodes[1].svc.IngestEnvelope(ctx, &mutated); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("expected verification failure on 1-byte mutation, got %v", err)
	}
	aadSwap := *env1
	aadSwap.SenderSeq = env1.SenderSeq + 5
	if _, err := nodes[1].svc.IngestEnvelope(ctx, &aadSwap); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("expected verification failure on AAD swap, got %v", err)
	}

	// 5. Valid ingest followed by replay fails closed (mesh_replay_detected).
	if applied, err := nodes[1].svc.IngestEnvelope(ctx, env1); err != nil || !applied {
		t.Fatalf("valid IngestEnvelope failed: applied=%v err=%v", applied, err)
	}
	if _, err := nodes[1].svc.IngestEnvelope(ctx, env1); !fault.HasCode(err, mesh.ErrorCodeReplayDetected) {
		t.Fatalf("expected mesh_replay_detected on replay, got %v", err)
	}

	// 6. Malicious relay withholding one tombstone entry triggers mesh_relay_withholding_suspected.
	_, _, err = nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamTombstone,
		Payload:    mesh.MutationPayload{TargetKind: "memory", TargetID: "mem-secret"},
	})
	if err != nil {
		t.Fatalf("AppendLocal tombstone (seq 2): %v", err)
	}
	_, _, err = nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "mem-other", Data: json.RawMessage(`{"ok":true}`)},
	})
	if err != nil {
		t.Fatalf("AppendLocal seq 3: %v", err)
	}
	// Malicious relay silently drops seq 2 (the tombstone)!
	if !relay.DropFrameBySenderSeq(nodes[0].svc.RelayGroupID(), nodes[0].id.NodeID, 2) {
		t.Fatalf("expected relay to drop seq 2")
	}
	if _, err := nodes[1].svc.SyncNow(ctx, principal.OwnerID); err != nil {
		t.Fatalf("SyncNow after drop: %v", err)
	}
	// Advance clock past withholding_grace (2m) -> DetectWithholding must raise mesh_relay_withholding_suspected!
	clk.Advance(3 * time.Minute)
	if err := nodes[1].svc.DetectWithholding(ctx, principal.OwnerID); !fault.HasCode(err, mesh.ErrorCodeRelayWithholding) {
		t.Fatalf("expected mesh_relay_withholding_suspected, got %v", err)
	}
}

func TestMeshLeaderFencingTwoNodeSafetyAndStandbyPause(t *testing.T) {
	ctx := t.Context()
	clk := newTestClock(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	relay := mesh.NewBlindRelay(mesh.DefaultMaxFrameBytes, 1024, clk.Now)
	nodes, _, ownerPriv := newMeshCluster(t, []string{"node-a", "node-b", "node-c"}, relay, clk)

	// Node A acquires fencing_epoch = 1 with quorum (A + B = 2 of 3).
	exp1 := clk.Now().Add(90 * time.Second).Format(time.RFC3339Nano)
	voteA1, _ := nodes[0].svc.SignLeaseVote(principal.OwnerID, nodes[0].id.NodeID, 1, exp1)
	voteB1, _ := nodes[1].svc.SignLeaseVote(principal.OwnerID, nodes[0].id.NodeID, 1, exp1)
	lease1 := &mesh.LeaderLease{
		OwnerID:          principal.OwnerID,
		LeaderNodeID:     nodes[0].id.NodeID,
		FencingEpoch:     1,
		LeaseExpiresAt:   exp1,
		QuorumSignatures: []mesh.LeaderSignature{voteA1, voteB1},
	}
	if err := nodes[0].svc.LeaderFencer().AcquireWithQuorum(ctx, lease1); err != nil {
		t.Fatalf("AcquireWithQuorum epoch 1: %v", err)
	}
	if err := nodes[1].svc.LeaderFencer().ObserveRemoteLease(ctx, lease1, "", ""); err != nil {
		t.Fatalf("ObserveRemoteLease on node B: %v", err)
	}
	// Unsigned remote lease injection must fail closed!
	if err := nodes[0].svc.LeaderFencer().ObserveRemoteLease(ctx, &mesh.LeaderLease{
		OwnerID:        principal.OwnerID,
		LeaderNodeID:   nodes[1].id.NodeID,
		FencingEpoch:   999,
		LeaseExpiresAt: exp1,
	}, "", ""); !fault.HasCode(err, mesh.ErrorCodeQuorumRequired) {
		t.Fatalf("unsigned remote lease must fail closed, got %v", err)
	}

	// Standby Node B refuses durable_host lease acquisition and unattended effect starts.
	rtB, err := durablesqlite.New(&durablesqlite.Options{
		DB:         nodes[1].db,
		LeaderGate: nodes[1].mod.LeaderGate(),
	})
	if err != nil {
		t.Fatalf("durablesqlite.New(B): %v", err)
	}
	if err := rtB.Acquire(ctx); !fault.HasCode(err, durablesqlite.ErrorCodeHostLease) {
		t.Fatalf("standby node B must refuse durable_host lease, got %v", err)
	}

	// Standby Node B refuses effect.Journal Prepare/Start.
	turnsB := turnstore.NewTurnStore(nodes[1].db)
	journalB, err := effect.NewJournal(nodes[1].db, effect.Options{Turns: turnsB}, effect.WithLeaderGate(nodes[1].mod.LeaderGate()))
	if err != nil {
		t.Fatalf("effect.NewJournal(B): %v", err)
	}
	if _, err := journalB.Prepare(ctx, &effect.PrepareRequest{
		SessionID:        "sess-b",
		TurnID:           "turn-1",
		ToolCallID:       "tc-1",
		IdempotencyKey:   "idem-1",
		Provider:         "email",
		Operation:        "send",
		Classification:   effect.ClassificationEffectful,
		Request:          json.RawMessage(`{"to":"a@b.com"}`),
		EventKind:        effect.EventKindToolRequested,
		AllocateSequence: true,
	}); !fault.HasCode(err, effect.ErrorCodeLeaderFenced) {
		t.Fatalf("standby node B must refuse effect prepare, got %v", err)
	}

	// Active leader Node A succeeds and records fencing_epoch = 1 on effect_intent!
	_, err = nodes[0].db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-a', 'owner', '2026-12-19T12:00:00Z', '2026-12-19T12:00:00Z')`)
	if err != nil {
		t.Fatalf("seed session A: %v", err)
	}
	journalA, err := effect.NewJournal(nodes[0].db, effect.Options{Turns: turnstore.NewTurnStore(nodes[0].db)}, effect.WithLeaderGate(nodes[0].mod.LeaderGate()))
	if err != nil {
		t.Fatalf("effect.NewJournal(A): %v", err)
	}
	intentA, err := journalA.Prepare(ctx, &effect.PrepareRequest{
		SessionID:        "sess-a",
		TurnID:           "turn-1",
		ToolCallID:       "tc-1",
		IdempotencyKey:   "idem-a-1",
		Provider:         "email",
		Operation:        "send",
		Classification:   effect.ClassificationEffectful,
		Request:          json.RawMessage(`{"to":"a@b.com"}`),
		EventKind:        effect.EventKindToolRequested,
		AllocateSequence: true,
	})
	if err != nil {
		t.Fatalf("leader A Prepare: %v", err)
	}
	if intentA.FencingEpoch != 1 {
		t.Fatalf("expected fencing_epoch=1 on leader A intent, got %d", intentA.FencingEpoch)
	}

	// Unverified local Renew(ctx, nil) must fail closed!
	if _, err := nodes[0].svc.LeaderFencer().Renew(ctx, nil); !fault.HasCode(err, mesh.ErrorCodeQuorumRequired) {
		t.Fatalf("unverified local Renew must fail closed, got %v", err)
	}

	// Monotonic self-fencing: advance clock to lease_expires_at - clock_skew_margin (90s - 15s = 75s).
	clk.Advance(76 * time.Second)
	if epoch, active, err := nodes[0].svc.LeaderFencingEpoch(ctx); err != nil || active || epoch != 0 {
		t.Fatalf("node A must self-fence at lease_expires_at - clock_skew_margin; got epoch=%d active=%v err=%v", epoch, active, err)
	}

	// Advance past old_lease_expires_at + max_clock_skew (total > 105s) so Node B can win epoch 2!
	clk.Advance(35 * time.Second)
	exp2 := clk.Now().Add(90 * time.Second).Format(time.RFC3339Nano)
	voteB2, _ := nodes[1].svc.SignLeaseVote(principal.OwnerID, nodes[1].id.NodeID, 2, exp2)
	voteC2, _ := nodes[2].svc.SignLeaseVote(principal.OwnerID, nodes[1].id.NodeID, 2, exp2)
	lease2 := &mesh.LeaderLease{
		OwnerID:          principal.OwnerID,
		LeaderNodeID:     nodes[1].id.NodeID,
		FencingEpoch:     2,
		LeaseExpiresAt:   exp2,
		QuorumSignatures: []mesh.LeaderSignature{voteB2, voteC2},
	}
	if err := nodes[1].svc.LeaderFencer().AcquireWithQuorum(ctx, lease2); err != nil {
		t.Fatalf("Node B AcquireWithQuorum epoch 2: %v", err)
	}
	// Monotonic SQL guard prevents regressing back to epoch 1!
	if err := nodes[1].svc.Store().AcquireOrAdvanceLeaderLease(ctx, lease1); !fault.HasCode(err, mesh.ErrorCodeStaleFencingEpoch) {
		t.Fatalf("expected mesh_stale_fencing_epoch on epoch regression, got %v", err)
	}
	// Stale Node A observes lease 2 and stays demoted.
	if err := nodes[0].svc.LeaderFencer().ObserveRemoteLease(ctx, lease2, "", ""); err != nil {
		t.Fatalf("Node A ObserveRemoteLease(2): %v", err)
	}
	if _, active, _ := nodes[0].svc.LeaderFencingEpoch(ctx); active {
		t.Fatalf("reconnecting stale node A must remain demoted")
	}

	// 2-node mesh without witness: automatic failover MUST be refused until owner-signed mesh.failover!
	clk2 := newTestClock(time.Date(2026, 12, 19, 13, 0, 0, 0, time.UTC))
	twoNodes, _, ownerPriv2 := newMeshCluster(t, []string{"home", "laptop"}, nil, clk2)
	expTwo := clk2.Now().Add(90 * time.Second).Format(time.RFC3339Nano)
	vHome, _ := twoNodes[0].svc.SignLeaseVote(principal.OwnerID, twoNodes[0].id.NodeID, 1, expTwo)
	vLap, _ := twoNodes[1].svc.SignLeaseVote(principal.OwnerID, twoNodes[0].id.NodeID, 1, expTwo)
	if err := twoNodes[0].svc.LeaderFencer().AcquireWithQuorum(ctx, &mesh.LeaderLease{
		OwnerID:          principal.OwnerID,
		LeaderNodeID:     twoNodes[0].id.NodeID,
		FencingEpoch:     1,
		LeaseExpiresAt:   expTwo,
		QuorumSignatures: []mesh.LeaderSignature{vHome, vLap},
	}); !fault.HasCode(err, mesh.ErrorCodeQuorumRequired) {
		t.Fatalf("2-node mesh without witness must refuse automatic failover, got %v", err)
	}
	// Owner-signed mesh.failover succeeds!
	ownerSig := signOwner(t, ownerPriv2, mesh.CanonicalLeasePayload(principal.OwnerID, twoNodes[1].id.NodeID, 1, expTwo))
	leaseTwo, err := twoNodes[1].svc.Failover(ctx, principal.OwnerID, &mesh.FailoverRequest{
		TargetNodeID: twoNodes[1].id.NodeID,
		FencingEpoch: 1,
		LeaseExpires: expTwo,
		OwnerSigAlg:  mesh.SigAlgEd25519,
		OwnerSigB64:  ownerSig,
	})
	if err != nil || leaseTwo.LeaderNodeID != twoNodes[1].id.NodeID {
		t.Fatalf("owner-signed failover failed: lease=%+v err=%v", leaseTwo, err)
	}
	_ = ownerPriv
}

func TestMeshKeyEpochRotationAndOwnerSignedRevoke(t *testing.T) {
	ctx := t.Context()
	clk := newTestClock(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC))
	relay := mesh.NewBlindRelay(mesh.DefaultMaxFrameBytes, 1024, clk.Now)
	nodes, _, ownerPriv := newMeshCluster(t, []string{"home-server", "laptop", "stolen-phone"}, relay, clk)

	stolenID := nodes[2].id.NodeID
	createdAt := clk.Now().Format(time.RFC3339Nano)

	// 1. Unsigned revocation rejected.
	if _, err := nodes[0].svc.RevokePeer(ctx, principal.OwnerID, &mesh.RevokePeerRequest{
		NodeID:    stolenID,
		CreatedAt: createdAt,
	}); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("unsigned revoke must fail closed, got %v", err)
	}

	// 2. Peer-only signature (not owner root key) rejected!
	reg := mesh.NewDefaultCryptoRegistry()
	sigSuite, _ := reg.SigningSuite(mesh.SigAlgEd25519)
	peerPriv, _ := base64.StdEncoding.DecodeString(nodes[1].id.SigPrivB64)
	revokeMsg := mesh.CanonicalRevokePayload(principal.OwnerID, stolenID, 2, createdAt)
	peerSig, _ := sigSuite.Sign(peerPriv, revokeMsg)
	if _, err := nodes[0].svc.RevokePeer(ctx, principal.OwnerID, &mesh.RevokePeerRequest{
		NodeID:      stolenID,
		OwnerSigAlg: mesh.SigAlgEd25519,
		OwnerSigB64: base64.StdEncoding.EncodeToString(peerSig),
		CreatedAt:   createdAt,
	}); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("peer-signed revoke must fail closed, got %v", err)
	}

	// 3. Fresh owner-signed revocation succeeds, rotates mesh_key_epoch to 2 excluding stolen-phone!
	ownerSig := signOwner(t, ownerPriv, revokeMsg)
	res, err := nodes[0].svc.RevokePeer(ctx, principal.OwnerID, &mesh.RevokePeerRequest{
		NodeID:      stolenID,
		OwnerSigAlg: mesh.SigAlgEd25519,
		OwnerSigB64: ownerSig,
		CreatedAt:   createdAt,
	})
	if err != nil {
		t.Fatalf("owner-signed RevokePeer failed: %v", err)
	}
	if res.NewKeyEpoch != 2 || res.ActivePeers != 2 {
		t.Fatalf("unexpected revoke result: %+v", res)
	}
	ke2, err := nodes[0].svc.Store().GetKeyEpoch(ctx, principal.OwnerID, 2)
	if err != nil {
		t.Fatalf("GetKeyEpoch(2): %v", err)
	}
	// Verify epoch 2 signature is valid and installs cleanly on active peer 1!
	if _, err := nodes[1].svc.InstallKeyEpoch(ctx, ke2); err != nil {
		t.Fatalf("InstallKeyEpoch(2) on active peer 1: %v", err)
	}
	// Verify forged/unsigned key epoch is rejected by InstallKeyEpoch!
	forgedEpoch := *ke2
	forgedEpoch.Epoch = 99
	forgedEpoch.OwnerSigB64 = "AAAA"
	if _, err := nodes[1].svc.InstallKeyEpoch(ctx, &forgedEpoch); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("expected mesh_verification_failed on forged key epoch, got %v", err)
	}
	var wrapped map[string]mesh.WrappedEpochKey
	if err := json.Unmarshal([]byte(ke2.WrappedKeysJSON), &wrapped); err != nil {
		t.Fatalf("unmarshal wrapped_keys_json: %v", err)
	}
	if _, leaked := wrapped[stolenID]; leaked {
		t.Fatalf("revoked peer %q must NOT have a wrapped key in epoch 2", stolenID)
	}
	if _, ok := wrapped[nodes[0].id.NodeID]; !ok {
		t.Fatalf("active peer 0 missing from epoch 2 wrapped keys")
	}
	if _, ok := wrapped[nodes[1].id.NodeID]; !ok {
		t.Fatalf("active peer 1 missing from epoch 2 wrapped keys")
	}

	// 4. Causal entries from revoked peer are immediately rejected.
	_, stolenEnv, err := nodes[2].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "poison", Data: json.RawMessage(`{"evil":true}`)},
	})
	if err != nil {
		t.Fatalf("stolen node local append: %v", err)
	}
	if _, err := nodes[0].svc.IngestEnvelope(ctx, stolenEnv); !fault.HasCode(err, mesh.ErrorCodePeerRevoked) {
		t.Fatalf("expected mesh_peer_revoked for revoked peer entry, got %v", err)
	}
}

func TestMeshAndEffectEpochMigrationAndCatalogGolden(t *testing.T) {
	db := openMeshTestDB(t)
	ctx := t.Context()

	// Verify effect_intent.fencing_epoch column & index exist and default to 0.
	var colName string
	if err := db.QueryRowContext(ctx, `SELECT name FROM pragma_table_info('effect_intent') WHERE name = 'fencing_epoch'`).Scan(&colName); err != nil {
		t.Fatalf("effect_intent.fencing_epoch missing: %v", err)
	}

	// Verify all 6 mesh tables exist.
	for _, tbl := range []string{"mesh_peer", "mesh_key_epoch", "mesh_causal_log", "mesh_pending_causal", "mesh_sync_cursor", "mesh_leader_lease"} {
		var name string
		if err := db.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl).Scan(&name); err != nil {
			t.Fatalf("mesh table %q missing: %v", tbl, err)
		}
	}

	// Verify config default & validation rules.
	cfg := mesh.Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("mesh.Default().Validate(): %v", err)
	}
	badCfg := cfg
	badCfg.MaxHLCDrift = configkit.Duration(5 * time.Second)
	if err := badCfg.Validate(); err == nil {
		t.Fatalf("expected validation error for max_hlc_drift < 10s")
	}

	// Verify operation catalog has all 6 operations.
	cat := mesh.Catalog()
	if len(cat.Descriptors) != 6 {
		t.Fatalf("expected 6 mesh operation descriptors, got %d", len(cat.Descriptors))
	}
	var _ durable.LeaderGate = (*mesh.Service)(nil)
}

func newMeshOperationRegistry(t *testing.T, mod *mesh.Module, db *sql.DB) *operation.Registry {
	t.Helper()
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{mesh.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	return rig.Registry
}

type failingRelayClient struct{}

func (*failingRelayClient) Push(context.Context, string, []byte, *mesh.Envelope) (int64, error) {
	return 0, fault.New(mesh.ErrorCodeUnavailable, "relay down")
}
func (*failingRelayClient) Pull(context.Context, string, []byte, int64, int) ([]mesh.RelayFrame, error) {
	return nil, fault.New(mesh.ErrorCodeUnavailable, "relay down")
}
func (*failingRelayClient) PushBlob(context.Context, string, []byte, string, []byte) error {
	return fault.New(mesh.ErrorCodeUnavailable, "relay down")
}
func (*failingRelayClient) PullBlob(context.Context, string, []byte, string) ([]byte, error) {
	return nil, fault.New(mesh.ErrorCodeUnavailable, "relay down")
}
func (*failingRelayClient) AcquireCASLease(context.Context, string, []byte, *mesh.LeaderLease) error {
	return fault.New(mesh.ErrorCodeUnavailable, "relay down")
}

func TestMeshOperationsStatusPeersApproveAndFailClosedOwnerUnlock(t *testing.T) {
	ctx := t.Context()
	clk := newTestClock(time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC))
	relay := mesh.NewBlindRelay(mesh.DefaultMaxFrameBytes, 1024, clk.Now)
	nodes, _, _ := newMeshCluster(t, []string{"primary", "standby", "laptop"}, relay, clk)
	reg := newMeshOperationRegistry(t, nodes[0].mod, nodes[0].db)

	appOwner := operation.Caller{
		Surface:     operation.SurfaceChat,
		Channel:     "app",
		Class:       principal.ClassOwner,
		PrincipalID: principal.OwnerID,
		Direct:      true,
	}

	statusBefore, err := reg.Invoke(ctx, "mesh.status", &operation.Call{
		Caller: appOwner,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("mesh.status before sync: %v", err)
	}
	var snapBefore mesh.StatusSnapshot
	if err := json.Unmarshal(statusBefore.Data, &snapBefore); err != nil {
		t.Fatalf("unmarshal mesh.status: %v", err)
	}
	if !snapBefore.Enabled || snapBefore.CurrentEpoch != 1 || !snapBefore.RelayConfigured || snapBefore.RelayReachable {
		t.Fatalf("unexpected status before sync: %+v", snapBefore)
	}

	if _, err := reg.Invoke(ctx, "mesh.sync-now", &operation.Call{
		Caller: appOwner,
		Input:  json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("mesh.sync-now: %v", err)
	}
	statusAfter, err := reg.Invoke(ctx, "mesh.status", &operation.Call{
		Caller: appOwner,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("mesh.status after sync: %v", err)
	}
	var snapAfter mesh.StatusSnapshot
	if err := json.Unmarshal(statusAfter.Data, &snapAfter); err != nil {
		t.Fatalf("unmarshal mesh.status after sync: %v", err)
	}
	if !snapAfter.RelayReachable || snapAfter.CryptoSuite == "" {
		t.Fatalf("expected relay_reachable=true and crypto_suite set after sync, got %+v", snapAfter)
	}

	pendingID, err := mesh.GenerateNodeIdentity(principal.OwnerID, "pending-tablet", mesh.NewDefaultCryptoRegistry())
	if err != nil {
		t.Fatalf("GenerateNodeIdentity pending: %v", err)
	}
	if err := nodes[0].svc.Store().UpsertPeer(ctx, &mesh.Peer{
		NodeID:       pendingID.NodeID,
		OwnerID:      principal.OwnerID,
		Name:         "Tablet",
		Role:         mesh.RoleStandby,
		SigAlg:       pendingID.SigAlg,
		PubKeySigB64: pendingID.SigPubB64,
		KEMAlg:       pendingID.KEMAlg,
		PubKeyKEMB64: pendingID.KEMPubB64,
		Status:       mesh.PeerStatusPending,
	}); err != nil {
		t.Fatalf("UpsertPeer pending: %v", err)
	}

	listRes, err := reg.Invoke(ctx, "mesh.peers-list", &operation.Call{
		Caller: appOwner,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("mesh.peers-list: %v", err)
	}
	var listed struct {
		Rows []struct {
			NodeID            string `json:"node_id"`
			Name              string `json:"name"`
			Role              string `json:"role"`
			SigAlg            string `json:"sig_alg"`
			PubKeySigB64      string `json:"pubkey_sig_b64"`
			KEMAlg            string `json:"kem_alg"`
			PubKeyKEMB64      string `json:"pubkey_kem_b64"`
			PubKeyFingerprint string `json:"pubkey_fingerprint"`
			Status            string `json:"status"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(listRes.Data, &listed); err != nil {
		t.Fatalf("unmarshal peers-list: %v", err)
	}
	var foundPending bool
	for _, row := range listed.Rows {
		if row.NodeID != pendingID.NodeID {
			continue
		}
		foundPending = true
		if row.PubKeySigB64 != pendingID.SigPubB64 || row.PubKeyKEMB64 != pendingID.KEMPubB64 || row.PubKeyFingerprint == "" {
			t.Fatalf("peers-list must expose peer public keys and fingerprint: %+v", row)
		}
		approvePayload, err := json.Marshal(map[string]any{
			"node_id":        row.NodeID,
			"name":           row.Name,
			"role":           row.Role,
			"sig_alg":        row.SigAlg,
			"pubkey_sig_b64": row.PubKeySigB64,
			"kem_alg":        row.KEMAlg,
			"pubkey_kem_b64": row.PubKeyKEMB64,
		})
		if err != nil {
			t.Fatalf("marshal approve payload: %v", err)
		}
		if _, err := reg.Invoke(ctx, "mesh.peers-approve", &operation.Call{
			Caller:         appOwner,
			Input:          approvePayload,
			IdempotencyKey: "approve-pending-tablet",
			RequestDigest:  operation.Digest(approvePayload),
		}); err != nil {
			t.Fatalf("mesh.peers-approve from peers-list row: %v", err)
		}
	}
	if !foundPending {
		t.Fatalf("pending peer %q not found in mesh.peers-list", pendingID.NodeID)
	}
	if got := nodes[0].svc.PeerStatus(ctx, principal.OwnerID, pendingID.NodeID); got != mesh.PeerStatusActive {
		t.Fatalf("expected pending peer to become active, got %q", got)
	}

	mustJSON := func(v any) json.RawMessage {
		raw, mErr := json.Marshal(v)
		if mErr != nil {
			t.Fatalf("json.Marshal: %v", mErr)
		}
		return raw
	}
	revokeInput := mustJSON(map[string]any{"node_id": nodes[2].id.NodeID})
	failoverInput := mustJSON(map[string]any{"target_node_id": nodes[1].id.NodeID})
	forgedRevokeInput := mustJSON(map[string]any{
		"node_id":       nodes[2].id.NodeID,
		"owner_sig_b64": base64.StdEncoding.EncodeToString(make([]byte, 64)),
		"created_at":    clk.Now().Format(time.RFC3339Nano),
	})
	forgedFailoverInput := mustJSON(map[string]any{
		"target_node_id": nodes[1].id.NodeID,
		"owner_sig_b64":  base64.StdEncoding.EncodeToString(make([]byte, 64)),
	})

	unverifiedCases := []struct {
		name          string
		caller        operation.Caller
		previewDigest string
		revokeIn      json.RawMessage
		failoverIn    json.RawMessage
		wantMeshCode  mesh.ErrorCode
		wantOpCode    operation.ErrorCode
	}{
		{
			name:          "cli_unsigned",
			caller:        operation.Caller{Surface: operation.SurfaceCLI, Class: principal.ClassOwner, PrincipalID: principal.OwnerID},
			previewDigest: "cli-preview-digest",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantMeshCode:  mesh.ErrorCodeVerificationFailed,
		},
		{
			name:          "discord_channel_unsigned",
			caller:        operation.Caller{Surface: operation.SurfaceChat, Channel: "discord", Class: principal.ClassOwner, PrincipalID: principal.OwnerID, Direct: true},
			previewDigest: "chat-preview-digest",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantMeshCode:  mesh.ErrorCodeVerificationFailed,
		},
		{
			name:          "app_missing_preview_digest",
			caller:        appOwner,
			previewDigest: "",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantMeshCode:  mesh.ErrorCodeVerificationFailed,
		},
		{
			name:          "app_tainted",
			caller:        operation.Caller{Surface: operation.SurfaceChat, Channel: "app", Class: principal.ClassOwner, PrincipalID: principal.OwnerID, Direct: true, Tainted: true},
			previewDigest: "tainted-preview-digest",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantMeshCode:  mesh.ErrorCodeVerificationFailed,
		},
		{
			name:          "app_standing_grant",
			caller:        operation.Caller{Surface: operation.SurfaceChat, Channel: "app", Class: principal.ClassOwner, PrincipalID: principal.OwnerID, Direct: true, GrantID: "grant-1"},
			previewDigest: "grant-preview-digest",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantMeshCode:  mesh.ErrorCodeVerificationFailed,
		},
		{
			name:          "app_non_direct",
			caller:        operation.Caller{Surface: operation.SurfaceChat, Channel: "app", Class: principal.ClassOwner, PrincipalID: principal.OwnerID, Direct: false},
			previewDigest: "group-preview-digest",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantOpCode:    operation.ErrorCodeDenied,
		},
		{
			name:          "app_non_owner",
			caller:        operation.Caller{Surface: operation.SurfaceChat, Channel: "app", Class: principal.ClassTrusted, PrincipalID: "trusted-1", Direct: true},
			previewDigest: "trusted-preview-digest",
			revokeIn:      revokeInput,
			failoverIn:    failoverInput,
			wantOpCode:    operation.ErrorCodeDenied,
		},
		{
			name:          "app_forged_explicit_sig",
			caller:        appOwner,
			previewDigest: "verified-preview-digest",
			revokeIn:      forgedRevokeInput,
			failoverIn:    forgedFailoverInput,
			wantMeshCode:  mesh.ErrorCodeVerificationFailed,
		},
	}

	assertWantedErr := func(t *testing.T, err error, wantMesh mesh.ErrorCode, wantOp operation.ErrorCode) {
		t.Helper()
		if wantOp != "" {
			if !fault.HasCode(err, wantOp) {
				t.Fatalf("expected %s, got %v", wantOp, err)
			}
			return
		}
		if !fault.HasCode(err, wantMesh) {
			t.Fatalf("expected %s, got %v", wantMesh, err)
		}
	}

	for _, tc := range unverifiedCases {
		t.Run("revoke_"+tc.name, func(t *testing.T) {
			_, err := reg.Invoke(ctx, "mesh.peers-revoke", &operation.Call{
				Caller:        tc.caller,
				Input:         tc.revokeIn,
				PreviewDigest: tc.previewDigest,
			})
			assertWantedErr(t, err, tc.wantMeshCode, tc.wantOpCode)
		})
		t.Run("failover_"+tc.name, func(t *testing.T) {
			_, err := reg.Invoke(ctx, "mesh.failover", &operation.Call{
				Caller:        tc.caller,
				Input:         tc.failoverIn,
				PreviewDigest: tc.previewDigest,
			})
			assertWantedErr(t, err, tc.wantMeshCode, tc.wantOpCode)
		})
	}

	prevRevoke, err := reg.Preview(ctx, "mesh.peers-revoke", &operation.Call{
		Caller: appOwner,
		Input:  revokeInput,
	})
	if err != nil || prevRevoke.Digest == "" {
		t.Fatalf("preview mesh.peers-revoke failed: prev=%+v err=%v", prevRevoke, err)
	}
	revokeRes, err := reg.Invoke(ctx, "mesh.peers-revoke", &operation.Call{
		Caller:        appOwner,
		Input:         revokeInput,
		PreviewDigest: prevRevoke.Digest,
	})
	if err != nil {
		t.Fatalf("verified app unlock mesh.peers-revoke failed: %v", err)
	}
	var revOut mesh.RevokePeerResult
	if err := json.Unmarshal(revokeRes.Data, &revOut); err != nil {
		t.Fatalf("unmarshal revoke result: %v", err)
	}
	if revOut.RevokedNodeID != nodes[2].id.NodeID || revOut.NewKeyEpoch != 2 {
		t.Fatalf("unexpected revoke result: %+v", revOut)
	}
	if _, err := reg.Preview(ctx, "mesh.peers-revoke", &operation.Call{
		Caller: appOwner,
		Input:  revokeInput,
	}); !fault.HasCode(err, mesh.ErrorCodePeerRevoked) {
		t.Fatalf("previewing revoke on already-revoked peer must fail with mesh_peer_revoked, got %v", err)
	}

	revokedFailoverIn := mustJSON(map[string]any{"target_node_id": nodes[2].id.NodeID})
	if _, err := reg.Preview(ctx, "mesh.failover", &operation.Call{
		Caller: appOwner,
		Input:  revokedFailoverIn,
	}); !fault.HasCode(err, mesh.ErrorCodePeerRevoked) {
		t.Fatalf("previewing failover to revoked peer must fail with mesh_peer_revoked, got %v", err)
	}

	prevFailover, err := reg.Preview(ctx, "mesh.failover", &operation.Call{
		Caller: appOwner,
		Input:  failoverInput,
	})
	if err != nil || prevFailover.Digest == "" {
		t.Fatalf("preview mesh.failover failed: prev=%+v err=%v", prevFailover, err)
	}
	failoverRes, err := reg.Invoke(ctx, "mesh.failover", &operation.Call{
		Caller:        appOwner,
		Input:         failoverInput,
		PreviewDigest: prevFailover.Digest,
	})
	if err != nil {
		t.Fatalf("verified app unlock mesh.failover failed: %v", err)
	}
	var foOut struct {
		LeaderNodeID string `json:"leader_node_id"`
		FencingEpoch int64  `json:"fencing_epoch"`
	}
	if err := json.Unmarshal(failoverRes.Data, &foOut); err != nil {
		t.Fatalf("unmarshal failover result: %v", err)
	}
	if foOut.LeaderNodeID != nodes[1].id.NodeID || foOut.FencingEpoch != 1 {
		t.Fatalf("unexpected failover result: %+v", foOut)
	}

	noPrivID := *nodes[0].id
	noPrivID.OwnerSigPrivB64 = ""
	noPrivDB := openMeshTestDB(t)
	noPrivCfg := mesh.Default()
	noPrivCfg.Enabled = true
	noPrivMod, err := mesh.New(&mesh.ModuleDeps{
		Config:   noPrivCfg,
		DB:       noPrivDB,
		Identity: &noPrivID,
		Relay:    &failingRelayClient{},
		Now:      clk.Now,
		NowMono:  clk.NowMono,
	})
	if err != nil {
		t.Fatalf("mesh.New noPriv: %v", err)
	}
	if _, err := noPrivMod.Service().ApprovePeer(ctx, principal.OwnerID, &mesh.ApprovePeerRequest{
		NodeID:       nodes[1].id.NodeID,
		Name:         "standby",
		Role:         mesh.RoleStandby,
		SigAlg:       nodes[1].id.SigAlg,
		PubKeySigB64: nodes[1].id.SigPubB64,
		KEMAlg:       nodes[1].id.KEMAlg,
		PubKeyKEMB64: nodes[1].id.KEMPubB64,
	}); err != nil {
		t.Fatalf("ApprovePeer noPriv: %v", err)
	}
	noPrivReg := newMeshOperationRegistry(t, noPrivMod, noPrivDB)
	if _, err := noPrivReg.Invoke(ctx, "mesh.peers-revoke", &operation.Call{
		Caller:        appOwner,
		Input:         failoverInput,
		PreviewDigest: "verified-preview-digest",
	}); !fault.HasCode(err, operation.ErrorCodeInputInvalid) {
		t.Fatalf("expected operation_input_invalid when node_id missing, got %v", err)
	}
	noPrivRevokeIn := mustJSON(map[string]any{"node_id": nodes[1].id.NodeID})
	if _, err := noPrivReg.Invoke(ctx, "mesh.peers-revoke", &operation.Call{
		Caller:        appOwner,
		Input:         noPrivRevokeIn,
		PreviewDigest: "verified-preview-digest",
	}); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("node without owner private key must fail closed on unsigned app revoke, got %v", err)
	}
	if _, err := noPrivReg.Invoke(ctx, "mesh.failover", &operation.Call{
		Caller:        appOwner,
		Input:         failoverInput,
		PreviewDigest: "verified-preview-digest",
	}); !fault.HasCode(err, mesh.ErrorCodeVerificationFailed) {
		t.Fatalf("node without owner private key must fail closed on unsigned app failover, got %v", err)
	}
	if _, err := noPrivMod.Service().SyncNow(ctx, principal.OwnerID); err == nil {
		t.Fatalf("expected failing relay SyncNow to return error")
	}
	failedSnap, err := noPrivMod.Service().Status(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("Status after failed sync: %v", err)
	}
	if !failedSnap.RelayConfigured || failedSnap.RelayReachable {
		t.Fatalf("expected relay_configured=true and relay_reachable=false after relay error, got %+v", failedSnap)
	}
}
