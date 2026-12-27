package devices

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "devices"

	operationStatus = "devices.status"
	operationList   = "devices.list"
	operationPair   = "devices.pair"
	operationRevoke = "devices.revoke"
	operationRename = "devices.rename"
	operationGrant  = "devices.grant"
)

func recordFieldsOutput(names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: operation.OutputRecord, Fields: fields}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Pair, inspect, rename, grant capabilities, and revoke first-party app devices",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationStatus,
				Summary:     "Show first-party app listener, server identity, device, and push status",
				Description: "Reports whether the first-party app API listener is enabled, the server Ed25519 identity fingerprint, paired and active device counts, active realtime WebSocket sessions, and push provider enablement without exposing any secrets.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output:      recordFieldsOutput("enabled", "listen_address", "public_base_url", "fingerprint", "paired_devices", "active_devices", "active_ws_connections", "gateway_allowed", "apns_enabled", "fcm_enabled", "unifiedpush_enabled"),
			},
			{
				ID:          operationList,
				Summary:     "List paired first-party app devices",
				Description: "Lists all paired owner app devices with platform, push status, granted capabilities, pairing time, last activity, and status.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "name"},
						{Name: "platform"},
						{Name: "via"},
						{Name: "push", Format: formatDevicePushColumn},
						{Name: "capabilities"},
						{Name: "paired_at"},
						{Name: "last_seen_at"},
						{Name: "status"},
					},
				},
			},
			{
				ID:          operationPair,
				Summary:     "Generate a short-lived setup code and pairing URI for a first-party app device",
				Description: "Creates a single-use split setup code and aura://pair URI pinned to this server's Ed25519 identity fingerprint. Redeeming the code still requires explicit owner approval.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskTrustGrant,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:     "wait",
						Kind:     operation.KindBoolean,
						Summary:  "wait for the device to redeem the setup code and approve it locally",
						Surfaces: []operation.Surface{operation.SurfaceCLI},
					},
					{
						Name:     "qr",
						Kind:     operation.KindBoolean,
						Summary:  "include an ASCII pairing card alongside the aura://pair URI",
						Surfaces: []operation.Surface{operation.SurfaceCLI},
					},
				},
				Output: recordFieldsOutput("code_id", "code", "link", "uri", "phone_ready", "fingerprint", "expires_at", "qr", "device_id", "state"),
			},
			{
				ID:          operationRevoke,
				Summary:     "Immediately revoke a paired app device",
				Description: "Revokes the device credential immediately, clears push registration, supersedes queued pushes, and terminates active WebSocket connections for that device.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 12,
						MaxLength: 12,
						Summary:   "device id",
					},
					{
						Name:     "force",
						Kind:     operation.KindBoolean,
						Summary:  "allow revoking the last sign-in method from the host terminal",
						Surfaces: []operation.Surface{operation.SurfaceCLI},
					},
				},
				Output: recordFieldsOutput("id", "name", "revoked_at"),
			},
			{
				ID:          operationRename,
				Summary:     "Rename a paired app device",
				Description: "Updates the human-readable display name of a paired app device.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 12,
						MaxLength: 12,
						Summary:   "device id",
					},
					{
						Name:      "name",
						Kind:      operation.KindString,
						Required:  true,
						Position:  2,
						MinLength: 1,
						MaxLength: 80,
						Summary:   "new device display name",
					},
				},
				Output: recordFieldsOutput("id", "name"),
			},
			{
				ID:            operationGrant,
				Summary:       "Request additional capabilities for a paired app device",
				Description:   "Opens a durable owner approval card to expand the capabilities of an active paired app device.",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskTrustGrant,
				Commit:        operation.CommitTransactional,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				FreshApproval: true,
				Params: []operation.Param{
					{
						Name:      "id",
						Kind:      operation.KindString,
						Required:  true,
						Position:  1,
						MinLength: 12,
						MaxLength: 12,
						Summary:   "device id",
					},
					{
						Name:      "capabilities",
						Kind:      operation.KindString,
						Required:  true,
						Position:  2,
						MinLength: 1,
						MaxLength: 128,
						Summary:   "comma-separated capabilities to grant (chat, approvals, notifications, voice, canvas, nodes)",
					},
				},
				Output: recordFieldsOutput("grant_request_id", "approval_token_id", "device_id", "capabilities", "state"),
			},
		},
	}
}

func formatDevicePushColumn(raw json.RawMessage) string {
	var st appdevice.DevicePushStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		return appdevice.PushStatusStateOff
	}
	switch st.State {
	case appdevice.PushStatusStateOn:
		if st.Provider != "" {
			return "on (" + st.Provider + ")"
		}
		return "on"
	case appdevice.PushStatusStateUnreachable:
		return appdevice.PushStatusStateUnreachable
	default:
		return appdevice.PushStatusStateOff
	}
}
