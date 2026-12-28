package canvas

import "errors"

const (
	DefaultMaxTreeDepth       = 6
	DefaultMaxNodes           = 128
	DefaultMaxBlueprintBytes  = 65536
	DefaultMCPAppMaxHTMLBytes = 262144

	DefaultMaxViewsPerOwner   = 200
	DefaultMaxVersionsPerView = 10
	DefaultMaxViewBytes       = 1048576
	DefaultMaxViewTableRows   = 2000
	DefaultMaxViewTreeDepth   = 8
	DefaultMaxViewNodes       = 256
)

type Config struct {
	A2UIEnabled        bool `json:"a2ui_enabled"`
	MaxTreeDepth       int  `json:"max_tree_depth"`
	MaxNodes           int  `json:"max_nodes"`
	MaxBlueprintBytes  int  `json:"max_blueprint_bytes"`
	MCPAppsEnabled     bool `json:"mcp_apps_enabled"`
	MCPAppMaxHTMLBytes int  `json:"mcp_app_max_html_bytes"`
	MaxViewsPerOwner   int  `json:"max_views_per_owner"`
	MaxVersionsPerView int  `json:"max_versions_per_view"`
	MaxViewBytes       int  `json:"max_view_bytes"`
	MaxTableRows       int  `json:"max_table_rows"`
	MaxViewTreeDepth   int  `json:"max_view_tree_depth"`
	MaxViewNodes       int  `json:"max_view_nodes"`
}

func DefaultConfig() Config {
	return Config{
		A2UIEnabled:        true,
		MaxTreeDepth:       DefaultMaxTreeDepth,
		MaxNodes:           DefaultMaxNodes,
		MaxBlueprintBytes:  DefaultMaxBlueprintBytes,
		MCPAppsEnabled:     false,
		MCPAppMaxHTMLBytes: DefaultMCPAppMaxHTMLBytes,
		MaxViewsPerOwner:   DefaultMaxViewsPerOwner,
		MaxVersionsPerView: DefaultMaxVersionsPerView,
		MaxViewBytes:       DefaultMaxViewBytes,
		MaxTableRows:       DefaultMaxViewTableRows,
		MaxViewTreeDepth:   DefaultMaxViewTreeDepth,
		MaxViewNodes:       DefaultMaxViewNodes,
	}
}

func (c *Config) WithDefaults() Config {
	def := DefaultConfig()
	if c == nil {
		return def
	}
	out := *c
	if out.MaxTreeDepth == 0 {
		out.MaxTreeDepth = def.MaxTreeDepth
	}
	if out.MaxNodes == 0 {
		out.MaxNodes = def.MaxNodes
	}
	if out.MaxBlueprintBytes == 0 {
		out.MaxBlueprintBytes = def.MaxBlueprintBytes
	}
	if out.MCPAppMaxHTMLBytes == 0 {
		out.MCPAppMaxHTMLBytes = def.MCPAppMaxHTMLBytes
	}
	if out.MaxViewsPerOwner == 0 {
		out.MaxViewsPerOwner = def.MaxViewsPerOwner
	}
	if out.MaxVersionsPerView == 0 {
		out.MaxVersionsPerView = def.MaxVersionsPerView
	}
	if out.MaxViewBytes == 0 {
		out.MaxViewBytes = def.MaxViewBytes
	}
	if out.MaxTableRows == 0 {
		out.MaxTableRows = def.MaxTableRows
	}
	if out.MaxViewTreeDepth == 0 {
		out.MaxViewTreeDepth = def.MaxViewTreeDepth
	}
	if out.MaxViewNodes == 0 {
		out.MaxViewNodes = def.MaxViewNodes
	}
	return out
}

func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	if c.MaxTreeDepth < 1 || c.MaxTreeDepth > 16 {
		return errors.New("canvas.max_tree_depth must be between 1 and 16")
	}
	if c.MaxNodes < 1 || c.MaxNodes > 512 {
		return errors.New("canvas.max_nodes must be between 1 and 512")
	}
	if c.MaxBlueprintBytes < 1024 || c.MaxBlueprintBytes > 1048576 {
		return errors.New("canvas.max_blueprint_bytes must be between 1024 and 1048576")
	}
	if c.MCPAppMaxHTMLBytes < 1024 || c.MCPAppMaxHTMLBytes > 2097152 {
		return errors.New("canvas.mcp_app_max_html_bytes must be between 1024 and 2097152")
	}
	if c.MaxViewsPerOwner < 1 || c.MaxViewsPerOwner > 2000 {
		return errors.New("canvas.max_views_per_owner must be between 1 and 2000")
	}
	if c.MaxVersionsPerView < 1 || c.MaxVersionsPerView > 100 {
		return errors.New("canvas.max_versions_per_view must be between 1 and 100")
	}
	if c.MaxViewBytes < 1024 || c.MaxViewBytes > 10485760 {
		return errors.New("canvas.max_view_bytes must be between 1024 and 10485760")
	}
	if c.MaxTableRows < 1 || c.MaxTableRows > 20000 {
		return errors.New("canvas.max_table_rows must be between 1 and 20000")
	}
	if c.MaxViewTreeDepth < 1 || c.MaxViewTreeDepth > 16 {
		return errors.New("canvas.max_view_tree_depth must be between 1 and 16")
	}
	if c.MaxViewNodes < 1 || c.MaxViewNodes > 1024 {
		return errors.New("canvas.max_view_nodes must be between 1 and 1024")
	}
	return nil
}
