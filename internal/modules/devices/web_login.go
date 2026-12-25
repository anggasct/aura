package devices

import (
	"context"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

const (
	WebGroupName = "web"

	operationWebLogin = "web.login"
)

func WebCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    WebGroupName,
			Summary: "Sign into Aura Web Workspace from the host station",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:            operationWebLogin,
				Summary:       "Generate a short-lived single-use recovery login code for Web Workspace",
				Description:   "Creates a single-use 2-minute recovery code and /login?mode=recovery URL so the station owner can sign into Aura Web Workspace without a paired mobile app.",
				Exposure:      operation.ExposureHost,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "host recovery login codes are issued exclusively from the local station CLI",
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				Output:        fieldsOutput(operation.OutputRecord, "code", "login_url", "expires_at"),
			},
		},
	}
}

func (m *Module) runWebLogin(ctx context.Context, call *operation.Call) (operation.Result, error) {
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		code, rec, err := m.store.CreateWebCLILoginCode(txCtx, principal.OwnerID)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](err)
		}
		st := m.currentStatus()
		baseURL := strings.TrimSpace(st.PublicBaseURL)
		if baseURL != "" {
			if canonical, cErr := appdevice.CanonicalPublicBaseURL(baseURL); cErr == nil {
				baseURL = canonical
			}
		} else if listen := strings.TrimSpace(st.ListenAddress); listen != "" {
			baseURL = configcontrol.ResolveSetupBaseURL("", listen)
		}
		loginURL := "/login?mode=recovery"
		if baseURL != "" {
			loginURL = strings.TrimRight(baseURL, "/") + "/login?mode=recovery"
		}
		return operation.JSONResult(struct {
			Code      string `json:"code"`
			LoginURL  string `json:"login_url"`
			ExpiresAt string `json:"expires_at"`
		}{
			Code:      code,
			LoginURL:  loginURL,
			ExpiresAt: rec.ExpiresAt.UTC().Format(time.RFC3339),
		})
	})
}
