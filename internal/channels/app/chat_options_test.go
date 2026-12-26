package appchannel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/fault"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type fakeChatOptionsCatalog struct {
	localOnly bool
	models    []appchannel.ChatModelOption
	paces     []string
}

func (f *fakeChatOptionsCatalog) ModelsAvailable(_ context.Context, _ string, localOnly bool) []appchannel.ChatModelOption {
	out := make([]appchannel.ChatModelOption, len(f.models))
	for i, m := range f.models {
		if localOnly && m.EgressZone != "local" {
			m.Available = false
		}
		out[i] = m
	}
	return out
}

func (f *fakeChatOptionsCatalog) PacesAvailable(_ context.Context, _, _ string) []string {
	return slices.Clone(f.paces)
}

func (f *fakeChatOptionsCatalog) ValidateModel(_ context.Context, _, modelID string, localOnly bool) (appchannel.ChatModelOption, error) {
	for _, m := range f.models {
		if m.ID == modelID {
			if localOnly && m.EgressZone != "local" {
				return appchannel.ChatModelOption{}, fault.New(appchannel.ErrorCodeForbidden, "this chat is local-only and cannot use a cloud model")
			}
			if !m.Available {
				return appchannel.ChatModelOption{}, fault.New(appchannel.ErrorCodeModelUnavailable, "selected model is unavailable")
			}
			return m, nil
		}
	}
	return appchannel.ChatModelOption{}, fault.New(appchannel.ErrorCodeModelUnavailable, "selected model is not configured")
}

func (f *fakeChatOptionsCatalog) IsLocalOnly(_ context.Context, _ string) bool {
	return f.localOnly
}

func TestAppChatOptionsPersistenceHonestPacesLocalOnlyAndPerMessagePrecedence(t *testing.T) {
	t.Parallel()
	catalog := &fakeChatOptionsCatalog{
		localOnly: false,
		paces:     []string{"balanced"},
		models: []appchannel.ChatModelOption{
			{ID: "local-qwen", Label: "Qwen Local", EgressZone: "local", Reasoning: false, Vision: false, Tools: true, Available: true},
			{ID: "cloud-pro", Label: "Cloud Pro", EgressZone: "cloud", Reasoning: true, Vision: true, Tools: true, Available: true},
		},
	}

	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.ChatOptions = catalog
	})
	_, tok, _ := rig.pairDevice(t, []string{"chat"})

	createStatus, _, createRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions", tok, map[string]any{
		"agent_id": "main",
	}, nil)
	if createStatus != http.StatusCreated {
		t.Fatalf("POST /v1/app/sessions status = %d body=%s", createStatus, createRaw)
	}
	var created struct {
		Session struct {
			ID              string                       `json:"id"`
			PacesAvailable  []string                     `json:"paces_available"`
			ModelsAvailable []appchannel.ChatModelOption `json:"models_available"`
		} `json:"session"`
	}
	if err := json.Unmarshal(createRaw, &created); err != nil {
		t.Fatalf("decode created session: %v", err)
	}
	if !slices.Equal(created.Session.PacesAvailable, []string{"balanced"}) || len(created.Session.ModelsAvailable) != 2 {
		t.Fatalf("POST /v1/app/sessions missing chat options metadata: paces=%v models=%+v", created.Session.PacesAvailable, created.Session.ModelsAvailable)
	}
	if !created.Session.ModelsAvailable[1].Vision || !created.Session.ModelsAvailable[1].Tools {
		t.Fatalf("POST /v1/app/sessions model metadata missing vision/tools: %+v", created.Session.ModelsAvailable[1])
	}
	sessID := created.Session.ID

	patchStatus, _, patchRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, tok, map[string]any{
		"pace":  "thorough",
		"model": "cloud-pro",
		"learn": false,
	}, nil)
	if patchStatus != http.StatusOK {
		t.Fatalf("PATCH non-security chat options without unlock_proof status = %d, want 200 (body=%s)", patchStatus, patchRaw)
	}
	var patched struct {
		Pace           string   `json:"pace"`
		Model          string   `json:"model"`
		Learn          *bool    `json:"learn"`
		PacesAvailable []string `json:"paces_available"`
	}
	if err := json.Unmarshal(patchRaw, &patched); err != nil {
		t.Fatalf("decode patch response: %v", err)
	}
	if patched.Pace != "thorough" || patched.Model != "cloud-pro" || patched.Learn == nil || *patched.Learn {
		t.Fatalf("patched options = %+v, want pace=thorough model=cloud-pro learn=false", patched)
	}
	if !slices.Equal(patched.PacesAvailable, []string{"balanced"}) {
		t.Fatalf("paces_available = %v, want honest [balanced]", patched.PacesAvailable)
	}

	unknownModelStatus, _, unknownModelRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, tok, map[string]any{
		"model": "missing-model",
	}, nil)
	if unknownModelStatus != http.StatusConflict {
		t.Fatalf("PATCH unknown model status = %d, want 409 model_unavailable (body=%s)", unknownModelStatus, unknownModelRaw)
	}

	msgStatus, _, msgRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+sessID+"/messages", tok, map[string]any{
		"text": "use session options",
	}, nil)
	if msgStatus != http.StatusAccepted {
		t.Fatalf("POST message with session options status = %d, want 202 (body=%s)", msgStatus, msgRaw)
	}
	rig.turns.mu.Lock()
	firstTurn := *rig.turns.submitted[0]
	rig.turns.mu.Unlock()
	if firstTurn.TierHint != runtimeingress.TierHintDeep || firstTurn.EffortHint != runtimeingress.EffortHigh || firstTurn.ModelOverride != "cloud-pro" {
		t.Fatalf("first turn = (tier=%q, effort=%q, model=%q), want (deep, high, cloud-pro)", firstTurn.TierHint, firstTurn.EffortHint, firstTurn.ModelOverride)
	}

	overrideStatus, _, overrideRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+sessID+"/messages", tok, map[string]any{
		"text":        "per-message override wins",
		"tier_hint":   "fast",
		"effort_hint": "low",
	}, nil)
	if overrideStatus != http.StatusAccepted {
		t.Fatalf("POST message with per-message override status = %d, want 202 (body=%s)", overrideStatus, overrideRaw)
	}
	rig.turns.mu.Lock()
	secondTurn := *rig.turns.submitted[1]
	rig.turns.mu.Unlock()
	if secondTurn.TierHint != runtimeingress.TierHintFast || secondTurn.EffortHint != runtimeingress.EffortLow {
		t.Fatalf("second turn per-message hints = (tier=%q, effort=%q), want (fast, low)", secondTurn.TierHint, secondTurn.EffortHint)
	}

	catalog.localOnly = true
	cloudInLocalStatus, _, cloudInLocalRaw := doJSON(t, http.MethodPatch, rig.server.URL+"/v1/app/sessions/"+sessID, tok, map[string]any{
		"model": "cloud-pro",
	}, nil)
	if cloudInLocalStatus != http.StatusForbidden {
		t.Fatalf("PATCH cloud model in local-only mode status = %d, want 403 (body=%s)", cloudInLocalStatus, cloudInLocalRaw)
	}

	driftedMsgStatus, _, driftedMsgRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions/"+sessID+"/messages", tok, map[string]any{
		"text": "should be refused after local-only drift",
	}, nil)
	if driftedMsgStatus != http.StatusConflict {
		t.Fatalf("POST message with drifted cloud model in local-only mode status = %d, want 409 model_unavailable (body=%s)", driftedMsgStatus, driftedMsgRaw)
	}

	createNewStatus, _, createNewRaw := doJSON(t, http.MethodPost, rig.server.URL+"/v1/app/sessions", tok, map[string]any{
		"agent_id": "main",
	}, nil)
	if createNewStatus != http.StatusCreated {
		t.Fatalf("POST second session status = %d body=%s", createNewStatus, createNewRaw)
	}
	listStatus, _, listRaw := doJSON(t, http.MethodGet, rig.server.URL+"/v1/app/sessions", tok, nil, nil)
	if listStatus != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions status = %d body=%s", listStatus, listRaw)
	}
	var listed struct {
		Sessions []struct {
			ID    string `json:"id"`
			Pace  string `json:"pace"`
			Model string `json:"model"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(listRaw, &listed); err != nil {
		t.Fatalf("decode sessions list: %v", err)
	}
	for _, s := range listed.Sessions {
		if s.ID != sessID && (s.Pace != "" || s.Model != "") {
			t.Fatalf("new session %s carried over options from previous chat: pace=%q model=%q", s.ID, s.Pace, s.Model)
		}
	}
}
