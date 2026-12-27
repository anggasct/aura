package appchannel_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/turn"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
	"github.com/anggasct/aura/internal/platform/workspace"
)

var errPerfStubUnused = errors.New("stub method unused")

type stubPerfConfigControl struct {
	etag   string
	schema []byte
}

func (s *stubPerfConfigControl) Schema(_ context.Context) ([]byte, error) {
	return s.schema, nil
}
func (s *stubPerfConfigControl) GetConfig(_ context.Context, _ string) (*appchannel.ConfigDocumentResponse, error) {
	return &appchannel.ConfigDocumentResponse{
		ActiveRevision: 3,
		GlobalRevision: 3,
		ConfigMode:     "ui",
		ETag:           s.etag,
		Config:         map[string]any{"logging": map[string]any{"level": "info"}},
	}, nil
}
func (s *stubPerfConfigControl) GetSettings(_ context.Context, _ bool) (*appchannel.SettingsReadModelResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) SurfaceIA(_ context.Context) (any, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) ListChanges(_ context.Context, _ int, _ int64) (*appchannel.ConfigChangesResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) UndoChange(_ context.Context, _ *appdevice.Device, _ int64, _ appchannel.ConfigUndoRequest) (*appchannel.ConfigApplyResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) Validate(_ context.Context, _ appchannel.ConfigValidateRequest) (any, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) IssueChallenge(_ context.Context, _ *appdevice.Device, _ appchannel.ConfigChallengeRequest) (*configcontrol.Challenge, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) Apply(_ context.Context, _ *appdevice.Device, _ appchannel.ConfigApplyRequest) (*appchannel.ConfigApplyResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) ListRevisions(_ context.Context, _ int, _ int64) ([]configcontrol.Revision, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) Rollback(_ context.Context, _ *appdevice.Device, _ appchannel.ConfigRollbackRequest) (*appchannel.ConfigApplyResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) ExportYAML(_ context.Context) (yamlBytes []byte, revision int64, err error) {
	return nil, 0, errPerfStubUnused
}
func (s *stubPerfConfigControl) ImportYAML(_ context.Context, _ *appdevice.Device, _ appchannel.ConfigImportRequest) (*appchannel.ConfigApplyResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) ListSecrets(_ context.Context) ([]configcontrol.SecretMeta, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) PutSecret(_ context.Context, _ *appdevice.Device, _ appchannel.SecretWriteRequest) (configcontrol.SecretMeta, error) {
	return configcontrol.SecretMeta{}, errPerfStubUnused
}
func (s *stubPerfConfigControl) DeleteSecret(_ context.Context, _ *appdevice.Device, _ string, _ appchannel.SecretDeleteRequest) error {
	return errPerfStubUnused
}
func (s *stubPerfConfigControl) ListLegacySecrets(_ context.Context) (*appchannel.LegacySecretsResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) MigrateLegacySecrets(_ context.Context, _ *appdevice.Device, _ *appchannel.SecretMigrateRequest) (*appchannel.SecretMigrateResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) TestConnection(_ context.Context, _ *appdevice.Device, _ *appchannel.TestConnectionRequest) (*appchannel.TestConnectionResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) DiscoverModels(_ context.Context, _ *appdevice.Device, _ *appchannel.DiscoverModelsRequest) (*appchannel.DiscoverModelsResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) Restart(_ context.Context, _ *appdevice.Device, _ appchannel.SystemRestartRequest) (*appchannel.SystemRestartResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) PreflightRelayPatch(_ context.Context, _ *appdevice.Device, _ int64, _ map[string]any, _ string, _ *configcontrol.UnlockProof) error {
	return errPerfStubUnused
}
func (s *stubPerfConfigControl) CommitRelayPatch(_ context.Context, _ *appdevice.Device, _ int64, _ map[string]any, _ string, _ *configcontrol.UnlockProof) (*appchannel.ConfigApplyResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) SetupProgress(_ context.Context) (*appchannel.SetupProgressResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) AILocal(_ context.Context) (*appchannel.AILocalResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) AICheck(_ context.Context, _ *appdevice.Device, _ *appchannel.AICheckRequest) (*appchannel.AICheckResponse, error) {
	return nil, errPerfStubUnused
}
func (s *stubPerfConfigControl) SetupFinish(_ context.Context, _ *appdevice.Device, _ *appchannel.SetupFinishRequest) (*appchannel.SetupFinishResponse, error) {
	return nil, errPerfStubUnused
}

type countingScopeResolver struct {
	calls atomic.Int64
}

func (r *countingScopeResolver) LoadScopeOverrides(_ context.Context, _ security.Scope) (security.ScopedOverrides, error) {
	r.calls.Add(1)
	return security.ScopedOverrides{}, nil
}

func TestHTTPGzipCompressionAndPassthrough(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	largeSchema := []byte(`{"type":"object","properties":{"logging":{"type":"object","description":"` + strings.Repeat("compressible ", 80) + `"}}}`)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.ConfigControl = &stubPerfConfigControl{
			etag:   `"rev-3-abcdef"`,
			schema: largeSchema,
		}
	})
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/config/schema", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+cred)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	rig.handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatalf("Vary = %q, want Accept-Encoding", rec.Header().Get("Vary"))
	}
	gr, err := gzip.NewReader(rec.Body)
	if err != nil {
		t.Fatalf("gzip.NewReader: %v", err)
	}
	defer func() { _ = gr.Close() }()
	plain, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	if !bytes.Equal(plain, largeSchema) {
		t.Fatalf("decompressed schema mismatch: len=%d want=%d", len(plain), len(largeSchema))
	}

	reqQZero := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/config/schema", http.NoBody)
	reqQZero.Header.Set("Authorization", "Bearer "+cred)
	reqQZero.Header.Set("Accept-Encoding", "gzip;q=0")
	recQZero := httptest.NewRecorder()
	rig.handler.ServeHTTP(recQZero, reqQZero)
	if got := recQZero.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("unexpected Content-Encoding for gzip;q=0: %q", got)
	}

	reqNoGzip := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/config/schema", http.NoBody)
	reqNoGzip.Header.Set("Authorization", "Bearer "+cred)
	recNoGzip := httptest.NewRecorder()
	rig.handler.ServeHTTP(recNoGzip, reqNoGzip)
	if got := recNoGzip.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("unexpected Content-Encoding without Accept-Encoding: %q", got)
	}

	reqAdminRedirect := httptest.NewRequestWithContext(ctx, http.MethodGet, "/admin", http.NoBody)
	reqAdminRedirect.Header.Set("Accept-Encoding", "gzip")
	recRedirect := httptest.NewRecorder()
	rig.handler.ServeHTTP(recRedirect, reqAdminRedirect)
	if recRedirect.Code == http.StatusPermanentRedirect && recRedirect.Header().Get("Content-Encoding") != "" {
		t.Fatalf("bodyless 308 redirect should not be gzipped, got Content-Encoding=%q", recRedirect.Header().Get("Content-Encoding"))
	}

	reqSPA := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", http.NoBody)
	reqSPA.Header.Set("Accept-Encoding", "gzip")
	recSPA := httptest.NewRecorder()
	rig.handler.ServeHTTP(recSPA, reqSPA)
	if recSPA.Code == http.StatusOK {
		if got := recSPA.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("SPA index Content-Encoding = %q, want gzip", got)
		}
	}

	reqFont := httptest.NewRequestWithContext(ctx, http.MethodGet, "/assets/font.woff2", http.NoBody)
	reqFont.Header.Set("Accept-Encoding", "gzip")
	recFont := httptest.NewRecorder()
	rig.handler.ServeHTTP(recFont, reqFont)
	if got := recFont.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("binary .woff2 should skip gzip, got Content-Encoding=%q", got)
	}

	reqWS := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/realtime", http.NoBody)
	reqWS.Header.Set("Authorization", "Bearer "+cred)
	reqWS.Header.Set("Accept-Encoding", "gzip")
	reqWS.Header.Set("Upgrade", "websocket")
	recWS := httptest.NewRecorder()
	rig.handler.ServeHTTP(recWS, reqWS)
	if got := recWS.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("websocket upgrade should skip gzip, got Content-Encoding=%q", got)
	}
}

func TestConfigAndSchemaETagWeakComparison304(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	schemaBytes := []byte(`{"type":"object","properties":{"logging":{"type":"object"}}}`)
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.ConfigControl = &stubPerfConfigControl{
			etag:   `"rev-3-abcdef"`,
			schema: schemaBytes,
		}
	})
	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat, appdevice.CapabilityConfigAdmin})

	for _, endpoint := range []string{"/v1/app/config", "/v1/app/config/schema"} {
		t.Run(endpoint, func(t *testing.T) {
			req1 := httptest.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
			req1.Header.Set("Authorization", "Bearer "+cred)
			rec1 := httptest.NewRecorder()
			rig.handler.ServeHTTP(rec1, req1)
			if rec1.Code != http.StatusOK {
				t.Fatalf("initial GET %s = %d, want 200", endpoint, rec1.Code)
			}
			etag := rec1.Header().Get("ETag")
			if etag == "" {
				t.Fatalf("expected non-empty ETag for %s", endpoint)
			}

			for _, inm := range []string{etag, "W/" + etag, `"other", W/` + etag, "*"} {
				req2 := httptest.NewRequestWithContext(ctx, http.MethodGet, endpoint, http.NoBody)
				req2.Header.Set("Authorization", "Bearer "+cred)
				req2.Header.Set("If-None-Match", inm)
				rec2 := httptest.NewRecorder()
				rig.handler.ServeHTTP(rec2, req2)
				if rec2.Code != http.StatusNotModified {
					t.Fatalf("GET %s with If-None-Match=%q = %d, want 304", endpoint, inm, rec2.Code)
				}
				if rec2.Body.Len() != 0 {
					t.Fatalf("GET %s 304 returned non-empty body (%d bytes)", endpoint, rec2.Body.Len())
				}
			}
		})
	}
}

func TestListSessionsBatchSecurityO1QueriesAndIndex(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	resolver := &countingScopeResolver{}
	pol, err := security.NewPolicyWithScope(security.Default(), nil, resolver, nil)
	if err != nil {
		t.Fatalf("NewPolicyWithScope: %v", err)
	}
	rig := newTestRigWithOptions(t, nil, func(opts *appchannel.HandlerOptions) {
		opts.SecurityPolicy = pol
	})

	var indexCount int
	if err := rig.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_session_owner_updated_id'`).Scan(&indexCount); err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	if indexCount != 1 {
		t.Fatalf("idx_session_owner_updated_id count = %d, want 1", indexCount)
	}

	proj, err := rig.projects.CreateProject(ctx, &workspace.CreateProjectRequest{
		OwnerID:             principal.OwnerID,
		Name:                "Perf Proj",
		DefaultApprovalMode: string(security.ApprovalModeStrict),
	})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	ts := turnstore.NewTurnStore(rig.db)
	base := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	for i := range 25 {
		sessID := fmt.Sprintf("main/app/sess-%02d", i)
		projID := ""
		if i%2 == 0 {
			projID = proj.ID
		}
		if err := ts.CreateSession(ctx, &turn.Session{
			ID:        sessID,
			OwnerID:   principal.OwnerID,
			AgentID:   "main",
			Origin:    string(turn.OriginApp),
			ProjectID: projID,
			CreatedAt: base.Add(time.Duration(i) * time.Minute),
			UpdatedAt: base.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("CreateSession(%d): %v", i, err)
		}
	}

	_, cred, _ := rig.pairDevice(t, []string{appdevice.CapabilityChat})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/app/sessions?limit=50", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+cred)
	rec := httptest.NewRecorder()
	rig.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/app/sessions = %d: %s", rec.Code, rec.Body.String())
	}

	if got := resolver.calls.Load(); got != 0 {
		t.Fatalf("scopeResolver.LoadScopeOverrides called %d times for 25 sessions, want 0", got)
	}

	var payload struct {
		Sessions []struct {
			ID             string `json:"id"`
			ProjectID      string `json:"project_id"`
			ApprovalMode   string `json:"approval_mode"`
			ApprovalSource string `json:"approval_source"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	if len(payload.Sessions) != 25 {
		t.Fatalf("sessions len = %d, want 25", len(payload.Sessions))
	}
	for _, s := range payload.Sessions {
		if s.ProjectID == proj.ID {
			if s.ApprovalMode != string(security.ApprovalModeStrict) || s.ApprovalSource != security.SourceProject {
				t.Fatalf("project session %s approval = (%q, %q), want (strict, project)", s.ID, s.ApprovalMode, s.ApprovalSource)
			}
		} else if s.ApprovalMode != string(security.ApprovalModeAutoSafe) {
			t.Fatalf("non-project session %s approval = %q, want auto_safe", s.ID, s.ApprovalMode)
		}
	}
}
