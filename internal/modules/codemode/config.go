package codemode

import (
	"errors"
	"time"

	"github.com/anggasct/aura/internal/platform/configkit"
)

const (
	defaultTimeout          = 30 * time.Second
	defaultMaxTimeout       = 2 * time.Minute
	minTimeout              = time.Second
	hardMaxTimeout          = 5 * time.Minute
	minScriptBytes          = 4096
	defaultMaxScriptBytes   = 64 << 10
	hardMaxScriptBytes      = 256 << 10
	defaultMaxToolCalls     = 20
	hardMaxToolCalls        = 100
	defaultMaxBatchSize     = 8
	hardMaxBatchSize        = 16
	defaultMaxParallelCalls = 4
	hardMaxParallelCalls    = 8
	minInnerBytes           = 4096
	defaultMaxInnerBytes    = 64 << 10
	hardMaxInnerBytes       = 256 << 10
	minOutputBytes          = 4096
	defaultMaxOutputBytes   = 64 << 10
	hardMaxOutputBytes      = 256 << 10
	defaultMaxConcurrent    = 4
	hardMaxConcurrent       = 16
	minMemoryBytes          = 64 << 20
	defaultMemoryBytes      = 256 << 20
	hardMaxMemoryBytes      = 2 << 30
	minProcesses            = 4
	defaultMaxProcesses     = 16
	hardMaxProcesses        = 64
)

type Config struct {
	Enabled              bool               `json:"enabled"`
	DefaultTimeout       configkit.Duration `json:"default_timeout"`
	MaxTimeout           configkit.Duration `json:"max_timeout"`
	MaxScriptBytes       int64              `json:"max_script_bytes"`
	MaxToolCalls         int                `json:"max_tool_calls"`
	MaxBatchSize         int                `json:"max_batch_size"`
	MaxParallelCalls     int                `json:"max_parallel_calls"`
	MaxInnerRequestBytes int64              `json:"max_inner_request_bytes"`
	MaxInnerResultBytes  int64              `json:"max_inner_result_bytes"`
	MaxOutputBytes       int64              `json:"max_output_bytes"`
	MaxConcurrentRuns    int                `json:"max_concurrent_runs"`
	MemoryBytes          int64              `json:"memory_bytes"`
	MaxProcesses         int64              `json:"max_processes"`
}

func Default() *Config {
	return &Config{
		Enabled:              true,
		DefaultTimeout:       configkit.Duration(defaultTimeout),
		MaxTimeout:           configkit.Duration(defaultMaxTimeout),
		MaxScriptBytes:       defaultMaxScriptBytes,
		MaxToolCalls:         defaultMaxToolCalls,
		MaxBatchSize:         defaultMaxBatchSize,
		MaxParallelCalls:     defaultMaxParallelCalls,
		MaxInnerRequestBytes: defaultMaxInnerBytes,
		MaxInnerResultBytes:  defaultMaxInnerBytes,
		MaxOutputBytes:       defaultMaxOutputBytes,
		MaxConcurrentRuns:    defaultMaxConcurrent,
		MemoryBytes:          defaultMemoryBytes,
		MaxProcesses:         defaultMaxProcesses,
	}
}

func (c *Config) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	var problems []error
	maxT := time.Duration(c.MaxTimeout)
	defT := time.Duration(c.DefaultTimeout)
	if maxT < minTimeout || maxT > hardMaxTimeout {
		problems = append(problems, configkit.Invalid("code_mode.max_timeout", "must be between 1s and 5m"))
	}
	if defT < minTimeout || (maxT >= minTimeout && defT > maxT) {
		problems = append(problems, configkit.Invalid("code_mode.default_timeout", "must be between 1s and max_timeout"))
	}
	if c.MaxScriptBytes < minScriptBytes || c.MaxScriptBytes > hardMaxScriptBytes {
		problems = append(problems, configkit.Invalid("code_mode.max_script_bytes", "must be between 4096 and 262144"))
	}
	if c.MaxToolCalls < 1 || c.MaxToolCalls > hardMaxToolCalls {
		problems = append(problems, configkit.Invalid("code_mode.max_tool_calls", "must be between 1 and 100"))
	}
	if c.MaxBatchSize < 1 || c.MaxBatchSize > hardMaxBatchSize || (c.MaxToolCalls >= 1 && c.MaxBatchSize > c.MaxToolCalls) {
		problems = append(problems, configkit.Invalid("code_mode.max_batch_size", "must be between 1 and min(16, max_tool_calls)"))
	}
	if c.MaxParallelCalls < 1 || c.MaxParallelCalls > hardMaxParallelCalls || (c.MaxBatchSize >= 1 && c.MaxParallelCalls > c.MaxBatchSize) {
		problems = append(problems, configkit.Invalid("code_mode.max_parallel_calls", "must be between 1 and min(8, max_batch_size)"))
	}
	if c.MaxInnerRequestBytes < minInnerBytes || c.MaxInnerRequestBytes > hardMaxInnerBytes {
		problems = append(problems, configkit.Invalid("code_mode.max_inner_request_bytes", "must be between 4096 and 262144"))
	}
	if c.MaxInnerResultBytes < minInnerBytes || c.MaxInnerResultBytes > hardMaxInnerBytes {
		problems = append(problems, configkit.Invalid("code_mode.max_inner_result_bytes", "must be between 4096 and 262144"))
	}
	if c.MaxOutputBytes < minOutputBytes || c.MaxOutputBytes > hardMaxOutputBytes {
		problems = append(problems, configkit.Invalid("code_mode.max_output_bytes", "must be between 4096 and 262144"))
	}
	if c.MaxConcurrentRuns < 1 || c.MaxConcurrentRuns > hardMaxConcurrent {
		problems = append(problems, configkit.Invalid("code_mode.max_concurrent_runs", "must be between 1 and 16"))
	}
	if c.MemoryBytes < minMemoryBytes || c.MemoryBytes > hardMaxMemoryBytes {
		problems = append(problems, configkit.Invalid("code_mode.memory_bytes", "must be between 64MiB and 2GiB"))
	}
	if c.MaxProcesses < minProcesses || c.MaxProcesses > hardMaxProcesses {
		problems = append(problems, configkit.Invalid("code_mode.max_processes", "must be between 4 and 64"))
	}
	return errors.Join(problems...)
}
