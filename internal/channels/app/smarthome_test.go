package appchannel_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubSmartHomeService struct {
	mu           sync.Mutex
	connInfo     appchannel.HomeConnectionInfo
	unit         string
	limits       appchannel.HomeComfortLimits
	telephonyOK  bool
	things       map[string]appchannel.HomeThingRecord
	alerts       []appchannel.HomeAlertView
	rules        map[string]json.RawMessage
	candidates   []appchannel.HomeDiscoveryCandidate
	findErr      error
	connectErr   error
	draftErr     error
	dispatched   []string
	clearedOv    []string
	disconnected bool
	connected    bool
}

func newStubSmartHomeService() *stubSmartHomeService {
	return &stubSmartHomeService{
		connInfo: appchannel.HomeConnectionInfo{
			Enabled:      true,
			Online:       true,
			HAVersion:    "2026.12.0",
			LocationName: "Home",
		},
		unit: "°C",
		limits: appchannel.HomeComfortLimits{
			MinC:       16,
			MaxC:       28,
			Unit:       "°C",
			MinDisplay: 16,
			MaxDisplay: 28,
		},
		telephonyOK: true,
		things:      make(map[string]appchannel.HomeThingRecord),
		rules:       make(map[string]json.RawMessage),
	}
}

func (s *stubSmartHomeService) ConnectionInfo(context.Context) (info appchannel.HomeConnectionInfo, unit string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connInfo, s.unit
}

func (s *stubSmartHomeService) ComfortLimits(context.Context) appchannel.HomeComfortLimits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limits
}

func (s *stubSmartHomeService) TelephonyAvailable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.telephonyOK
}

func (s *stubSmartHomeService) ListThings(_ context.Context, _, _, includeMissing bool) ([]appchannel.HomeThingRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]appchannel.HomeThingRecord, 0, len(s.things))
	for k := range s.things {
		rec := s.things[k]
		if !includeMissing && rec.MissingSince != "" {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (s *stubSmartHomeService) GetThing(_ context.Context, id string) (appchannel.HomeThingRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.things[id]
	if !ok {
		return appchannel.HomeThingRecord{}, fault.New("smarthome_not_found", "not found")
	}
	return rec, nil
}

func (s *stubSmartHomeService) UpdateThing(_ context.Context, id string, choice, customName, roomID *string, confirmReviewed bool, _ string) (appchannel.HomeThingRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.things[id]
	if !ok {
		return appchannel.HomeThingRecord{}, fault.New("smarthome_not_found", "not found")
	}
	if rec.Domain == "camera" && choice != nil && *choice != "not_at_all" {
		return appchannel.HomeThingRecord{}, fault.New("camera_locked", "cameras cannot be enabled")
	}
	if rec.RequiresReview && choice != nil && *choice == "may_switch" && !confirmReviewed {
		return appchannel.HomeThingRecord{}, fault.New("review_confirmation_required", "confirm review required")
	}
	if choice != nil {
		rec.Choice = *choice
	}
	if customName != nil {
		rec.CustomName = *customName
		if *customName != "" {
			rec.DisplayName = *customName
		}
	}
	if roomID != nil {
		rec.RoomID = *roomID
	}
	s.things[id] = rec
	return rec, nil
}

func (s *stubSmartHomeService) BulkRoomChoice(_ context.Context, roomID, choice, _ string) (appchannel.HomeBulkRoomResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res appchannel.HomeBulkRoomResult
	for id := range s.things {
		rec := s.things[id]
		if rec.RoomID != roomID {
			continue
		}
		if rec.Domain == "camera" {
			res.LockedCameraCount++
			continue
		}
		rec.Choice = choice
		s.things[id] = rec
		res.Updated = append(res.Updated, id)
	}
	return res, nil
}

func (s *stubSmartHomeService) ForgetMissingThing(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.things, id)
	return nil
}

func (s *stubSmartHomeService) CheckUIActuatePolicy(_ context.Context, id, function string, value any) (appchannel.HomeUIActuatePolicy, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.things[id]
	if !ok {
		return appchannel.HomeUIActuatePolicy{}, fault.New("smarthome_not_found", "not found")
	}
	if rec.Domain == "climate" && function == "set_temperature" {
		if f, ok := value.(float64); ok && (f < s.limits.MinC || f > s.limits.MaxC) {
			return appchannel.HomeUIActuatePolicy{}, fault.New("comfort_limit_exceeded", "temperature outside comfort limits")
		}
	}
	needsProof := false
	switch rec.Domain {
	case "lock":
		needsProof = function != "lock"
	case "cover":
		needsProof = rec.HazardClass == "security_critical" && function != "close_cover"
	case "alarm_control_panel":
		needsProof = !strings.HasPrefix(function, "alarm_arm_")
	case "valve":
		needsProof = function != "close_valve"
	}
	return appchannel.HomeUIActuatePolicy{
		LiveState:     rec.LastState,
		HazardClass:   rec.HazardClass,
		NeedsProof:    needsProof,
		ComfortLimits: s.limits,
	}, nil
}

func (s *stubSmartHomeService) DispatchUICommand(_ context.Context, id, function string, _ any, _, _ string) (appchannel.HomeCommandAccepted, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dispatched = append(s.dispatched, id+":"+function)
	return appchannel.HomeCommandAccepted{
		CommandID:  "cmd_1",
		IntentID:   "intent_1",
		EntityID:   id,
		Expected:   appchannel.HomeCommandExpected{State: "on"},
		DeadlineAt: time.Now().UTC().Add(5 * time.Second).Format(time.RFC3339Nano),
	}, nil
}

func (s *stubSmartHomeService) CheckThingNow(_ context.Context, id string) (appchannel.HomeCheckResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.things[id]
	if !ok {
		return appchannel.HomeCheckResult{}, fault.New("smarthome_not_found", "not found")
	}
	return appchannel.HomeCheckResult{
		ID:        id,
		Available: rec.Available,
		LastState: rec.LastState,
		CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *stubSmartHomeService) ClearOverride(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearedOv = append(s.clearedOv, id)
	return nil
}

func (s *stubSmartHomeService) FindLocal(context.Context) ([]appchannel.HomeDiscoveryCandidate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findErr != nil {
		return nil, s.findErr
	}
	return s.candidates, nil
}

func (s *stubSmartHomeService) TestConnection(_ context.Context, baseURL, _, _ string) appchannel.HomeConnectionTestResult {
	return appchannel.HomeConnectionTestResult{
		OK:               true,
		HAVersion:        "2026.12.0",
		LocationName:     "Home",
		UnitSystem:       "metric",
		EntityCount:      len(s.things),
		CleartextWarning: strings.HasPrefix(baseURL, "http://"),
	}
}

func (s *stubSmartHomeService) Connect(_ context.Context, _, _, _, _ string) (appchannel.HomeConnectResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connectErr != nil {
		return appchannel.HomeConnectResult{}, s.connectErr
	}
	s.connected = true
	return appchannel.HomeConnectResult{
		Connected:    true,
		HAVersion:    "2026.12.0",
		LocationName: "Home",
		UnitSystem:   "metric",
		SyncedCount:  len(s.things),
	}, nil
}

func (s *stubSmartHomeService) Disconnect(context.Context) (appchannel.HomeDisconnectResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.disconnected = true
	return appchannel.HomeDisconnectResult{
		Disconnected:   true,
		RetentionUntil: time.Now().UTC().Add(30 * 24 * time.Hour).Format(time.RFC3339Nano),
	}, nil
}

func (s *stubSmartHomeService) ListRules(context.Context) ([]json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]json.RawMessage, 0, len(s.rules))
	for _, r := range s.rules {
		out = append(out, r)
	}
	return out, nil
}

func (s *stubSmartHomeService) UpsertRule(_ context.Context, _, ruleID string, raw json.RawMessage) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ruleID == "" {
		ruleID = "hr_created_1"
	}
	s.rules[ruleID] = raw
	return raw, nil
}

func (s *stubSmartHomeService) DeleteRule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.rules, id)
	return nil
}

func (s *stubSmartHomeService) TryRule(_ context.Context, _, _ string) ([]appchannel.HomeRuleTryOutcomeView, error) {
	return []appchannel.HomeRuleTryOutcomeView{{ActionIndex: 0, ActionKind: "direct_actuate", Outcome: "executed"}}, nil
}

func (s *stubSmartHomeService) ResumeRule(_ context.Context, id string) (json.RawMessage, error) {
	return json.RawMessage(fmt.Sprintf(`{"id":%q,"enabled":true,"paused_reason":""}`, id)), nil
}

func (s *stubSmartHomeService) DraftRule(_ context.Context, sentence string) (json.RawMessage, []string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.draftErr != nil {
		return nil, nil, s.draftErr
	}
	return json.RawMessage(fmt.Sprintf(`{"name":%q,"trigger_kind":"solar"}`, sentence)), []string{}, nil
}

func (s *stubSmartHomeService) ListAlerts(context.Context) ([]appchannel.HomeAlertView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alerts, nil
}

func (s *stubSmartHomeService) AckAlert(_ context.Context, _ string) (string, error) {
	return time.Now().UTC().Format(time.RFC3339Nano), nil
}

func (s *stubSmartHomeService) CallMeForAlert(_ context.Context, _, _ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.telephonyOK {
		return "", fault.New("telephony_unconfigured", "telephony is not configured")
	}
	return "call_alert_1", nil
}

func requestHomeChallenge(t *testing.T, baseURL, tok, opID, reqDigest, prevDigest string) *appdevice.OperationChallenge {
	t.Helper()
	status, _, raw := doJSON(t, http.MethodPost, baseURL+"/v1/app/operations/"+opID+"/challenge", tok, map[string]any{
		"request_digest": reqDigest,
		"preview_digest": prevDigest,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("POST /v1/app/operations/%s/challenge = %d %s", opID, status, raw)
	}
	var resp struct {
		Nonce         string `json:"nonce"`
		OperationID   string `json:"operation_id"`
		RequestDigest string `json:"request_digest"`
		PreviewDigest string `json:"preview_digest"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil || resp.Nonce == "" {
		t.Fatalf("decode challenge: %v (%s)", err, raw)
	}
	return &appdevice.OperationChallenge{
		Nonce:         resp.Nonce,
		OperationID:   resp.OperationID,
		RequestDigest: resp.RequestDigest,
		PreviewDigest: resp.PreviewDigest,
	}
}

func sha256CanonicalTestJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal digest input: %v", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sha256StringTest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func signHomeChallenge(t *testing.T, priv ed25519.PrivateKey, deviceID string, ch *appdevice.OperationChallenge) *durable.ApprovalUnlockProof {
	t.Helper()
	return signOperationUnlock(t, priv, ch.OperationID, deviceID, ch.RequestDigest, ch.PreviewDigest, ch.Nonce)
}

func TestUIUnlockProofDigestBinding(t *testing.T) {
	t.Parallel()
	sh := newStubSmartHomeService()
	sh.things["lock.front_door"] = appchannel.HomeThingRecord{
		ID:             "lock.front_door",
		Source:         "home_assistant",
		DisplayName:    "Front Door",
		FriendlyName:   "Front Door",
		Domain:         "lock",
		RoomID:         "entry",
		RoomName:       "Entry",
		Choice:         "asks_me",
		AllowedChoices: []string{"not_at_all", "may_look", "asks_me"},
		HazardFloor:    "security_critical",
		HazardClass:    "security_critical",
		Available:      true,
		LastState:      "locked",
	}
	sh.things["cover.garage"] = appchannel.HomeThingRecord{
		ID:          "cover.garage",
		Source:      "home_assistant",
		DisplayName: "Garage Door",
		Domain:      "cover",
		DeviceClass: "garage",
		RoomID:      "garage",
		RoomName:    "Garage",
		Choice:      "asks_me",
		HazardFloor: "security_critical",
		HazardClass: "security_critical",
		Available:   true,
		LastState:   "open",
	}
	sh.things["alarm_control_panel.home"] = appchannel.HomeThingRecord{
		ID:          "alarm_control_panel.home",
		Source:      "home_assistant",
		DisplayName: "Home Alarm",
		Domain:      "alarm_control_panel",
		RoomID:      "entry",
		RoomName:    "Entry",
		Choice:      "asks_me",
		HazardFloor: "security_critical",
		HazardClass: "security_critical",
		Available:   true,
		LastState:   "disarmed",
	}
	sh.things["valve.water_main"] = appchannel.HomeThingRecord{
		ID:          "valve.water_main",
		Source:      "home_assistant",
		DisplayName: "Water Main",
		Domain:      "valve",
		RoomID:      "utility",
		RoomName:    "Utility",
		Choice:      "asks_me",
		HazardFloor: "security_critical",
		HazardClass: "security_critical",
		Available:   true,
		LastState:   "open",
	}
	sh.things["climate.living"] = appchannel.HomeThingRecord{
		ID:          "climate.living",
		Source:      "home_assistant",
		DisplayName: "Living Thermostat",
		Domain:      "climate",
		RoomID:      "living",
		RoomName:    "Living Room",
		Choice:      "may_switch",
		HazardFloor: "reversible_env",
		HazardClass: "reversible_env",
		Available:   true,
		LastState:   "heat",
	}
	sh.things["light.living"] = appchannel.HomeThingRecord{
		ID:          "light.living",
		Source:      "home_assistant",
		DisplayName: "Living Lamp",
		Domain:      "light",
		RoomID:      "living",
		RoomName:    "Living Room",
		Choice:      "not_at_all",
		HazardFloor: "reversible_env",
		HazardClass: "reversible_env",
		Available:   true,
		LastState:   "off",
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.SmartHome = sh
	})
	devID, tok, priv := rig.pairDevice(t, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityConfigAdmin,
	})

	for _, tc := range []struct {
		id       string
		function string
	}{
		{"lock.front_door", "lock"},
		{"cover.garage", "close_cover"},
		{"alarm_control_panel.home", "alarm_arm_home"},
		{"valve.water_main", "close_valve"},
	} {
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-things/"+tc.id+"/do", tok, map[string]any{
			"function": tc.function,
		}, nil)
		if status != http.StatusAccepted {
			t.Fatalf("safe-direction %s.%s without proof = %d %s, want 202", tc.id, tc.function, status, raw)
		}
	}

	status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-things/lock.front_door/do", tok, map[string]any{
		"function": "unlock",
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_required") {
		t.Fatalf("lock.unlock without proof = %d %s, want 403 unlock_proof_required", status, raw)
	}

	reqDigest := sha256CanonicalTestJSON(t, struct {
		EntityID string `json:"entity_id"`
		Function string `json:"function"`
		Value    any    `json:"value,omitempty"`
	}{EntityID: "lock.front_door", Function: "unlock"})
	prevDigest := sha256StringTest("lock.front_door|locked|security_critical")

	chStale := requestHomeChallenge(t, rig.server.URL, tok, "home.ui-actuate", reqDigest, prevDigest)
	staleProof := signHomeChallenge(t, priv, devID, chStale)

	sh.mu.Lock()
	rec := sh.things["lock.front_door"]
	rec.LastState = "jammed"
	sh.things["lock.front_door"] = rec
	sh.mu.Unlock()

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-things/lock.front_door/do", tok, map[string]any{
		"function":     "unlock",
		"unlock_proof": staleProof,
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_stale") {
		t.Fatalf("lock.unlock after state drift = %d %s, want 403 unlock_proof_stale", status, raw)
	}

	freshPrevDigest := sha256StringTest("lock.front_door|jammed|security_critical")
	chFresh := requestHomeChallenge(t, rig.server.URL, tok, "home.ui-actuate", reqDigest, freshPrevDigest)
	freshProof := signHomeChallenge(t, priv, devID, chFresh)

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-things/lock.front_door/do", tok, map[string]any{
		"function":     "unlock",
		"unlock_proof": freshProof,
	}, nil)
	if status != http.StatusAccepted {
		t.Fatalf("lock.unlock with valid fresh proof = %d %s, want 202", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-things/climate.living/do", tok, map[string]any{
		"function": "set_temperature",
		"value":    35.0,
	}, nil)
	if status != http.StatusConflict || !strings.Contains(string(raw), "comfort_limit_exceeded") || !strings.Contains(string(raw), `"min_c":16`) || !strings.Contains(string(raw), `"max_c":28`) {
		t.Fatalf("comfort limit violation = %d %s, want 409 comfort_limit_exceeded with limits", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/home-things/light.living", tok, map[string]any{
		"choice": "may_switch",
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_required") {
		t.Fatalf("expanding choice without proof = %d %s, want 403 unlock_proof_required", status, raw)
	}

	allowDigest := sha256CanonicalTestJSON(t, struct {
		Choice          string `json:"choice"`
		ConfirmReviewed bool   `json:"confirm_reviewed"`
		TargetID        string `json:"target_id"`
	}{Choice: "may_switch", ConfirmReviewed: false, TargetID: "light.living"})
	chAllow := requestHomeChallenge(t, rig.server.URL, tok, "home.devices-allow", allowDigest, allowDigest)
	proofAllow := signHomeChallenge(t, priv, devID, chAllow)

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/home-things/light.living", tok, map[string]any{
		"choice":       "may_switch",
		"unlock_proof": proofAllow,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("expanding choice with proof = %d %s, want 200", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/home-things/light.living", tok, map[string]any{
		"choice":      "not_at_all",
		"custom_name": "Corner Lamp",
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("revoking/renaming choice must succeed without proof = %d %s", status, raw)
	}

	connDigest := sha256CanonicalTestJSON(t, struct {
		BaseURL  string `json:"base_url"`
		HasCAPEM bool   `json:"has_ca_pem"`
	}{BaseURL: "http://192.168.1.50:8123", HasCAPEM: false})
	chConn := requestHomeChallenge(t, rig.server.URL, tok, "home.connect", connDigest, connDigest)
	proofConn := signHomeChallenge(t, priv, devID, chConn)
	status, _, raw = doJSON(t, http.MethodPut, rig.server.URL+"/v1/app/home-connection", tok, map[string]any{
		"base_url":     "http://192.168.1.50:8123",
		"token":        "ha_test_token",
		"unlock_proof": proofConn,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("PUT /v1/app/home-connection = %d %s, want 200", status, raw)
	}

	discDigest := sha256CanonicalTestJSON(t, struct {
		BaseURL  string `json:"base_url"`
		HasCAPEM bool   `json:"has_ca_pem"`
	}{})
	chDisc := requestHomeChallenge(t, rig.server.URL, tok, "home.disconnect", discDigest, discDigest)
	proofDisc := signHomeChallenge(t, priv, devID, chDisc)
	status, _, raw = doJSON(t, http.MethodDelete, rig.server.URL+"/v1/app/home-connection", tok, map[string]any{
		"unlock_proof": proofDisc,
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("DELETE /v1/app/home-connection = %d %s, want 200", status, raw)
	}
}

func TestHomeState300EntitiesPayloadBudget(t *testing.T) {
	t.Parallel()
	sh := newStubSmartHomeService()
	roomNames := []string{"Living Room", "Kitchen", "Bedroom", "Office", "Hallway", "Bath", "Patio", "Garage", "Entry", "Basement"}
	for i := range 300 {
		rid := fmt.Sprintf("room_%02d", i%len(roomNames))
		rname := roomNames[i%len(roomNames)]
		id := fmt.Sprintf("light.lamp_%03d", i)
		sh.things[id] = appchannel.HomeThingRecord{
			ID:           id,
			Source:       "home_assistant",
			DisplayName:  fmt.Sprintf("Lamp %d", i+1),
			FriendlyName: fmt.Sprintf("Lamp %d", i+1),
			Domain:       "light",
			RoomID:       rid,
			RoomName:     rname,
			Choice:       "may_switch",
			HazardFloor:  "reversible_env",
			HazardClass:  "reversible_env",
			Available:    true,
			LastState:    "off",
			Attributes: map[string]any{
				"brightness":          200,
				"supported_features":  63,
				"color_modes":         []string{"xy", "color_temp"},
				"min_mireds":          153,
				"max_mireds":          500,
				"verbose_debug_extra": strings.Repeat("x", 400),
			},
		}
	}
	sh.things["light.hidden_secret"] = appchannel.HomeThingRecord{
		ID:          "light.hidden_secret",
		Source:      "home_assistant",
		DisplayName: "Hidden Secret",
		Domain:      "light",
		RoomID:      "vault",
		RoomName:    "Vault",
		Choice:      "not_at_all",
		Pending:     true,
		Available:   true,
		LastState:   "on",
	}
	sh.things["light.revoked_item"] = appchannel.HomeThingRecord{
		ID:          "light.revoked_item",
		Source:      "home_assistant",
		DisplayName: "Revoked Lamp",
		Domain:      "light",
		RoomID:      "vault",
		RoomName:    "Vault",
		Choice:      "not_at_all",
		Pending:     false,
		Available:   true,
		LastState:   "off",
	}
	for i := range 10 {
		sid := fmt.Sprintf("scene.s_%d", i)
		sh.things[sid] = appchannel.HomeThingRecord{
			ID:              sid,
			Source:          "home_assistant",
			DisplayName:     fmt.Sprintf("Scene %d", i),
			Domain:          "scene",
			Choice:          "may_switch",
			Available:       true,
			LastState:       "scening",
			SceneUseCount:   int64(10 - i),
			SceneLastUsedAt: fmt.Sprintf("2026-12-26T10:%02d:00Z", i),
		}
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.SmartHome = sh
	})
	_, tok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/app/home-state", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	rig.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/home-state = %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	wireBytes := rec.Body.Len()
	if wireBytes > 15*1024 {
		t.Fatalf("gzipped /v1/app/home-state for 300 entities = %d bytes, exceeds 15 KB budget (%d)", wireBytes, 15*1024)
	}

	gzr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	plain, err := io.ReadAll(gzr)
	if err != nil {
		t.Fatalf("read gzipped body: %v", err)
	}
	_ = gzr.Close()

	if strings.Contains(string(plain), "hidden_secret") || strings.Contains(string(plain), "verbose_debug_extra") {
		t.Fatalf("home-state leaked not_at_all entity or raw HA attributes")
	}

	var decoded struct {
		NewCount int `json:"new_count"`
		Scenes   []struct {
			ID string `json:"id"`
		} `json:"scenes"`
		Rooms []struct {
			ID    string `json:"id"`
			Tiles []struct {
				ID string `json:"id"`
			} `json:"tiles"`
		} `json:"rooms"`
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(plain, &decoded); err != nil {
		t.Fatalf("decode home-state: %v", err)
	}
	if decoded.NewCount != 1 {
		t.Fatalf("new_count = %d, want 1", decoded.NewCount)
	}
	if len(decoded.Scenes) != 6 {
		t.Fatalf("scenes len = %d, want capped at 6", len(decoded.Scenes))
	}
	tileCount := 0
	for _, rm := range decoded.Rooms {
		tileCount += len(rm.Tiles)
	}
	if tileCount != 300 {
		t.Fatalf("total tiles = %d, want 300", tileCount)
	}
	if decoded.Summary == "" {
		t.Fatal("expected non-empty plain-language summary")
	}
}

func TestHomeEventCoalescerAndAuxiliaryEndpoints(t *testing.T) {
	t.Parallel()
	hub := turn.NewSessionHub(turn.SessionHubOptions{})
	sub := hub.Subscribe(t.Context(), principal.OwnerID, "", 0)
	defer sub.Close()
	<-sub.Frames()

	coalescer := appchannel.NewHomeEventCoalescer(hub, time.Now)
	defer coalescer.Close()

	for i := range 5 {
		coalescer.Publish(principal.OwnerID, &appchannel.HomeChangedData{
			Kind:     "entity_state",
			EntityID: "sensor.power",
			Tile:     json.RawMessage(fmt.Sprintf(`{"state":"%d"}`, i)),
		})
	}
	coalescer.Publish(principal.OwnerID, &appchannel.HomeChangedData{
		Kind:     "command_result",
		EntityID: "light.living",
		Command:  json.RawMessage(`{"status":"confirmed"}`),
	})

	immediate := <-sub.Frames()
	if immediate.Stream != turn.HubStreamHome || immediate.Type != "home.changed" || !strings.Contains(string(immediate.Payload), "command_result") {
		t.Fatalf("expected immediate command_result frame on HubStreamHome, got %+v", immediate)
	}

	select {
	case coalesced := <-sub.Frames():
		if coalesced.Stream != turn.HubStreamHome || !strings.Contains(string(coalesced.Payload), `"state":"4"`) {
			t.Fatalf("expected coalesced trailing-edge sensor.power=4 frame, got %s", string(coalesced.Payload))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for coalesced entity_state frame")
	}

	sh := newStubSmartHomeService()
	sh.draftErr = fault.New("ai_offline", "provider unreachable")
	sh.findErr = fault.New("rate_limited", "try again in 10s")
	sh.telephonyOK = false
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.SmartHome = sh
	})
	_, tok, _ := rig.pairDevice(t, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityConfigAdmin,
	})

	status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-rules/draft", tok, map[string]any{"sentence": "dim lights at sunset"}, nil)
	if status != http.StatusServiceUnavailable || !strings.Contains(string(raw), "ai_offline") {
		t.Fatalf("draft while AI offline = %d %s, want 503 ai_offline", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-connection/find", tok, map[string]any{}, nil)
	if status != http.StatusTooManyRequests || !strings.Contains(string(raw), "rate_limited") {
		t.Fatalf("rate-limited find = %d %s, want 429 rate_limited", status, raw)
	}
	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-alerts/alert_1/call-me", tok, map[string]any{}, nil)
	if status != http.StatusConflict || !strings.Contains(string(raw), "telephony_unconfigured") {
		t.Fatalf("call-me without telephony = %d %s, want 409 telephony_unconfigured", status, raw)
	}
}

type stubAmbientHomeService struct {
	mu     sync.Mutex
	things map[string]appchannel.HomeThingRecord
}

func (a *stubAmbientHomeService) ListHomeThings(_ context.Context, _ string) ([]appchannel.HomeThingRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]appchannel.HomeThingRecord, 0, len(a.things))
	for k := range a.things {
		out = append(out, a.things[k])
	}
	return out, nil
}

func (a *stubAmbientHomeService) GetHomeThing(_ context.Context, _, id string) (appchannel.HomeThingRecord, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.things[id]
	return rec, ok, nil
}

func (a *stubAmbientHomeService) UpdateHomeThing(_ context.Context, _, id string, choice, customName, roomID *string) (appchannel.HomeThingRecord, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.things[id]
	if !ok {
		return appchannel.HomeThingRecord{}, fault.New("ambient_not_found", "not found")
	}
	if choice != nil {
		rec.Choice = *choice
	}
	if customName != nil {
		rec.CustomName = *customName
	}
	if roomID != nil {
		rec.RoomID = *roomID
	}
	a.things[id] = rec
	return rec, nil
}

func (a *stubAmbientHomeService) ForgetMissingHomeThing(_ context.Context, _, id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.things, id)
	return nil
}

func TestBulkRoomChoiceProofDirectionAndAmbientNodes(t *testing.T) {
	t.Parallel()
	sh := newStubSmartHomeService()
	sh.things["light.study"] = appchannel.HomeThingRecord{
		ID:          "light.study",
		Source:      "home_assistant",
		DisplayName: "Study Lamp",
		Domain:      "light",
		RoomID:      "study",
		RoomName:    "Study",
		Choice:      "not_at_all",
		Pending:     true,
		HazardFloor: "reversible_env",
		Available:   true,
		LastState:   "off",
	}
	amb := &stubAmbientHomeService{
		things: map[string]appchannel.HomeThingRecord{
			"node_study_fan": {
				ID:          "node_study_fan",
				Source:      "ambient_node",
				DisplayName: "Study Fan Node",
				Domain:      "smart_home",
				RoomID:      "study",
				RoomName:    "Study",
				Choice:      "not_at_all",
				Pending:     true,
				HazardFloor: "reversible_env",
				Available:   true,
				LastState:   "active",
			},
			"node_study_revoked": {
				ID:          "node_study_revoked",
				Source:      "ambient_node",
				DisplayName: "Revoked Sensor",
				Domain:      "smart_home",
				RoomID:      "study",
				RoomName:    "Study",
				Choice:      "not_at_all",
				Pending:     false,
				HazardFloor: "informational",
				Available:   false,
				LastState:   "revoked",
			},
			"node_study_missing": {
				ID:           "node_study_missing",
				Source:       "ambient_node",
				DisplayName:  "Missing Node",
				Domain:       "smart_home",
				RoomID:       "study",
				RoomName:     "Study",
				Choice:       "not_at_all",
				MissingSince: "2026-12-20T00:00:00Z",
				HazardFloor:  "informational",
				Available:    false,
				LastState:    "revoked",
			},
		},
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.SmartHome = sh
		opts.AmbientHome = amb
	})
	devID, tok, priv := rig.pairDevice(t, []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityConfigAdmin,
	})

	status, _, raw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/home-state", tok, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/app/home-state = %d %s", status, raw)
	}
	var stateResp struct {
		NewCount int `json:"new_count"`
	}
	if err := json.Unmarshal(raw, &stateResp); err != nil || stateResp.NewCount != 2 {
		t.Fatalf("new_count must count only pending (not revoked/missing) items = %d (%s)", stateResp.NewCount, raw)
	}

	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/home-things", tok, nil, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/app/home-things = %d %s", status, raw)
	}
	if strings.Contains(string(raw), "node_study_missing") {
		t.Fatalf("home-things without include_missing must omit missing ambient nodes: %s", raw)
	}
	status, _, raw = doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/home-things?include_missing=1", tok, nil, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "node_study_missing") {
		t.Fatalf("home-things with include_missing=1 must include missing ambient nodes: %d %s", status, raw)
	}

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-rooms/study/choice", tok, map[string]any{
		"choice": "may_look",
	}, nil)
	if status != http.StatusForbidden || !strings.Contains(string(raw), "unlock_proof_required") {
		t.Fatalf("expanding not_at_all -> may_look must require unlock_proof: %d %s", status, raw)
	}

	lookDigest := sha256CanonicalTestJSON(t, struct {
		Choice          string `json:"choice"`
		ConfirmReviewed bool   `json:"confirm_reviewed"`
		TargetID        string `json:"target_id"`
	}{Choice: "may_look", ConfirmReviewed: false, TargetID: "study"})
	chLook := requestHomeChallenge(t, rig.server.URL, tok, "home.devices-allow", lookDigest, lookDigest)
	proofLook := signHomeChallenge(t, priv, devID, chLook)
	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-rooms/study/choice", tok, map[string]any{
		"choice":       "may_look",
		"unlock_proof": proofLook,
	}, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), "node_study_fan") || !strings.Contains(string(raw), "light.study") {
		t.Fatalf("expanding to may_look with proof must update HA + ambient nodes: %d %s", status, raw)
	}

	sh.mu.Lock()
	rec := sh.things["light.study"]
	rec.Choice = "may_switch"
	sh.things["light.study"] = rec
	sh.mu.Unlock()
	amb.mu.Lock()
	af := amb.things["node_study_fan"]
	af.Choice = "may_switch"
	amb.things["node_study_fan"] = af
	delete(amb.things, "node_study_revoked")
	amb.mu.Unlock()

	status, _, raw = doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/home-rooms/study/choice", tok, map[string]any{
		"choice": "asks_me",
	}, nil)
	if status != http.StatusOK {
		t.Fatalf("narrowing may_switch -> asks_me must NOT require unlock_proof: %d %s", status, raw)
	}
}

func TestSmartHomeChallengeRejectsNonOwnerAndUnreachableMaps422(t *testing.T) {
	t.Parallel()
	sh := newStubSmartHomeService()
	sh.connectErr = fault.New("ha_unreachable", "Home Assistant could not be reached")
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.SmartHome = sh
	})

	trustedTok := issueTestDeviceToken(t, rig.db, rig.store, "trusted-guest", string(principal.ClassTrusted), []string{
		appdevice.CapabilityChat,
		appdevice.CapabilityApprovals,
		appdevice.CapabilityConfigAdmin,
	})
	digest := sha256StringTest("probe")
	for _, opID := range []string{"home.ui-actuate", "home.devices-allow", "home.connect", "home.disconnect"} {
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+opID+"/challenge", trustedTok, map[string]any{
			"request_digest": digest,
			"preview_digest": digest,
		}, nil)
		if status != http.StatusUnauthorized && status != http.StatusForbidden {
			t.Fatalf("non-owner challenge %s = %d %s, want 401/403", opID, status, raw)
		}
	}

	_, chatOnlyTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	for _, opID := range []string{"home.ui-actuate", "home.devices-allow", "home.connect", "home.disconnect"} {
		status, _, raw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/operations/"+opID+"/challenge", chatOnlyTok, map[string]any{
			"request_digest": digest,
			"preview_digest": digest,
		}, nil)
		if status != http.StatusForbidden {
			t.Fatalf("chat-only owner challenge %s = %d %s, want 403", opID, status, raw)
		}
	}

	devID, ownerTok, priv := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	connDigest := sha256CanonicalTestJSON(t, struct {
		BaseURL  string `json:"base_url"`
		HasCAPEM bool   `json:"has_ca_pem"`
	}{BaseURL: "http://192.168.1.99:8123", HasCAPEM: false})
	chConn := requestHomeChallenge(t, rig.server.URL, ownerTok, "home.connect", connDigest, connDigest)
	proofConn := signHomeChallenge(t, priv, devID, chConn)
	status, _, raw := doJSON(t, http.MethodPut, rig.server.URL+"/v1/app/home-connection", ownerTok, map[string]any{
		"base_url":     "http://192.168.1.99:8123",
		"token":        "ha_test_token",
		"unlock_proof": proofConn,
	}, nil)
	if status != http.StatusUnprocessableEntity || !strings.Contains(string(raw), "ha_unreachable") {
		t.Fatalf("PUT /v1/app/home-connection unreachable = %d %s, want 422 ha_unreachable", status, raw)
	}
}
