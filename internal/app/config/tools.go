package config

import (
	"path/filepath"
	"strings"

	"github.com/anggasct/aura/internal/modules/fetch"
	"github.com/anggasct/aura/internal/modules/gittools"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/shellexec"
	"github.com/anggasct/aura/internal/platform/configkit"
	"github.com/anggasct/aura/internal/platform/toolbroker"
	"github.com/anggasct/aura/internal/platform/turn/harness"
	"github.com/anggasct/aura/internal/platform/workspace"
)

const (
	DefaultWorkspaceTaintScanEntries = 50000
	MinWorkspaceTaintScanEntries     = 1000
	MaxWorkspaceTaintScanEntries     = 1000000

	DefaultDeferredDiscovery  = harness.DefaultDeferredDiscoveryEnabled
	DefaultDeferredThreshold  = harness.DefaultDeferredThreshold
	MinDeferredThreshold      = harness.MinDeferredThreshold
	MaxDeferredThreshold      = harness.MaxDeferredThreshold
	DefaultMaxHydratedPerTurn = harness.DefaultMaxHydratedPerTurn
	MinMaxHydratedPerTurn     = harness.MinMaxHydratedPerTurn
	MaxMaxHydratedPerTurn     = harness.MaxMaxHydratedPerTurn
	DefaultAutoHydrateLimit   = harness.DefaultAutoHydrateLimit
	MaxAutoHydrateLimit       = harness.MaxAutoHydrateLimit
)

type Tools struct {
	Workspace                 string                         `json:"workspace"`
	MaxInlineResultBytes      int64                          `json:"max_inline_result_bytes"`
	WorkspaceTaintScanEntries int                            `json:"workspace_taint_scan_entries"`
	DeferredDiscovery         bool                           `json:"deferred_discovery"`
	DeferredThreshold         int                            `json:"deferred_threshold"`
	MaxHydratedPerTurn        int                            `json:"max_hydrated_per_turn"`
	AutoHydrateLimit          int                            `json:"auto_hydrate_limit"`
	Exec                      shellexec.Config               `json:"exec"`
	Fetch                     fetch.Config                   `json:"fetch"`
	WebSearch                 search.Config                  `json:"web_search"`
	Git                       *gittools.Config               `json:"git,omitempty"`
	ReadCache                 *toolbroker.ReadCacheConfig    `json:"read_cache,omitempty"`
	SpillPreview              *toolbroker.SpillPreviewConfig `json:"spill_preview,omitempty"`
	Checkpoints               workspace.CheckpointConfig     `json:"checkpoints"`
}

func DefaultTools() *Tools {
	return &Tools{
		Workspace:                 "/srv/aura/workspace",
		MaxInlineResultBytes:      65536,
		WorkspaceTaintScanEntries: DefaultWorkspaceTaintScanEntries,
		DeferredDiscovery:         DefaultDeferredDiscovery,
		DeferredThreshold:         DefaultDeferredThreshold,
		MaxHydratedPerTurn:        DefaultMaxHydratedPerTurn,
		AutoHydrateLimit:          DefaultAutoHydrateLimit,
		Exec:                      shellexec.Default(),
		Fetch:                     fetch.Default(),
		WebSearch:                 search.Default(),
		Checkpoints:               workspace.DefaultCheckpointConfig(),
	}
}

func (t *Tools) Validate() error {
	if t == nil {
		return nil
	}
	if strings.TrimSpace(t.Workspace) == "" {
		return configkit.Invalid("workspace", "must not be empty")
	}
	if !filepath.IsAbs(t.Workspace) {
		return configkit.Invalid("workspace", "must be an absolute path")
	}
	if t.MaxInlineResultBytes <= 0 {
		return configkit.Invalid("max_inline_result_bytes", "must be positive")
	}
	if t.WorkspaceTaintScanEntries < MinWorkspaceTaintScanEntries || t.WorkspaceTaintScanEntries > MaxWorkspaceTaintScanEntries {
		return configkit.Invalid("workspace_taint_scan_entries", "must be between 1000 and 1000000")
	}
	if t.DeferredThreshold < MinDeferredThreshold || t.DeferredThreshold > MaxDeferredThreshold {
		return configkit.Invalid("deferred_threshold", "must be between 1 and 1000")
	}
	if t.MaxHydratedPerTurn < MinMaxHydratedPerTurn || t.MaxHydratedPerTurn > MaxMaxHydratedPerTurn {
		return configkit.Invalid("max_hydrated_per_turn", "must be between 1 and 256")
	}
	if t.AutoHydrateLimit < 0 || t.AutoHydrateLimit > MaxAutoHydrateLimit {
		return configkit.Invalid("auto_hydrate_limit", "must be between 0 and 20")
	}
	if t.AutoHydrateLimit > t.MaxHydratedPerTurn {
		return configkit.Invalid("auto_hydrate_limit", "must not exceed max_hydrated_per_turn")
	}
	if err := configkit.Under("exec", t.Exec.Validate()); err != nil {
		return err
	}
	if err := configkit.Under("fetch", t.Fetch.Validate()); err != nil {
		return err
	}
	if err := configkit.Under("web_search", t.WebSearch.Validate()); err != nil {
		return err
	}
	if t.Git != nil {
		if err := configkit.Under("git", t.Git.Validate()); err != nil {
			return err
		}
	}
	if t.ReadCache != nil {
		if err := configkit.Under("read_cache", t.ReadCache.Validate()); err != nil {
			return err
		}
	}
	if t.SpillPreview != nil {
		if err := configkit.Under("spill_preview", t.SpillPreview.Validate()); err != nil {
			return err
		}
		if t.SpillPreview.HeadBytes > 0 && t.SpillPreview.TailBytes > 0 &&
			int64(t.SpillPreview.HeadBytes+t.SpillPreview.TailBytes) >= t.MaxInlineResultBytes {
			return configkit.Invalid("spill_preview", "head_bytes + tail_bytes must be less than max_inline_result_bytes")
		}
	}
	return configkit.Under("checkpoints", t.Checkpoints.Validate())
}
