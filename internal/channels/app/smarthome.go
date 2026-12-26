package appchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/turn"
)

const (
	wsTypeHomeChanged = "home.changed"

	homeUIActuateOp    = "home.ui-actuate"
	homeDevicesAllowOp = "home.devices-allow"
	homeConnectOp      = "home.connect"
	homeDisconnectOp   = "home.disconnect"

	homeCoalesceWindow = 500 * time.Millisecond
	maxHomeScenes      = 6
)

type HomeConnectionInfo struct {
	Enabled        bool   `json:"enabled"`
	Online         bool   `json:"online"`
	AuthFailed     bool   `json:"auth_failed"`
	Reason         string `json:"reason,omitempty"`
	OfflineSince   string `json:"offline_since,omitempty"`
	HAVersion      string `json:"ha_version,omitempty"`
	LocationName   string `json:"location_name,omitempty"`
	LastSyncAt     string `json:"last_sync_at,omitempty"`
	DisconnectedAt string `json:"disconnected_at,omitempty"`
}

type HomeComfortLimits struct {
	MinC       float64 `json:"min_c"`
	MaxC       float64 `json:"max_c"`
	Unit       string  `json:"unit"`
	MinDisplay float64 `json:"min_display"`
	MaxDisplay float64 `json:"max_display"`
}

type HomeOverrideInfo struct {
	Active bool   `json:"active"`
	Reason string `json:"reason,omitempty"`
	Until  string `json:"until,omitempty"`
}

type HomeThingRecord struct {
	ID                 string            `json:"id"`
	Source             string            `json:"source"`
	DisplayName        string            `json:"display_name"`
	FriendlyName       string            `json:"friendly_name"`
	CustomName         string            `json:"custom_name,omitempty"`
	Domain             string            `json:"domain"`
	DeviceClass        string            `json:"device_class,omitempty"`
	RoomID             string            `json:"room_id"`
	RoomName           string            `json:"room_name"`
	Choice             string            `json:"choice"`
	Pending            bool              `json:"-"`
	AllowedChoices     []string          `json:"allowed_choices"`
	HazardFloor        string            `json:"hazard_floor"`
	HazardClass        string            `json:"hazard_class"`
	RequiresReview     bool              `json:"requires_review"`
	Available          bool              `json:"available"`
	MissingSince       string            `json:"missing_since,omitempty"`
	LastState          string            `json:"last_state"`
	LastChangedAt      string            `json:"last_changed_at,omitempty"`
	Attributes         map[string]any    `json:"attributes,omitempty"`
	CapabilitiesSHA256 string            `json:"capabilities_sha256,omitempty"`
	SceneLastUsedAt    string            `json:"scene_last_used_at,omitempty"`
	SceneUseCount      int64             `json:"scene_use_count,omitempty"`
	Override           *HomeOverrideInfo `json:"override,omitempty"`
}

type HomeAlertView struct {
	ID             string `json:"id"`
	EntityID       string `json:"entity_id"`
	DisplayName    string `json:"display_name"`
	RoomID         string `json:"room_id,omitempty"`
	RoomName       string `json:"room_name,omitempty"`
	Kind           string `json:"kind"`
	Message        string `json:"message"`
	Since          string `json:"since"`
	AcknowledgedAt string `json:"acknowledged_at,omitempty"`
}

type HomeDiscoveryCandidate struct {
	URL              string `json:"url"`
	IP               string `json:"ip"`
	Port             int    `json:"port"`
	Scheme           string `json:"scheme"`
	LocationName     string `json:"location_name,omitempty"`
	Version          string `json:"version,omitempty"`
	CleartextWarning bool   `json:"cleartext_warning"`
}

type HomeConnectionTestResult struct {
	OK               bool   `json:"ok"`
	HAVersion        string `json:"ha_version,omitempty"`
	LocationName     string `json:"location_name,omitempty"`
	UnitSystem       string `json:"unit_system,omitempty"`
	Timezone         string `json:"timezone,omitempty"`
	EntityCount      int    `json:"entity_count"`
	CleartextWarning bool   `json:"cleartext_warning"`
	ErrorCode        string `json:"error_code,omitempty"`
	Message          string `json:"message,omitempty"`
}

type HomeConnectResult struct {
	Connected    bool   `json:"connected"`
	HAVersion    string `json:"ha_version,omitempty"`
	LocationName string `json:"location_name,omitempty"`
	UnitSystem   string `json:"unit_system,omitempty"`
	SyncedCount  int    `json:"synced_count"`
}

type HomeDisconnectResult struct {
	Disconnected   bool   `json:"disconnected"`
	RetentionUntil string `json:"retention_until"`
}

type HomeCommandExpected struct {
	State      string         `json:"state,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`
}

type HomeCommandAccepted struct {
	CommandID  string              `json:"command_id"`
	IntentID   string              `json:"intent_id"`
	EntityID   string              `json:"entity_id"`
	Expected   HomeCommandExpected `json:"expected"`
	DeadlineAt string              `json:"deadline_at"`
}

type HomeCheckResult struct {
	ID            string `json:"id"`
	Available     bool   `json:"available"`
	LastState     string `json:"last_state"`
	LastChangedAt string `json:"last_changed_at,omitempty"`
	CheckedAt     string `json:"checked_at"`
}

type HomeSkippedThing struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
	Reason      string `json:"reason"`
}

type HomeBulkRoomResult struct {
	Updated           []string           `json:"updated"`
	SkippedForReview  []HomeSkippedThing `json:"skipped_for_review"`
	LockedCameraCount int                `json:"locked_camera_count"`
}

type HomeRuleTryOutcomeView struct {
	ActionIndex int    `json:"action_index"`
	ActionKind  string `json:"action_kind"`
	Outcome     string `json:"outcome"`
	Error       string `json:"error,omitempty"`
}

type HomeUIActuatePolicy struct {
	LiveState     string
	HazardClass   string
	NeedsProof    bool
	ComfortLimits HomeComfortLimits
}

type SmartHomeService interface {
	ConnectionInfo(ctx context.Context) (HomeConnectionInfo, string)
	ComfortLimits(ctx context.Context) HomeComfortLimits
	TelephonyAvailable() bool
	ListThings(ctx context.Context, includePending, includeRevoked, includeMissing bool) ([]HomeThingRecord, error)
	GetThing(ctx context.Context, id string) (HomeThingRecord, error)
	UpdateThing(ctx context.Context, id string, choice, customName, roomID *string, confirmReviewed bool, actor string) (HomeThingRecord, error)
	BulkRoomChoice(ctx context.Context, roomID, choice, actor string) (HomeBulkRoomResult, error)
	ForgetMissingThing(ctx context.Context, id string) error
	CheckUIActuatePolicy(ctx context.Context, id, function string, value any) (HomeUIActuatePolicy, error)
	DispatchUICommand(ctx context.Context, id, function string, value any, idempotencyKey, actor string) (HomeCommandAccepted, error)
	CheckThingNow(ctx context.Context, id string) (HomeCheckResult, error)
	ClearOverride(ctx context.Context, id string) error
	FindLocal(ctx context.Context) ([]HomeDiscoveryCandidate, error)
	TestConnection(ctx context.Context, baseURL, token, tlsCAPEM string) HomeConnectionTestResult
	Connect(ctx context.Context, baseURL, token, tlsCAPEM, ownerUnitOverride string) (HomeConnectResult, error)
	Disconnect(ctx context.Context) (HomeDisconnectResult, error)
	ListRules(ctx context.Context) ([]json.RawMessage, error)
	UpsertRule(ctx context.Context, ownerID string, ruleID string, raw json.RawMessage) (json.RawMessage, error)
	DeleteRule(ctx context.Context, id string) error
	TryRule(ctx context.Context, id, actor string) ([]HomeRuleTryOutcomeView, error)
	ResumeRule(ctx context.Context, id string) (json.RawMessage, error)
	DraftRule(ctx context.Context, sentence string) (json.RawMessage, []string, error)
	ListAlerts(ctx context.Context) ([]HomeAlertView, error)
	AckAlert(ctx context.Context, id string) (string, error)
	CallMeForAlert(ctx context.Context, ownerID, id string) (string, error)
}

type AmbientHomeService interface {
	ListHomeThings(ctx context.Context, ownerID string) ([]HomeThingRecord, error)
	GetHomeThing(ctx context.Context, ownerID, id string) (HomeThingRecord, bool, error)
	UpdateHomeThing(ctx context.Context, ownerID, id string, choice, customName, roomID *string) (HomeThingRecord, error)
	ForgetMissingHomeThing(ctx context.Context, ownerID, id string) error
}

type homeTileView struct {
	ID            string `json:"id"`
	Source        string `json:"source"`
	Name          string `json:"name"`
	RoomID        string `json:"room_id"`
	Kind          string `json:"kind"`
	State         string `json:"state"`
	StateLabel    string `json:"state_label"`
	PrimaryValue  string `json:"primary_value,omitempty"`
	Choice        string `json:"choice"`
	Available     bool   `json:"available"`
	OverrideUntil string `json:"override_until,omitempty"`
	ChangedAt     string `json:"changed_at,omitempty"`
}

type homeRoomTilesView struct {
	ID    string         `json:"id"`
	Name  string         `json:"name"`
	Tiles []homeTileView `json:"tiles"`
}

type homeSceneTileView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type homeStateResponse struct {
	Connection         HomeConnectionInfo  `json:"connection"`
	Unit               string              `json:"unit"`
	Summary            string              `json:"summary"`
	TelephonyAvailable bool                `json:"telephony_available"`
	NewCount           int                 `json:"new_count"`
	Alerts             []HomeAlertView     `json:"alerts"`
	Scenes             []homeSceneTileView `json:"scenes"`
	Rooms              []homeRoomTilesView `json:"rooms"`
	Cursor             string              `json:"cursor"`
}

type homeRoomMetaView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type homeThingListItem struct {
	ID             string   `json:"id"`
	Source         string   `json:"source"`
	DisplayName    string   `json:"display_name"`
	FriendlyName   string   `json:"friendly_name"`
	CustomName     string   `json:"custom_name,omitempty"`
	Domain         string   `json:"domain"`
	DeviceClass    string   `json:"device_class,omitempty"`
	RoomID         string   `json:"room_id"`
	Choice         string   `json:"choice"`
	AllowedChoices []string `json:"allowed_choices"`
	HazardFloor    string   `json:"hazard_floor"`
	HazardClass    string   `json:"hazard_class"`
	RequiresReview bool     `json:"requires_review"`
	Available      bool     `json:"available"`
	MissingSince   string   `json:"missing_since,omitempty"`
	LastState      string   `json:"last_state"`
	LastChangedAt  string   `json:"last_changed_at,omitempty"`
}

type homeThingsResponse struct {
	Rooms  []homeRoomMetaView  `json:"rooms"`
	Things []homeThingListItem `json:"things"`
}

type homeThingControlView struct {
	Kind     string  `json:"kind"`
	Function string  `json:"function"`
	Min      float64 `json:"min,omitempty"`
	Max      float64 `json:"max,omitempty"`
	Step     float64 `json:"step,omitempty"`
	Unit     string  `json:"unit,omitempty"`
}

type homeThingTechnicalView struct {
	EntityID           string `json:"entity_id"`
	Domain             string `json:"domain"`
	DeviceClass        string `json:"device_class,omitempty"`
	AreaID             string `json:"area_id,omitempty"`
	HazardFloor        string `json:"hazard_floor"`
	HazardClass        string `json:"hazard_class"`
	CapabilitiesSHA256 string `json:"capabilities_sha256,omitempty"`
}

type homeThingDetailResponse struct {
	ID            string                 `json:"id"`
	Source        string                 `json:"source"`
	DisplayName   string                 `json:"display_name"`
	RoomID        string                 `json:"room_id"`
	RoomName      string                 `json:"room_name"`
	Choice        string                 `json:"choice"`
	Available     bool                   `json:"available"`
	LastState     string                 `json:"last_state"`
	LastChangedAt string                 `json:"last_changed_at,omitempty"`
	MissingSince  string                 `json:"missing_since,omitempty"`
	Controls      []homeThingControlView `json:"controls"`
	ComfortLimits HomeComfortLimits      `json:"comfort_limits"`
	Override      HomeOverrideInfo       `json:"override"`
	Technical     homeThingTechnicalView `json:"technical"`
}

type homeThingPatchRequest struct {
	Choice          *string                      `json:"choice,omitempty"`
	CustomName      *string                      `json:"custom_name,omitempty"`
	RoomID          *string                      `json:"room_id,omitempty"`
	ConfirmReviewed bool                         `json:"confirm_reviewed,omitempty"`
	UnlockProof     *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type homeBulkRoomChoiceRequest struct {
	Choice      string                       `json:"choice"`
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type homeThingForgetResponse struct {
	ID        string `json:"id"`
	Forgotten bool   `json:"forgotten"`
}

type homeThingDoRequest struct {
	Function       string                       `json:"function"`
	Value          any                          `json:"value,omitempty"`
	IdempotencyKey string                       `json:"idempotency_key,omitempty"`
	UnlockProof    *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type homeThingOverrideClearResponse struct {
	ID              string `json:"id"`
	OverrideCleared bool   `json:"override_cleared"`
}

type homeConnectionFindRequest struct{}

type homeConnectionFindResponse struct {
	Candidates []HomeDiscoveryCandidate `json:"candidates"`
}

type homeConnectionTestRequest struct {
	BaseURL  string `json:"base_url"`
	Token    string `json:"token"`
	TLSCAPEM string `json:"tls_ca_pem,omitempty"`
}

type homeConnectionPutRequest struct {
	BaseURL           string                       `json:"base_url"`
	Token             string                       `json:"token,omitempty"`
	TLSCAPEM          string                       `json:"tls_ca_pem,omitempty"`
	OwnerUnitOverride string                       `json:"owner_unit_override,omitempty"`
	UnlockProof       *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type homeConnectionDeleteRequest struct {
	UnlockProof *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type homeRulesListResponse struct {
	Rules []json.RawMessage `json:"rules"`
}

type homeRuleDeleteResponse struct {
	ID      string `json:"id"`
	Deleted bool   `json:"deleted"`
}

type homeRuleTryResponse struct {
	RuleID   string                   `json:"rule_id"`
	Outcomes []HomeRuleTryOutcomeView `json:"outcomes"`
}

type homeRuleDraftRequest struct {
	Sentence string `json:"sentence"`
}

type homeRuleDraftResponse struct {
	Draft    json.RawMessage `json:"draft"`
	Warnings []string        `json:"warnings"`
}

type homeAlertAckResponse struct {
	ID             string `json:"id"`
	AcknowledgedAt string `json:"acknowledged_at"`
}

type homeAlertCallMeResponse struct {
	CallID string `json:"call_id"`
}

func requireOwnerSmartHome(w http.ResponseWriter, dev *appdevice.Device, capName string) bool {
	if dev == nil || dev.PrincipalClass != string(principal.ClassOwner) {
		writeAppError(w, http.StatusForbidden, ErrorCodeForbidden, "owner device required")
		return false
	}
	if capName != "" && !requireCap(w, dev, capName) {
		return false
	}
	return true
}

func (h *Handler) handleHomeState(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityChat) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	roomFilter := strings.TrimSpace(r.URL.Query().Get("room"))
	connInfo, unit := h.smartHome.ConnectionInfo(ctx)
	haThings, err := h.smartHome.ListThings(ctx, true, false, false)
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	allThings := haThings
	if h.ambientHome != nil {
		if ambThings, ambErr := h.ambientHome.ListHomeThings(ctx, dev.OwnerID); ambErr == nil {
			allThings = append(allThings, ambThings...)
		}
	}

	alerts, _ := h.smartHome.ListAlerts(ctx)
	if alerts == nil {
		alerts = []HomeAlertView{}
	}

	newCount := 0
	var sceneCandidates []HomeThingRecord
	roomsByID := make(map[string]*homeRoomTilesView)
	var roomOrder []string
	allowedVisible := make([]HomeThingRecord, 0, len(allThings))

	for i := range allThings {
		t := &allThings[i]
		if t.Choice == "not_at_all" {
			if t.Pending && t.MissingSince == "" {
				newCount++
			}
			continue
		}
		if t.MissingSince != "" {
			continue
		}
		allowedVisible = append(allowedVisible, *t)
		if t.Domain == "scene" {
			sceneCandidates = append(sceneCandidates, *t)
			continue
		}
		roomID := t.RoomID
		roomName := t.RoomName
		if roomID == "" {
			roomID = "_other"
			roomName = "Other"
		}
		if roomFilter != "" && roomID != roomFilter {
			continue
		}
		rm, ok := roomsByID[roomID]
		if !ok {
			rm = &homeRoomTilesView{ID: roomID, Name: roomName, Tiles: make([]homeTileView, 0)}
			roomsByID[roomID] = rm
			roomOrder = append(roomOrder, roomID)
		}
		rm.Tiles = append(rm.Tiles, buildHomeTileView(t, unit))
	}

	slices.SortFunc(sceneCandidates, func(a, b HomeThingRecord) int {
		if c := strings.Compare(b.SceneLastUsedAt, a.SceneLastUsedAt); c != 0 {
			return c
		}
		if a.SceneUseCount != b.SceneUseCount {
			if b.SceneUseCount > a.SceneUseCount {
				return 1
			}
			return -1
		}
		return strings.Compare(a.DisplayName, b.DisplayName)
	})
	scenes := make([]homeSceneTileView, 0, min(len(sceneCandidates), maxHomeScenes))
	for i := range min(len(sceneCandidates), maxHomeScenes) {
		scenes = append(scenes, homeSceneTileView{
			ID:   sceneCandidates[i].ID,
			Name: sceneCandidates[i].DisplayName,
		})
	}

	slices.SortFunc(roomOrder, func(a, b string) int {
		if a == "_other" {
			return 1
		}
		if b == "_other" {
			return -1
		}
		return strings.Compare(roomsByID[a].Name, roomsByID[b].Name)
	})
	rooms := make([]homeRoomTilesView, 0, len(roomOrder))
	for _, rid := range roomOrder {
		rm := roomsByID[rid]
		slices.SortFunc(rm.Tiles, func(a, b homeTileView) int {
			return strings.Compare(a.Name, b.Name)
		})
		rooms = append(rooms, *rm)
	}

	summary := buildHomeSummarySentence(&connInfo, alerts, allowedVisible, unit)
	cursor := strconv.FormatInt(h.clock().UTC().UnixMilli(), 10)
	writeJSON(w, http.StatusOK, homeStateResponse{
		Connection:         connInfo,
		Unit:               unit,
		Summary:            summary,
		TelephonyAvailable: h.smartHome.TelephonyAvailable(),
		NewCount:           newCount,
		Alerts:             alerts,
		Scenes:             scenes,
		Rooms:              rooms,
		Cursor:             cursor,
	})
}

func buildHomeTileView(t *HomeThingRecord, unit string) homeTileView {
	roomID := t.RoomID
	if roomID == "" {
		roomID = "_other"
	}
	tile := homeTileView{
		ID:         t.ID,
		Source:     t.Source,
		Name:       t.DisplayName,
		RoomID:     roomID,
		Kind:       humanKindForDomain(t.Domain, t.DeviceClass),
		State:      t.LastState,
		StateLabel: humanStateLabel(t.Domain, t.DeviceClass, t.LastState),
		Choice:     t.Choice,
		Available:  t.Available,
		ChangedAt:  t.LastChangedAt,
	}
	if t.Override != nil && t.Override.Active {
		tile.OverrideUntil = t.Override.Until
	}
	if t.Attributes != nil {
		switch t.Domain {
		case "light":
			if br, ok := t.Attributes["brightness"]; ok {
				tile.PrimaryValue = fmt.Sprintf("%v", br)
			}
		case "climate":
			if cur, ok := t.Attributes["current_temperature"]; ok {
				tile.PrimaryValue = fmt.Sprintf("%v%s", cur, unit)
			}
		case "cover":
			if pos, ok := t.Attributes["current_position"]; ok {
				tile.PrimaryValue = fmt.Sprintf("%v%%", pos)
			}
		case "sensor":
			if u, ok := t.Attributes["unit_of_measurement"].(string); ok && u != "" {
				tile.PrimaryValue = t.LastState + " " + u
			}
		}
	}
	return tile
}

func humanKindForDomain(domain, deviceClass string) string {
	switch strings.ToLower(domain) {
	case "light":
		return "light"
	case "switch", "outlet":
		return "switch"
	case "climate":
		return "thermostat"
	case "lock":
		return "lock"
	case "cover":
		if deviceClass == "garage" || deviceClass == "gate" || deviceClass == "door" || deviceClass == "" {
			return "door"
		}
		return "shade"
	case "alarm_control_panel":
		return "alarm"
	case "fan":
		return "fan"
	case "media_player":
		return "speaker"
	case "scene":
		return "scene"
	case "binary_sensor", "sensor":
		if deviceClass != "" {
			return deviceClass
		}
		return "sensor"
	default:
		return "device"
	}
}

func humanStateLabel(domain, deviceClass, state string) string {
	low := strings.ToLower(strings.TrimSpace(state))
	switch low {
	case "":
		return "Unknown"
	case "on":
		if domain == "binary_sensor" {
			switch deviceClass {
			case "door", "window", "garage_door":
				return "Open"
			case "moisture":
				return "Wet"
			case "motion":
				return "Motion"
			}
		}
		return "On"
	case "off":
		if domain == "binary_sensor" {
			switch deviceClass {
			case "door", "window", "garage_door":
				return "Closed"
			case "moisture":
				return "Dry"
			case "motion":
				return "Clear"
			}
		}
		return "Off"
	case "locked":
		return "Locked"
	case "unlocked":
		return "Unlocked"
	case "open":
		return "Open"
	case "closed":
		return "Closed"
	case "triggered":
		return "Alarm"
	default:
		return strings.ToUpper(low[:1]) + low[1:]
	}
}

func buildHomeSummarySentence(conn *HomeConnectionInfo, alerts []HomeAlertView, things []HomeThingRecord, unit string) string {
	if len(alerts) > 0 {
		return alerts[0].Message
	}
	if conn != nil && conn.Enabled && !conn.Online {
		if conn.AuthFailed {
			return "Home Assistant rejected the key."
		}
		if conn.OfflineSince != "" {
			if ts, err := time.Parse(time.RFC3339Nano, conn.OfflineSince); err == nil {
				return fmt.Sprintf("Home Assistant hasn't answered since %s.", ts.UTC().Format("15:04"))
			}
		}
		return "Home Assistant is not answering right now."
	}
	for i := range things {
		t := &things[i]
		if !t.Available {
			continue
		}
		if t.Domain == "lock" && strings.EqualFold(t.LastState, "unlocked") {
			return t.DisplayName + " is unlocked."
		}
		if t.Domain == "cover" && t.HazardFloor == "security_critical" && strings.EqualFold(t.LastState, "open") {
			return t.DisplayName + " is open."
		}
	}
	lightsOn := 0
	var tempFact string
	for i := range things {
		t := &things[i]
		if !t.Available {
			continue
		}
		if t.Domain == "light" && strings.EqualFold(t.LastState, "on") {
			lightsOn++
		}
		if tempFact == "" && t.Domain == "climate" && t.Attributes != nil {
			if cur, ok := t.Attributes["current_temperature"]; ok {
				tempFact = fmt.Sprintf("%v %s inside", cur, unit)
			}
		}
	}
	var facts []string
	if tempFact != "" {
		facts = append(facts, tempFact)
	}
	if lightsOn == 1 {
		facts = append(facts, "1 light on")
	} else if lightsOn > 1 {
		facts = append(facts, fmt.Sprintf("%d lights on", lightsOn))
	}
	if len(facts) == 0 {
		return "Everything is fine."
	}
	return "Everything is fine — " + strings.Join(facts, ", ") + "."
}

func (h *Handler) handleHomeThingsList(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	roomFilter := strings.TrimSpace(r.URL.Query().Get("room"))
	choiceFilter := strings.TrimSpace(r.URL.Query().Get("choice"))
	includeMissing := r.URL.Query().Get("include_missing") == "1" || r.URL.Query().Get("include_missing") == "true"

	haThings, err := h.smartHome.ListThings(ctx, true, true, includeMissing)
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	allThings := haThings
	if h.ambientHome != nil {
		if ambThings, ambErr := h.ambientHome.ListHomeThings(ctx, dev.OwnerID); ambErr == nil {
			allThings = append(allThings, ambThings...)
		}
	}

	roomMap := make(map[string]string)
	items := make([]homeThingListItem, 0, len(allThings))
	for i := range allThings {
		t := &allThings[i]
		if !includeMissing && t.MissingSince != "" {
			continue
		}
		rid := t.RoomID
		rname := t.RoomName
		if rid == "" {
			rid = "_other"
			rname = "Other"
		}
		roomMap[rid] = rname
		if roomFilter != "" && rid != roomFilter {
			continue
		}
		if choiceFilter != "" && t.Choice != choiceFilter {
			continue
		}
		items = append(items, homeThingListItem{
			ID:             t.ID,
			Source:         t.Source,
			DisplayName:    t.DisplayName,
			FriendlyName:   t.FriendlyName,
			CustomName:     t.CustomName,
			Domain:         t.Domain,
			DeviceClass:    t.DeviceClass,
			RoomID:         rid,
			Choice:         t.Choice,
			AllowedChoices: t.AllowedChoices,
			HazardFloor:    t.HazardFloor,
			HazardClass:    t.HazardClass,
			RequiresReview: t.RequiresReview,
			Available:      t.Available,
			MissingSince:   t.MissingSince,
			LastState:      t.LastState,
			LastChangedAt:  t.LastChangedAt,
		})
	}
	rooms := make([]homeRoomMetaView, 0, len(roomMap))
	for rid, rname := range roomMap {
		rooms = append(rooms, homeRoomMetaView{ID: rid, Name: rname})
	}
	slices.SortFunc(rooms, func(a, b homeRoomMetaView) int {
		if a.ID == "_other" {
			return 1
		}
		if b.ID == "_other" {
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
	writeJSON(w, http.StatusOK, homeThingsResponse{Rooms: rooms, Things: items})
}

func (h *Handler) routeHomeThings(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	switch {
	case strings.HasSuffix(tail, "/missing") && r.Method == http.MethodDelete:
		id := strings.TrimSuffix(tail, "/missing")
		h.handleHomeThingForgetMissing(w, r, dev, id)
	case strings.HasSuffix(tail, "/do") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(tail, "/do")
		h.handleHomeThingDo(w, r, dev, id)
	case strings.HasSuffix(tail, "/check") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(tail, "/check")
		h.handleHomeThingCheck(w, r, dev, id)
	case strings.HasSuffix(tail, "/override") && r.Method == http.MethodDelete:
		id := strings.TrimSuffix(tail, "/override")
		h.handleHomeThingClearOverride(w, r, dev, id)
	case tail != "" && !strings.Contains(tail, "/") && r.Method == http.MethodGet:
		h.handleHomeThingGet(w, r, dev, tail)
	case tail != "" && !strings.Contains(tail, "/") && r.Method == http.MethodPatch:
		h.handleHomeThingPatch(w, r, dev, tail)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "smart home thing endpoint not found")
	}
}

func (h *Handler) handleHomeThingGet(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityChat) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	rec, err := h.smartHome.GetThing(ctx, id)
	if err != nil && h.ambientHome != nil {
		if ambRec, found, ambErr := h.ambientHome.GetHomeThing(ctx, dev.OwnerID, id); ambErr == nil && found {
			rec = ambRec
			err = nil
		}
	}
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	limits := h.smartHome.ComfortLimits(ctx)
	ov := HomeOverrideInfo{}
	if rec.Override != nil {
		ov = *rec.Override
	}
	rid := rec.RoomID
	rname := rec.RoomName
	if rid == "" {
		rid = "_other"
		rname = "Other"
	}
	writeJSON(w, http.StatusOK, homeThingDetailResponse{
		ID:            rec.ID,
		Source:        rec.Source,
		DisplayName:   rec.DisplayName,
		RoomID:        rid,
		RoomName:      rname,
		Choice:        rec.Choice,
		Available:     rec.Available,
		LastState:     rec.LastState,
		LastChangedAt: rec.LastChangedAt,
		MissingSince:  rec.MissingSince,
		Controls:      buildThingControls(&rec, &limits),
		ComfortLimits: limits,
		Override:      ov,
		Technical: homeThingTechnicalView{
			EntityID:           rec.ID,
			Domain:             rec.Domain,
			DeviceClass:        rec.DeviceClass,
			AreaID:             rec.RoomID,
			HazardFloor:        rec.HazardFloor,
			HazardClass:        rec.HazardClass,
			CapabilitiesSHA256: rec.CapabilitiesSHA256,
		},
	})
}

func buildThingControls(rec *HomeThingRecord, limits *HomeComfortLimits) []homeThingControlView {
	if rec == nil || rec.Choice == "not_at_all" || rec.Choice == "may_look" {
		return []homeThingControlView{}
	}
	switch rec.Domain {
	case "light":
		return []homeThingControlView{
			{Kind: "toggle", Function: "turn_on"},
			{Kind: "slider", Function: "set_brightness", Min: 0, Max: 255, Step: 1},
		}
	case "climate":
		return []homeThingControlView{
			{Kind: "temperature", Function: "set_temperature", Min: limits.MinDisplay, Max: limits.MaxDisplay, Step: 0.5, Unit: limits.Unit},
			{Kind: "mode", Function: "set_hvac_mode"},
		}
	case "cover":
		return []homeThingControlView{
			{Kind: "open_close", Function: "open_cover"},
			{Kind: "slider", Function: "set_position", Min: 0, Max: 100, Step: 1, Unit: "%"},
		}
	case "media_player":
		return []homeThingControlView{
			{Kind: "toggle", Function: "turn_on"},
			{Kind: "slider", Function: "set_volume", Min: 0, Max: 1, Step: 0.05},
		}
	case "lock":
		return []homeThingControlView{
			{Kind: "lock", Function: "lock"},
			{Kind: "unlock", Function: "unlock"},
		}
	case "alarm_control_panel":
		return []homeThingControlView{
			{Kind: "arm", Function: "alarm_arm_home"},
			{Kind: "disarm", Function: "alarm_disarm"},
		}
	case "valve":
		return []homeThingControlView{
			{Kind: "close", Function: "close_valve"},
			{Kind: "open", Function: "open_valve"},
		}
	case "scene":
		return []homeThingControlView{{Kind: "activate", Function: "turn_on"}}
	default:
		return []homeThingControlView{{Kind: "toggle", Function: "turn_on"}}
	}
}

func isChoiceExpanding(from, to string) bool {
	rank := func(c string) int {
		switch c {
		case "not_at_all":
			return 0
		case "may_look":
			return 1
		case "asks_me":
			return 2
		case "may_switch":
			return 3
		default:
			return 0
		}
	}
	return rank(to) > rank(from)
}

func sha256CanonicalJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (h *Handler) handleHomeThingPatch(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	var body homeThingPatchRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	ctx := r.Context()
	isAmbient := false
	cur, err := h.smartHome.GetThing(ctx, id)
	if err != nil && h.ambientHome != nil {
		if ambRec, found, ambErr := h.ambientHome.GetHomeThing(ctx, dev.OwnerID, id); ambErr == nil && found {
			cur = ambRec
			isAmbient = true
			err = nil
		}
	}
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	if body.Choice != nil && isChoiceExpanding(cur.Choice, *body.Choice) {
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "unlock proof is required to expand smart home access")
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		reqDigest := sha256CanonicalJSON(struct {
			Choice          string `json:"choice"`
			ConfirmReviewed bool   `json:"confirm_reviewed"`
			TargetID        string `json:"target_id"`
		}{
			Choice:          *body.Choice,
			ConfirmReviewed: body.ConfirmReviewed,
			TargetID:        id,
		})
		if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
			OperationID:   homeDevicesAllowOp,
			DeviceID:      dev.ID,
			RequestDigest: reqDigest,
			PreviewDigest: reqDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
	}
	var updated HomeThingRecord
	if isAmbient {
		updated, err = h.ambientHome.UpdateHomeThing(ctx, dev.OwnerID, id, body.Choice, body.CustomName, body.RoomID)
	} else {
		updated, err = h.smartHome.UpdateThing(ctx, id, body.Choice, body.CustomName, body.RoomID, body.ConfirmReviewed, dev.OwnerID)
	}
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (h *Handler) routeHomeRooms(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if !strings.HasSuffix(tail, "/choice") || r.Method != http.MethodPost {
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "smart home room endpoint not found")
		return
	}
	roomID := strings.TrimSuffix(tail, "/choice")
	if roomID == "" || strings.Contains(roomID, "/") {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "room_id is required")
		return
	}
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	var body homeBulkRoomChoiceRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	ctx := r.Context()
	switch body.Choice {
	case "not_at_all", "may_look", "may_switch", "asks_me":
	default:
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "invalid choice")
		return
	}
	haThings, err := h.smartHome.ListThings(ctx, true, true, false)
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	var roomAmbThings []HomeThingRecord
	anyExpanding := false
	for i := range haThings {
		rid := haThings[i].RoomID
		if rid == "" {
			rid = "_other"
		}
		if rid != roomID {
			continue
		}
		if isChoiceExpanding(haThings[i].Choice, body.Choice) {
			anyExpanding = true
		}
	}
	if h.ambientHome != nil {
		if ambThings, ambErr := h.ambientHome.ListHomeThings(ctx, dev.OwnerID); ambErr == nil {
			for i := range ambThings {
				if ambThings[i].MissingSince != "" {
					continue
				}
				rid := ambThings[i].RoomID
				if rid == "" {
					rid = "_other"
				}
				if rid != roomID {
					continue
				}
				roomAmbThings = append(roomAmbThings, ambThings[i])
				if isChoiceExpanding(ambThings[i].Choice, body.Choice) {
					anyExpanding = true
				}
			}
		}
	}
	if anyExpanding {
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "unlock proof is required to expand room access")
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		reqDigest := sha256CanonicalJSON(struct {
			Choice          string `json:"choice"`
			ConfirmReviewed bool   `json:"confirm_reviewed"`
			TargetID        string `json:"target_id"`
		}{
			Choice:          body.Choice,
			ConfirmReviewed: false,
			TargetID:        roomID,
		})
		if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
			OperationID:   homeDevicesAllowOp,
			DeviceID:      dev.ID,
			RequestDigest: reqDigest,
			PreviewDigest: reqDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
	}
	res, err := h.smartHome.BulkRoomChoice(ctx, roomID, body.Choice, dev.OwnerID)
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	for i := range roomAmbThings {
		at := &roomAmbThings[i]
		if body.Choice == "may_switch" && at.HazardFloor != "reversible_env" {
			res.SkippedForReview = append(res.SkippedForReview, HomeSkippedThing{
				ID:          at.ID,
				DisplayName: at.DisplayName,
				Reason:      "hazard_floor_" + at.HazardFloor,
			})
			continue
		}
		if body.Choice == "asks_me" && at.HazardFloor == "informational" {
			res.SkippedForReview = append(res.SkippedForReview, HomeSkippedThing{
				ID:          at.ID,
				DisplayName: at.DisplayName,
				Reason:      "read_only_entity",
			})
			continue
		}
		ch := body.Choice
		if _, upErr := h.ambientHome.UpdateHomeThing(ctx, dev.OwnerID, at.ID, &ch, nil, nil); upErr != nil {
			res.SkippedForReview = append(res.SkippedForReview, HomeSkippedThing{
				ID:          at.ID,
				DisplayName: at.DisplayName,
				Reason:      "skipped",
			})
			continue
		}
		res.Updated = append(res.Updated, at.ID)
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleHomeThingForgetMissing(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	err := h.smartHome.ForgetMissingThing(ctx, id)
	if err != nil && h.ambientHome != nil {
		if ambErr := h.ambientHome.ForgetMissingHomeThing(ctx, dev.OwnerID, id); ambErr == nil {
			err = nil
		}
	}
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusOK, homeThingForgetResponse{ID: id, Forgotten: true})
}

func (h *Handler) handleHomeThingDo(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	var body homeThingDoRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	if strings.TrimSpace(body.Function) == "" {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "function is required")
		return
	}
	ctx := r.Context()
	pol, err := h.smartHome.CheckUIActuatePolicy(ctx, id, body.Function, body.Value)
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	if pol.NeedsProof {
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "biometric unlock proof is required for this control")
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		reqDigest := sha256CanonicalJSON(struct {
			EntityID string `json:"entity_id"`
			Function string `json:"function"`
			Value    any    `json:"value,omitempty"`
		}{
			EntityID: id,
			Function: body.Function,
			Value:    body.Value,
		})
		prevSum := sha256.Sum256([]byte(id + "|" + pol.LiveState + "|" + pol.HazardClass))
		prevDigest := hex.EncodeToString(prevSum[:])
		if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
			OperationID:   homeUIActuateOp,
			DeviceID:      dev.ID,
			RequestDigest: reqDigest,
			PreviewDigest: prevDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofStale, "unlock proof is invalid, expired, or live device state changed")
			return
		}
	}
	idemKey := strings.TrimSpace(body.IdempotencyKey)
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	accepted, err := h.smartHome.DispatchUICommand(ctx, id, body.Function, body.Value, idemKey, dev.OwnerID)
	if err != nil {
		h.writeSmartHomeError(ctx, w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, accepted)
}

func (h *Handler) handleHomeThingCheck(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityChat) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	res, err := h.smartHome.CheckThingNow(r.Context(), id)
	if err != nil {
		h.writeSmartHomeError(r.Context(), w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleHomeThingClearOverride(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	if err := h.smartHome.ClearOverride(r.Context(), id); err != nil {
		h.writeSmartHomeError(r.Context(), w, err)
		return
	}
	writeJSON(w, http.StatusOK, homeThingOverrideClearResponse{ID: id, OverrideCleared: true})
}

func (h *Handler) routeHomeConnection(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	switch {
	case tail == "/find" && r.Method == http.MethodPost:
		cands, err := h.smartHome.FindLocal(ctx)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		if cands == nil {
			cands = []HomeDiscoveryCandidate{}
		}
		writeJSON(w, http.StatusOK, homeConnectionFindResponse{Candidates: cands})
	case tail == "/test" && r.Method == http.MethodPost:
		var body homeConnectionTestRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		res := h.smartHome.TestConnection(ctx, body.BaseURL, body.Token, body.TLSCAPEM)
		writeJSON(w, http.StatusOK, res)
	case tail == "" && r.Method == http.MethodPut:
		var body homeConnectionPutRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "unlock proof is required to connect Home Assistant")
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		reqDigest := sha256CanonicalJSON(struct {
			BaseURL  string `json:"base_url"`
			HasCAPEM bool   `json:"has_ca_pem"`
		}{
			BaseURL:  strings.TrimSpace(body.BaseURL),
			HasCAPEM: strings.TrimSpace(body.TLSCAPEM) != "",
		})
		if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
			OperationID:   homeConnectOp,
			DeviceID:      dev.ID,
			RequestDigest: reqDigest,
			PreviewDigest: reqDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
		res, err := h.smartHome.Connect(ctx, body.BaseURL, body.Token, body.TLSCAPEM, body.OwnerUnitOverride)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	case tail == "" && r.Method == http.MethodDelete:
		var body homeConnectionDeleteRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		if body.UnlockProof == nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "unlock proof is required to disconnect Home Assistant")
			return
		}
		if h.store == nil {
			writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
			return
		}
		reqDigest := sha256CanonicalJSON(struct {
			BaseURL  string `json:"base_url"`
			HasCAPEM bool   `json:"has_ca_pem"`
		}{})
		if err := h.store.VerifyAndConsumeOperationUnlock(ctx, &appdevice.OperationUnlockRequest{
			OperationID:   homeDisconnectOp,
			DeviceID:      dev.ID,
			RequestDigest: reqDigest,
			PreviewDigest: reqDigest,
			Proof:         body.UnlockProof,
		}); err != nil {
			writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
			return
		}
		res, err := h.smartHome.Disconnect(ctx)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "smart home connection endpoint not found")
	}
}

func (h *Handler) routeHomeRules(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	switch {
	case tail == "" && r.Method == http.MethodGet:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityChat) {
			return
		}
		rules, err := h.smartHome.ListRules(ctx)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		if rules == nil {
			rules = []json.RawMessage{}
		}
		writeJSON(w, http.StatusOK, homeRulesListResponse{Rules: rules})
	case tail == "" && r.Method == http.MethodPost:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		var raw json.RawMessage
		if !decodeJSONBody(w, r, &raw) {
			return
		}
		saved, err := h.smartHome.UpsertRule(ctx, dev.OwnerID, "", raw)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusCreated, saved)
	case tail == "/draft" && r.Method == http.MethodPost:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		var body homeRuleDraftRequest
		if !decodeJSONBody(w, r, &body) {
			return
		}
		draft, warnings, err := h.smartHome.DraftRule(ctx, body.Sentence)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		if warnings == nil {
			warnings = []string{}
		}
		writeJSON(w, http.StatusOK, homeRuleDraftResponse{Draft: draft, Warnings: warnings})
	case strings.HasPrefix(tail, "/") && strings.HasSuffix(tail, "/try") && r.Method == http.MethodPost:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(tail, "/"), "/try")
		outcomes, err := h.smartHome.TryRule(ctx, id, dev.OwnerID)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		if outcomes == nil {
			outcomes = []HomeRuleTryOutcomeView{}
		}
		writeJSON(w, http.StatusAccepted, homeRuleTryResponse{RuleID: id, Outcomes: outcomes})
	case strings.HasPrefix(tail, "/") && strings.HasSuffix(tail, "/resume") && r.Method == http.MethodPost:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(tail, "/"), "/resume")
		saved, err := h.smartHome.ResumeRule(ctx, id)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	case strings.HasPrefix(tail, "/") && !strings.Contains(strings.TrimPrefix(tail, "/"), "/") && r.Method == http.MethodPut:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		id := strings.TrimPrefix(tail, "/")
		var raw json.RawMessage
		if !decodeJSONBody(w, r, &raw) {
			return
		}
		saved, err := h.smartHome.UpsertRule(ctx, dev.OwnerID, id, raw)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusOK, saved)
	case strings.HasPrefix(tail, "/") && !strings.Contains(strings.TrimPrefix(tail, "/"), "/") && r.Method == http.MethodDelete:
		if !requireOwnerSmartHome(w, dev, appdevice.CapabilityConfigAdmin) {
			return
		}
		id := strings.TrimPrefix(tail, "/")
		if err := h.smartHome.DeleteRule(ctx, id); err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusOK, homeRuleDeleteResponse{ID: id, Deleted: true})
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "smart home rule endpoint not found")
	}
}

func (h *Handler) routeHomeAlerts(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	if !requireOwnerSmartHome(w, dev, appdevice.CapabilityApprovals) {
		return
	}
	if h.smartHome == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "smart home service is unavailable")
		return
	}
	ctx := r.Context()
	switch {
	case strings.HasSuffix(tail, "/ack") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(tail, "/ack")
		ackedAt, err := h.smartHome.AckAlert(ctx, id)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusOK, homeAlertAckResponse{ID: id, AcknowledgedAt: ackedAt})
	case strings.HasSuffix(tail, "/call-me") && r.Method == http.MethodPost:
		id := strings.TrimSuffix(tail, "/call-me")
		callID, err := h.smartHome.CallMeForAlert(ctx, dev.OwnerID, id)
		if err != nil {
			h.writeSmartHomeError(ctx, w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, homeAlertCallMeResponse{CallID: callID})
	default:
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "smart home alert endpoint not found")
	}
}

func (h *Handler) writeSmartHomeError(ctx context.Context, w http.ResponseWriter, err error) {
	code, _ := fault.CodeString(err)
	switch code {
	case "invalid_argument":
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, err.Error())
	case "smarthome_not_found", "ambient_not_found":
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, err.Error())
	case "camera_locked":
		writeAppError(w, http.StatusForbidden, ErrorCodeCameraLocked, err.Error())
	case "smarthome_hazard_downgrade_denied", "ambient_hazard_class_mismatch":
		writeAppError(w, http.StatusForbidden, ErrorCodeHazardFloorViolation, err.Error())
	case "review_confirmation_required":
		writeAppError(w, http.StatusForbidden, ErrorCodeReviewConfirmationRequired, err.Error())
	case "smarthome_read_only_entity", "smarthome_entity_not_allowed":
		writeAppError(w, http.StatusForbidden, ErrorCodeReadOnlyEntity, err.Error())
	case "private_endpoint_disabled":
		writeAppError(w, http.StatusForbidden, ErrorCodePrivateEndpointDisabled, err.Error())
	case "smarthome_bridge_offline":
		writeAppError(w, http.StatusConflict, ErrorCodeBridgeOffline, err.Error())
	case "comfort_limit_exceeded":
		lim := h.smartHome.ComfortLimits(ctx)
		writeJSON(w, http.StatusConflict, struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			MinC       float64 `json:"min_c"`
			MaxC       float64 `json:"max_c"`
			Unit       string  `json:"unit"`
			MinDisplay float64 `json:"min_display"`
			MaxDisplay float64 `json:"max_display"`
		}{
			Error: struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}{Code: string(ErrorCodeComfortLimitExceeded), Message: err.Error()},
			MinC:       lim.MinC,
			MaxC:       lim.MaxC,
			Unit:       lim.Unit,
			MinDisplay: lim.MinDisplay,
			MaxDisplay: lim.MaxDisplay,
		})
	case "telephony_unconfigured":
		writeAppError(w, http.StatusConflict, ErrorCodeTelephonyUnconfigured, err.Error())
	case "constitution_halted", "ambient_constitution_halted":
		writeAppError(w, http.StatusConflict, ErrorCodeConstitutionHalted, err.Error())
	case "invalid_endpoint":
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeInvalidEndpoint, err.Error())
	case "invalid_tls_ca":
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeInvalidTLSCA, err.Error())
	case "smarthome_auth_failed":
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeHAAuthFailed, err.Error())
	case "ha_unreachable":
		writeAppError(w, http.StatusUnprocessableEntity, ErrorCodeHAUnreachable, err.Error())
	case "rate_limited":
		writeAppError(w, http.StatusTooManyRequests, ErrorCodeRateLimited, err.Error())
	case "ai_offline":
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeAIOffline, err.Error())
	default:
		writeFaultError(w, err)
	}
}

type HomeChangedData struct {
	Kind       string          `json:"kind"`
	EntityID   string          `json:"entity_id,omitempty"`
	Tile       json.RawMessage `json:"tile,omitempty"`
	Command    json.RawMessage `json:"command,omitempty"`
	Connection json.RawMessage `json:"connection,omitempty"`
	Override   json.RawMessage `json:"override,omitempty"`
	RuleID     string          `json:"rule_id,omitempty"`
	NewCount   *int            `json:"new_count,omitempty"`
	Alert      json.RawMessage `json:"alert,omitempty"`
}

type HomeEventCoalescer struct {
	hub    *turn.SessionHub
	window time.Duration
	now    func() time.Time
	seq    atomic.Uint64

	mu      sync.Mutex
	closed  bool
	pending map[string]*pendingCoalescedEntity
}

type pendingCoalescedEntity struct {
	ownerID string
	data    HomeChangedData
	timer   *time.Timer
}

func NewHomeEventCoalescer(hub *turn.SessionHub, now func() time.Time) *HomeEventCoalescer {
	if now == nil {
		now = time.Now
	}
	return &HomeEventCoalescer{
		hub:     hub,
		window:  homeCoalesceWindow,
		now:     now,
		pending: make(map[string]*pendingCoalescedEntity),
	}
}

func (c *HomeEventCoalescer) Publish(ownerID string, data *HomeChangedData) {
	if c == nil || c.hub == nil || data == nil {
		return
	}
	if data.Kind != "entity_state" || data.EntityID == "" {
		c.emitNow(ownerID, data)
		return
	}
	key := ownerID + "\x00" + data.EntityID
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	if existing, ok := c.pending[key]; ok {
		existing.data = *data
		return
	}
	entry := &pendingCoalescedEntity{ownerID: ownerID, data: *data}
	entry.timer = time.AfterFunc(c.window, func() {
		c.flushKey(key)
	})
	c.pending[key] = entry
}

func (c *HomeEventCoalescer) flushKey(key string) {
	c.mu.Lock()
	entry, ok := c.pending[key]
	if ok {
		delete(c.pending, key)
	}
	c.mu.Unlock()
	if !ok {
		return
	}
	c.emitNow(entry.ownerID, &entry.data)
}

func (c *HomeEventCoalescer) emitNow(ownerID string, data *HomeChangedData) {
	payload, err := json.Marshal(struct {
		Seq    uint64           `json:"seq"`
		SentAt string           `json:"sent_at"`
		Data   *HomeChangedData `json:"data"`
	}{
		Seq:    c.seq.Add(1),
		SentAt: c.now().UTC().Format(time.RFC3339Nano),
		Data:   data,
	})
	if err != nil {
		return
	}
	c.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamHome,
		Type:    wsTypeHomeChanged,
		Payload: payload,
	})
}

func (c *HomeEventCoalescer) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.closed = true
	for k, e := range c.pending {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(c.pending, k)
	}
	c.mu.Unlock()
}
