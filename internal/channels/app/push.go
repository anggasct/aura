package appchannel

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeDevicePushChanged = "device.push.changed"
	wsTypePushResult        = "push.result"
	wsTypeAppForeground     = "app.foreground"

	pushTestRateLimitPerMin = 5
)

type pushOptionsResponse struct {
	Providers      []string `json:"providers"`
	GatewayURL     string   `json:"gateway_url"`
	FCMProjectID   string   `json:"fcm_project_id"`
	VAPIDPublicKey string   `json:"vapid_public_key"`
}

type setDevicePushRequest struct {
	PushProvider     string `json:"push_provider,omitempty"`
	PushTarget       string `json:"push_target,omitempty"`
	PushEnvironment  string `json:"push_environment,omitempty"`
	Environment      string `json:"environment,omitempty"`
	P256DH           string `json:"p256dh,omitempty"`
	Auth             string `json:"auth,omitempty"`
	ProjectID        string `json:"project_id,omitempty"`
	NotificationTier string `json:"notification_tier,omitempty"`
}

type setDevicePushResponse struct {
	DeviceID         string `json:"device_id"`
	PushProvider     string `json:"push_provider,omitempty"`
	PushEnvironment  string `json:"push_environment,omitempty"`
	Registered       bool   `json:"registered"`
	NotificationTier string `json:"notification_tier"`
}

type pushAckRequest struct {
	DeliveryID string `json:"delivery_id"`
	Shown      bool   `json:"shown"`
}

type pushTestResponse struct {
	DeliveryID string `json:"delivery_id"`
}

func (h *Handler) effectivePushConfig() PushConfig {
	if h == nil {
		return PushConfig{}
	}
	if h.livePushConfig != nil {
		return h.livePushConfig()
	}
	if h.cfg != nil {
		return h.cfg.Push
	}
	return PushConfig{}
}

func (h *Handler) effectivePushGatewayURL() string {
	if h == nil {
		return ""
	}
	if h.pushGatewayURL != nil {
		return strings.TrimRight(strings.TrimSpace(h.pushGatewayURL()), "/")
	}
	if h.cfg == nil {
		return ""
	}
	cp := *h.cfg
	cp.Push = h.effectivePushConfig()
	if h.relay != nil {
		st := h.relay.Status()
		cp.Relay.Enabled = st.Enabled
		if st.RelayURL != "" {
			cp.Relay.URL = st.RelayURL
		}
	}
	return EffectivePushGatewayURL(&cp)
}

func (h *Handler) RelayStatus() RelayStatus {
	if h == nil || h.relay == nil {
		return RelayStatus{}
	}
	return h.relay.Status()
}

func (h *Handler) vapidPublicKey() string {
	if h == nil || h.vapidKey == nil {
		return ""
	}
	return h.vapidKey.PublicKeyBase64URL()
}

func (h *Handler) PublishDevicePushChanged(ownerID, deviceID, state, provider string) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(deviceID) == "" {
		return
	}
	raw, err := json.Marshal(struct {
		DeviceID string `json:"device_id"`
		State    string `json:"state"`
		Provider string `json:"provider,omitempty"`
	}{
		DeviceID: deviceID,
		State:    state,
		Provider: provider,
	})
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypeDevicePushChanged,
		Payload: raw,
	})
}

func (h *Handler) PublishPushTestResult(ownerID, deviceID, deliveryID, result string, afterMS int64) {
	if h == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" || strings.TrimSpace(deviceID) == "" {
		return
	}
	raw, err := json.Marshal(struct {
		DeviceID   string `json:"device_id"`
		DeliveryID string `json:"delivery_id"`
		Result     string `json:"result"`
		AfterMS    int64  `json:"after_ms"`
	}{
		DeviceID:   deviceID,
		DeliveryID: deliveryID,
		Result:     result,
		AfterMS:    afterMS,
	})
	if err != nil {
		return
	}
	h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    wsTypePushResult,
		Payload: raw,
	})
}

func (h *Handler) handleGetPushOptions(w http.ResponseWriter, _ *http.Request) {
	pushCfg := h.effectivePushConfig()
	gwURL := h.effectivePushGatewayURL()
	providers := make([]string, 0, 4)
	if pushCfg.GatewayAllowed && gwURL != "" {
		providers = append(providers, appdevice.PushProviderGateway)
	}
	fcmProjectID := ""
	if pushCfg.FCM.Enabled && strings.TrimSpace(pushCfg.FCM.ProjectID) != "" {
		providers = append(providers, appdevice.PushProviderFCM)
		fcmProjectID = strings.TrimSpace(pushCfg.FCM.ProjectID)
	}
	providers = append(providers, appdevice.PushProviderUnifiedPush)
	if pushCfg.APNs.Enabled {
		providers = append(providers, appdevice.PushProviderAPNs)
	}
	writeJSON(w, http.StatusOK, pushOptionsResponse{
		Providers:      providers,
		GatewayURL:     gwURL,
		FCMProjectID:   fcmProjectID,
		VAPIDPublicKey: h.vapidPublicKey(),
	})
}

func (h *Handler) validatePushProviderAvailability(provider, projectID string, requireProjectID bool) error {
	pushCfg := h.effectivePushConfig()
	switch provider {
	case appdevice.PushProviderGateway:
		if !pushCfg.GatewayAllowed || h.effectivePushGatewayURL() == "" {
			return fault.New(ErrorCodePushNotAvailable, "push gateway is not available on this server")
		}
		return nil
	case appdevice.PushProviderFCM:
		if !pushCfg.FCM.Enabled || strings.TrimSpace(pushCfg.FCM.ProjectID) == "" {
			return fault.New(ErrorCodePushNotAvailable, "direct fcm push is not configured on this server")
		}
		expected := strings.TrimSpace(pushCfg.FCM.ProjectID)
		provided := strings.TrimSpace(projectID)
		if requireProjectID && provided == "" {
			return fault.New(ErrorCodePushNotAvailable, "fcm project_id is required for encrypted fcm registration")
		}
		if provided != "" && provided != expected {
			return fault.New(ErrorCodePushNotAvailable, "fcm project_id does not match this server")
		}
		return nil
	case appdevice.PushProviderAPNs:
		if !pushCfg.APNs.Enabled {
			return fault.New(ErrorCodePushNotAvailable, "apns push is not configured on this server")
		}
		return nil
	case appdevice.PushProviderUnifiedPush:
		return nil
	default:
		return fault.New(appdevice.ErrorCodePushInvalid, "unsupported push provider")
	}
}

func (h *Handler) handleGetPush(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	fresh, found, err := h.store.GetDevice(r.Context(), dev.ID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "device not found")
		return
	}
	tier := strings.TrimSpace(fresh.NotificationTier)
	if tier == "" {
		tier = appdevice.NotificationTierNeedsMe
	}
	writeJSON(w, http.StatusOK, setDevicePushResponse{
		DeviceID:         fresh.ID,
		PushProvider:     fresh.PushProvider,
		PushEnvironment:  fresh.PushEnvironment,
		Registered:       fresh.PushProvider != "" && fresh.PushTarget != "",
		NotificationTier: tier,
	})
}

func (h *Handler) handleSetPush(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	var body setDevicePushRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	provider := strings.ToLower(strings.TrimSpace(body.PushProvider))
	tierRaw := strings.TrimSpace(body.NotificationTier)
	if provider == "" && strings.TrimSpace(body.PushTarget) == "" && tierRaw != "" {
		updated, err := h.store.UpdateDeviceNotificationTier(r.Context(), dev.ID, tierRaw)
		if err != nil {
			writeFaultError(w, err)
			return
		}
		tier := strings.TrimSpace(updated.NotificationTier)
		if tier == "" {
			tier = appdevice.NotificationTierNeedsMe
		}
		h.broadcastSettingsChanged(dev.OwnerID, "device_push", 0)
		writeJSON(w, http.StatusOK, setDevicePushResponse{
			DeviceID:         updated.ID,
			PushProvider:     updated.PushProvider,
			PushEnvironment:  updated.PushEnvironment,
			Registered:       updated.PushProvider != "" && updated.PushTarget != "",
			NotificationTier: tier,
		})
		return
	}
	if err := h.validatePushProviderAvailability(provider, body.ProjectID, true); err != nil {
		writeFaultError(w, err)
		return
	}
	env := strings.TrimSpace(body.Environment)
	if env == "" {
		env = strings.TrimSpace(body.PushEnvironment)
	}
	updated, err := h.store.UpsertDevicePush(r.Context(), &appdevice.UpsertDevicePushRequest{
		DeviceID:         dev.ID,
		Provider:         provider,
		Target:           body.PushTarget,
		Environment:      env,
		P256DH:           body.P256DH,
		Auth:             body.Auth,
		NotificationTier: tierRaw,
	}, h.egressResolver)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	tier := strings.TrimSpace(updated.NotificationTier)
	if tier == "" {
		tier = appdevice.NotificationTierNeedsMe
	}
	h.PublishDevicePushChanged(dev.OwnerID, updated.ID, appdevice.PushStatusStateOn, updated.PushProvider)
	h.broadcastSettingsChanged(dev.OwnerID, "device_push", 0)
	writeJSON(w, http.StatusOK, setDevicePushResponse{
		DeviceID:         updated.ID,
		PushProvider:     updated.PushProvider,
		PushEnvironment:  updated.PushEnvironment,
		Registered:       true,
		NotificationTier: tier,
	})
}

func (h *Handler) handleDeletePush(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if err := h.store.ClearDevicePush(r.Context(), dev.ID); err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishDevicePushChanged(dev.OwnerID, dev.ID, appdevice.PushStatusStateOff, "")
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handlePushAck(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.pushDispatcher == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "push dispatcher is unavailable")
		return
	}
	var body pushAckRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.DeliveryID) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "delivery_id is required")
		return
	}
	_, err := h.pushDispatcher.AckDelivery(r.Context(), dev.ID, body.DeliveryID, body.Shown)
	if err != nil {
		if fault.HasCode(err, appdevice.ErrorCodeDeviceUnauthorized) {
			writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "push delivery belongs to another device")
			return
		}
		writeFaultError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) handlePushTest(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, targetDeviceID string) {
	targetDeviceID = strings.ToLower(strings.TrimSpace(targetDeviceID))
	if targetDeviceID == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "device id is required")
		return
	}
	if dev.ID != targetDeviceID && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing config_admin capability to test another device")
		return
	}
	if h.pushDispatcher == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "push dispatcher is unavailable")
		return
	}
	if !h.pushTestLimiter.Allow(dev.OwnerID + ":" + targetDeviceID) {
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, "push test rate limit exceeded")
		return
	}
	targetDev, found, err := h.store.GetDevice(r.Context(), targetDeviceID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found || !targetDev.Active() || targetDev.OwnerID != dev.OwnerID {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "active device not found")
		return
	}
	if targetDev.PushProvider == "" || targetDev.PushTarget == "" {
		writeAppError(w, http.StatusConflict, ErrorCodePushNotAvailable, "device has no active push registration")
		return
	}
	if err := h.validatePushProviderAvailability(targetDev.PushProvider, "", false); err != nil {
		writeFaultError(w, err)
		return
	}
	deliveryID, err := h.pushDispatcher.EnqueueTestPush(r.Context(), dev.OwnerID, targetDeviceID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, pushTestResponse{DeliveryID: deliveryID})
}

func (h *Handler) handleDeleteDevicePush(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, targetDeviceID string) {
	targetDeviceID = strings.ToLower(strings.TrimSpace(targetDeviceID))
	if targetDeviceID == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "device id is required")
		return
	}
	if dev.ID != targetDeviceID && !dev.HasCapability(appdevice.CapabilityConfigAdmin) {
		writeAppError(w, http.StatusForbidden, ErrorCodeCapabilityDenied, "missing config_admin capability to clear another device push registration")
		return
	}
	targetDev, found, err := h.store.GetDevice(r.Context(), targetDeviceID)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !found || !targetDev.Active() || targetDev.OwnerID != dev.OwnerID {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "active device not found")
		return
	}
	if err := h.store.ClearDevicePush(r.Context(), targetDeviceID); err != nil {
		writeFaultError(w, err)
		return
	}
	h.PublishDevicePushChanged(dev.OwnerID, targetDeviceID, appdevice.PushStatusStateOff, "")
	w.WriteHeader(http.StatusNoContent)
}
