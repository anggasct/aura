package appchannel_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubGoalsService struct {
	ownerID string
	items   map[string]appchannel.GoalView
}

func (s *stubGoalsService) List(_ context.Context, ownerID string) (*appchannel.GoalsListResponse, error) {
	if ownerID != s.ownerID {
		return &appchannel.GoalsListResponse{Items: []appchannel.GoalView{}}, nil
	}
	items := make([]appchannel.GoalView, 0, len(s.items))
	for k := range s.items {
		items = append(items, s.items[k])
	}
	return &appchannel.GoalsListResponse{Items: items}, nil
}

func (s *stubGoalsService) Get(_ context.Context, ownerID, id string) (*appchannel.GoalView, error) {
	if ownerID != s.ownerID {
		return nil, fault.New(appchannel.ErrorCodeNotFound, "goal not found")
	}
	item, ok := s.items[id]
	if !ok {
		return nil, fault.New(appchannel.ErrorCodeNotFound, "goal not found")
	}
	return &item, nil
}

func TestGoalsRoutesListGetAndNotFound(t *testing.T) {
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema())
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db})

	ownerPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ownerDER, _ := x509.MarshalPKIXPublicKey(&ownerPriv.PublicKey)
	_, ownerToken, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Owner Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(ownerDER),
		Capabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityApprovals},
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	deadline := now.Add(30 * 24 * time.Hour)
	goalView := appchannel.GoalView{
		ID:         "goal_1",
		Title:      "Watch flight price",
		State:      "waiting_answer",
		DeadlineAt: &deadline,
		Steps:      []appchannel.GoalStepView{{ID: "s1", Title: "Check prices", State: "done", Result: "Found under Rp5.000.000"}},
		Question: &appchannel.GoalQuestionView{
			ID:      "gq_1",
			Text:    "Airline A or Airline B?",
			Options: []string{"Airline A", "Airline B"},
			Outside: true,
		},
		Limits: appchannel.GoalLimitsView{
			ByItself:     []string{"web_fetch"},
			AsksBefore:   []string{"email_send"},
			SpentMicros:  15000,
			BudgetMicros: 5000000,
		},
		Checks:  []appchannel.GoalCheckView{{At: now, Result: "question_asked", Summary: "Waiting for owner choice"}},
		Actions: []string{"check", "pause", "cancel"},
	}
	goalsSvc := &stubGoalsService{
		ownerID: principal.OwnerID,
		items:   map[string]appchannel.GoalView{"goal_1": goalView},
	}
	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config: &cfg,
		Store:  store,
		Hub:    turn.NewSessionHub(turn.SessionHubOptions{}),
		Goals:  goalsSvc,
	})
	if err != nil {
		t.Fatal(err)
	}

	reqList := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/goals", http.NoBody)
	reqList.Header.Set("Authorization", "Bearer "+ownerToken)
	recList := httptest.NewRecorder()
	h.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/goals status = %d body = %s", recList.Code, recList.Body.String())
	}
	var listResp appchannel.GoalsListResponse
	if err := json.Unmarshal(recList.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].ID != "goal_1" || listResp.Items[0].Question == nil {
		t.Fatalf("unexpected goals list: %+v", listResp)
	}

	reqGet := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/goals/goal_1", http.NoBody)
	reqGet.Header.Set("Authorization", "Bearer "+ownerToken)
	recGet := httptest.NewRecorder()
	h.ServeHTTP(recGet, reqGet)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/goals/goal_1 status = %d body = %s", recGet.Code, recGet.Body.String())
	}
	var got appchannel.GoalView
	if err := json.Unmarshal(recGet.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "goal_1" || got.State != "waiting_answer" || got.Question == nil || got.Question.ID != "gq_1" {
		t.Fatalf("unexpected goal detail: %+v", got)
	}

	reqMissing := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/goals/goal_missing", http.NoBody)
	reqMissing.Header.Set("Authorization", "Bearer "+ownerToken)
	recMissing := httptest.NewRecorder()
	h.ServeHTTP(recMissing, reqMissing)
	if recMissing.Code != http.StatusNotFound {
		t.Fatalf("GET /v1/app/goals/goal_missing status = %d, want 404", recMissing.Code)
	}
}
