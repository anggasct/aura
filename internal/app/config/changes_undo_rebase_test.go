package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

type refModelState struct {
	ownerName string
	timezone  string
	logLevel  string
	budget    int64
	agents    map[string]map[string]any
	webhooks  map[string]map[string]any
}

func cloneRefState(s refModelState) refModelState {
	cp := s
	cp.agents = make(map[string]map[string]any, len(s.agents))
	for k, v := range s.agents {
		cp.agents[k] = cloneAnyMap(v)
	}
	cp.webhooks = make(map[string]map[string]any, len(s.webhooks))
	for k, v := range s.webhooks {
		cp.webhooks[k] = cloneAnyMap(v)
	}
	return cp
}

func refAgentSlice(m map[string]map[string]any) []any {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, cloneAnyMap(m[k]))
	}
	return out
}

func TestPerChangeUndoRandomized50StepSequenceAgainstReferenceModel(t *testing.T) {
	t.Parallel()

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)
	ctx := t.Context()

	rng := mathrand.New(mathrand.NewPCG(20261227, 99))
	ref := refModelState{
		ownerName: "",
		timezone:  "",
		logLevel:  "info",
		budget:    10000000,
		agents:    map[string]map[string]any{},
		webhooks:  map[string]map[string]any{},
	}

	type opRecord struct {
		rev         int64
		touchedKeys []string
		undoApply   func(st *refModelState)
	}
	var history []opRecord
	var activeRev int64

	names := []string{"Ada", "Grace", "Linus", "Ken", "Rob", "Alan"}
	tzs := []string{"UTC", "Asia/Jakarta", "America/New_York", "Europe/London"}
	levels := []string{"debug", "info", "warn", "error"}
	budgets := []int64{4000000, 5000000, 6000000, 7000000, 8000000, 9000000, 10000000}
	agentIDs := []string{"writer", "coder", "planner", "editor", "tester", "helper"}
	whIDs := []string{"hook-a", "hook-b", "hook-c", "hook-d"}

	for step := range 50 {
		if step > 4 && step%5 == 0 {
			changesResp, err := svc.ListChanges(ctx, 100, 0)
			if err != nil {
				t.Fatalf("step %d ListChanges: %v", step, err)
			}
			var undoable []appchannel.ConfigChangeEntry
			var conflicted []appchannel.ConfigChangeEntry
			for _, ch := range changesResp.Changes {
				switch ch.Undo {
				case "yes":
					undoable = append(undoable, ch)
				case "later_change":
					conflicted = append(conflicted, ch)
				}
			}
			if len(conflicted) > 0 {
				cEntry := conflicted[rng.IntN(len(conflicted))]
				_, cErr := svc.UndoChange(ctx, dev, cEntry.Revision, appchannel.ConfigUndoRequest{})
				var uConflict *appchannel.ConfigUndoConflictError
				if !errors.As(cErr, &uConflict) {
					t.Fatalf("step %d UndoChange on later_change rev %d = %v, want ConfigUndoConflictError", step, cEntry.Revision, cErr)
				}
				if uConflict.ConflictingRevision == nil || uConflict.ConflictingRevision.Revision == 0 {
					t.Fatalf("step %d conflicting revision must be non-zero", step)
				}
			}
			if len(undoable) > 0 {
				target := undoable[rng.IntN(len(undoable))]
				var rec *opRecord
				for i := range history {
					if history[i].rev == target.Revision {
						rec = &history[i]
						break
					}
				}
				if rec != nil {
					var req appchannel.ConfigUndoRequest
					if target.UndoRequiresProof {
						req.UnlockProof = signProof(configcontrol.ActionConfigUndo, activeRev, map[string]any{
							"action":              configcontrol.ActionConfigUndo,
							"target_revision":     target.Revision,
							"restart_after_apply": false,
						})
					}
					undoResp, uErr := svc.UndoChange(ctx, dev, target.Revision, req)
					if uErr != nil {
						if fault.HasCode(uErr, configcontrol.ErrorCodeUnlockRequired) {
							proof := signProof(configcontrol.ActionConfigUndo, activeRev, map[string]any{
								"action":              configcontrol.ActionConfigUndo,
								"target_revision":     target.Revision,
								"restart_after_apply": false,
							})
							undoResp, uErr = svc.UndoChange(ctx, dev, target.Revision, appchannel.ConfigUndoRequest{UnlockProof: proof})
						}
					}
					if uErr != nil {
						t.Fatalf("step %d UndoChange rev %d failed: %v", step, target.Revision, uErr)
					}
					activeRev = undoResp.ActiveRevision
					prevRef := cloneRefState(ref)
					rec.undoApply(&ref)
					afterRef := cloneRefState(ref)
					history = append(history, opRecord{
						rev:         activeRev,
						touchedKeys: rec.touchedKeys,
						undoApply: func(st *refModelState) {
							for _, k := range rec.touchedKeys {
								applySingleRefField(st, k, prevRef, afterRef)
							}
						},
					})

					revs, rErr := svc.store.ListRevisions(ctx, 1, 0)
					if rErr != nil || len(revs) == 0 || revs[0].Reason != fmt.Sprintf("undo_revision:%d", target.Revision) {
						t.Fatalf("step %d undo reason = %+v (err=%v), want undo_revision:%d", step, revs, rErr, target.Revision)
					}

					verifyEffectiveMatchesRef(t, svc, ref, step)
					continue
				}
			}
		}

		kind := rng.IntN(6)
		patch := map[string]any{}
		var touched []string
		prev := cloneRefState(ref)

		switch kind {
		case 0:
			nextVal := names[rng.IntN(len(names))]
			if nextVal == ref.ownerName {
				nextVal = names[(rng.IntN(len(names)-1)+1)%len(names)]
				if nextVal == ref.ownerName {
					nextVal = fmt.Sprintf("User-%d", step)
				}
			}
			ref.ownerName = nextVal
			patch["owner"] = map[string]any{"name": nextVal}
			touched = []string{"owner.name"}
		case 1:
			nextVal := tzs[rng.IntN(len(tzs))]
			if nextVal == ref.timezone {
				nextVal = "Asia/Tokyo"
			}
			ref.timezone = nextVal
			patch["owner"] = map[string]any{"timezone": nextVal}
			touched = []string{"owner.timezone"}
		case 2:
			nextVal := levels[rng.IntN(len(levels))]
			if nextVal == ref.logLevel {
				nextVal = "warn"
				if ref.logLevel == "warn" {
					nextVal = "debug"
				}
			}
			ref.logLevel = nextVal
			patch["logging"] = map[string]any{"level": nextVal}
			touched = []string{"logging.level"}
		case 3:
			nextVal := budgets[rng.IntN(len(budgets))]
			if nextVal == ref.budget {
				nextVal = 7500000
				if ref.budget == 7500000 {
					nextVal = 6500000
				}
			}
			ref.budget = nextVal
			patch["usage"] = map[string]any{"daily_budget_micros": nextVal}
			touched = []string{"usage.daily_budget_micros"}
		case 4:
			aid := agentIDs[rng.IntN(len(agentIDs))]
			if _, exists := ref.agents[aid]; exists && rng.IntN(3) == 0 {
				delete(ref.agents, aid)
			} else {
				ref.agents[aid] = map[string]any{
					"id":           aid,
					"name":         fmt.Sprintf("Agent %s %d", aid, step),
					"description":  "Test persona",
					"instructions": fmt.Sprintf("Be concise #%d", step),
					"tools_policy": "none",
				}
			}
			patch["agents"] = map[string]any{"definitions": refAgentSlice(ref.agents)}
			touched = []string{"agents.definitions[id=" + aid + "]"}
		case 5:
			wid := whIDs[rng.IntN(len(whIDs))]
			if _, exists := ref.webhooks[wid]; exists && rng.IntN(3) == 0 {
				delete(ref.webhooks, wid)
			} else {
				ref.webhooks[wid] = map[string]any{
					"id":         wid,
					"secret_env": fmt.Sprintf("WEBHOOK_SECRET_%d", step%4),
				}
			}
			patch["webhook"] = map[string]any{"keys": refAgentSlice(ref.webhooks)}
			touched = []string{"webhook.keys[id=" + wid + "]"}
		}

		resp, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
			BaseRevision: activeRev,
			Patch:        patch,
		})
		if fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
			proof := signProof(configcontrol.ActionConfigApply, activeRev, patch)
			resp, err = svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
				BaseRevision: activeRev,
				Patch:        patch,
				UnlockProof:  proof,
			})
		}
		if err != nil {
			t.Fatalf("step %d Apply failed: %v (patch=%v)", step, err, patch)
		}
		activeRev = resp.ActiveRevision
		after := cloneRefState(ref)
		capturedTouched := slices.Clone(touched)
		history = append(history, opRecord{
			rev:         activeRev,
			touchedKeys: capturedTouched,
			undoApply: func(st *refModelState) {
				for _, k := range capturedTouched {
					applySingleRefField(st, k, prev, after)
				}
			},
		})
		verifyEffectiveMatchesRef(t, svc, ref, step)
	}
}

func applySingleRefField(st *refModelState, key string, prev, _ refModelState) {
	switch {
	case key == "owner.name":
		st.ownerName = prev.ownerName
	case key == "owner.timezone":
		st.timezone = prev.timezone
	case key == "logging.level":
		st.logLevel = prev.logLevel
	case key == "usage.daily_budget_micros":
		st.budget = prev.budget
	case strings.HasPrefix(key, "agents.definitions[id="):
		aid := strings.TrimSuffix(strings.TrimPrefix(key, "agents.definitions[id="), "]")
		if v, ok := prev.agents[aid]; ok {
			st.agents[aid] = cloneAnyMap(v)
		} else {
			delete(st.agents, aid)
		}
	case strings.HasPrefix(key, "webhook.keys[id="):
		wid := strings.TrimSuffix(strings.TrimPrefix(key, "webhook.keys[id="), "]")
		if v, ok := prev.webhooks[wid]; ok {
			st.webhooks[wid] = cloneAnyMap(v)
		} else {
			delete(st.webhooks, wid)
		}
	}
}

func verifyEffectiveMatchesRef(t *testing.T, svc *ControlService, ref refModelState, step int) {
	t.Helper()
	doc, err := svc.GetConfig(t.Context(), "")
	if err != nil {
		t.Fatalf("step %d GetConfig: %v", step, err)
	}
	raw, err := json.Marshal(doc.Config)
	if err != nil {
		t.Fatalf("marshal doc.Config: %v", err)
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal doc.Config: %v", err)
	}
	gotOwnerName := ""
	gotOwnerTZ := ""
	if cfg.Owner != nil {
		gotOwnerName = cfg.Owner.Name
		gotOwnerTZ = cfg.Owner.Timezone
	}
	if gotOwnerName != ref.ownerName {
		t.Fatalf("step %d owner.name = %q, want %q", step, gotOwnerName, ref.ownerName)
	}
	if gotOwnerTZ != ref.timezone {
		t.Fatalf("step %d owner.timezone = %q, want %q", step, gotOwnerTZ, ref.timezone)
	}
	if cfg.Logging.Level != ref.logLevel {
		t.Fatalf("step %d logging.level = %q, want %q", step, cfg.Logging.Level, ref.logLevel)
	}
	if cfg.Usage.DailyBudgetMicros != ref.budget {
		t.Fatalf("step %d usage.daily_budget_micros = %d, want %d", step, cfg.Usage.DailyBudgetMicros, ref.budget)
	}
	gotAgents := map[string]string{}
	for i := range cfg.Agents.Definitions {
		gotAgents[cfg.Agents.Definitions[i].ID] = cfg.Agents.Definitions[i].Name
	}
	wantAgents := map[string]string{}
	for id, m := range ref.agents {
		wantAgents[id] = fmt.Sprint(m["name"])
	}
	if !reflect.DeepEqual(gotAgents, wantAgents) {
		t.Fatalf("step %d agents = %v, want %v", step, gotAgents, wantAgents)
	}
	gotHooks := map[string]string{}
	for _, k := range cfg.Webhook.Keys {
		gotHooks[k.ID] = k.SecretEnv
	}
	wantHooks := map[string]string{}
	for id, m := range ref.webhooks {
		wantHooks[id] = fmt.Sprint(m["secret_env"])
	}
	if !reflect.DeepEqual(gotHooks, wantHooks) {
		t.Fatalf("step %d webhooks = %v, want %v", step, gotHooks, wantHooks)
	}
}

func TestPerChangeUndoIrreversibleMarkersAndDeletedVaultSecret(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	svc, secretStore, _ := newDiscoveryTestService(t, "version: 1\n")
	dev, signProof := newTestOwnerDeviceAndSigner(t, svc)

	if _, err := secretStore.Put(ctx, "old_provider_key", "sk-old-secret-111", "global", "owner"); err != nil {
		t.Fatalf("Put old_provider_key: %v", err)
	}
	if _, err := secretStore.Put(ctx, "new_provider_key", "sk-new-secret-222", "global", "owner"); err != nil {
		t.Fatalf("Put new_provider_key: %v", err)
	}

	setupPatch := map[string]any{"owner": map[string]any{"name": "Initial"}}
	setupResp, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        setupPatch,
		Reason:       "setup_finish",
	})
	if err != nil {
		t.Fatalf("setup_finish Apply: %v", err)
	}

	p1 := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"p1": map[string]any{
					"protocol":         "openai_chat_compat",
					"base_url":         "https://p1.example/v1",
					"auth_scheme":      "bearer",
					"api_key_ref":      "vault://old_provider_key",
					"session_behavior": "none",
				},
			},
		},
	}
	r1, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: setupResp.ActiveRevision,
		Patch:        p1,
		UnlockProof:  signProof(configcontrol.ActionConfigApply, setupResp.ActiveRevision, p1),
	})
	if err != nil {
		t.Fatalf("Apply p1: %v", err)
	}

	p2 := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"p1": map[string]any{
					"api_key_ref": "vault://new_provider_key",
				},
			},
		},
	}
	r2, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision: r1.ActiveRevision,
		Patch:        p2,
		UnlockProof:  signProof(configcontrol.ActionConfigApply, r1.ActiveRevision, p2),
	})
	if err != nil {
		t.Fatalf("Apply p2: %v", err)
	}

	if err := secretStore.Delete(ctx, "old_provider_key"); err != nil {
		t.Fatalf("Delete old_provider_key: %v", err)
	}

	changes, err := svc.ListChanges(ctx, 20, 0)
	if err != nil {
		t.Fatalf("ListChanges: %v", err)
	}
	byRev := map[int64]appchannel.ConfigChangeEntry{}
	for _, c := range changes.Changes {
		byRev[c.Revision] = c
	}

	if byRev[setupResp.Revision].Undo != "no" {
		t.Fatalf("setup_finish undo = %q, want no", byRev[setupResp.Revision].Undo)
	}
	if byRev[r2.Revision].Undo != "no" {
		t.Fatalf("revision referencing deleted vault key undo = %q, want no", byRev[r2.Revision].Undo)
	}

	if _, err := svc.UndoChange(ctx, dev, setupResp.Revision, appchannel.ConfigUndoRequest{}); !fault.HasCode(err, configcontrol.ErrorCodeUndoNotAllowed) {
		t.Fatalf("UndoChange(setup_finish) = %v, want %s", err, configcontrol.ErrorCodeUndoNotAllowed)
	}
	if _, err := svc.UndoChange(ctx, dev, r2.Revision, appchannel.ConfigUndoRequest{}); !fault.HasCode(err, configcontrol.ErrorCodeUndoNotAllowed) {
		t.Fatalf("UndoChange(deleted secret) = %v, want %s", err, configcontrol.ErrorCodeUndoNotAllowed)
	}
}

func newSecondTestDevice(t *testing.T, id string) *appdevice.Device {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return &appdevice.Device{
		ID:             id,
		OwnerID:        "owner-1",
		PrincipalID:    "owner-1",
		PrincipalClass: string(principal.ClassOwner),
		PublicKeyAlg:   appdevice.KeyAlgEd25519,
		PublicKeyB64:   base64.StdEncoding.EncodeToString(pub),
		Capabilities:   []string{appdevice.CapabilityConfigAdmin},
	}
}

func TestConcurrentApplySafeAutoRebaseConflictAndSensitiveOmission(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	svc, secretStore, vault := newDiscoveryTestService(t, "version: 1\n")
	svc.clock = func() time.Time { return now }
	devA, signA := newTestOwnerDeviceAndSigner(t, svc)
	devB := newSecondTestDevice(t, "dev-owner-test-02")

	var wg sync.WaitGroup
	var respA, respB *appchannel.ConfigApplyResponse
	var errA, errB error

	wg.Add(2)
	go func() {
		defer wg.Done()
		respA, errA = svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch:        map[string]any{"owner": map[string]any{"name": "Ada"}},
		})
	}()
	go func() {
		defer wg.Done()
		respB, errB = svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
			BaseRevision: 0,
			Patch:        map[string]any{"logging": map[string]any{"level": "debug"}},
		})
	}()
	wg.Wait()

	if errA != nil || errB != nil {
		t.Fatalf("disjoint concurrent Apply failed: errA=%v errB=%v", errA, errB)
	}
	if respA.AutoRebased == respB.AutoRebased {
		t.Fatalf("expected exactly one auto_rebased=true, got A=%v B=%v", respA.AutoRebased, respB.AutoRebased)
	}
	activeRev := max(respA.ActiveRevision, respB.ActiveRevision)

	doc, err := svc.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	cfgMap, ok := doc.Config.(map[string]any)
	if !ok {
		t.Fatalf("doc.Config type = %T, want map[string]any", doc.Config)
	}
	ownerMap, ok := cfgMap["owner"].(map[string]any)
	if !ok {
		t.Fatalf("owner type = %T, want map[string]any", cfgMap["owner"])
	}
	logMap, ok := cfgMap["logging"].(map[string]any)
	if !ok {
		t.Fatalf("logging type = %T, want map[string]any", cfgMap["logging"])
	}
	if ownerMap["name"] != "Ada" || logMap["level"] != "debug" {
		t.Fatalf("disjoint auto-rebase clobbered edit: owner.name=%v logging.level=%v", ownerMap["name"], logMap["level"])
	}

	rAgent1, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch: map[string]any{
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "alpha",
						"name":         "Alpha",
						"description":  "Alpha agent",
						"instructions": "Help with alpha.",
						"tools_policy": "none",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Apply alpha agent: %v", err)
	}

	rAgent2, err := svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch: map[string]any{
			"agents": map[string]any{
				"definitions": []any{
					map[string]any{
						"id":           "beta",
						"name":         "Beta",
						"description":  "Beta agent",
						"instructions": "Help with beta.",
						"tools_policy": "none",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("disjoint keyed-array auto-rebase failed: %v", err)
	}
	if !rAgent2.AutoRebased {
		t.Fatalf("expected keyed-array rebase AutoRebased=true, got false (rev1=%d rev2=%d)", rAgent1.ActiveRevision, rAgent2.ActiveRevision)
	}
	activeRev = rAgent2.ActiveRevision

	rOverlap, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        map[string]any{"owner": map[string]any{"name": "Grace"}},
	})
	if err != nil {
		t.Fatalf("Apply Grace: %v", err)
	}
	_, err = svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        map[string]any{"owner": map[string]any{"name": "Linus"}},
	})
	var fieldErr *appchannel.ConfigFieldChangedError
	if !errors.As(err, &fieldErr) {
		t.Fatalf("overlapping scalar Apply = %v, want ConfigFieldChangedError", err)
	}
	if fieldErr.ActiveRevision != rOverlap.ActiveRevision || len(fieldErr.Conflicts) != 1 {
		t.Fatalf("unexpected fieldErr: %+v", fieldErr)
	}
	if fieldErr.Conflicts[0].Sensitive || fieldErr.Conflicts[0].CurrentValue != "Grace" || fieldErr.Conflicts[0].YourValue != "Linus" {
		t.Fatalf("non-sensitive conflict mismatch: %+v", fieldErr.Conflicts[0])
	}
	activeRev = rOverlap.ActiveRevision

	const secretCanary = "sk-ant-conflict-secret-canary-7777"
	if _, err := secretStore.Put(ctx, "k1", secretCanary, "global", "owner"); err != nil {
		t.Fatalf("Put k1: %v", err)
	}
	vault.Set("k1", secretCanary)
	if _, err := secretStore.Put(ctx, "k2", "sk-ant-second-secret-8888", "global", "owner"); err != nil {
		t.Fatalf("Put k2: %v", err)
	}
	if _, err := secretStore.Put(ctx, "k3", "sk-ant-third-secret-9999", "global", "owner"); err != nil {
		t.Fatalf("Put k3: %v", err)
	}

	pSens1 := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"p_sens": map[string]any{
					"protocol":         "openai_chat_compat",
					"base_url":         "https://sens.example/v1",
					"auth_scheme":      "bearer",
					"api_key_ref":      "vault://k1",
					"session_behavior": "none",
				},
			},
		},
	}
	rSens1, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        pSens1,
		UnlockProof:  signA(configcontrol.ActionConfigApply, activeRev, pSens1),
	})
	if err != nil {
		t.Fatalf("Apply pSens1: %v", err)
	}
	activeRev = rSens1.ActiveRevision

	pSens2 := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"p_sens": map[string]any{
					"api_key_ref": "vault://k2",
				},
			},
		},
	}
	rSens2, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        pSens2,
		UnlockProof:  signA(configcontrol.ActionConfigApply, activeRev, pSens2),
	})
	if err != nil {
		t.Fatalf("Apply pSens2: %v", err)
	}

	pSensConflict := map[string]any{
		"models": map[string]any{
			"providers": map[string]any{
				"p_sens": map[string]any{
					"api_key_ref": "vault://k3",
				},
			},
		},
	}
	_, err = svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        pSensConflict,
	})
	fieldErr = nil
	if !errors.As(err, &fieldErr) {
		t.Fatalf("overlapping secret_ref Apply = %v, want ConfigFieldChangedError", err)
	}
	if len(fieldErr.Conflicts) != 1 || !fieldErr.Conflicts[0].Sensitive || fieldErr.Conflicts[0].CurrentValue != nil || fieldErr.Conflicts[0].YourValue != nil {
		t.Fatalf("sensitive conflict must omit values: %+v", fieldErr.Conflicts)
	}
	activeRev = rSens2.ActiveRevision

	rLow, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        map[string]any{"usage": map[string]any{"daily_budget_micros": 5000000}},
	})
	if err != nil {
		t.Fatalf("lower budget to 5M: %v", err)
	}
	_, err = svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev,
		Patch:        map[string]any{"usage": map[string]any{"monthly_budget_micros": 120000000}},
	})
	if err != nil {
		t.Fatalf("unrelated monthly budget within 2x should auto-rebase cleanly, got %v", err)
	}
	_ = rLow

	rBaseForEsc, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: activeRev + 2,
		Patch:        map[string]any{"owner": map[string]any{"timezone": "UTC"}},
	})
	if err != nil {
		t.Fatalf("Apply timezone: %v", err)
	}
	_, err = svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: rBaseForEsc.ActiveRevision,
		Patch:        map[string]any{"usage": map[string]any{"daily_budget_micros": 3000000}},
	})
	if err != nil {
		t.Fatalf("lower daily budget to 3M: %v", err)
	}
	_, err = svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
		BaseRevision: rBaseForEsc.ActiveRevision,
		Patch:        map[string]any{"usage": map[string]any{"daily_budget_micros": 9000000}},
	})
	fieldErr = nil
	if !errors.As(err, &fieldErr) {
		t.Fatalf("stale conflicting budget raise = %v, want ConfigFieldChangedError", err)
	}
}

func TestFieldChangedSetBooleansEscalationKeyedElementAndMCPEnvironmentRedaction(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	if !isSensitiveConflictField("mcp.servers.demo.environment.API_TOKEN", nil) {
		t.Fatal("mcp.servers.*.environment must be treated as sensitive in conflict payloads")
	}

	svc, _, _ := newDiscoveryTestService(t, "version: 1\n")
	devA, signA := newTestOwnerDeviceAndSigner(t, svc)
	devB := newSecondTestDevice(t, "dev-owner-set-02")

	baseDoc, err := svc.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	baseMap, ok := baseDoc.Config.(map[string]any)
	if !ok {
		t.Fatalf("doc.Config type = %T", baseDoc.Config)
	}
	capsObj, ok := baseMap["capabilities"].(map[string]any)
	if !ok {
		t.Fatalf("capabilities type = %T", baseMap["capabilities"])
	}
	rawCaps, ok := capsObj["enabled"].([]any)
	if !ok || len(rawCaps) == 0 {
		t.Fatalf("expected non-empty default capabilities.enabled, got %v", capsObj["enabled"])
	}
	defaultCaps := make([]string, 0, len(rawCaps))
	for _, c := range rawCaps {
		defaultCaps = append(defaultCaps, fmt.Sprint(c))
	}
	targetCap := defaultCaps[0]
	withoutTarget := make([]any, 0, len(defaultCaps)-1)
	for _, c := range defaultCaps[1:] {
		withoutTarget = append(withoutTarget, c)
	}
	withTarget := make([]any, 0, len(defaultCaps))
	for _, c := range defaultCaps {
		withTarget = append(withTarget, c)
	}

	rOffPatch := map[string]any{"capabilities": map[string]any{"enabled": withoutTarget}}
	rOff, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: 0,
		Patch:        rOffPatch,
		UnlockProof:  signA(configcontrol.ActionConfigApply, 0, rOffPatch),
	})
	if err != nil {
		t.Fatalf("disable capability %s: %v", targetCap, err)
	}

	rOnPatch := map[string]any{"capabilities": map[string]any{"enabled": withTarget}}
	rOn, err := svc.Apply(ctx, devA, appchannel.ConfigApplyRequest{
		BaseRevision: rOff.ActiveRevision,
		Patch:        rOnPatch,
		UnlockProof:  signA(configcontrol.ActionConfigApply, rOff.ActiveRevision, rOnPatch),
	})
	if err != nil {
		t.Fatalf("re-enable capability %s: %v", targetCap, err)
	}

	_, err = svc.Apply(ctx, devB, appchannel.ConfigApplyRequest{
		BaseRevision: rOff.ActiveRevision,
		Patch:        map[string]any{"capabilities": map[string]any{"enabled": withTarget}},
	})
	var fieldErr *appchannel.ConfigFieldChangedError
	if !errors.As(err, &fieldErr) {
		t.Fatalf("overlapping capabilities.enabled toggle = %v, want ConfigFieldChangedError", err)
	}
	if len(fieldErr.Conflicts) != 1 {
		t.Fatalf("expected 1 set conflict, got %+v", fieldErr.Conflicts)
	}
	curBool, okCur := fieldErr.Conflicts[0].CurrentValue.(bool)
	yourBool, okYour := fieldErr.Conflicts[0].YourValue.(bool)
	if !okCur || !okYour || !curBool || !yourBool {
		t.Fatalf("set conflict values must be booleans (true/true), got current=%#v your=%#v (rev=%d)", fieldErr.Conflicts[0].CurrentValue, fieldErr.Conflicts[0].YourValue, rOn.ActiveRevision)
	}

	effMap := map[string]any{
		"agents": map[string]any{
			"definitions": []any{
				map[string]any{"id": "alpha", "name": "Alpha"},
				map[string]any{"id": "beta", "name": "Beta"},
			},
		},
	}
	elemVal := currentValueForChangeUnit(effMap, &changeUnit{
		Kind:     changeUnitKindKeyedArray,
		BasePath: "agents.definitions",
		KeyField: "id",
		ElemKey:  "beta",
	})
	elemMap, ok := elemVal.(map[string]any)
	if !ok || elemMap["id"] != "beta" || elemMap["name"] != "Beta" {
		t.Fatalf("currentValueForChangeUnit(keyed_array) = %#v, want single beta element", elemVal)
	}
}
