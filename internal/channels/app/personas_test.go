package appchannel_test

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
)

type stubPersonaLookup struct {
	defaultID string
	personas  []appchannel.PersonaSummary
}

func (s stubPersonaLookup) HasAgent(agentID string) bool {
	for i := range s.personas {
		if s.personas[i].ID == agentID {
			return true
		}
	}
	return false
}

func (s stubPersonaLookup) DefaultAgentID() string {
	return s.defaultID
}

func (s stubPersonaLookup) ListPersonas() []appchannel.PersonaSummary {
	return slices.Clone(s.personas)
}

func TestAppPersonasEndpointAuthCapabilityAndOrdering(t *testing.T) {
	t.Parallel()
	personas := stubPersonaLookup{
		defaultID: "main",
		personas: []appchannel.PersonaSummary{
			{
				ID:          "writer",
				Name:        "Writer",
				Description: "Long-form writing specialist",
				ModelRoute:  "creative",
			},
			{
				ID:          "alpha-b",
				Name:        "alpha",
				Description: "Second alpha persona",
				ModelRoute:  "secondary",
			},
			{
				ID:          "main",
				Name:        "Aura",
				Description: "Default personal assistant",
				IsDefault:   true,
				ModelRoute:  "primary",
			},
			{
				ID:          "alpha-a",
				Name:        "Alpha",
				Description: "First alpha persona",
				ModelRoute:  "primary",
			},
		},
	}
	rig := newTestRigWithPersonas(t, personas)
	client := rig.server.Client()

	unauthReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest unauth: %v", err)
	}
	unauthResp, err := client.Do(unauthReq)
	if err != nil {
		t.Fatalf("GET personas unauth: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthResp.StatusCode)
	}

	_, approvalsOnlyCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityApprovals})
	forbidReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest forbid: %v", err)
	}
	forbidReq.Header.Set("Authorization", "Bearer "+approvalsOnlyCred)
	forbidResp, err := client.Do(forbidReq)
	if err != nil {
		t.Fatalf("GET personas without chat cap: %v", err)
	}
	_ = forbidResp.Body.Close()
	if forbidResp.StatusCode != http.StatusForbidden {
		t.Fatalf("without chat cap status = %d, want 403", forbidResp.StatusCode)
	}

	_, chatCred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	okReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rig.server.URL+"/v1/app/personas", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest ok: %v", err)
	}
	okReq.Header.Set("Authorization", "Bearer "+chatCred)
	okResp, err := client.Do(okReq)
	if err != nil {
		t.Fatalf("GET personas ok: %v", err)
	}
	defer func() { _ = okResp.Body.Close() }()
	if okResp.StatusCode != http.StatusOK {
		t.Fatalf("ok status = %d, want 200", okResp.StatusCode)
	}
	var out struct {
		DefaultAgentID string                      `json:"default_agent_id"`
		Personas       []appchannel.PersonaSummary `json:"personas"`
	}
	if err := json.NewDecoder(okResp.Body).Decode(&out); err != nil {
		t.Fatalf("decode personas: %v", err)
	}
	if out.DefaultAgentID != "main" {
		t.Fatalf("default_agent_id = %q, want main", out.DefaultAgentID)
	}
	want := []appchannel.PersonaSummary{
		{
			ID:          "main",
			Name:        "Aura",
			Description: "Default personal assistant",
			IsDefault:   true,
			ModelRoute:  "primary",
		},
		{
			ID:          "alpha-a",
			Name:        "Alpha",
			Description: "First alpha persona",
			IsDefault:   false,
			ModelRoute:  "primary",
		},
		{
			ID:          "alpha-b",
			Name:        "alpha",
			Description: "Second alpha persona",
			IsDefault:   false,
			ModelRoute:  "secondary",
		},
		{
			ID:          "writer",
			Name:        "Writer",
			Description: "Long-form writing specialist",
			IsDefault:   false,
			ModelRoute:  "creative",
		},
	}
	if !slices.Equal(out.Personas, want) {
		t.Fatalf("personas = %+v, want %+v", out.Personas, want)
	}
}

func TestAppPersonasEndpointNilAndEmptyFallbacks(t *testing.T) {
	t.Parallel()
	nilRig := newTestRig(t)
	_, cred, _ := nilRig.pairDevice(t, []string{appdevice.CapabilityChat})
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, nilRig.server.URL+"/v1/app/personas", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest nil personas: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+cred)
	resp, err := nilRig.server.Client().Do(req)
	if err != nil {
		t.Fatalf("GET personas nil lookup: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("nil lookup status = %d, want 200", resp.StatusCode)
	}
	var nilOut struct {
		DefaultAgentID string                      `json:"default_agent_id"`
		Personas       []appchannel.PersonaSummary `json:"personas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&nilOut); err != nil {
		t.Fatalf("decode nil lookup: %v", err)
	}
	if nilOut.DefaultAgentID != "main" || len(nilOut.Personas) != 1 || nilOut.Personas[0].ID != "main" || nilOut.Personas[0].Name != "Aura" || !nilOut.Personas[0].IsDefault {
		t.Fatalf("nil lookup out = %+v", nilOut)
	}

	emptyRig := newTestRigWithPersonas(t, stubPersonaLookup{defaultID: "main", personas: nil})
	_, emptyCred, _ := emptyRig.pairDevice(t, []string{appdevice.CapabilityChat})
	emptyReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, emptyRig.server.URL+"/v1/app/personas", http.NoBody)
	if err != nil {
		t.Fatalf("NewRequest empty personas: %v", err)
	}
	emptyReq.Header.Set("Authorization", "Bearer "+emptyCred)
	emptyResp, err := emptyRig.server.Client().Do(emptyReq)
	if err != nil {
		t.Fatalf("GET personas empty lookup: %v", err)
	}
	raw, readErr := io.ReadAll(emptyResp.Body)
	_ = emptyResp.Body.Close()
	if readErr != nil {
		t.Fatalf("read empty personas: %v", readErr)
	}
	if emptyResp.StatusCode != http.StatusOK {
		t.Fatalf("empty lookup status = %d, want 200", emptyResp.StatusCode)
	}
	if !strings.Contains(string(raw), `"personas":[]`) {
		t.Fatalf("expected non-null empty personas array, got %s", string(raw))
	}
}
