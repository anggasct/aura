package appchannel

import (
	"context"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/fault"
)

type SetupStatusResponse struct {
	Unclaimed         bool   `json:"unclaimed"`
	ServerFingerprint string `json:"server_fingerprint"`
	ServerPublicKey   string `json:"server_public_key_b64,omitempty"`
	ProtocolVersion   int    `json:"protocol_version"`
	ListenAddress     string `json:"listen_address,omitempty"`
}

type SetupClaimRequest struct {
	SetupToken            string   `json:"setup_token"`
	DeviceName            string   `json:"device_name"`
	Platform              string   `json:"platform"`
	PublicKeyAlg          string   `json:"public_key_alg"`
	PublicKeyB64          string   `json:"public_key_b64"`
	RequestedCapabilities []string `json:"requested_capabilities,omitempty"`
}

type SetupClaimResponse struct {
	DeviceID          string   `json:"device_id"`
	OwnerID           string   `json:"owner_id"`
	Credential        string   `json:"credential"`
	Capabilities      []string `json:"capabilities"`
	ServerFingerprint string   `json:"server_fingerprint"`
	ProtocolVersion   int      `json:"protocol_version"`
}

type SetupControl interface {
	Status(ctx context.Context) (*SetupStatusResponse, error)
	Claim(ctx context.Context, req *SetupClaimRequest) (*SetupClaimResponse, error)
}

type SetupService struct {
	store         *configcontrol.Store
	devices       *appdevice.Store
	identity      *appdevice.ServerIdentity
	listenAddress string
}

func NewSetupService(store *configcontrol.Store, devices *appdevice.Store, identity *appdevice.ServerIdentity, listenAddress string) *SetupService {
	return &SetupService{
		store:         store,
		devices:       devices,
		identity:      identity,
		listenAddress: strings.TrimSpace(listenAddress),
	}
}

func (s *SetupService) Status(ctx context.Context) (*SetupStatusResponse, error) {
	if s == nil || s.store == nil || s.identity == nil {
		return nil, fault.New(ErrorCodeUnavailable, "setup service is unavailable")
	}
	claimed, err := s.store.HasActiveOwnerDevice(ctx)
	if err != nil {
		return nil, err
	}
	if claimed {
		return nil, fault.New(configcontrol.ErrorCodeSetupAlreadyClaimed, "server setup has already been claimed")
	}
	return &SetupStatusResponse{
		Unclaimed:         true,
		ServerFingerprint: s.identity.Fingerprint(),
		ServerPublicKey:   s.identity.PublicKeyBase64(),
		ProtocolVersion:   appdevice.ProtocolVersion,
		ListenAddress:     s.listenAddress,
	}, nil
}

func (s *SetupService) Claim(ctx context.Context, req *SetupClaimRequest) (*SetupClaimResponse, error) {
	if s == nil || s.store == nil || s.devices == nil || s.identity == nil {
		return nil, fault.New(ErrorCodeUnavailable, "setup service is unavailable")
	}
	if req == nil {
		return nil, invalidArg("setup claim request is required")
	}
	res, err := s.store.ClaimSetupOwner(ctx, s.devices, &configcontrol.SetupClaimInput{
		SetupToken:            req.SetupToken,
		DeviceName:            req.DeviceName,
		Platform:              req.Platform,
		PublicKeyAlg:          req.PublicKeyAlg,
		PublicKeyB64:          req.PublicKeyB64,
		RequestedCapabilities: req.RequestedCapabilities,
		ListenAddress:         s.listenAddress,
	})
	if err != nil {
		return nil, err
	}
	return &SetupClaimResponse{
		DeviceID:          res.Device.ID,
		OwnerID:           res.Device.OwnerID,
		Credential:        res.Credential,
		Capabilities:      res.Device.Capabilities,
		ServerFingerprint: s.identity.Fingerprint(),
		ProtocolVersion:   appdevice.ProtocolVersion,
	}, nil
}

func writeSetupError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	switch {
	case fault.HasCode(err, configcontrol.ErrorCodeSetupAlreadyClaimed):
		writeAppError(w, http.StatusGone, ErrorCode(configcontrol.ErrorCodeSetupAlreadyClaimed), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeSetupTokenInvalid):
		writeAppError(w, http.StatusUnauthorized, ErrorCode(configcontrol.ErrorCodeSetupTokenInvalid), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeSetupTokenExpired):
		writeAppError(w, http.StatusUnauthorized, ErrorCode(configcontrol.ErrorCodeSetupTokenExpired), err.Error())
	case fault.HasCode(err, configcontrol.ErrorCodeInvalidArgument), fault.HasCode(err, appdevice.ErrorCodeInvalidArgument):
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
	default:
		writeFaultError(w, err)
	}
}

func (h *Handler) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.publicLimiter.Allow("setupstatus:" + remoteAddrIP(r.RemoteAddr)) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if h.setupControl == nil {
		writeAppError(w, http.StatusGone, ErrorCode(configcontrol.ErrorCodeSetupAlreadyClaimed), "setup mode is not active")
		return
	}
	res, err := h.setupControl.Status(r.Context())
	if err != nil {
		writeSetupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleSetupClaim(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.globalPairLimiter.Allow("global") || !h.publicLimiter.Allow("setupclaim:"+remoteAddrIP(r.RemoteAddr)) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "rate limit exceeded")
		return
	}
	if h.setupControl == nil {
		writeAppError(w, http.StatusGone, ErrorCode(configcontrol.ErrorCodeSetupAlreadyClaimed), "setup mode is not active")
		return
	}
	var req SetupClaimRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	res, err := h.setupControl.Claim(r.Context(), &req)
	if err != nil {
		writeSetupError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
