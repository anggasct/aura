package devices

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/relayproto"
)

type StatusInfo struct {
	Enabled              bool
	ListenAddress        string
	PublicBaseURL        string
	PhoneAddress         string
	RelayEnabled         bool
	RelayURL             string
	OfficialServicesHost string
	GatewayAllowed       bool
	APNsEnabled          bool
	FCMEnabled           bool
	UnifiedPushEnabled   bool
}

type ModuleDeps struct {
	Store                  *appdevice.Store
	ConfigStore            *configcontrol.Store
	Identity               *appdevice.ServerIdentity
	DataRoot               string
	BootstrapListenAddress string
	SetupProbeClient       *http.Client
	ApprovalCards          durable.ApprovalCardStore
	ApprovalResolver       durable.ApprovalResolver
	Status                 StatusInfo
	StatusFunc             func() StatusInfo
	ActiveWSCount          func() int
	OnGrantOpened          func(ctx context.Context, card *durable.ApprovalCard)
	ProgressWriter         io.Writer
	ConfirmReader          io.Reader
	IsTerminal             func() bool
	Clock                  func() time.Time
}

type Module struct {
	store                  *appdevice.Store
	configStore            *configcontrol.Store
	identity               *appdevice.ServerIdentity
	dataRoot               string
	bootstrapListenAddress string
	setupProbeClient       *http.Client
	approvalCards          durable.ApprovalCardStore
	approvalResolver       durable.ApprovalResolver
	status                 StatusInfo
	statusFunc             func() StatusInfo
	activeWSCount          func() int
	onGrantOpened          func(ctx context.Context, card *durable.ApprovalCard)
	progressWriter         io.Writer
	confirmReader          io.Reader
	isTerminal             func() bool
	clock                  func() time.Time
}

func defaultIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func New(deps *ModuleDeps) (*Module, error) {
	if deps == nil || deps.Store == nil {
		return nil, errorf(ErrorCodeInvalidArgument, "devices module requires a store")
	}
	clock := deps.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	isTerminal := deps.IsTerminal
	if isTerminal == nil {
		isTerminal = defaultIsTerminal
	}
	return &Module{
		store:                  deps.Store,
		configStore:            deps.ConfigStore,
		identity:               deps.Identity,
		dataRoot:               deps.DataRoot,
		bootstrapListenAddress: strings.TrimSpace(deps.BootstrapListenAddress),
		setupProbeClient:       deps.SetupProbeClient,
		approvalCards:          deps.ApprovalCards,
		approvalResolver:       deps.ApprovalResolver,
		status:                 deps.Status,
		statusFunc:             deps.StatusFunc,
		activeWSCount:          deps.ActiveWSCount,
		onGrantOpened:          deps.OnGrantOpened,
		progressWriter:         deps.ProgressWriter,
		confirmReader:          deps.ConfirmReader,
		isTerminal:             isTerminal,
		clock:                  clock,
	}, nil
}

func (m *Module) currentStatus() StatusInfo {
	if m.statusFunc != nil {
		return m.statusFunc()
	}
	return m.status
}

func (m *Module) ensureIdentity() *appdevice.ServerIdentity {
	if m.identity != nil {
		return m.identity
	}
	if strings.TrimSpace(m.dataRoot) == "" {
		return nil
	}
	id, err := appdevice.LoadOrCreateIdentity(m.dataRoot)
	if err != nil {
		return nil
	}
	m.identity = id
	return id
}

func (m *Module) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStatus, Handle: m.runStatus},
		{ID: operationList, Handle: m.runList},
		{ID: operationPair, Handle: m.runPair},
		{ID: operationRevoke, Handle: m.runRevoke},
		{ID: operationRename, Handle: m.runRename},
		{ID: operationGrant, Handle: m.runGrant, Preview: m.previewGrant},
		{ID: operationWebLogin, Handle: m.runWebLogin},
		{ID: operationSetupLink, Handle: m.runSetupLink},
	}
}

func (m *Module) runStatus(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	devs, err := m.store.ListDevices(ctx, principal.OwnerID)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](err)
	}
	now := m.clock().UTC()
	active := 0
	for i := range devs {
		if devs[i].Active() && now.Before(devs[i].IdleExpiresAt) {
			active++
		}
	}
	fp := ""
	if id := m.ensureIdentity(); id != nil {
		fp = id.Fingerprint()
	}
	wsCount := 0
	if m.activeWSCount != nil {
		wsCount = m.activeWSCount()
	}
	st := m.currentStatus()
	return operation.JSONResult(struct {
		Enabled             bool   `json:"enabled"`
		ListenAddress       string `json:"listen_address"`
		PublicBaseURL       string `json:"public_base_url"`
		Fingerprint         string `json:"fingerprint"`
		PairedDevices       int    `json:"paired_devices"`
		ActiveDevices       int    `json:"active_devices"`
		ActiveWSConnections int    `json:"active_ws_connections"`
		GatewayAllowed      bool   `json:"gateway_allowed"`
		APNsEnabled         bool   `json:"apns_enabled"`
		FCMEnabled          bool   `json:"fcm_enabled"`
		UnifiedPushEnabled  bool   `json:"unifiedpush_enabled"`
	}{
		Enabled:             st.Enabled,
		ListenAddress:       st.ListenAddress,
		PublicBaseURL:       st.PublicBaseURL,
		Fingerprint:         fp,
		PairedDevices:       len(devs),
		ActiveDevices:       active,
		ActiveWSConnections: wsCount,
		GatewayAllowed:      st.GatewayAllowed,
		APNsEnabled:         st.APNsEnabled,
		FCMEnabled:          st.FCMEnabled,
		UnifiedPushEnabled:  st.UnifiedPushEnabled,
	})
}

func (m *Module) runList(ctx context.Context, _ *operation.Call) (operation.Result, error) {
	devs, err := m.store.ListDevices(ctx, principal.OwnerID)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](err)
	}
	pushStatuses, err := m.store.GetDevicePushStatuses(ctx, principal.OwnerID)
	if err != nil {
		return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](err)
	}
	now := m.clock().UTC()
	type row struct {
		ID           string                     `json:"id"`
		Name         string                     `json:"name"`
		Platform     string                     `json:"platform"`
		Via          string                     `json:"via"`
		Push         appdevice.DevicePushStatus `json:"push"`
		Capabilities string                     `json:"capabilities"`
		PairedAt     string                     `json:"paired_at"`
		LastSeenAt   string                     `json:"last_seen_at"`
		Status       string                     `json:"status"`
	}
	rows := make([]row, 0, len(devs))
	for i := range devs {
		d := &devs[i]
		status := "active"
		switch {
		case !d.Active():
			status = "revoked"
		case !now.Before(d.IdleExpiresAt):
			status = "idle_expired"
		}
		pushSt, ok := pushStatuses[d.ID]
		if !ok {
			pushSt = appdevice.DevicePushStatus{State: appdevice.PushStatusStateOff}
		}
		rows = append(rows, row{
			ID:           d.ID,
			Name:         d.Name,
			Platform:     d.Platform,
			Via:          d.Via,
			Push:         pushSt,
			Capabilities: strings.Join(d.Capabilities, ","),
			PairedAt:     d.PairedAt.UTC().Format(time.RFC3339),
			LastSeenAt:   d.LastSeenAt.UTC().Format(time.RFC3339),
			Status:       status,
		})
	}
	return operation.JSONResult(map[string]any{"rows": rows})
}

func (m *Module) runPair(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		Wait bool `json:"wait"`
		QR   bool `json:"qr"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	createdBy := string(call.Caller.Surface) + ":" + call.Caller.PrincipalID
	st := m.currentStatus()
	fp := ""
	var relayRouteID, relayRPKRawURL string
	if id := m.ensureIdentity(); id != nil {
		fp = id.Fingerprint()
		if st.RelayEnabled && strings.TrimSpace(st.RelayURL) != "" {
			if rID, rErr := id.RelayRouteID(); rErr == nil {
				relayRouteID = rID
			}
			if xPriv, xErr := id.DeriveRelayStaticX25519(); xErr == nil {
				relayRPKRawURL = base64.RawURLEncoding.EncodeToString(xPriv.PublicKey().Bytes())
			}
		}
	}
	directFallback := ""
	if listen := strings.TrimSpace(st.ListenAddress); listen != "" {
		if host, _, splitErr := net.SplitHostPort(listen); splitErr == nil && appdevice.IsLoopbackHost(host) {
			directFallback = "http://" + listen
		}
	}

	var setupCode, qrBlock string
	var links appdevice.PairingLinks
	var codeRec *appdevice.PairingCode
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		var txErr error
		setupCode, codeRec, txErr = m.store.CreatePairingCode(txCtx, principal.OwnerID, createdBy)
		if txErr != nil {
			return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](txErr)
		}
		links = appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
			Code:                 setupCode,
			Fingerprint:          fp,
			Role:                 codeRec.RequestedRole,
			IncludeMesh:          codeRec.IncludeMesh,
			PublicBaseURL:        st.PublicBaseURL,
			PhoneAddress:         st.PhoneAddress,
			DirectFallbackURL:    directFallback,
			RelayEnabled:         st.RelayEnabled,
			RelayURL:             st.RelayURL,
			RelayRouteID:         relayRouteID,
			RelayStaticX25519B64: relayRPKRawURL,
			OfficialServicesHost: st.OfficialServicesHost,
		})
		if in.QR {
			qrBlock = fmt.Sprintf("+----------------------------------------+\n| AURA PAIR CODE: %-22s |\n| Phone: %s\n| Other device: %s\n+----------------------------------------+", setupCode, links.Link, links.URI)
		}
		return operation.JSONResult(struct {
			CodeID      string `json:"code_id"`
			Code        string `json:"code"`
			Link        string `json:"link"`
			URI         string `json:"uri"`
			PhoneReady  bool   `json:"phone_ready"`
			Fingerprint string `json:"fingerprint"`
			ExpiresAt   string `json:"expires_at"`
			QR          string `json:"qr,omitempty"`
			DeviceID    string `json:"device_id,omitempty"`
			State       string `json:"state"`
		}{
			CodeID:      codeRec.ID,
			Code:        setupCode,
			Link:        links.Link,
			URI:         links.URI,
			PhoneReady:  links.PhoneReady,
			Fingerprint: fp,
			ExpiresAt:   codeRec.ExpiresAt.UTC().Format(time.RFC3339),
			QR:          qrBlock,
			State:       "pending",
		})
	})
	if err != nil {
		return operation.Result{}, err
	}
	if !in.Wait || call.Caller.Surface != operation.SurfaceCLI {
		return committed, nil
	}

	deviceID := ""
	state := "pending"
	w := m.progressWriter
	if w == nil {
		w = os.Stderr
	}
	_, _ = fmt.Fprintf(w, "Setup code: %s\nPhone: %s\nOther device: %s\nFingerprint: %s\nExpires at: %s\n",
		setupCode, links.Link, links.URI, fp, codeRec.ExpiresAt.UTC().Format(time.RFC3339))
	if !links.PhoneReady {
		_, _ = fmt.Fprintln(w, "Note: Phones cannot reach this Aura yet. Turn on the connection service or set an HTTPS phone address first.")
	}
	if qrBlock != "" {
		_, _ = fmt.Fprintln(w, qrBlock)
	}
	_, _ = fmt.Fprintln(w, "Waiting for device to redeem pairing code...")
	type confirmInput struct {
		line string
		err  error
	}
	var confirmCh chan confirmInput
	prompted := false
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
waitLoop:
	for {
		if !m.clock().UTC().Before(codeRec.ExpiresAt) {
			state = "expired"
			break waitLoop
		}
		pr, found, gErr := m.store.GetPairingRequestByCodeID(ctx, codeRec.ID)
		if gErr == nil && found {
			if pr.State != appdevice.PairingStatePending {
				deviceID = pr.DeviceID
				state = pr.State
				break waitLoop
			}
			if !prompted {
				prompted = true
				matchNum := ""
				if fp != "" {
					if mn, mnErr := relayproto.PairMatchNumberFromBase64(pr.ID, pr.PublicKeyAlg, pr.PublicKeyB64, fp); mnErr == nil {
						matchNum = mn
					}
				}
				abilities := appdevice.DescribeCapabilities(pr.RequestedCapabilities)
				_, _ = fmt.Fprintf(w, "\nDevice: %s (%s)\n", pr.DeviceName, pr.Platform)
				if matchNum != "" {
					_, _ = fmt.Fprintf(w, "Match number: %s\n", matchNum)
				}
				if len(abilities) > 0 {
					_, _ = fmt.Fprintln(w, "Abilities:")
					for _, ab := range abilities {
						_, _ = fmt.Fprintf(w, "- %s\n", ab)
					}
				}
				if m.isTerminal() && m.approvalResolver != nil && m.approvalCards != nil && pr.ApprovalTokenID != "" {
					_, _ = fmt.Fprint(w, "Connect this device? Type yes: ")
					reader := m.confirmReader
					if reader == nil {
						reader = os.Stdin
					}
					confirmCh = make(chan confirmInput, 1)
					go func(r io.Reader, ch chan<- confirmInput) {
						br := bufio.NewReader(io.LimitReader(r, 1024))
						line, rErr := br.ReadString('\n')
						ch <- confirmInput{line: line, err: rErr}
					}(reader, confirmCh)
				} else {
					_, _ = fmt.Fprintln(w, "No interactive terminal attached. Waiting for approval on another surface...")
				}
			}
		}
		select {
		case <-ctx.Done():
			return operation.Result{}, ctx.Err()
		case ans := <-confirmCh:
			prNow, okNow, pErr := m.store.GetPairingRequestByCodeID(ctx, codeRec.ID)
			if pErr == nil && okNow && prNow.State != appdevice.PairingStatePending {
				deviceID = prNow.DeviceID
				state = prNow.State
				break waitLoop
			}
			if pErr != nil || !okNow || prNow.ApprovalTokenID == "" {
				state = appdevice.PairingStateRejected
				break waitLoop
			}
			card, cFound, cErr := m.approvalCards.GetCardByToken(ctx, prNow.ApprovalTokenID)
			if cErr != nil || !cFound {
				state = appdevice.PairingStateRejected
				break waitLoop
			}
			action := durable.ApprovalActionReject
			if (ans.err == nil || (errors.Is(ans.err, io.EOF) && ans.line != "")) && strings.TrimSpace(ans.line) == "yes" {
				action = durable.ApprovalActionApprove
			}
			if _, rErr := m.approvalResolver.Resolve(ctx, &durable.ResolveApprovalCardRequest{
				TokenID:         card.TokenID,
				Action:          action,
				Channel:         "cli",
				Actor:           principal.OwnerID,
				ResolvedBy:      principal.OwnerID,
				DeviceLabel:     "CLI",
				ArgumentsDigest: card.ArgumentsDigest,
				CheckDigest:     true,
			}); rErr == nil {
				if pr2, ok2, _ := m.store.GetPairingRequestByCodeID(ctx, codeRec.ID); ok2 {
					deviceID = pr2.DeviceID
					state = pr2.State
				} else if action == durable.ApprovalActionReject {
					state = appdevice.PairingStateRejected
				}
			} else if pr2, ok2, _ := m.store.GetPairingRequestByCodeID(ctx, codeRec.ID); ok2 {
				deviceID = pr2.DeviceID
				state = pr2.State
			} else {
				state = appdevice.PairingStateRejected
			}
			if state == appdevice.PairingStateRejected {
				_, _ = fmt.Fprintln(w, "Connection rejected.")
			}
			break waitLoop
		case <-ticker.C:
		}
	}

	return operation.JSONResult(struct {
		CodeID      string `json:"code_id"`
		Code        string `json:"code"`
		Link        string `json:"link"`
		URI         string `json:"uri"`
		PhoneReady  bool   `json:"phone_ready"`
		Fingerprint string `json:"fingerprint"`
		ExpiresAt   string `json:"expires_at"`
		QR          string `json:"qr,omitempty"`
		DeviceID    string `json:"device_id,omitempty"`
		State       string `json:"state"`
	}{
		CodeID:      codeRec.ID,
		Code:        setupCode,
		Link:        links.Link,
		URI:         links.URI,
		PhoneReady:  links.PhoneReady,
		Fingerprint: fp,
		ExpiresAt:   codeRec.ExpiresAt.UTC().Format(time.RFC3339),
		QR:          qrBlock,
		DeviceID:    deviceID,
		State:       state,
	})
}

func (m *Module) runRevoke(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID    string `json:"id"`
		Force bool   `json:"force"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		actorLabel := strings.TrimSpace(call.Caller.DeviceName)
		if actorLabel == "" {
			actorLabel = strings.TrimSpace(call.Caller.Channel)
		}
		force := in.Force && call.Caller.Surface == operation.SurfaceCLI
		dev, err := m.store.RevokeDeviceWithOptions(txCtx, in.ID, actorLabel, force)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](err)
		}
		return operation.JSONResult(struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			RevokedAt string `json:"revoked_at"`
		}{
			ID:        dev.ID,
			Name:      dev.Name,
			RevokedAt: dev.RevokedAt.UTC().Format(time.RFC3339),
		})
	})
}

func (m *Module) runRename(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	return call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		dev, err := m.store.RenameDevice(txCtx, in.ID, in.Name)
		if err != nil {
			return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](err)
		}
		return operation.JSONResult(struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		}{
			ID:   dev.ID,
			Name: dev.Name,
		})
	})
}

func parseGrantCapabilitiesCSV(raw string) ([]string, error) {
	rawParts := strings.Split(raw, ",")
	caps := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			caps = append(caps, trimmed)
		}
	}
	return appdevice.NormalizeCapabilities(caps)
}

func (m *Module) previewGrant(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	var in struct {
		ID           string `json:"id"`
		Capabilities string `json:"capabilities"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Preview{}, err
	}
	caps, err := parseGrantCapabilitiesCSV(in.Capabilities)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[appdevice.ErrorCode](err)
	}
	deviceID := strings.ToLower(strings.TrimSpace(in.ID))
	dev, found, err := m.store.GetDevice(ctx, deviceID)
	if err != nil {
		return operation.Preview{}, operation.ModuleFailure[appdevice.ErrorCode](err)
	}
	if !found {
		return operation.Preview{}, operation.ModuleFailure[appdevice.ErrorCode](fault.New(appdevice.ErrorCodeNotFound, "device not found"))
	}
	if !dev.Active() {
		return operation.Preview{}, operation.ModuleFailure[appdevice.ErrorCode](fault.New(appdevice.ErrorCodeDeviceRevoked, "cannot grant capabilities to a revoked device"))
	}
	currentCaps := slices.Clone(dev.Capabilities)
	slices.Sort(currentCaps)
	digestPayload, err := json.Marshal(struct {
		DeviceID              string   `json:"device_id"`
		DeviceName            string   `json:"device_name"`
		CurrentCapabilities   []string `json:"current_capabilities"`
		RequestedCapabilities []string `json:"requested_capabilities"`
	}{
		DeviceID:              dev.ID,
		DeviceName:            dev.Name,
		CurrentCapabilities:   currentCaps,
		RequestedCapabilities: caps,
	})
	if err != nil {
		return operation.Preview{}, fmt.Errorf("encode grant preview digest: %w", err)
	}
	sum := sha256.Sum256(digestPayload)
	return operation.Preview{
		Digest: hex.EncodeToString(sum[:]),
		Lines: []string{
			fmt.Sprintf("Device: %s (%s)", dev.Name, dev.ID),
			"Current capabilities: " + strings.Join(currentCaps, ", "),
			"Grant capabilities: " + strings.Join(caps, ", "),
		},
	}, nil
}

func (m *Module) runGrant(ctx context.Context, call *operation.Call) (operation.Result, error) {
	var in struct {
		ID           string `json:"id"`
		Capabilities string `json:"capabilities"`
	}
	if err := call.Decode(&in); err != nil {
		return operation.Result{}, err
	}
	rawParts := strings.Split(in.Capabilities, ",")
	caps := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			caps = append(caps, trimmed)
		}
	}
	requestedBy := string(call.Caller.Surface) + ":" + call.Caller.PrincipalID
	var openedCard *durable.ApprovalCard
	committed, err := call.Commit(ctx, func(txCtx context.Context) (operation.Result, error) {
		grantReq, card, txErr := m.store.CreateGrantRequest(txCtx, in.ID, caps, requestedBy)
		if txErr != nil {
			return operation.Result{}, operation.ModuleFailure[appdevice.ErrorCode](txErr)
		}
		openedCard = card
		return operation.JSONResult(struct {
			GrantRequestID  string   `json:"grant_request_id"`
			ApprovalTokenID string   `json:"approval_token_id"`
			DeviceID        string   `json:"device_id"`
			Capabilities    []string `json:"capabilities"`
			State           string   `json:"state"`
		}{
			GrantRequestID:  grantReq.ID,
			ApprovalTokenID: grantReq.ApprovalTokenID,
			DeviceID:        grantReq.DeviceID,
			Capabilities:    grantReq.RequestedCapabilities,
			State:           grantReq.State,
		})
	})
	if err != nil {
		return operation.Result{}, err
	}
	if m.onGrantOpened != nil && openedCard != nil {
		m.onGrantOpened(ctx, openedCard)
	}
	return committed, nil
}
