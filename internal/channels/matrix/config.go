package matrix

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	DefaultMaxMediaBytes     int64 = 20971520
	DefaultSyncTimeout             = 30 * time.Second
	DefaultSyncMaxBackoff          = time.Minute
	DefaultSyncTimelineLimit       = 50

	minSyncTimeout        = time.Second
	maxSyncTimeout        = 60 * time.Second
	minSyncBackoff        = time.Second
	maxSyncBackoff        = 10 * time.Minute
	minTimelineLimit      = 1
	maxTimelineLimit      = 100
	maxRoomIDBytes        = 255
	maxDeviceIDBytes      = 128
	RemediationReviewE2EE = "review-matrix-gateway"
)

type Config struct {
	Enabled                bool               `json:"enabled"`
	Instance               string             `json:"instance"`
	Homeserver             string             `json:"homeserver"`
	UserID                 string             `json:"user_id"`
	DeviceID               string             `json:"device_id"`
	AccessTokenRef         secret.Ref         `json:"access_token_ref,omitzero"`
	RefreshTokenRef        secret.Ref         `json:"refresh_token_ref,omitzero"`
	RecoveryKeyRef         secret.Ref         `json:"recovery_key_ref,omitzero"`
	AllowedUserIDs         []string           `json:"allowed_user_ids"`
	AllowedRoomIDs         []string           `json:"allowed_room_ids"`
	RequireVerifiedDevices bool               `json:"require_verified_devices"`
	MaxMediaBytes          int64              `json:"max_media_bytes"`
	SyncTimeout            configkit.Duration `json:"sync_timeout"`
	SyncMaxBackoff         configkit.Duration `json:"sync_max_backoff"`
	SyncTimelineLimit      int                `json:"sync_timeline_limit"`
	AllowedMediaOrigins    []string           `json:"allowed_media_origins,omitempty"`
}

func Default() Config {
	return Config{
		Instance:               "owner",
		AllowedUserIDs:         []string{},
		AllowedRoomIDs:         []string{},
		RequireVerifiedDevices: true,
		MaxMediaBytes:          DefaultMaxMediaBytes,
		SyncTimeout:            configkit.Duration(DefaultSyncTimeout),
		SyncMaxBackoff:         configkit.Duration(DefaultSyncMaxBackoff),
		SyncTimelineLimit:      DefaultSyncTimelineLimit,
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.Instance != "" || c.Enabled {
		if err := configkit.ValidateAccountName("instance", c.Instance); err != nil {
			problems = append(problems, err)
		}
	}
	if c.Homeserver != "" || c.Enabled {
		if err := validateHomeserverURL("homeserver", c.Homeserver); err != nil {
			problems = append(problems, err)
		}
	}
	if c.UserID != "" || c.Enabled {
		if !principal.IsMatrixUserID(c.UserID) {
			problems = append(problems, configkit.Invalid("user_id", "must be a valid matrix user id"))
		}
	}
	if c.DeviceID != "" || c.Enabled {
		if !isValidDeviceID(c.DeviceID) {
			problems = append(problems, configkit.Invalid("device_id", "must be a valid matrix device id"))
		}
	}
	if c.Enabled && c.AccessTokenRef.IsZero() {
		problems = append(problems, configkit.Invalid("access_token_ref", "must not be empty when matrix is enabled"))
	}
	problems = append(problems, validateUserIDList("allowed_user_ids", c.AllowedUserIDs)...)
	problems = append(problems, validateRoomIDList("allowed_room_ids", c.AllowedRoomIDs)...)
	if c.Enabled && len(c.AllowedUserIDs) == 0 {
		problems = append(problems, configkit.Invalid("allowed_user_ids", "must include at least one allowed owner matrix user id"))
	}
	if c.Enabled && len(c.AllowedRoomIDs) == 0 {
		problems = append(problems, configkit.Invalid("allowed_room_ids", "must include at least one allowed encrypted matrix room id"))
	}
	if c.Enabled && !c.RequireVerifiedDevices {
		problems = append(problems, configkit.Invalid("require_verified_devices", "must be true; unverified devices are not permitted"))
	}
	if c.MaxMediaBytes < 1 || c.MaxMediaBytes > DefaultMaxMediaBytes {
		problems = append(problems, configkit.Invalid("max_media_bytes", fmt.Sprintf("must be between 1 and %d", DefaultMaxMediaBytes)))
	}
	timeout := time.Duration(c.SyncTimeout)
	if timeout < minSyncTimeout || timeout > maxSyncTimeout {
		problems = append(problems, configkit.Invalid("sync_timeout", fmt.Sprintf("must be between %s and %s", minSyncTimeout, maxSyncTimeout)))
	}
	backoff := time.Duration(c.SyncMaxBackoff)
	if backoff < minSyncBackoff || backoff > maxSyncBackoff {
		problems = append(problems, configkit.Invalid("sync_max_backoff", fmt.Sprintf("must be between %s and %s", minSyncBackoff, maxSyncBackoff)))
	}
	if c.SyncTimelineLimit < minTimelineLimit || c.SyncTimelineLimit > maxTimelineLimit {
		problems = append(problems, configkit.Invalid("sync_timeline_limit", fmt.Sprintf("must be between %d and %d", minTimelineLimit, maxTimelineLimit)))
	}
	for i, origin := range c.AllowedMediaOrigins {
		if err := validateHomeserverURL(fmt.Sprintf("allowed_media_origins[%d]", i), origin); err != nil {
			problems = append(problems, err)
		}
	}
	return errors.Join(problems...)
}

func validateHomeserverURL(field, raw string) error {
	if strings.TrimSpace(raw) == "" {
		return configkit.Invalid(field, "must not be empty")
	}
	if strings.ContainsAny(raw, "?#") {
		return configkit.Invalid(field, "must not carry a query or fragment")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return configkit.Invalid(field, "is not a valid URL")
	}
	if u.Scheme != "https" {
		return configkit.Invalid(field, "must use explicit https")
	}
	if u.User != nil {
		return configkit.Invalid(field, "must not contain credentials")
	}
	if u.Host == "" || u.Hostname() == "" {
		return configkit.Invalid(field, "must specify a host")
	}
	if u.Path != "" && u.Path != "/" {
		return configkit.Invalid(field, "must not carry a base path")
	}
	return nil
}

func isValidDeviceID(id string) bool {
	if id == "" || len(id) > maxDeviceIDBytes || !utf8.ValidString(id) {
		return false
	}
	for i := range len(id) {
		c := id[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func IsMatrixRoomID(id string) bool {
	if len(id) < 4 || len(id) > maxRoomIDBytes || id[0] != '!' || !utf8.ValidString(id) {
		return false
	}
	if strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	opaque, server, found := strings.Cut(id[1:], ":")
	if !found || opaque == "" || server == "" {
		return false
	}
	if strings.ContainsAny(opaque, "/?#@") || strings.ContainsAny(server, "/?#@") {
		return false
	}
	return true
}

func validateUserIDList(field string, ids []string) []error {
	var problems []error
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		switch {
		case id == "":
			problems = append(problems, configkit.Invalid(field, "must not contain empty ids"))
		case !principal.IsMatrixUserID(id):
			problems = append(problems, configkit.Invalid(field, "contains an invalid matrix user id"))
		case seen[id]:
			problems = append(problems, configkit.Invalid(field, "contains duplicate matrix user ids"))
		default:
			seen[id] = true
		}
	}
	return problems
}

func validateRoomIDList(field string, ids []string) []error {
	var problems []error
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		switch {
		case id == "":
			problems = append(problems, configkit.Invalid(field, "must not contain empty ids"))
		case !IsMatrixRoomID(id):
			problems = append(problems, configkit.Invalid(field, "contains an invalid matrix room id"))
		case seen[id]:
			problems = append(problems, configkit.Invalid(field, "contains duplicate matrix room ids"))
		default:
			seen[id] = true
		}
	}
	return problems
}
