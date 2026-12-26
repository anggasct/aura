package appchannel

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"

	"github.com/anggasct/aura/internal/platform/selfupdate"
)

const (
	CurrentAPILevel             = 3
	PairMatchAPILevel           = 2
	MinWebSignInV2MobileVersion = "0.2.0"

	HeaderServerVersion  = "X-Aura-Server-Version"
	HeaderServerAPILevel = "X-Aura-Api-Level"
	HeaderClientPlatform = "X-Aura-Client-Platform"
	HeaderClientVersion  = "X-Aura-Client-Version"

	ClientCompatStatusOK              = "ok"
	ClientCompatStatusUnknown         = "unknown"
	ClientCompatStatusUpgradeRequired = "client_upgrade_required"

	iosStoreURL       = "https://apps.apple.com/app/aura"
	desktopReleaseURL = "https://github.com/anggasct/aura/releases/latest"

	defaultUnsupportedUpdateGuidance = "Run `aura update` on the server host to update Aura."
)

func DefaultMinClientVersions() map[string]string {
	return map[string]string{
		"android": "0.1.0",
		"ios":     "0.1.0",
		"desktop": "0.1.0",
		"web":     "1.0.0",
	}
}

func DeclaredFeatures() []string {
	return []string{
		"astral.v1",
		"config_control.v1",
		"projects.v1",
		"selfupdate.v1",
		"team.v1",
		"web_signin.v2",
	}
}

func ClientDownloadURL(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "android":
		return OfficialInstallPageURL()
	case "ios":
		return iosStoreURL
	case "desktop":
		return desktopReleaseURL
	default:
		return ""
	}
}

type ClientCompatInfo struct {
	Status         string `json:"status"`
	Platform       string `json:"platform,omitempty"`
	CurrentVersion string `json:"current_version,omitempty"`
	MinVersion     string `json:"min_version,omitempty"`
	DownloadURL    string `json:"download_url"`
}

type SystemCapabilitiesResponse struct {
	ServerVersion    string            `json:"server_version"`
	ServerCommit     string            `json:"server_commit"`
	ServerBuilt      string            `json:"server_built"`
	ServerProfile    string            `json:"server_profile"`
	APILevel         int               `json:"api_level"`
	MinClientVersion map[string]string `json:"min_client_version"`
	UpdateMode       string            `json:"update_mode"`
	UpdateSupported  bool              `json:"update_supported"`
	UpdateGuidance   string            `json:"update_guidance"`
	Features         []string          `json:"features"`
	ClientCompat     ClientCompatInfo  `json:"client_compat"`
}

type clientUpgradeRequiredError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type clientUpgradeRequiredEnvelope struct {
	Error          clientUpgradeRequiredError `json:"error"`
	MinVersion     string                     `json:"min_version"`
	CurrentVersion string                     `json:"current_version"`
	Platform       string                     `json:"platform"`
	DownloadURL    string                     `json:"download_url"`
}

type compatSemver struct {
	major      int
	minor      int
	patch      int
	prerelease string
}

func parseCompatSemver(raw string) (compatSemver, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return compatSemver{}, false
	}
	body := strings.TrimPrefix(trimmed, "v")
	if plus := strings.IndexByte(body, '+'); plus >= 0 {
		body = body[:plus]
	}
	core, pre, hasPre := strings.Cut(body, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return compatSemver{}, false
	}
	for _, p := range parts {
		if !isCompatASCIIDigits(p) {
			return compatSemver{}, false
		}
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	patch, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil || major < 0 || minor < 0 || patch < 0 {
		return compatSemver{}, false
	}
	if hasPre {
		if pre == "" {
			return compatSemver{}, false
		}
		for _, id := range strings.Split(pre, ".") {
			if id == "" {
				return compatSemver{}, false
			}
		}
	}
	return compatSemver{
		major:      major,
		minor:      minor,
		patch:      patch,
		prerelease: pre,
	}, true
}

func isCompatASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func compareCompatNumeric(a, b string) int {
	aTrim := strings.TrimLeft(a, "0")
	bTrim := strings.TrimLeft(b, "0")
	if c := cmp.Compare(len(aTrim), len(bTrim)); c != 0 {
		return c
	}
	return cmp.Compare(aTrim, bTrim)
}

func compareCompatSemver(a, b compatSemver) int {
	if c := cmp.Compare(a.major, b.major); c != 0 {
		return c
	}
	if c := cmp.Compare(a.minor, b.minor); c != 0 {
		return c
	}
	if c := cmp.Compare(a.patch, b.patch); c != 0 {
		return c
	}
	switch {
	case a.prerelease == b.prerelease:
		return 0
	case a.prerelease == "":
		return 1
	case b.prerelease == "":
		return -1
	}
	partsA := strings.Split(a.prerelease, ".")
	partsB := strings.Split(b.prerelease, ".")
	for i := range min(len(partsA), len(partsB)) {
		pa, pb := partsA[i], partsB[i]
		if pa == pb {
			continue
		}
		aNum := isCompatASCIIDigits(pa)
		bNum := isCompatASCIIDigits(pb)
		switch {
		case aNum && bNum:
			if c := compareCompatNumeric(pa, pb); c != 0 {
				return c
			}
		case aNum && !bNum:
			return -1
		case !aNum && bNum:
			return 1
		default:
			return cmp.Compare(pa, pb)
		}
	}
	return cmp.Compare(len(partsA), len(partsB))
}

func EvaluateClientCompat(platform, clientVersion string, minVersions map[string]string) ClientCompatInfo {
	p := strings.ToLower(strings.TrimSpace(platform))
	v := strings.TrimSpace(clientVersion)
	if minVersions == nil {
		minVersions = DefaultMinClientVersions()
	}
	if p == "" || v == "" || strings.EqualFold(v, "dev") {
		return ClientCompatInfo{
			Status:         ClientCompatStatusUnknown,
			Platform:       p,
			CurrentVersion: v,
			MinVersion:     minVersions[p],
			DownloadURL:    "",
		}
	}
	minVer, knownPlatform := minVersions[p]
	if !knownPlatform || strings.TrimSpace(minVer) == "" {
		return ClientCompatInfo{
			Status:         ClientCompatStatusUnknown,
			Platform:       p,
			CurrentVersion: v,
			DownloadURL:    "",
		}
	}
	curSem, curOK := parseCompatSemver(v)
	minSem, minOK := parseCompatSemver(minVer)
	if !curOK || !minOK {
		return ClientCompatInfo{
			Status:         ClientCompatStatusUnknown,
			Platform:       p,
			CurrentVersion: v,
			MinVersion:     minVer,
			DownloadURL:    "",
		}
	}
	if compareCompatSemver(curSem, minSem) < 0 {
		return ClientCompatInfo{
			Status:         ClientCompatStatusUpgradeRequired,
			Platform:       p,
			CurrentVersion: v,
			MinVersion:     minVer,
			DownloadURL:    ClientDownloadURL(p),
		}
	}
	return ClientCompatInfo{
		Status:         ClientCompatStatusOK,
		Platform:       p,
		CurrentVersion: v,
		MinVersion:     minVer,
		DownloadURL:    "",
	}
}

func isClientCompatExemptRoute(method, path string) bool {
	switch {
	case path == "/v1/app/identity" && method == http.MethodGet:
		return true
	case path == "/v1/app/oauth/client-metadata.json" && method == http.MethodGet:
		return true
	case path == "/v1/app/system/capabilities" && method == http.MethodGet:
		return true
	case path == "/v1/app/setup/status" && method == http.MethodGet:
		return true
	case path == "/v1/app/web/login-options" && method == http.MethodGet:
		return true
	case path == "/v1/app/web/me" && method == http.MethodGet:
		return true
	case path == "/v1/app/web/logout" && method == http.MethodPost:
		return true
	default:
		return false
	}
}

func isLegacyWebSignInV1Client(r *http.Request) bool {
	if r == nil {
		return false
	}
	rawVer := strings.TrimSpace(r.Header.Get(HeaderClientVersion))
	if rawVer == "" {
		return false
	}
	curSem, curOK := parseCompatSemver(rawVer)
	minSem, minOK := parseCompatSemver(MinWebSignInV2MobileVersion)
	if !curOK || !minOK {
		return false
	}
	return compareCompatSemver(curSem, minSem) < 0
}

func (h *Handler) minClientVersions() map[string]string {
	out := DefaultMinClientVersions()
	if h != nil && len(h.minClientVers) > 0 {
		maps.Copy(out, h.minClientVers)
	}
	return out
}

func (h *Handler) serverBuildMeta(ctx context.Context) (version, commit, built, profile string) {
	version = "dev"
	commit = "none"
	built = "unknown"
	profile = "core"
	if h != nil && h.runtimeMeta != nil {
		meta := h.runtimeMeta.RuntimeMeta(ctx)
		version = cmp.Or(strings.TrimSpace(meta.ServerVersion), version)
		commit = cmp.Or(strings.TrimSpace(meta.ServerCommit), commit)
		built = cmp.Or(strings.TrimSpace(meta.ServerBuilt), built)
		profile = cmp.Or(strings.TrimSpace(meta.Profile), profile)
	}
	return version, commit, built, profile
}

func (h *Handler) setServerCompatHeaders(ctx context.Context, w http.ResponseWriter) {
	ver, _, _, _ := h.serverBuildMeta(ctx)
	w.Header().Set(HeaderServerVersion, ver)
	w.Header().Set(HeaderServerAPILevel, strconv.Itoa(CurrentAPILevel))
}

func (h *Handler) enforceClientCompat(w http.ResponseWriter, r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/v1/app/") {
		return true
	}
	h.setServerCompatHeaders(r.Context(), w)
	if isClientCompatExemptRoute(r.Method, r.URL.Path) {
		return true
	}
	compat := EvaluateClientCompat(
		r.Header.Get(HeaderClientPlatform),
		r.Header.Get(HeaderClientVersion),
		h.minClientVersions(),
	)
	if compat.Status != ClientCompatStatusUpgradeRequired {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusUpgradeRequired, clientUpgradeRequiredEnvelope{
		Error: clientUpgradeRequiredError{
			Code:    string(ErrorCodeClientUpgradeRequired),
			Message: fmt.Sprintf("Aura %s app v%s is below the server minimum v%s. Please update the app.", compat.Platform, strings.TrimPrefix(compat.CurrentVersion, "v"), strings.TrimPrefix(compat.MinVersion, "v")),
		},
		MinVersion:     compat.MinVersion,
		CurrentVersion: compat.CurrentVersion,
		Platform:       compat.Platform,
		DownloadURL:    compat.DownloadURL,
	})
	return false
}

func (h *Handler) handleSystemCapabilities(w http.ResponseWriter, r *http.Request) {
	ver, commit, built, profile := h.serverBuildMeta(r.Context())
	hosting := selfupdate.HostingStatus{
		Mode:            selfupdate.HostingModeUnsupported,
		UpdateSupported: false,
		Guidance:        defaultUnsupportedUpdateGuidance,
	}
	if h.systemUpdate != nil {
		hosting = h.systemUpdate.HostingStatus(r.Context())
	}
	minVers := h.minClientVersions()
	compat := EvaluateClientCompat(
		r.Header.Get(HeaderClientPlatform),
		r.Header.Get(HeaderClientVersion),
		minVers,
	)
	writeJSON(w, http.StatusOK, SystemCapabilitiesResponse{
		ServerVersion:    ver,
		ServerCommit:     commit,
		ServerBuilt:      built,
		ServerProfile:    profile,
		APILevel:         CurrentAPILevel,
		MinClientVersion: minVers,
		UpdateMode:       string(hosting.Mode),
		UpdateSupported:  hosting.UpdateSupported,
		UpdateGuidance:   hosting.Guidance,
		Features:         DeclaredFeatures(),
		ClientCompat:     compat,
	})
}
