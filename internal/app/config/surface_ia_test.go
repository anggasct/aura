package config

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/capability"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func TestSurfaceIACoversAllMutableConfigSectionsOnce(t *testing.T) {
	t.Parallel()

	schemaBytes, err := Schema()
	if err != nil {
		t.Fatalf("Schema(): %v", err)
	}
	var root struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(schemaBytes, &root); err != nil {
		t.Fatalf("unmarshal schema: %v", err)
	}

	ia := SurfaceIAContract()
	validGroups := make(map[string]bool, len(ia.SettingsGroups))
	for _, g := range ia.SettingsGroups {
		if g.ID == "" || g.Label == "" {
			t.Fatalf("invalid settings group %+v", g)
		}
		if validGroups[g.ID] {
			t.Fatalf("duplicate settings group id %q", g.ID)
		}
		validGroups[g.ID] = true
	}

	bootstrap := map[string]bool{
		"version":          true,
		"config_mode":      true,
		"master_key_ref":   true,
		"bootstrap_listen": true,
	}

	owned := make(map[string]string)
	domainIDs := make(map[string]bool, len(ia.SettingsDomains))
	for _, d := range ia.SettingsDomains {
		if d.ID == "" || d.Label == "" {
			t.Fatalf("invalid settings domain %+v", d)
		}
		if !validGroups[d.Group] {
			t.Fatalf("domain %q references unknown group %q", d.ID, d.Group)
		}
		if domainIDs[d.ID] {
			t.Fatalf("duplicate domain id %q", d.ID)
		}
		domainIDs[d.ID] = true
		for _, sec := range d.ConfigSections {
			if bootstrap[sec] {
				t.Fatalf("domain %q maps read-only bootstrap section %q", d.ID, sec)
			}
			if _, ok := root.Properties[sec]; !ok {
				t.Fatalf("domain %q maps unknown schema section %q", d.ID, sec)
			}
			if prev, dup := owned[sec]; dup {
				t.Fatalf("config section %q owned by both %q and %q", sec, prev, d.ID)
			}
			owned[sec] = d.ID
		}
	}

	var unmapped []string
	for sec := range root.Properties {
		if bootstrap[sec] {
			continue
		}
		if _, ok := owned[sec]; !ok {
			unmapped = append(unmapped, sec)
		}
	}
	slices.Sort(unmapped)
	if len(unmapped) > 0 {
		t.Fatalf("mutable schema sections missing from SurfaceIAContract().SettingsDomains: %v", unmapped)
	}
}

func TestHostCapabilityCatalogCoversAllBuiltins(t *testing.T) {
	t.Parallel()

	reg, err := capability.BuiltinRegistry()
	if err != nil {
		t.Fatalf("BuiltinRegistry(): %v", err)
	}
	catalog := make(map[string]HostCapabilityMeta)
	for _, item := range HostCapabilityCatalog() {
		if item.ID == "" || item.Label == "" || item.Description == "" || item.Category == "" {
			t.Fatalf("incomplete capability catalog entry: %+v", item)
		}
		if _, dup := catalog[item.ID]; dup {
			t.Fatalf("duplicate capability catalog entry %q", item.ID)
		}
		catalog[item.ID] = item
	}
	for _, def := range reg.Definitions() {
		if _, ok := catalog[def.Name]; !ok {
			t.Fatalf("builtin capability %q missing from HostCapabilityCatalog()", def.Name)
		}
	}
}

func TestControlServiceGetConfigIncludesHostCapabilities(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{
		Store: store,
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	doc, err := svc.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	if len(doc.HostCapabilities) == 0 {
		t.Fatal("expected HostCapabilities in GetConfig response")
	}
	var foundWebSearch bool
	var foundDiscordVoice bool
	for _, capItem := range doc.HostCapabilities {
		if capItem.ID == "provider-search" {
			foundWebSearch = true
			if capItem.Label != "Web Search" || capItem.Category != "web" {
				t.Fatalf("unexpected provider-search metadata: %+v", capItem)
			}
			if !capItem.Compiled || !capItem.Available || !capItem.Enabled || !capItem.Active {
				t.Fatalf("expected provider-search auto-enabled and active on fresh start, got %+v", capItem)
			}
		}
		if capItem.ID == "voice-native" {
			foundDiscordVoice = true
			if capItem.Label != "Discord Voice Channel" {
				t.Fatalf("voice-native label = %q, want Discord Voice Channel", capItem.Label)
			}
		}
	}
	if !foundWebSearch {
		t.Fatal("provider-search missing from HostCapabilities")
	}
	if !foundDiscordVoice {
		t.Fatal("voice-native missing from HostCapabilities")
	}
}

// noCapabilitiesYAML starts with every host capability off, so turning some on is a change on every platform.
const noCapabilitiesYAML = "version: 1\ncapabilities:\n  enabled: []\n"

func TestControlServiceApplyRestartAfterApply(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	restartCalls := 0
	svc, err := NewControlService(&ControlServiceOptions{
		BaseYAMLBytes: []byte(noCapabilitiesYAML),
		Store:         store,
		RestartFunc: func(_ context.Context) error {
			restartCalls++
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	patch := map[string]any{
		"capabilities": map[string]any{
			"enabled": []string{"provider-search", "public-web"},
		},
	}

	if _, err := svc.Apply(ctx, nil, appchannel.ConfigApplyRequest{
		BaseRevision:      0,
		Patch:             patch,
		Reason:            "enable web search without biometric",
		RestartAfterApply: true,
	}); !fault.HasCode(err, configcontrol.ErrorCodeUnlockRequired) {
		t.Fatalf("Apply without unlock_proof error = %v, want %s", err, configcontrol.ErrorCodeUnlockRequired)
	}
	if restartCalls != 0 {
		t.Fatalf("restartFunc called %d times on rejected apply, want 0", restartCalls)
	}

	dev, sign := newTestOwnerDeviceAndSigner(t, svc)
	proof := sign(configcontrol.ActionConfigApply, 0, patch)

	res, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision:      0,
		Patch:             patch,
		Reason:            "enable web search with single biometric confirmation",
		UnlockProof:       proof,
		RestartAfterApply: true,
	})
	if err != nil {
		t.Fatalf("Apply with RestartAfterApply: %v", err)
	}
	if !res.BiometricVerified {
		t.Fatal("expected BiometricVerified = true")
	}
	if !res.Restarting {
		t.Fatal("expected Restarting = true")
	}
	if restartCalls != 1 {
		t.Fatalf("restartFunc calls = %d, want 1", restartCalls)
	}

	doc, err := svc.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig after apply: %v", err)
	}
	enabledMap := make(map[string]bool, len(doc.HostCapabilities))
	for _, capItem := range doc.HostCapabilities {
		enabledMap[capItem.ID] = capItem.Enabled
	}
	if !enabledMap["provider-search"] || !enabledMap["public-web"] {
		t.Fatalf("expected provider-search and public-web enabled, got %+v", enabledMap)
	}
}

func TestControlServiceSaveOnlyCapabilitiesReportsActiveFalseUntilRestart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	db := sqlitetest.OpenMigrated(t, configcontrol.Schema())
	store, err := configcontrol.NewStore(db, configcontrol.StoreOptions{})
	if err != nil {
		t.Fatalf("configcontrol.NewStore: %v", err)
	}
	svc, err := NewControlService(&ControlServiceOptions{
		BaseYAMLBytes:       []byte(noCapabilitiesYAML),
		Store:               store,
		RunningCapabilities: map[string]bool{},
	})
	if err != nil {
		t.Fatalf("NewControlService: %v", err)
	}

	patch := map[string]any{
		"capabilities": map[string]any{
			"enabled": []string{"provider-search", "public-web"},
		},
	}
	dev, sign := newTestOwnerDeviceAndSigner(t, svc)
	proof := sign(configcontrol.ActionConfigApply, 0, patch)

	res, err := svc.Apply(ctx, dev, appchannel.ConfigApplyRequest{
		BaseRevision:      0,
		Patch:             patch,
		Reason:            "save capabilities without restart",
		UnlockProof:       proof,
		RestartAfterApply: false,
	})
	if err != nil {
		t.Fatalf("Apply save-only: %v", err)
	}
	if res.Restarting {
		t.Fatal("expected Restarting = false for Save Only")
	}
	if !res.PendingRestart {
		t.Fatal("expected PendingRestart = true after enabling capabilities without restart")
	}

	doc, err := svc.GetConfig(ctx, "")
	if err != nil {
		t.Fatalf("GetConfig: %v", err)
	}
	for _, capItem := range doc.HostCapabilities {
		if capItem.ID == "provider-search" || capItem.ID == "public-web" {
			if !capItem.Enabled {
				t.Fatalf("expected %s Enabled = true, got %+v", capItem.ID, capItem)
			}
			if capItem.Active {
				t.Fatalf("expected %s Active = false while pending restart, got %+v", capItem.ID, capItem)
			}
		}
	}
}
