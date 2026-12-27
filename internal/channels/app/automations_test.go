package appchannel_test

import (
	"bytes"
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
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubAutomationsService struct {
	listResp   *appchannel.AutomationsListResponse
	detailResp *appchannel.AutomationDetailResponse
	runsResp   *appchannel.AutomationRunsResponse
	runResp    *appchannel.AutomationRunDetailResponse
	answerFn   func(ctx context.Context, ownerID, id string, req *appchannel.ReminderAnswerRequest) (*appchannel.ReminderAnswerResponse, error)
}

func (s *stubAutomationsService) List(context.Context, string) (*appchannel.AutomationsListResponse, error) {
	return s.listResp, nil
}

func (s *stubAutomationsService) Get(context.Context, string, string) (*appchannel.AutomationDetailResponse, error) {
	if s.detailResp == nil {
		return nil, fault.New(appchannel.ErrorCodeNotFound, "automation not found")
	}
	return s.detailResp, nil
}

func (s *stubAutomationsService) Runs(context.Context, string, string, string, int) (*appchannel.AutomationRunsResponse, error) {
	return s.runsResp, nil
}

func (s *stubAutomationsService) RunDetail(context.Context, string, string, string) (*appchannel.AutomationRunDetailResponse, error) {
	return s.runResp, nil
}

func (s *stubAutomationsService) AnswerReminder(ctx context.Context, ownerID, id string, req *appchannel.ReminderAnswerRequest) (*appchannel.ReminderAnswerResponse, error) {
	if s.answerFn != nil {
		return s.answerFn(ctx, ownerID, id, req)
	}
	return &appchannel.ReminderAnswerResponse{
		ID:           id,
		OccurrenceID: req.OccurrenceID,
		Answer:       req.Answer,
		AnsweredAt:   time.Now().UTC(),
		MaxSnoozes:   12,
		CanSnooze:    true,
	}, nil
}

type haltedGateStub struct{}

func (haltedGateStub) IsHalted(context.Context, string) (bool, error) { return true, nil }

func TestAutomationsEndpointsAndHaltCarveOutForAnswer(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema())
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

	ownerPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey owner: %v", err)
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
		t.Fatalf("CreateBootstrapOwnerDevice owner: %v", err)
	}

	guestPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	guestDER, _ := x509.MarshalPKIXPublicKey(&guestPriv.PublicKey)
	guestDev, guestToken, err := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
		OwnerID:      principal.OwnerID,
		DeviceName:   "Guest Phone",
		Platform:     appdevice.PlatformIOS,
		PublicKeyAlg: appdevice.KeyAlgECDSAP256,
		PublicKeyB64: base64.StdEncoding.EncodeToString(guestDER),
		Capabilities: []string{appdevice.CapabilityChat},
	})
	if err != nil {
		t.Fatalf("CreateBootstrapOwnerDevice guest: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE app_device SET capabilities_json = '["approvals"]' WHERE id = ?`, guestDev.ID); err != nil {
		t.Fatalf("restrict device capabilities: %v", err)
	}

	answered := false
	svc := &stubAutomationsService{
		listResp: &appchannel.AutomationsListResponse{
			Items: []appchannel.AutomationItemView{{
				ID:        "job_1",
				Source:    "reminder",
				Title:     "Call dentist",
				Mode:      "remind",
				Once:      true,
				Ring:      true,
				State:     "active",
				StateText: "Today at 17:00",
				Starts:    []appchannel.AutomationStartView{{ID: "time:job_1", Kind: "time", Text: "Today at 17:00"}},
				Actions:   []string{"edit", "delete"},
			}},
			Today:        appchannel.AutomationsTodayView{Runs: 2, CostMicros: 5000},
			TimezoneText: "All times in Jakarta time",
		},
		detailResp: &appchannel.AutomationDetailResponse{
			AutomationItemView: appchannel.AutomationItemView{ID: "job_1", Source: "reminder", Title: "Call dentist", Mode: "remind", State: "active", StateText: "On", Starts: []appchannel.AutomationStartView{}, Actions: []string{"delete"}},
		},
		runsResp: &appchannel.AutomationRunsResponse{
			Items: []appchannel.AutomationRunView{{ID: "occ_1", JobID: "job_1", State: "reminded", StateText: "Reminded", Told: true}},
		},
		runResp: &appchannel.AutomationRunDetailResponse{
			AutomationRunView: appchannel.AutomationRunView{ID: "occ_1", JobID: "job_1", State: "reminded", StateText: "Reminded", Told: true},
		},
		answerFn: func(_ context.Context, _ string, id string, req *appchannel.ReminderAnswerRequest) (*appchannel.ReminderAnswerResponse, error) {
			if answered {
				return nil, fault.New(appchannel.ErrorCodeReminderAnswered, "already answered")
			}
			answered = true
			return &appchannel.ReminderAnswerResponse{
				ID:           id,
				OccurrenceID: req.OccurrenceID,
				Answer:       req.Answer,
				AnsweredAt:   now,
				MaxSnoozes:   12,
				CanSnooze:    true,
			}, nil
		},
	}

	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:      &cfg,
		Store:       store,
		Hub:         turn.NewSessionHub(turn.SessionHubOptions{}),
		HaltGate:    haltedGateStub{},
		Automations: svc,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	doReq := func(method, path, token string, body any) *http.Response {
		var rdr *bytes.Reader
		if body != nil {
			b, mErr := json.Marshal(body)
			if mErr != nil {
				t.Fatalf("marshal request body: %v", mErr)
			}
			rdr = bytes.NewReader(b)
		} else {
			rdr = bytes.NewReader(nil)
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		return resp
	}

	guestResp := doReq(http.MethodGet, "/v1/app/automations", guestToken, nil)
	_ = guestResp.Body.Close()
	if guestResp.StatusCode != http.StatusForbidden {
		t.Errorf("guest GET /v1/app/automations status = %d, want 403", guestResp.StatusCode)
	}

	listResp := doReq(http.MethodGet, "/v1/app/automations", ownerToken, nil)
	var listBody appchannel.AutomationsListResponse
	_ = json.NewDecoder(listResp.Body).Decode(&listBody)
	_ = listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(listBody.Items) != 1 || listBody.TimezoneText != "All times in Jakarta time" {
		t.Fatalf("GET /v1/app/automations = (%d, %+v)", listResp.StatusCode, listBody)
	}

	detailResp := doReq(http.MethodGet, "/v1/app/automations/job_1", ownerToken, nil)
	_ = detailResp.Body.Close()
	if detailResp.StatusCode != http.StatusOK {
		t.Errorf("GET /v1/app/automations/job_1 status = %d, want 200", detailResp.StatusCode)
	}

	runsResp := doReq(http.MethodGet, "/v1/app/automations/job_1/runs", ownerToken, nil)
	_ = runsResp.Body.Close()
	if runsResp.StatusCode != http.StatusOK {
		t.Errorf("GET /v1/app/automations/job_1/runs status = %d, want 200", runsResp.StatusCode)
	}

	runResp := doReq(http.MethodGet, "/v1/app/automations/job_1/runs/occ_1", ownerToken, nil)
	_ = runResp.Body.Close()
	if runResp.StatusCode != http.StatusOK {
		t.Errorf("GET /v1/app/automations/job_1/runs/occ_1 status = %d, want 200", runResp.StatusCode)
	}

	ansResp := doReq(http.MethodPost, "/v1/app/automations/job_1/answer", ownerToken, map[string]string{"occurrence_id": "occ_1", "answer": "done"})
	_ = ansResp.Body.Close()
	if ansResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /v1/app/automations/job_1/answer during owner_halt status = %d, want 200 (exempt from 423)", ansResp.StatusCode)
	}

	dupResp := doReq(http.MethodPost, "/v1/app/automations/job_1/answer", ownerToken, map[string]string{"occurrence_id": "occ_1", "answer": "later"})
	_ = dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate answer status = %d, want 409", dupResp.StatusCode)
	}
}

type stubScheduleChangedOps struct{}

func (stubScheduleChangedOps) Catalog() []operation.ChatGroup { return nil }
func (stubScheduleChangedOps) Operation(id string) (*operation.Descriptor, error) {
	return &operation.Descriptor{ID: id, Risk: operation.RiskChange, Confirmation: operation.ConfirmPreviewUntilApply}, nil
}
func (stubScheduleChangedOps) Preview(context.Context, *operation.Caller, string, json.RawMessage) (operation.ChatPreview, error) {
	return operation.ChatPreview{}, fault.New(operation.ErrorCodeFailed, "automation changed since it was loaded")
}
func (stubScheduleChangedOps) Confirm(context.Context, *operation.Caller, string, json.RawMessage, string) (operation.ChatPreview, error) {
	return operation.ChatPreview{}, fault.Wrap(operation.ErrorCodeFailed, "stale", fault.New(appchannel.ErrorCodeScheduleChanged, "automation changed since it was loaded"))
}
func (stubScheduleChangedOps) Execute(context.Context, *operation.ChatExecution) (operation.ChatResult, error) {
	return operation.ChatResult{}, fault.Wrap(operation.ErrorCodeFailed, "stale", fault.New(appchannel.ErrorCodeScheduleChanged, "automation changed since it was loaded"))
}

func TestCronUpdateScheduleChangedIncludesCurrentEntry(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db := sqlitetest.OpenMigrated(t, appdevice.Schema())
	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	ownerPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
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
		t.Fatalf("CreateBootstrapOwnerDevice: %v", err)
	}
	svc := &stubAutomationsService{
		detailResp: &appchannel.AutomationDetailResponse{
			AutomationItemView: appchannel.AutomationItemView{
				ID: "job_1", Source: "job", Title: "Current title", Version: 3, State: "active", StateText: "On",
				Starts: []appchannel.AutomationStartView{}, Actions: []string{"edit"},
			},
		},
	}
	cfg := appchannel.Default()
	cfg.Enabled = true
	h, err := appchannel.NewHandler(&appchannel.HandlerOptions{
		Config:      &cfg,
		Store:       store,
		Hub:         turn.NewSessionHub(turn.SessionHubOptions{}),
		Automations: svc,
		Operations:  stubScheduleChangedOps{},
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	reqBody := bytes.NewReader([]byte(`{"input":{"id":"job_1","version":1,"name":"stale"},"preview_digest":"abc"}`))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/app/operations/cron.update", reqBody)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+ownerToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("cron.update schedule_changed status = %d, want 409", resp.StatusCode)
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Entry *appchannel.AutomationDetailResponse `json:"entry"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode 409 body: %v", err)
	}
	if payload.Error.Code != string(appchannel.ErrorCodeScheduleChanged) || payload.Entry == nil || payload.Entry.Version != 3 {
		t.Fatalf("409 schedule_changed body = %+v, want schedule_changed with entry version 3", payload)
	}
}
