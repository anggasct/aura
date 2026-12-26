package appchannel_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/storage"
	"github.com/anggasct/aura/internal/platform/turn"
)

type stubBackupService struct {
	dataEpoch atomic.Int64
	goingBack atomic.Bool
}

func (s *stubBackupService) ListBackups(_ context.Context) (appchannel.BackupListResponse, error) {
	return appchannel.BackupListResponse{
		Backups: []storage.BackupSetSummary{
			{
				ID:        "backup-20261226T030000.000000000Z",
				Kind:      storage.BackupKindNightly,
				Version:   storage.BackupManifestVersion2,
				CreatedAt: time.Date(2026, 12, 26, 3, 0, 0, 0, time.UTC),
				Verification: storage.BackupVerification{
					Status: storage.BackupVerificationOK,
				},
			},
		},
		Plan: appchannel.BackupPlan{
			BackupAt:        "03:00",
			BackupEvery:     "daily",
			BackupRetention: 7,
		},
		DataEpoch: s.dataEpoch.Load(),
	}, nil
}

func (s *stubBackupService) CreateBackup(_ context.Context) (appchannel.BackupCreateResponse, error) {
	return appchannel.BackupCreateResponse{
		Backup: storage.BackupSetSummary{
			ID:      "backup-20261226T120000.000000000Z-manual",
			Kind:    storage.BackupKindManual,
			Version: storage.BackupManifestVersion2,
		},
	}, nil
}

func (s *stubBackupService) UpdateBackupPlan(_ context.Context, _ *appdevice.Device, req appchannel.BackupPlanRequest) (appchannel.BackupPlanResponse, error) {
	return appchannel.BackupPlanResponse{Plan: appchannel.BackupPlan(req)}, nil
}

func (s *stubBackupService) PreviewBackup(_ context.Context, backupID string) (storage.RestorePreview, error) {
	return storage.RestorePreview{
		BackupID: backupID,
		Usable:   true,
		Missing:  storage.RestoreDiffCounts{Messages: 5},
	}, nil
}

func (s *stubBackupService) StartGoBack(_ context.Context, _ *appdevice.Device, backupID string, _ appchannel.BackupGoBackRequest) (appchannel.BackupGoBackAcceptedResponse, error) {
	s.goingBack.Store(true)
	return appchannel.BackupGoBackAcceptedResponse{
		Accepted:   true,
		BackupID:   backupID,
		Mode:       storage.RestoreModeInPlace,
		Restarting: true,
	}, nil
}

func (s *stubBackupService) StartUndoGoBack(_ context.Context, _ *appdevice.Device, req appchannel.BackupUndoGoBackRequest) (appchannel.BackupGoBackAcceptedResponse, error) {
	return appchannel.BackupGoBackAcceptedResponse{
		Accepted:   true,
		BackupID:   req.BackupID,
		Mode:       storage.RestoreModeUndo,
		Restarting: true,
	}, nil
}

func (s *stubBackupService) GoingBackStatus(_ context.Context) (appchannel.BackupGoingBackStatusResponse, error) {
	return appchannel.BackupGoingBackStatusResponse{
		Active: s.goingBack.Load(),
		State:  &storage.RestoreState{Phase: storage.PhaseBootVerifying},
	}, nil
}

func (s *stubBackupService) IsGoingBack() bool {
	return s.goingBack.Load()
}

func (s *stubBackupService) CurrentDataEpoch(_ context.Context) int64 {
	return s.dataEpoch.Load()
}

func TestBackupsEndpointsIdentityDataEpochAndGoingBack503(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	stub := &stubBackupService{}
	stub.dataEpoch.Store(4)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.Backups = stub
		opts.Hub.SetDataEpoch(4)
	})

	_, adminTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})
	_, chatTok, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})

	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/identity?nonce=0123456789abcdef0123456789abcdef", http.NoBody)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("identity status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var proof appdevice.IdentityProof
	if err := json.Unmarshal(rec.Body.Bytes(), &proof); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if proof.DataEpoch != 4 {
		t.Fatalf("identity data_epoch = %d, want 4", proof.DataEpoch)
	}

	sub := rig.hub.SubscribeWithDataEpoch(ctx, "owner-1", rig.hub.Epoch(), 0, 2)
	defer sub.Close()
	firstFrame := <-sub.Frames()
	if firstFrame.Type != turn.HubTypeSyncRequired {
		t.Fatalf("first WS frame type = %q, want %q", firstFrame.Type, turn.HubTypeSyncRequired)
	}
	var sysPayload struct {
		DataEpoch int64  `json:"data_epoch"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(firstFrame.Payload, &sysPayload); err != nil {
		t.Fatalf("decode WS payload: %v", err)
	}
	if sysPayload.DataEpoch != 4 || sysPayload.Reason != "data_epoch_changed" {
		t.Fatalf("unexpected WS sync payload: %+v", sysPayload)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/backups", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+chatTok)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/backups status = %d, want 200", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/backups/backup-1/look", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+chatTok)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /look without config_admin = %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/backups/backup-1/look", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /look with config_admin = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/backups/backup-1/go-back", bytes.NewBufferString(`{"manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /go-back = %d, want 202: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/app/backups", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("mutating POST while going_back = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"going_back"`)) {
		t.Fatalf("expected going_back error code, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/backups/going-back", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+chatTok)
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /going-back while going_back = %d, want 200", rec.Code)
	}
}
