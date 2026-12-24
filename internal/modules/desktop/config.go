package desktop

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	DisplayBackendXvfb            = "xvfb"
	DisplayBackendWaylandHeadless = "wayland_headless"

	MinResolutionWidth            = 800
	MaxResolutionWidth            = 1920
	MinResolutionHeight           = 600
	MaxResolutionHeight           = 1200
	MinIdleTimeout                = 30 * time.Second
	MaxIdleTimeout                = 30 * time.Minute
	MinMaxDuration                = 1 * time.Minute
	MaxMaxDuration                = 2 * time.Hour
	MinQueueCapacity              = 1
	MaxQueueCapacity              = 8
	MinMemoryBytes                = configkit.ByteSize(512 << 20)
	MaxMemoryBytes                = configkit.ByteSize(8 << 30)
	MinProcesses                  = 64
	MaxProcesses                  = 2048
	MinRunDirBytes                = configkit.ByteSize(128 << 20)
	MaxRunDirBytes                = configkit.ByteSize(4 << 30)
	MinCPUQuotaPercent            = 50
	MaxCPUQuotaPercent            = 1600
	MaxAllowedPorts               = 16
	MinCommandTimeout             = 3 * time.Second
	MaxCommandTimeout             = 60 * time.Second
	MinLeaseTTL                   = 5 * time.Second
	MaxLeaseTTL                   = 60 * time.Second
	MinPhysicalOverride           = 4
	MaxPhysicalOverride           = 64
	MinA11yNodes                  = 50
	MaxA11yNodes                  = 1000
	MinA11yDepth                  = 4
	MaxA11yDepth                  = 24
	MinA11yBytes                  = configkit.ByteSize(8 << 10)
	MaxA11yBytes                  = configkit.ByteSize(64 << 10)
	MinScreenshotBytes            = configkit.ByteSize(256 << 10)
	MaxScreenshotBytes            = configkit.ByteSize(32 << 20)
	MinMaskPaddingPx              = 0
	MaxMaskPaddingPx              = 16
	MinPreviewFPS                 = 1
	MaxPreviewFPS                 = 5
	MinPreviewWidth               = 640
	MaxPreviewWidth               = 1920
	MinPreviewHeight              = 480
	MaxPreviewHeight              = 1200
	MinPreviewFrameBytes          = configkit.ByteSize(32 << 10)
	MaxPreviewFrameBytes          = configkit.ByteSize(512 << 10)
	MinStepsPerSession            = 5
	MaxStepsPerSession            = 300
	MinActionsPerMinute           = 1
	MaxNonCopilotActionsPerMinute = 60
	MaxActionsPerMinute           = 180
	MinDoomLoopWindow             = 3
	MaxDoomLoopWindow             = 15
	MinDoomLoopRepeat             = 2
	MaxDoomLoopRepeat             = 10
	MinAuditRetention             = 24 * time.Hour
	MaxAuditRetention             = 720 * time.Hour

	DesktopFileBytes    int64 = 64 << 20
	DesktopMaxOpenFiles int64 = 1024
)

type Config struct {
	Enabled       bool             `json:"enabled"`
	DefaultTarget TargetKind       `json:"default_target"`
	Virtual       VirtualConfig    `json:"virtual"`
	LiveNode      LiveNodeConfig   `json:"live_node"`
	Perception    PerceptionConfig `json:"perception"`
	Preview       PreviewConfig    `json:"preview"`
	Safety        SafetyConfig     `json:"safety"`
	Astral        AstralConfig     `json:"astral"`
	Grounding     GroundingConfig  `json:"grounding"`
}

type GroundingConfig struct {
	Preset              string             `json:"preset"`
	LocalEndpointURL    string             `json:"local_endpoint_url"`
	GrounderNodeID      string             `json:"grounder_node_id,omitempty"`
	LocalModel          string             `json:"local_model"`
	LocalAPIKeyRef      secret.Ref         `json:"local_api_key_ref"`
	AllowLANLocalHTTP   bool               `json:"allow_lan_local_http"`
	ConfidenceThreshold float64            `json:"confidence_threshold"`
	Timeout             configkit.Duration `json:"timeout"`
}

type AstralConfig struct {
	DefaultLiveMode        string             `json:"default_live_mode"`
	MaxBatchSteps          int                `json:"max_batch_steps"`
	AdaptiveFPSActive      int                `json:"adaptive_fps_active"`
	AdaptiveFPSMotionBurst int                `json:"adaptive_fps_motion_burst"`
	MotionBurstDuration    configkit.Duration `json:"motion_burst_duration"`
}

type VirtualConfig struct {
	DisplayBackend     string             `json:"display_backend"`
	Resolution         string             `json:"resolution"`
	SessionIdleTimeout configkit.Duration `json:"session_idle_timeout"`
	SessionMaxDuration configkit.Duration `json:"session_max_duration"`
	QueueCapacity      int                `json:"queue_capacity"`
	MaxMemoryBytes     configkit.ByteSize `json:"max_memory_bytes"`
	MaxProcesses       int                `json:"max_processes"`
	MaxRunDirBytes     configkit.ByteSize `json:"max_run_dir_bytes"`
	CPUQuotaPercent    int                `json:"cpu_quota_percent"`
	AllowedPorts       []int              `json:"allowed_ports"`
	AllowedHosts       []string           `json:"allowed_hosts"`
}

type LiveNodeConfig struct {
	Enabled            bool               `json:"enabled"`
	CommandTimeout     configkit.Duration `json:"command_timeout"`
	LeaseTTL           configkit.Duration `json:"lease_ttl"`
	PanicHotkey        string             `json:"panic_hotkey"`
	PhysicalOverridePx int                `json:"physical_override_px"`
}

type PerceptionConfig struct {
	MaxA11yNodes       int                `json:"max_a11y_nodes"`
	MaxA11yDepth       int                `json:"max_a11y_depth"`
	MaxA11yBytes       configkit.ByteSize `json:"max_a11y_bytes"`
	MaxScreenshotBytes configkit.ByteSize `json:"max_screenshot_bytes"`
	MaskPaddingPx      int                `json:"mask_padding_px"`
}

type PreviewConfig struct {
	Enabled       bool               `json:"enabled"`
	FPS           int                `json:"fps"`
	MaxWidth      int                `json:"max_width"`
	MaxHeight     int                `json:"max_height"`
	MaxFrameBytes configkit.ByteSize `json:"max_frame_bytes"`
}

type SafetyConfig struct {
	MaxStepsPerSession     int                `json:"max_steps_per_session"`
	MaxActionsPerMinute    int                `json:"max_actions_per_minute"`
	DoomLoopWindow         int                `json:"doom_loop_window"`
	DoomLoopRepeatLimit    int                `json:"doom_loop_repeat_limit"`
	AuditArtifactRetention configkit.Duration `json:"audit_artifact_retention"`
}

func Default() Config {
	return Config{
		Enabled:       false,
		DefaultTarget: TargetVirtual,
		Virtual: VirtualConfig{
			DisplayBackend:     DisplayBackendXvfb,
			Resolution:         "1280x800",
			SessionIdleTimeout: configkit.Duration(5 * time.Minute),
			SessionMaxDuration: configkit.Duration(30 * time.Minute),
			QueueCapacity:      2,
			MaxMemoryBytes:     configkit.ByteSize(1536 << 20),
			MaxProcesses:       256,
			MaxRunDirBytes:     configkit.ByteSize(512 << 20),
			CPUQuotaPercent:    200,
			AllowedPorts:       []int{80, 443},
			AllowedHosts:       []string{},
		},
		LiveNode: LiveNodeConfig{
			Enabled:            false,
			CommandTimeout:     configkit.Duration(15 * time.Second),
			LeaseTTL:           configkit.Duration(30 * time.Second),
			PanicHotkey:        "Ctrl+Alt+Esc",
			PhysicalOverridePx: 16,
		},
		Perception: PerceptionConfig{
			MaxA11yNodes:       250,
			MaxA11yDepth:       12,
			MaxA11yBytes:       configkit.ByteSize(48 << 10),
			MaxScreenshotBytes: configkit.ByteSize(16 << 20),
			MaskPaddingPx:      4,
		},
		Preview: PreviewConfig{
			Enabled:       true,
			FPS:           2,
			MaxWidth:      1280,
			MaxHeight:     720,
			MaxFrameBytes: configkit.ByteSize(256 << 10),
		},
		Safety: SafetyConfig{
			MaxStepsPerSession:     60,
			MaxActionsPerMinute:    20,
			DoomLoopWindow:         5,
			DoomLoopRepeatLimit:    3,
			AuditArtifactRetention: configkit.Duration(168 * time.Hour),
		},
		Astral: AstralConfig{
			DefaultLiveMode:        string(ModeGuide),
			MaxBatchSteps:          MaxBatchSteps,
			AdaptiveFPSActive:      DefaultAdaptiveFPSActive,
			AdaptiveFPSMotionBurst: DefaultAdaptiveFPSMotion,
			MotionBurstDuration:    configkit.Duration(DefaultMotionBurstDuration),
		},
		Grounding: GroundingConfig{
			Preset:              GroundingPresetCloudLive,
			AllowLANLocalHTTP:   false,
			ConfidenceThreshold: 0.70,
			Timeout:             configkit.Duration(4 * time.Second),
		},
	}
}

func ParseResolution(raw string) (width, height int, err error) {
	wStr, hStr, ok := strings.Cut(strings.TrimSpace(raw), "x")
	if !ok {
		return 0, 0, Errorf(ErrorCodeInvalidArgument, "resolution must be WxH")
	}
	w, err := strconv.Atoi(wStr)
	if err != nil {
		return 0, 0, Errorf(ErrorCodeInvalidArgument, "resolution width must be an integer")
	}
	h, err := strconv.Atoi(hStr)
	if err != nil {
		return 0, 0, Errorf(ErrorCodeInvalidArgument, "resolution height must be an integer")
	}
	if w < MinResolutionWidth || w > MaxResolutionWidth || h < MinResolutionHeight || h > MaxResolutionHeight {
		return 0, 0, Errorf(ErrorCodeInvalidArgument, "resolution must be between %dx%d and %dx%d", MinResolutionWidth, MinResolutionHeight, MaxResolutionWidth, MaxResolutionHeight)
	}
	return w, h, nil
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if c.DefaultTarget != TargetVirtual && c.DefaultTarget != TargetNode {
		problems = append(problems, configkit.Invalid("default_target", "must be one of: virtual, node"))
	}
	problems = append(problems, c.Virtual.validate()...)
	problems = append(problems, c.LiveNode.validate()...)
	problems = append(problems, c.Perception.validate()...)
	problems = append(problems, c.Preview.validate()...)
	problems = append(problems, c.Safety.validate()...)
	problems = append(problems, c.Astral.validate()...)
	problems = append(problems, c.Grounding.validate()...)
	return errors.Join(problems...)
}

func (g *GroundingConfig) validate() []error {
	var problems []error
	preset := strings.ToLower(strings.TrimSpace(g.Preset))
	switch preset {
	case GroundingPresetCloudLive, GroundingPresetHybridTurbo, GroundingPresetLocalOnly:
	default:
		problems = append(problems, configkit.Invalid("grounding.preset", "must be one of: cloud_live, hybrid_turbo, local_only"))
	}
	if math.IsNaN(g.ConfidenceThreshold) || math.IsInf(g.ConfidenceThreshold, 0) ||
		g.ConfidenceThreshold < MinGroundingConfidence || g.ConfidenceThreshold > MaxGroundingConfidence {
		problems = append(problems, configkit.Invalid("grounding.confidence_threshold", fmt.Sprintf("must be between %.2f and %.2f", MinGroundingConfidence, MaxGroundingConfidence)))
	}
	if d := time.Duration(g.Timeout); d < MinGroundingTimeout || d > MaxGroundingTimeout {
		problems = append(problems, configkit.Invalid("grounding.timeout", fmt.Sprintf("must be between %s and %s", MinGroundingTimeout, MaxGroundingTimeout)))
	}
	endpointTrim := strings.TrimSpace(g.LocalEndpointURL)
	nodeIDTrim := strings.TrimSpace(g.GrounderNodeID)
	if nodeIDTrim != "" && !isValidGrounderNodeID(nodeIDTrim) {
		problems = append(problems, configkit.Invalid("grounding.grounder_node_id", "must be 1..64 ASCII letters, digits, '.', '_', or '-' starting with alphanumeric"))
	}
	if endpointTrim != "" && nodeIDTrim != "" {
		problems = append(problems, configkit.Invalid("grounding.grounder_node_id", "cannot be set at the same time as grounding.local_endpoint_url"))
	}
	if preset == GroundingPresetHybridTurbo || preset == GroundingPresetLocalOnly {
		if endpointTrim == "" && nodeIDTrim == "" {
			problems = append(problems, configkit.Invalid("grounding.local_endpoint_url", "is required (or set grounding.grounder_node_id) for hybrid_turbo and local_only presets"))
		} else if endpointTrim != "" {
			if err := ValidateConfigLocalGrounderURL(endpointTrim, g.AllowLANLocalHTTP); err != nil {
				problems = append(problems, configkit.Invalid("grounding.local_endpoint_url", err.Error()))
			}
			if strings.TrimSpace(g.LocalModel) == "" {
				problems = append(problems, configkit.Invalid("grounding.local_model", "is required for hybrid_turbo and local_only presets when local_endpoint_url is set"))
			}
		}
	} else if endpointTrim != "" {
		if err := ValidateConfigLocalGrounderURL(endpointTrim, g.AllowLANLocalHTTP); err != nil {
			problems = append(problems, configkit.Invalid("grounding.local_endpoint_url", err.Error()))
		}
	}
	return problems
}

func isValidGrounderNodeID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (a *AstralConfig) validate() []error {
	var problems []error
	mode := strings.ToLower(strings.TrimSpace(a.DefaultLiveMode))
	if mode != string(ModeGuide) && mode != string(ModeCopilot) {
		problems = append(problems, configkit.Invalid("astral.default_live_mode", "must be one of: guide, copilot"))
	}
	if a.MaxBatchSteps < 1 || a.MaxBatchSteps > MaxBatchSteps {
		problems = append(problems, configkit.Invalid("astral.max_batch_steps", fmt.Sprintf("must be between 1 and %d", MaxBatchSteps)))
	}
	if a.AdaptiveFPSActive < 1 || a.AdaptiveFPSActive > MaxAdaptiveFPSActive {
		problems = append(problems, configkit.Invalid("astral.adaptive_fps_active", fmt.Sprintf("must be between 1 and %d", MaxAdaptiveFPSActive)))
	}
	if a.AdaptiveFPSMotionBurst < 1 || a.AdaptiveFPSMotionBurst > MaxAdaptiveFPSMotion {
		problems = append(problems, configkit.Invalid("astral.adaptive_fps_motion_burst", fmt.Sprintf("must be between 1 and %d", MaxAdaptiveFPSMotion)))
	}
	if a.AdaptiveFPSMotionBurst > 0 && a.AdaptiveFPSActive > 0 && a.AdaptiveFPSMotionBurst < a.AdaptiveFPSActive {
		problems = append(problems, configkit.Invalid("astral.adaptive_fps_motion_burst", "must be greater than or equal to adaptive_fps_active"))
	}
	if d := time.Duration(a.MotionBurstDuration); d < MinMotionBurstDuration || d > MaxMotionBurstDuration {
		problems = append(problems, configkit.Invalid("astral.motion_burst_duration", fmt.Sprintf("must be between %s and %s", MinMotionBurstDuration, MaxMotionBurstDuration)))
	}
	return problems
}

func (v *VirtualConfig) validate() []error {
	var problems []error
	if v.DisplayBackend != DisplayBackendXvfb && v.DisplayBackend != DisplayBackendWaylandHeadless {
		problems = append(problems, configkit.Invalid("virtual.display_backend", "must be one of: xvfb, wayland_headless"))
	}
	if _, _, err := ParseResolution(v.Resolution); err != nil {
		problems = append(problems, configkit.Invalid("virtual.resolution", err.Error()))
	}
	if d := time.Duration(v.SessionIdleTimeout); d < MinIdleTimeout || d > MaxIdleTimeout {
		problems = append(problems, configkit.Invalid("virtual.session_idle_timeout", fmt.Sprintf("must be between %s and %s", MinIdleTimeout, MaxIdleTimeout)))
	}
	if d := time.Duration(v.SessionMaxDuration); d < MinMaxDuration || d > MaxMaxDuration {
		problems = append(problems, configkit.Invalid("virtual.session_max_duration", fmt.Sprintf("must be between %s and %s", MinMaxDuration, MaxMaxDuration)))
	}
	if v.QueueCapacity < MinQueueCapacity || v.QueueCapacity > MaxQueueCapacity {
		problems = append(problems, configkit.Invalid("virtual.queue_capacity", fmt.Sprintf("must be between %d and %d", MinQueueCapacity, MaxQueueCapacity)))
	}
	if v.MaxMemoryBytes < MinMemoryBytes || v.MaxMemoryBytes > MaxMemoryBytes {
		problems = append(problems, configkit.Invalid("virtual.max_memory_bytes", fmt.Sprintf("must be between %d and %d bytes", MinMemoryBytes, MaxMemoryBytes)))
	}
	if v.MaxProcesses < MinProcesses || v.MaxProcesses > MaxProcesses {
		problems = append(problems, configkit.Invalid("virtual.max_processes", fmt.Sprintf("must be between %d and %d", MinProcesses, MaxProcesses)))
	}
	if v.MaxRunDirBytes < MinRunDirBytes || v.MaxRunDirBytes > MaxRunDirBytes {
		problems = append(problems, configkit.Invalid("virtual.max_run_dir_bytes", fmt.Sprintf("must be between %d and %d bytes", MinRunDirBytes, MaxRunDirBytes)))
	}
	if v.CPUQuotaPercent != 0 && (v.CPUQuotaPercent < MinCPUQuotaPercent || v.CPUQuotaPercent > MaxCPUQuotaPercent) {
		problems = append(problems, configkit.Invalid("virtual.cpu_quota_percent", fmt.Sprintf("must be 0 or between %d and %d", MinCPUQuotaPercent, MaxCPUQuotaPercent)))
	}
	if len(v.AllowedPorts) < 1 || len(v.AllowedPorts) > MaxAllowedPorts {
		problems = append(problems, configkit.Invalid("virtual.allowed_ports", fmt.Sprintf("must contain between 1 and %d ports", MaxAllowedPorts)))
	} else {
		seen := make(map[int]bool, len(v.AllowedPorts))
		for _, port := range v.AllowedPorts {
			if port < 1 || port > 65535 {
				problems = append(problems, configkit.Invalid("virtual.allowed_ports", "ports must be between 1 and 65535"))
				break
			}
			if seen[port] {
				problems = append(problems, configkit.Invalid("virtual.allowed_ports", "must not contain duplicate ports"))
				break
			}
			seen[port] = true
		}
	}
	for _, host := range v.AllowedHosts {
		trimmed := strings.TrimSpace(host)
		if trimmed == "" || trimmed == "*" || strings.ContainsAny(trimmed, " /:\\\t\n\r") {
			problems = append(problems, configkit.Invalid("virtual.allowed_hosts", "host entry is invalid"))
			break
		}
	}
	return problems
}

func (l *LiveNodeConfig) validate() []error {
	var problems []error
	if d := time.Duration(l.CommandTimeout); d < MinCommandTimeout || d > MaxCommandTimeout {
		problems = append(problems, configkit.Invalid("live_node.command_timeout", fmt.Sprintf("must be between %s and %s", MinCommandTimeout, MaxCommandTimeout)))
	}
	if d := time.Duration(l.LeaseTTL); d < MinLeaseTTL || d > MaxLeaseTTL {
		problems = append(problems, configkit.Invalid("live_node.lease_ttl", fmt.Sprintf("must be between %s and %s", MinLeaseTTL, MaxLeaseTTL)))
	}
	if strings.TrimSpace(l.PanicHotkey) == "" {
		problems = append(problems, configkit.Invalid("live_node.panic_hotkey", "must not be empty"))
	}
	if l.PhysicalOverridePx < MinPhysicalOverride || l.PhysicalOverridePx > MaxPhysicalOverride {
		problems = append(problems, configkit.Invalid("live_node.physical_override_px", fmt.Sprintf("must be between %d and %d", MinPhysicalOverride, MaxPhysicalOverride)))
	}
	return problems
}

func (p *PerceptionConfig) validate() []error {
	var problems []error
	if p.MaxA11yNodes < MinA11yNodes || p.MaxA11yNodes > MaxA11yNodes {
		problems = append(problems, configkit.Invalid("perception.max_a11y_nodes", fmt.Sprintf("must be between %d and %d", MinA11yNodes, MaxA11yNodes)))
	}
	if p.MaxA11yDepth < MinA11yDepth || p.MaxA11yDepth > MaxA11yDepth {
		problems = append(problems, configkit.Invalid("perception.max_a11y_depth", fmt.Sprintf("must be between %d and %d", MinA11yDepth, MaxA11yDepth)))
	}
	if p.MaxA11yBytes < MinA11yBytes || p.MaxA11yBytes > MaxA11yBytes {
		problems = append(problems, configkit.Invalid("perception.max_a11y_bytes", fmt.Sprintf("must be between %d and %d bytes", MinA11yBytes, MaxA11yBytes)))
	}
	if p.MaxScreenshotBytes < MinScreenshotBytes || p.MaxScreenshotBytes > MaxScreenshotBytes {
		problems = append(problems, configkit.Invalid("perception.max_screenshot_bytes", fmt.Sprintf("must be between %d and %d bytes", MinScreenshotBytes, MaxScreenshotBytes)))
	}
	if p.MaskPaddingPx < MinMaskPaddingPx || p.MaskPaddingPx > MaxMaskPaddingPx {
		problems = append(problems, configkit.Invalid("perception.mask_padding_px", fmt.Sprintf("must be between %d and %d", MinMaskPaddingPx, MaxMaskPaddingPx)))
	}
	return problems
}

func (p *PreviewConfig) validate() []error {
	var problems []error
	if p.FPS < MinPreviewFPS || p.FPS > MaxPreviewFPS {
		problems = append(problems, configkit.Invalid("preview.fps", fmt.Sprintf("must be between %d and %d", MinPreviewFPS, MaxPreviewFPS)))
	}
	if p.MaxWidth < MinPreviewWidth || p.MaxWidth > MaxPreviewWidth {
		problems = append(problems, configkit.Invalid("preview.max_width", fmt.Sprintf("must be between %d and %d", MinPreviewWidth, MaxPreviewWidth)))
	}
	if p.MaxHeight < MinPreviewHeight || p.MaxHeight > MaxPreviewHeight {
		problems = append(problems, configkit.Invalid("preview.max_height", fmt.Sprintf("must be between %d and %d", MinPreviewHeight, MaxPreviewHeight)))
	}
	if p.MaxFrameBytes < MinPreviewFrameBytes || p.MaxFrameBytes > MaxPreviewFrameBytes {
		problems = append(problems, configkit.Invalid("preview.max_frame_bytes", fmt.Sprintf("must be between %d and %d bytes", MinPreviewFrameBytes, MaxPreviewFrameBytes)))
	}
	return problems
}

func (s *SafetyConfig) validate() []error {
	var problems []error
	if s.MaxStepsPerSession < MinStepsPerSession || s.MaxStepsPerSession > MaxStepsPerSession {
		problems = append(problems, configkit.Invalid("safety.max_steps_per_session", fmt.Sprintf("must be between %d and %d", MinStepsPerSession, MaxStepsPerSession)))
	}
	if s.MaxActionsPerMinute < MinActionsPerMinute || s.MaxActionsPerMinute > MaxActionsPerMinute {
		problems = append(problems, configkit.Invalid("safety.max_actions_per_minute", fmt.Sprintf("must be between %d and %d", MinActionsPerMinute, MaxActionsPerMinute)))
	}
	if s.DoomLoopWindow < MinDoomLoopWindow || s.DoomLoopWindow > MaxDoomLoopWindow {
		problems = append(problems, configkit.Invalid("safety.doom_loop_window", fmt.Sprintf("must be between %d and %d", MinDoomLoopWindow, MaxDoomLoopWindow)))
	}
	if s.DoomLoopRepeatLimit < MinDoomLoopRepeat || s.DoomLoopRepeatLimit > MaxDoomLoopRepeat {
		problems = append(problems, configkit.Invalid("safety.doom_loop_repeat_limit", fmt.Sprintf("must be between %d and %d", MinDoomLoopRepeat, MaxDoomLoopRepeat)))
	}
	if s.DoomLoopRepeatLimit > s.DoomLoopWindow {
		problems = append(problems, configkit.Invalid("safety.doom_loop_repeat_limit", "must not exceed doom_loop_window"))
	}
	if d := time.Duration(s.AuditArtifactRetention); d < MinAuditRetention || d > MaxAuditRetention {
		problems = append(problems, configkit.Invalid("safety.audit_artifact_retention", fmt.Sprintf("must be between %s and %s", MinAuditRetention, MaxAuditRetention)))
	}
	return problems
}

func NormalizeAllowedApps(apps []string) ([]string, error) {
	if len(apps) == 0 {
		return nil, Errorf(ErrorCodeInvalidArgument, "allowed_apps must not be empty")
	}
	seen := make(map[string]bool, len(apps))
	out := make([]string, 0, len(apps))
	for _, raw := range apps {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, Errorf(ErrorCodeInvalidArgument, "allowed_apps must not contain empty entries")
		}
		if strings.Contains(trimmed, "*") || strings.Contains(trimmed, "?") {
			return nil, Errorf(ErrorCodeInvalidArgument, "wildcard app identifiers are not allowed")
		}
		if strings.ContainsRune(trimmed, 0) {
			return nil, Errorf(ErrorCodeInvalidArgument, "allowed_apps must not contain null bytes")
		}
		if !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return out, nil
}
