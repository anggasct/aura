package mesh_test

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/platform/configkit"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestMeshModuleBootRestartAndLeaseRenewal(t *testing.T) {
	db := openMeshTestDB(t)
	dataRoot := t.TempDir()
	ctx := t.Context()

	_, err := db.ExecContext(ctx, `INSERT INTO session (id, owner_id, created_at, updated_at) VALUES ('sess-boot', 'owner', '2026-12-21T00:00:00Z', '2026-12-21T00:00:00Z')`)
	if err != nil {
		t.Fatalf("seed session: %v", err)
	}

	synctest.Test(t, func(t *testing.T) {
		runCtx := t.Context()
		cfg := mesh.Default()
		cfg.Enabled = true
		cfg.NodeName = "primary-station"
		cfg.Role = mesh.RolePrimary
		cfg.LeaderLeaseTTL = configkit.Duration(90 * time.Second)
		cfg.ClockSkewMargin = configkit.Duration(15 * time.Second)
		cfg.MaxClockSkew = configkit.Duration(15 * time.Second)
		cfg.SyncInterval = configkit.Duration(30 * time.Second)

		mod1, err := mesh.New(&mesh.ModuleDeps{
			Config:   cfg,
			DataRoot: dataRoot,
			DB:       db,
		})
		if err != nil {
			t.Fatalf("mesh.New(1): %v", err)
		}

		ctx1, cancel1 := context.WithCancel(runCtx)
		done1 := make(chan struct{})
		go func() {
			defer close(done1)
			mod1.Run(ctx1)
		}()
		synctest.Wait()

		ke, err := mod1.Store().LatestKeyEpoch(runCtx, principal.OwnerID)
		if err != nil || ke.Epoch != 1 {
			t.Fatalf("expected bootstrapped key epoch 1, got ke=%+v err=%v", ke, err)
		}
		epoch, active, err := mod1.Service().LeaderFencingEpoch(runCtx)
		if err != nil || !active || epoch != 1 {
			t.Fatalf("expected active leader epoch 1 on boot, got epoch=%d active=%v err=%v", epoch, active, err)
		}

		rt1, err := durablesqlite.New(&durablesqlite.Options{
			DB:         db,
			LeaderGate: mod1.LeaderGate(),
		})
		if err != nil {
			t.Fatalf("durablesqlite.New(1): %v", err)
		}
		if err := rt1.Acquire(runCtx); err != nil {
			t.Fatalf("durable host Acquire failed on primary leader: %v", err)
		}
		stopRt1Ctx, cancelRt1 := context.WithCancel(runCtx)
		cancelRt1()
		if err := rt1.Run(stopRt1Ctx); err != nil {
			t.Fatalf("durable host stop(1): %v", err)
		}

		journal1, err := effect.NewJournal(db, effect.Options{Turns: turnstore.NewTurnStore(db)}, effect.WithLeaderGate(mod1.LeaderGate()))
		if err != nil {
			t.Fatalf("effect.NewJournal(1): %v", err)
		}
		intent1, err := journal1.Prepare(runCtx, &effect.PrepareRequest{
			SessionID:        "sess-boot",
			TurnID:           "turn-boot-1",
			ToolCallID:       "tc-boot-1",
			IdempotencyKey:   "idem-boot-1",
			Provider:         "email",
			Operation:        "send",
			Classification:   effect.ClassificationEffectful,
			Request:          json.RawMessage(`{"to":"owner@example.com"}`),
			EventKind:        effect.EventKindToolRequested,
			AllocateSequence: true,
		})
		if err != nil {
			t.Fatalf("effect Prepare on boot leader: %v", err)
		}
		if intent1.FencingEpoch != 1 {
			t.Fatalf("expected fencing_epoch=1, got %d", intent1.FencingEpoch)
		}

		initialLease, err := mod1.Store().GetLeaderLease(runCtx, principal.OwnerID)
		if err != nil {
			t.Fatalf("GetLeaderLease initial: %v", err)
		}
		initialExp, err := time.Parse(time.RFC3339Nano, initialLease.LeaseExpiresAt)
		if err != nil {
			t.Fatalf("parse initial lease expiry: %v", err)
		}

		for range 4 {
			time.Sleep(35 * time.Second)
			synctest.Wait()
		}

		epoch, active, err = mod1.Service().LeaderFencingEpoch(runCtx)
		if err != nil || !active || epoch != 1 {
			t.Fatalf("leader lease did not stay alive across LeaderLeaseTTL: epoch=%d active=%v err=%v", epoch, active, err)
		}
		renewedLease, err := mod1.Store().GetLeaderLease(runCtx, principal.OwnerID)
		if err != nil {
			t.Fatalf("GetLeaderLease renewed: %v", err)
		}
		renewedExp, err := time.Parse(time.RFC3339Nano, renewedLease.LeaseExpiresAt)
		if err != nil {
			t.Fatalf("parse renewed lease expiry: %v", err)
		}
		if !renewedExp.After(initialExp) {
			t.Fatalf("expected renewed lease expiry %s > initial %s", renewedExp, initialExp)
		}

		cancel1()
		<-done1

		mod2, err := mesh.New(&mesh.ModuleDeps{
			Config:   cfg,
			DataRoot: dataRoot,
			DB:       db,
		})
		if err != nil {
			t.Fatalf("mesh.New(2): %v", err)
		}
		if err := mod2.Bootstrap(runCtx); err != nil {
			t.Fatalf("mod2.Bootstrap (fast restart): %v", err)
		}
		epoch, active, err = mod2.Service().LeaderFencingEpoch(runCtx)
		if err != nil || !active || epoch != 1 {
			t.Fatalf("expected re-hydrated active leader epoch 1 after fast restart, got epoch=%d active=%v err=%v", epoch, active, err)
		}
		if _, _, err := mod2.Service().AppendLocal(runCtx, principal.OwnerID, &mesh.AppendRequest{
			StreamKind: mesh.StreamMemory,
			Payload:    mesh.MutationPayload{TargetID: "mem-restart", Data: json.RawMessage(`{"ok":true}`)},
		}); err != nil {
			t.Fatalf("AppendLocal after restart failed: %v", err)
		}

		rt2, err := durablesqlite.New(&durablesqlite.Options{
			DB:         db,
			LeaderGate: mod2.LeaderGate(),
		})
		if err != nil {
			t.Fatalf("durablesqlite.New(2): %v", err)
		}
		if err := rt2.Acquire(runCtx); err != nil {
			t.Fatalf("durable host Acquire failed after restart: %v", err)
		}
		stopRt2Ctx, cancelRt2 := context.WithCancel(runCtx)
		cancelRt2()
		if err := rt2.Run(stopRt2Ctx); err != nil {
			t.Fatalf("durable host stop(2): %v", err)
		}

		time.Sleep(120 * time.Second)
		synctest.Wait()

		mod3, err := mesh.New(&mesh.ModuleDeps{
			Config:   cfg,
			DataRoot: dataRoot,
			DB:       db,
		})
		if err != nil {
			t.Fatalf("mesh.New(3): %v", err)
		}
		if err := mod3.Bootstrap(runCtx); err != nil {
			t.Fatalf("mod3.Bootstrap (cold restart): %v", err)
		}
		epoch, active, err = mod3.Service().LeaderFencingEpoch(runCtx)
		if err != nil || !active || epoch != 2 {
			t.Fatalf("expected re-acquired active leader epoch 2 after cold restart, got epoch=%d active=%v err=%v", epoch, active, err)
		}

		standbyCfg := cfg
		standbyCfg.NodeName = "standby-laptop"
		standbyCfg.Role = mesh.RoleStandby
		standbyMod, err := mesh.New(&mesh.ModuleDeps{
			Config:   standbyCfg,
			DataRoot: t.TempDir(),
			DB:       db,
		})
		if err != nil {
			t.Fatalf("mesh.New(standby): %v", err)
		}
		if err := standbyMod.Bootstrap(runCtx); err != nil {
			t.Fatalf("standbyMod.Bootstrap: %v", err)
		}
		if _, standbyActive, err := standbyMod.Service().LeaderFencingEpoch(runCtx); err != nil || standbyActive {
			t.Fatalf("standby must remain demoted when primary holds lease, got active=%v err=%v", standbyActive, err)
		}
	})
}

func TestMeshSyncNowQuarantinesPoisonFramesAndPersistsProgress(t *testing.T) {
	ctx := t.Context()
	clk := newTestClock(time.Date(2026, 12, 21, 19, 0, 0, 0, time.UTC))
	relay := mesh.NewBlindRelay(mesh.DefaultMaxFrameBytes, 1024, clk.Now)
	nodes, _, _ := newMeshCluster(t, []string{"primary", "standby"}, relay, clk)

	groupID := nodes[0].svc.RelayGroupID()
	authKey := nodes[0].svc.RelayAuthKey()
	epochKey, err := mesh.GenerateRandomKey()
	if err != nil {
		t.Fatalf("GenerateRandomKey: %v", err)
	}
	ke2, err := nodes[0].svc.BootstrapKeyEpoch(ctx, 2, epochKey, "", "")
	if err != nil {
		t.Fatalf("BootstrapKeyEpoch(2): %v", err)
	}
	if _, err := nodes[1].svc.InstallKeyEpoch(ctx, ke2); err != nil {
		t.Fatalf("InstallKeyEpoch(2): %v", err)
	}

	entry1, _, err := nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "mem-valid-1", Data: json.RawMessage(`{"step":1}`)},
	})
	if err != nil {
		t.Fatalf("AppendLocal valid 1: %v", err)
	}

	pushRawFrame := func(env *mesh.Envelope) {
		t.Helper()
		raw, mErr := json.Marshal(env)
		if mErr != nil {
			t.Fatalf("marshal poison envelope: %v", mErr)
		}
		ts := clk.Now().UTC().Format(time.RFC3339Nano)
		sum := sha256.Sum256(raw)
		mac := mesh.ComputeRelayRequestHMAC(authKey, groupID, http.MethodPost, "/v1/groups/"+groupID+"/frames", ts, hex.EncodeToString(sum[:]))
		if _, pErr := relay.PushSigned(groupID, ts, mac, raw); pErr != nil {
			t.Fatalf("PushSigned poison frame: %v", pErr)
		}
	}

	pushRawFrame(&mesh.Envelope{
		Version:       mesh.EnvelopeVersionV1,
		RelayGroupID:  groupID,
		SenderNodeID:  nodes[0].id.NodeID,
		KeyEpoch:      2,
		SenderSeq:     100,
		NonceB64:      base64.StdEncoding.EncodeToString(make([]byte, 12)),
		CiphertextB64: base64.StdEncoding.EncodeToString([]byte("forged-ciphertext-payload-invalid-tag")),
	})

	malformedJSONEnv, err := mesh.SealEnvelope(epochKey, groupID, nodes[0].id.NodeID, 2, 101, []byte("{not-valid-json"), mesh.DefaultPadBucketBytes)
	if err != nil {
		t.Fatalf("SealEnvelope malformed JSON: %v", err)
	}
	pushRawFrame(malformedJSONEnv)

	reg := mesh.NewDefaultCryptoRegistry()
	sigSuite, _ := reg.SigningSuite(nodes[0].id.SigAlg)
	sigPriv, _ := base64.StdEncoding.DecodeString(nodes[0].id.SigPrivB64)

	signAndSeal := func(entry *mesh.CausalEntry, payload mesh.MutationPayload) *mesh.Envelope {
		t.Helper()
		payloadBytes, mErr := json.Marshal(&payload)
		if mErr != nil {
			t.Fatalf("marshal payload: %v", mErr)
		}
		pSum := sha256.Sum256(payloadBytes)
		entry.PayloadSHA256 = hex.EncodeToString(pSum[:])
		entry.SigAlg = nodes[0].id.SigAlg
		signMsg, cErr := mesh.CanonicalCausalPayload(entry)
		if cErr != nil {
			t.Fatalf("CanonicalCausalPayload: %v", cErr)
		}
		sig, sErr := sigSuite.Sign(sigPriv, signMsg)
		if sErr != nil {
			t.Fatalf("Sign: %v", sErr)
		}
		entry.SignatureB64 = base64.StdEncoding.EncodeToString(sig)
		wire, wErr := json.Marshal(&mesh.CausalWireRecord{Entry: *entry, Payload: payloadBytes})
		if wErr != nil {
			t.Fatalf("marshal wire record: %v", wErr)
		}
		env, envErr := mesh.SealEnvelope(epochKey, groupID, entry.OriginNodeID, entry.KeyEpoch, entry.SenderSeq, wire, mesh.DefaultPadBucketBytes)
		if envErr != nil {
			t.Fatalf("SealEnvelope: %v", envErr)
		}
		return env
	}

	driftedHLC := mesh.HLC{
		Physical: clk.Now().Add(10 * time.Minute),
		Counter:  0,
		NodeID:   nodes[0].id.NodeID,
	}.String()
	pushRawFrame(signAndSeal(&mesh.CausalEntry{
		EntryID:      "poison-drift-102",
		OwnerID:      principal.OwnerID,
		OriginNodeID: nodes[0].id.NodeID,
		SenderSeq:    102,
		KeyEpoch:     2,
		HLCTS:        driftedHLC,
		StreamKind:   mesh.StreamMemory,
		ParentIDs:    []string{},
	}, mesh.MutationPayload{TargetID: "mem-drift", Data: json.RawMessage(`{"bad":true}`)}))

	cycleHLC := mesh.HLC{
		Physical: clk.Now().Add(time.Second),
		Counter:  0,
		NodeID:   nodes[0].id.NodeID,
	}.String()
	pushRawFrame(signAndSeal(&mesh.CausalEntry{
		EntryID:      "poison-cycle-103",
		OwnerID:      principal.OwnerID,
		OriginNodeID: nodes[0].id.NodeID,
		SenderSeq:    103,
		KeyEpoch:     2,
		HLCTS:        cycleHLC,
		StreamKind:   mesh.StreamMemory,
		ParentIDs:    []string{"poison-cycle-103"},
	}, mesh.MutationPayload{TargetID: "mem-cycle", Data: json.RawMessage(`{"bad":true}`)}))

	entry2, _, err := nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "mem-valid-2", Data: json.RawMessage(`{"step":2}`)},
		ParentIDs:  []string{entry1.EntryID},
	})
	if err != nil {
		t.Fatalf("AppendLocal valid 2: %v", err)
	}

	syncRes, err := nodes[1].svc.SyncNow(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("SyncNow stalled on poison frames: %v", err)
	}
	if syncRes.PulledFrames != 6 || syncRes.AppliedCount != 2 || syncRes.LastRelaySeq != 6 {
		t.Fatalf("unexpected SyncResult after poison quarantine: %+v", syncRes)
	}
	snap := nodes[1].svc.MergeState().Snapshot()
	if _, ok := snap.LWW[mesh.StreamMemory+":mem-valid-1"]; !ok {
		t.Fatalf("missing mem-valid-1 after SyncNow")
	}
	if _, ok := snap.LWW[mesh.StreamMemory+":mem-valid-2"]; !ok {
		t.Fatalf("missing mem-valid-2 after SyncNow")
	}
	if _, ok := snap.LWW[mesh.StreamMemory+":mem-drift"]; ok {
		t.Fatalf("drifted poison frame must not be applied")
	}
	if _, ok := snap.LWW[mesh.StreamMemory+":mem-cycle"]; ok {
		t.Fatalf("cyclic poison frame must not be applied")
	}

	secondRes, err := nodes[1].svc.SyncNow(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("second SyncNow failed: %v", err)
	}
	if secondRes.PulledFrames != 0 || secondRes.LastRelaySeq != 6 {
		t.Fatalf("expected cursor to stay past quarantined frames, got %+v", secondRes)
	}

	_, _, err = nodes[0].svc.AppendLocal(ctx, principal.OwnerID, &mesh.AppendRequest{
		StreamKind: mesh.StreamMemory,
		Payload:    mesh.MutationPayload{TargetID: "mem-valid-3", Data: json.RawMessage(`{"step":3}`)},
		ParentIDs:  []string{entry2.EntryID},
	})
	if err != nil {
		t.Fatalf("AppendLocal valid 3: %v", err)
	}
	pushRawFrame(&mesh.Envelope{
		Version:       mesh.EnvelopeVersionV1,
		RelayGroupID:  groupID,
		SenderNodeID:  nodes[0].id.NodeID,
		KeyEpoch:      99,
		SenderSeq:     200,
		NonceB64:      base64.StdEncoding.EncodeToString(make([]byte, 12)),
		CiphertextB64: base64.StdEncoding.EncodeToString([]byte("future-epoch")),
	})

	if _, err := nodes[1].svc.SyncNow(ctx, principal.OwnerID); !fault.HasCode(err, mesh.ErrorCodeNotFound) {
		t.Fatalf("expected transient ErrorCodeNotFound for future epoch 99, got %v", err)
	}
	cur, err := nodes[1].svc.Store().GetSyncCursor(ctx, nodes[1].id.NodeID)
	if err != nil {
		t.Fatalf("GetSyncCursor: %v", err)
	}
	if cur.LastRelaySeq != 7 {
		t.Fatalf("expected persisted LastRelaySeq=7 past valid frame 3 before transient error at seq 8, got %d", cur.LastRelaySeq)
	}
	if _, ok := nodes[1].svc.MergeState().Snapshot().LWW[mesh.StreamMemory+":mem-valid-3"]; !ok {
		t.Fatalf("expected mem-valid-3 applied before transient error")
	}
}

func TestMeshEnrollFailsClosedWhenDisabled(t *testing.T) {
	db := openMeshTestDB(t)
	cfg := mesh.Default()
	cfg.Enabled = false
	mod, err := mesh.New(&mesh.ModuleDeps{
		Config:   cfg,
		DataRoot: t.TempDir(),
		DB:       db,
	})
	if err != nil {
		t.Fatalf("mesh.New(disabled): %v", err)
	}
	if mod.Service().Enabled() {
		t.Fatalf("expected Service.Enabled() == false")
	}

	pubSig, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	kemPriv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("X25519: %v", err)
	}
	pubSigB64 := base64.StdEncoding.EncodeToString(pubSig)
	pubKEMB64 := base64.StdEncoding.EncodeToString(kemPriv.PublicKey().Bytes())

	if err := mod.Service().ValidateEnrollRequest(
		t.Context(),
		principal.OwnerID,
		"standby-disabled-1",
		mesh.SigAlgEd25519,
		pubSigB64,
		mesh.KEMAlgX25519,
		pubKEMB64,
	); !fault.HasCode(err, mesh.ErrorCodeDisabled) {
		t.Fatalf("expected mesh_disabled from ValidateEnrollRequest, got %v", err)
	}

	if _, err := mod.Service().EnrollStandbyPeerWithBootstrap(t.Context(), principal.OwnerID, &mesh.ApprovePeerRequest{
		NodeID:       "standby-disabled-1",
		Name:         "Disabled Standby",
		Role:         mesh.RoleStandby,
		SigAlg:       mesh.SigAlgEd25519,
		PubKeySigB64: pubSigB64,
		KEMAlg:       mesh.KEMAlgX25519,
		PubKeyKEMB64: pubKEMB64,
	}); !fault.HasCode(err, mesh.ErrorCodeDisabled) {
		t.Fatalf("expected mesh_disabled from EnrollStandbyPeerWithBootstrap, got %v", err)
	}
}

func TestMeshBlindRelayHMACCanonicalVector(t *testing.T) {
	groupRoot := make([]byte, 32)
	for i := range 32 {
		groupRoot[i] = byte(i + 1)
	}
	relayGroupID, err := mesh.DeriveRelayGroupID(groupRoot, "owner")
	if err != nil {
		t.Fatalf("DeriveRelayGroupID: %v", err)
	}
	relayAuthKey, err := mesh.DeriveRelayAuthKey(groupRoot, "owner")
	if err != nil {
		t.Fatalf("DeriveRelayAuthKey: %v", err)
	}

	const (
		expectedGroupID = "7af3c0b546da806d4d12337a99ffefc905c2297a31a3fbd195a5406a8a9437c6"
		expectedHMAC    = "1fd89b511ffc794e319f4ff5ba23d3ddec3501050d4f29cabe53397788f3592a"
	)
	if relayGroupID != expectedGroupID {
		t.Fatalf("unexpected relayGroupID: got %q want %q", relayGroupID, expectedGroupID)
	}
	ts := time.UnixMilli(1797879600123).UTC().Format(time.RFC3339Nano)
	if ts != "2026-12-21T19:00:00.123Z" {
		t.Fatalf("unexpected RFC3339Nano timestamp %q", ts)
	}
	emptyBodyHash := sha256.Sum256(nil)
	bodySHA := hex.EncodeToString(emptyBodyHash[:])
	path := "/v1/groups/" + relayGroupID + "/frames?since=42&limit=512"
	mac := mesh.ComputeRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodGet, path, ts, bodySHA)
	if mac != expectedHMAC {
		t.Fatalf("unexpected canonical HMAC: got %q want %q", mac, expectedHMAC)
	}
	if !mesh.VerifyRelayRequestHMAC(relayAuthKey, relayGroupID, http.MethodGet, path, ts, bodySHA, mac) {
		t.Fatalf("VerifyRelayRequestHMAC failed for canonical pull request")
	}
}
