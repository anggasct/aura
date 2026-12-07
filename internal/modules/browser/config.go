package browser

import (
	"errors"
	"fmt"
	"mime"
	"slices"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/sandbox"
)

const (
	MinPageTimeout        = 5 * time.Second
	MaxPageTimeout        = 5 * time.Minute
	MinActionTimeout      = time.Second
	MaxActionTimeout      = 2 * time.Minute
	MinSessionIdleTimeout = 15 * time.Second
	MaxSessionIdleTimeout = 30 * time.Minute
	MinQueueCapacity      = 1
	MaxQueueCapacity      = 32
	MinDOMBytes           = configkit.ByteSize(4 << 10)
	MaxDOMBytes           = configkit.ByteSize(1 << 20)
	MinScreenshotBytes    = configkit.ByteSize(64 << 10)
	MaxScreenshotBytes    = configkit.ByteSize(32 << 20)
	MinDownloadBytes      = configkit.ByteSize(64 << 10)
	MaxDownloadBytes      = configkit.ByteSize(64 << 20)
	MinMemoryBytes        = configkit.ByteSize(256 << 20)
	MaxMemoryBytes        = configkit.ByteSize(8 << 30)
	MinProcesses          = 32
	MaxProcesses          = 2048
	MinRunDirBytes        = configkit.ByteSize(64 << 20)
	MaxRunDirBytes        = configkit.ByteSize(4 << 30)
	MinCPUQuotaPercent    = 25
	MaxCPUQuotaPercent    = 1600
	MinPinAge             = 24 * time.Hour
	MaxPinAge             = 8760 * time.Hour
	MaxAllowedPorts       = 16
	MaxAllowedMIMEs       = 32

	BrowserFileBytes    int64 = 64 << 20
	BrowserMaxOpenFiles int64 = 1024
)

type Config struct {
	PageTimeout              configkit.Duration `json:"page_timeout"`
	ActionTimeout            configkit.Duration `json:"action_timeout"`
	SessionIdleTimeout       configkit.Duration `json:"session_idle_timeout"`
	QueueCapacity            int                `json:"queue_capacity"`
	MaxDOMBytes              configkit.ByteSize `json:"max_dom_bytes"`
	MaxScreenshotBytes       configkit.ByteSize `json:"max_screenshot_bytes"`
	MaxDownloadBytes         configkit.ByteSize `json:"max_download_bytes"`
	MaxMemoryBytes           configkit.ByteSize `json:"max_memory_bytes"`
	MaxProcesses             int                `json:"max_processes"`
	MaxRunDirBytes           configkit.ByteSize `json:"max_run_dir_bytes"`
	CPUQuotaPercent          int                `json:"cpu_quota_percent"`
	MaxPinAge                configkit.Duration `json:"max_pin_age"`
	AllowedPorts             []int              `json:"allowed_ports"`
	AllowedDownloadMIMETypes []string           `json:"allowed_download_mime_types"`
}

func Default() Config {
	return Config{
		PageTimeout:        configkit.Duration(30 * time.Second),
		ActionTimeout:      configkit.Duration(10 * time.Second),
		SessionIdleTimeout: configkit.Duration(5 * time.Minute),
		QueueCapacity:      4,
		MaxDOMBytes:        configkit.ByteSize(48 << 10),
		MaxScreenshotBytes: configkit.ByteSize(16 << 20),
		MaxDownloadBytes:   configkit.ByteSize(16 << 20),
		MaxMemoryBytes:     configkit.ByteSize(768 << 20),
		MaxProcesses:       256,
		MaxRunDirBytes:     configkit.ByteSize(256 << 20),
		CPUQuotaPercent:    200,
		MaxPinAge:          configkit.Duration(45 * 24 * time.Hour),
		AllowedPorts:       []int{80, 443},
		AllowedDownloadMIMETypes: []string{
			"application/pdf",
			"image/png",
			"image/jpeg",
		},
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return configkit.Invalid("", "must not be nil")
	}
	var problems []error
	if d := time.Duration(c.PageTimeout); d < MinPageTimeout || d > MaxPageTimeout {
		problems = append(problems, configkit.Invalid("page_timeout", fmt.Sprintf("must be between %s and %s", MinPageTimeout, MaxPageTimeout)))
	}
	if d := time.Duration(c.ActionTimeout); d < MinActionTimeout || d > MaxActionTimeout {
		problems = append(problems, configkit.Invalid("action_timeout", fmt.Sprintf("must be between %s and %s", MinActionTimeout, MaxActionTimeout)))
	}
	if d := time.Duration(c.SessionIdleTimeout); d < MinSessionIdleTimeout || d > MaxSessionIdleTimeout {
		problems = append(problems, configkit.Invalid("session_idle_timeout", fmt.Sprintf("must be between %s and %s", MinSessionIdleTimeout, MaxSessionIdleTimeout)))
	}
	if c.QueueCapacity < MinQueueCapacity || c.QueueCapacity > MaxQueueCapacity {
		problems = append(problems, configkit.Invalid("queue_capacity", fmt.Sprintf("must be between %d and %d", MinQueueCapacity, MaxQueueCapacity)))
	}
	for _, bound := range []struct {
		name  string
		value configkit.ByteSize
		min   configkit.ByteSize
		max   configkit.ByteSize
	}{
		{"max_dom_bytes", c.MaxDOMBytes, MinDOMBytes, MaxDOMBytes},
		{"max_screenshot_bytes", c.MaxScreenshotBytes, MinScreenshotBytes, MaxScreenshotBytes},
		{"max_download_bytes", c.MaxDownloadBytes, MinDownloadBytes, MaxDownloadBytes},
		{"max_memory_bytes", c.MaxMemoryBytes, MinMemoryBytes, MaxMemoryBytes},
		{"max_run_dir_bytes", c.MaxRunDirBytes, MinRunDirBytes, MaxRunDirBytes},
	} {
		if bound.value < bound.min || bound.value > bound.max {
			problems = append(problems, configkit.Invalid(bound.name, fmt.Sprintf("must be between %d and %d bytes", bound.min, bound.max)))
		}
	}
	if c.MaxProcesses < MinProcesses || c.MaxProcesses > MaxProcesses {
		problems = append(problems, configkit.Invalid("max_processes", fmt.Sprintf("must be between %d and %d", MinProcesses, MaxProcesses)))
	}
	if c.CPUQuotaPercent != 0 && (c.CPUQuotaPercent < MinCPUQuotaPercent || c.CPUQuotaPercent > MaxCPUQuotaPercent) {
		problems = append(problems, configkit.Invalid("cpu_quota_percent", fmt.Sprintf("must be 0 or between %d and %d", MinCPUQuotaPercent, MaxCPUQuotaPercent)))
	}
	if d := time.Duration(c.MaxPinAge); d < MinPinAge || d > MaxPinAge {
		problems = append(problems, configkit.Invalid("max_pin_age", fmt.Sprintf("must be between %s and %s", MinPinAge, MaxPinAge)))
	}
	if len(c.AllowedPorts) == 0 || len(c.AllowedPorts) > MaxAllowedPorts {
		problems = append(problems, configkit.Invalid("allowed_ports", fmt.Sprintf("must have between 1 and %d ports", MaxAllowedPorts)))
	} else {
		seen := make(map[int]struct{}, len(c.AllowedPorts))
		for i, p := range c.AllowedPorts {
			if p < 1 || p > 65535 {
				problems = append(problems, configkit.Invalid(fmt.Sprintf("allowed_ports[%d]", i), "must be between 1 and 65535"))
				continue
			}
			if _, dup := seen[p]; dup {
				problems = append(problems, configkit.Invalid(fmt.Sprintf("allowed_ports[%d]", i), "must not contain duplicates"))
			}
			seen[p] = struct{}{}
		}
	}
	if len(c.AllowedDownloadMIMETypes) > MaxAllowedMIMEs {
		problems = append(problems, configkit.Invalid("allowed_download_mime_types", fmt.Sprintf("must have at most %d entries", MaxAllowedMIMEs)))
	}
	for i, raw := range c.AllowedDownloadMIMETypes {
		mt, params, err := mime.ParseMediaType(strings.TrimSpace(raw))
		if err != nil || len(params) > 0 || !strings.Contains(mt, "/") {
			problems = append(problems, configkit.Invalid(fmt.Sprintf("allowed_download_mime_types[%d]", i), "must be a bare MIME type/subtype"))
		}
	}
	return errors.Join(problems...)
}

func (c *Config) SandboxLimits(timeout time.Duration) sandbox.Limits {
	if c == nil {
		d := Default()
		return d.SandboxLimits(timeout)
	}
	if timeout < 0 {
		timeout = 0
	}
	return sandbox.Limits{
		MemoryBytes:     int64(c.MaxMemoryBytes),
		MaxProcesses:    int64(c.MaxProcesses),
		FileBytes:       BrowserFileBytes,
		MaxOpenFiles:    BrowserMaxOpenFiles,
		RunDirBytes:     int64(c.MaxRunDirBytes),
		CPUQuotaPercent: c.CPUQuotaPercent,
		Timeout:         timeout,
	}
}

func (c *Config) ToolTimeout() time.Duration {
	if c == nil {
		d := Default()
		return d.ToolTimeout()
	}
	return max(time.Duration(c.PageTimeout), time.Duration(c.ActionTimeout)) + 15*time.Second
}

func (c *Config) AllowsDownloadMIME(mediaType string) bool {
	if c == nil {
		return false
	}
	mt, _, err := mime.ParseMediaType(strings.TrimSpace(mediaType))
	if err != nil {
		return false
	}
	mt = strings.ToLower(mt)
	return slices.ContainsFunc(c.AllowedDownloadMIMETypes, func(allowed string) bool {
		return strings.EqualFold(strings.TrimSpace(allowed), mt)
	})
}
