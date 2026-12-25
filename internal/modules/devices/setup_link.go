package devices

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/egress"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	SetupGroupName = "setup"

	operationSetupLink = "setup.link"

	setupLinkProbeTimeout  = 3 * time.Second
	setupLinkMaxProbeBytes = 64 << 10
)

func SetupCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    SetupGroupName,
			Summary: "Manage first-run setup links on the host",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:            operationSetupLink,
				Summary:       "Generate a single-use setup link for a running unclaimed Aura",
				Description:   "Verifies that the running Aura server matches this configuration and issues a new 15-minute single-use setup link without restarting.",
				Exposure:      operation.ExposureHost,
				Surfaces:      []operation.Surface{operation.SurfaceCLI},
				SurfaceReason: "setup links are issued exclusively from the local station CLI",
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitNone,
				Output:        fieldsOutput(operation.OutputRecord, "url", "deep_link", "expires_at"),
			},
		},
	}
}

func (m *Module) runSetupLink(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	if m.configStore == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "setup store is unavailable")
	}
	claimed, err := m.configStore.HasActiveOwnerDevice(ctx)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[configcontrol.ErrorCode](err)
	}
	if claimed {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "this Aura already has an owner; run `aura web login` to sign in")
	}
	identity := m.ensureIdentity()
	if identity == nil {
		return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "server identity is unavailable")
	}

	st := m.currentStatus()
	listenAddr := resolveSetupProbeListenAddress(&st, m.bootstrapListenAddress)
	if err := m.probeRunningServerIdentity(ctx, listenAddr, identity.Fingerprint()); err != nil {
		return operation.Result{}, err
	}

	token, expiresAt, err := m.configStore.IssueSetupToken(ctx)
	if err != nil {
		if fault.HasCode(err, configcontrol.ErrorCodeSetupAlreadyClaimed) {
			return operation.Result{}, fault.New(ErrorCodeInvalidArgument, "this Aura already has an owner; run `aura web login` to sign in")
		}
		return operation.Result{}, operation.ModuleFailure[configcontrol.ErrorCode](err)
	}

	baseURL := configcontrol.ResolveSetupBaseURL(st.PublicBaseURL, listenAddr)
	deepLink, localURL := configcontrol.BuildSetupURIs(baseURL, identity.Fingerprint(), token)
	return operation.JSONResult(struct {
		URL       string `json:"url"`
		DeepLink  string `json:"deep_link"`
		ExpiresAt string `json:"expires_at"`
	}{
		URL:       localURL,
		DeepLink:  deepLink,
		ExpiresAt: expiresAt.UTC().Format(time.RFC3339),
	})
}

func resolveSetupProbeListenAddress(st *StatusInfo, bootstrapListen string) string {
	if st.Enabled && strings.TrimSpace(st.ListenAddress) != "" {
		return strings.TrimSpace(st.ListenAddress)
	}
	if strings.TrimSpace(bootstrapListen) != "" {
		return strings.TrimSpace(bootstrapListen)
	}
	if strings.TrimSpace(st.ListenAddress) != "" {
		return strings.TrimSpace(st.ListenAddress)
	}
	return "127.0.0.1:8285"
}

func loopbackProbeAuthority(listenAddr string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil || port == "" {
		return "127.0.0.1:8285"
	}
	h := strings.ToLower(strings.TrimSpace(strings.Trim(host, "[]")))
	switch h {
	case "", "localhost", "0.0.0.0", "127.0.0.1":
		return net.JoinHostPort("127.0.0.1", port)
	case "::", "::1":
		return net.JoinHostPort("::1", port)
	default:
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			if ip.To4() != nil {
				return net.JoinHostPort("127.0.0.1", port)
			}
			return net.JoinHostPort("::1", port)
		}
		return net.JoinHostPort(h, port)
	}
}

func (m *Module) probeRunningServerIdentity(ctx context.Context, listenAddr, expectedFingerprint string) error {
	probeCtx, cancel := context.WithTimeout(ctx, setupLinkProbeTimeout)
	defer cancel()

	authority := loopbackProbeAuthority(listenAddr)
	client := m.setupProbeClient
	if client == nil {
		var err error
		client, err = egress.NewLoopbackClient(authority)
		if err != nil {
			return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
		}
	}

	var nonceBytes [16]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return fault.Wrap(ErrorCodeInvalidArgument, "generate identity probe nonce", err)
	}
	probeURL := "http://" + authority + "/v1/app/identity?nonce=" + hex.EncodeToString(nonceBytes[:])
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, http.NoBody)
	if err != nil {
		return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
	}
	resp, err := client.Do(req)
	if err != nil {
		return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, setupLinkMaxProbeBytes+1))
	if err != nil || len(raw) > setupLinkMaxProbeBytes {
		return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
	}
	var proof appdevice.IdentityProof
	if err := json.Unmarshal(raw, &proof); err != nil {
		return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
	}
	if strings.TrimSpace(proof.Fingerprint) != strings.TrimSpace(expectedFingerprint) {
		return fault.New(ErrorCodeInvalidArgument, "This is not the Aura that is running. Pass --config pointing to the running Aura's configuration.")
	}
	return nil
}
