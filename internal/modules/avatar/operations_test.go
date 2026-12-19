package avatar_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/modules/avatar"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestAvatarOperationsAndManifestValidation(t *testing.T) {
	ctx := t.Context()
	db := openAvatarTestDB(t)
	now := func() time.Time { return time.Date(2026, 12, 19, 18, 30, 0, 0, time.UTC) }

	mod, err := avatar.New(&avatar.ModuleDeps{
		DB:  db,
		Now: now,
	})
	if err != nil {
		t.Fatalf("avatar.New: %v", err)
	}

	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{avatar.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding {
			return mod.Bindings()
		},
	})

	ownerCaller := operation.Caller{
		Surface:     operation.SurfaceCLI,
		PrincipalID: principal.OwnerID,
		Class:       principal.ClassOwner,
	}

	res, err := rig.Registry.Invoke(ctx, "avatar.list-presets", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{}`),
	})
	if err != nil {
		t.Fatalf("avatar.list_presets: %v", err)
	}
	var presetsOut struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(res.Data, &presetsOut); err != nil {
		t.Fatalf("unmarshal presets: %v", err)
	}
	if len(presetsOut.Rows) < 6 {
		t.Fatalf("expected at least 6 built-in presets, got %d", len(presetsOut.Rows))
	}

	res, err = rig.Registry.Invoke(ctx, "avatar.set", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"agent_id":"main","preset_id":"tactical_halo","display_scope":"talk_only","accent_token":"emerald_pulse"}`),
	})
	if err != nil {
		t.Fatalf("avatar.set: %v", err)
	}
	var profileOut map[string]any
	if err := json.Unmarshal(res.Data, &profileOut); err != nil {
		t.Fatalf("unmarshal profile: %v", err)
	}
	if profileOut["preset_id"] != avatar.PresetTacticalHalo || profileOut["display_scope"] != avatar.DisplayScopeTalkOnly {
		t.Fatalf("unexpected set output: %+v", profileOut)
	}

	res, err = rig.Registry.Invoke(ctx, "avatar.get", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"agent_id":"main"}`),
	})
	if err != nil {
		t.Fatalf("avatar.get: %v", err)
	}
	if err := json.Unmarshal(res.Data, &profileOut); err != nil {
		t.Fatalf("unmarshal get: %v", err)
	}
	if profileOut["preset_id"] != avatar.PresetTacticalHalo {
		t.Fatalf("expected persisted preset tactical_halo, got %v", profileOut["preset_id"])
	}

	_, err = rig.Registry.Invoke(ctx, "avatar.clear", &operation.Call{
		Caller: ownerCaller,
		Input:  json.RawMessage(`{"agent_id":"main","mode":"none"}`),
	})
	if err != nil {
		t.Fatalf("avatar.clear: %v", err)
	}

	gotCleared, err := mod.Service().GetProfile(ctx, principal.OwnerID, "main")
	if err != nil {
		t.Fatalf("GetProfile after clear: %v", err)
	}
	if gotCleared.PresetID != avatar.PresetNone || gotCleared.DisplayScope != avatar.DisplayScopeOff {
		t.Fatalf("expected cleared none/off profile, got %+v", gotCleared)
	}

	badPreset := "hologram_clone"
	_, err = mod.Service().SetProfile(ctx, principal.OwnerID, &avatar.SetProfileRequest{
		AgentID:  "main",
		PresetID: &badPreset,
	})
	if !fault.HasCode(err, avatar.ErrorCodeInvalidPreset) {
		t.Fatalf("expected avatar_invalid_preset, got %v", err)
	}

	scriptPayload := json.RawMessage(`{"schema":"avatar_rig.v1","geometry":"obsidian_orb","palette":{"core":"<script>alert(1)</script>","shell":"#0A0A0B","rim":"#38BDF8"},"motion_scale":1.0,"viseme_gain":1.0}`)
	_, err = mod.Service().SetProfile(ctx, principal.OwnerID, &avatar.SetProfileRequest{
		AgentID:     "main",
		RigManifest: scriptPayload,
	})
	if !fault.HasCode(err, avatar.ErrorCodeInvalidManifest) {
		t.Fatalf("expected avatar_invalid_manifest for script payload, got %v", err)
	}

	oversized := json.RawMessage(`{"schema":"avatar_rig.v1","geometry":"obsidian_orb","pad":"` + strings.Repeat("a", avatar.MaxManifestBytes+100) + `"}`)
	_, err = mod.Service().SetProfile(ctx, principal.OwnerID, &avatar.SetProfileRequest{
		AgentID:     "main",
		RigManifest: oversized,
	})
	if !fault.HasCode(err, avatar.ErrorCodeInvalidManifest) {
		t.Fatalf("expected avatar_invalid_manifest for oversized manifest, got %v", err)
	}

	unknownField := json.RawMessage(`{"schema":"avatar_rig.v1","geometry":"obsidian_orb","palette":{"core":"#22D3EE","shell":"#0A0A0B","rim":"#38BDF8"},"motion_scale":1.0,"viseme_gain":1.0,"exec":"rm -rf /"}`)
	_, err = avatar.ParseAndValidateManifest(unknownField)
	if !fault.HasCode(err, avatar.ErrorCodeInvalidManifest) {
		t.Fatalf("expected avatar_invalid_manifest for unknown field, got %v", err)
	}

	_, err = rig.Registry.Invoke(ctx, "avatar.get", &operation.Call{
		Caller: operation.Caller{
			Surface:     operation.SurfaceAgent,
			PrincipalID: "guest-1",
			Class:       principal.ClassPublic,
		},
		Input: json.RawMessage(`{"agent_id":"main"}`),
	})
	if err == nil {
		t.Fatalf("expected non-owner caller to be rejected")
	}
}
