package shellexec

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

type BackgroundConfig struct {
	Enabled                 bool               `json:"enabled"`
	DefaultDuration         configkit.Duration `json:"default_duration"`
	MaxDuration             configkit.Duration `json:"max_duration"`
	MaxConcurrentPerSession int                `json:"max_concurrent_per_session"`
	MaxConcurrentGlobal     int                `json:"max_concurrent_global"`
	MaxOutputBytes          int64              `json:"max_output_bytes"`
	MemoryBytes             int64              `json:"memory_bytes"`
	MaxProcesses            int64              `json:"max_processes"`
	MaxOpenFiles            int64              `json:"max_open_files"`
	FileBytes               int64              `json:"file_bytes"`
	Retention               configkit.Duration `json:"retention"`
}

func DefaultBackgroundConfig() BackgroundConfig {
	return BackgroundConfig{
		Enabled:                 true,
		DefaultDuration:         configkit.Duration(10 * time.Minute),
		MaxDuration:             configkit.Duration(time.Hour),
		MaxConcurrentPerSession: 2,
		MaxConcurrentGlobal:     6,
		MaxOutputBytes:          65536,
		MemoryBytes:             1073741824,
		MaxProcesses:            128,
		MaxOpenFiles:            1024,
		FileBytes:               268435456,
		Retention:               configkit.Duration(168 * time.Hour),
	}
}

func (c *BackgroundConfig) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var problems []error
	maxDur := time.Duration(c.MaxDuration)
	if maxDur < time.Second || maxDur > 24*time.Hour {
		problems = append(problems, configkit.Invalid("max_duration", "must be between 1s and 24h"))
	}
	defDur := time.Duration(c.DefaultDuration)
	if defDur < time.Second || (maxDur >= time.Second && defDur > maxDur) {
		problems = append(problems, configkit.Invalid("default_duration", "must be between 1s and max_duration"))
	}
	if c.MaxConcurrentGlobal < 1 || c.MaxConcurrentGlobal > 64 {
		problems = append(problems, configkit.Invalid("max_concurrent_global", "must be between 1 and 64"))
	}
	if c.MaxConcurrentPerSession < 1 || c.MaxConcurrentPerSession > 16 {
		problems = append(problems, configkit.Invalid("max_concurrent_per_session", "must be between 1 and 16"))
	}
	if c.MaxConcurrentGlobal >= 1 && c.MaxConcurrentPerSession > c.MaxConcurrentGlobal {
		problems = append(problems, configkit.Invalid("max_concurrent_per_session", "must not exceed max_concurrent_global"))
	}
	if c.MaxOutputBytes < 4096 || c.MaxOutputBytes > 1048576 {
		problems = append(problems, configkit.Invalid("max_output_bytes", "must be between 4096 and 1048576"))
	}
	const (
		minMemoryBytes = int64(64 << 20)
		maxMemoryBytes = int64(16 << 30)
		minFileBytes   = int64(1 << 20)
		maxFileBytes   = int64(4 << 30)
	)
	if c.MemoryBytes < minMemoryBytes || c.MemoryBytes > maxMemoryBytes {
		problems = append(problems, configkit.Invalid("memory_bytes", "must be between 64MiB and 16GiB"))
	}
	if c.MaxProcesses < 8 || c.MaxProcesses > 4096 {
		problems = append(problems, configkit.Invalid("max_processes", "must be between 8 and 4096"))
	}
	if c.MaxOpenFiles < 64 || c.MaxOpenFiles > 65536 {
		problems = append(problems, configkit.Invalid("max_open_files", "must be between 64 and 65536"))
	}
	if c.FileBytes < minFileBytes || c.FileBytes > maxFileBytes {
		problems = append(problems, configkit.Invalid("file_bytes", "must be between 1MiB and 4GiB"))
	}
	ret := time.Duration(c.Retention)
	if ret < time.Hour || ret > 2160*time.Hour {
		problems = append(problems, configkit.Invalid("retention", "must be between 1h and 2160h"))
	}
	return errors.Join(problems...)
}

type Config struct {
	Timeout        configkit.Duration `json:"timeout"`
	MaxStdoutBytes int64              `json:"max_stdout_bytes"`
	MaxStderrBytes int64              `json:"max_stderr_bytes"`
	Background     BackgroundConfig   `json:"background"`
}

func Default() Config {
	return Config{
		Timeout:        configkit.Duration(30 * time.Second),
		MaxStdoutBytes: 65536,
		MaxStderrBytes: 65536,
		Background:     DefaultBackgroundConfig(),
	}
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	var problems []error
	if c.Timeout <= 0 {
		problems = append(problems, configkit.Invalid("timeout", "must be positive"))
	}
	if c.MaxStdoutBytes <= 0 || c.MaxStderrBytes <= 0 {
		problems = append(problems, configkit.Invalid("", "output limits must be positive"))
	}
	if err := c.Background.Validate(); err != nil {
		problems = append(problems, configkit.Under("background", err))
	}
	return errors.Join(problems...)
}
