package canvas

import "errors"

const (
	DefaultMaxTreeDepth       = 6
	DefaultMaxNodes           = 128
	DefaultMaxBlueprintBytes  = 65536
	DefaultMCPAppMaxHTMLBytes = 262144
)

type Config struct {
	A2UIEnabled        bool `json:"a2ui_enabled"`
	MaxTreeDepth       int  `json:"max_tree_depth"`
	MaxNodes           int  `json:"max_nodes"`
	MaxBlueprintBytes  int  `json:"max_blueprint_bytes"`
	MCPAppsEnabled     bool `json:"mcp_apps_enabled"`
	MCPAppMaxHTMLBytes int  `json:"mcp_app_max_html_bytes"`
}

func DefaultConfig() Config {
	return Config{
		A2UIEnabled:        true,
		MaxTreeDepth:       DefaultMaxTreeDepth,
		MaxNodes:           DefaultMaxNodes,
		MaxBlueprintBytes:  DefaultMaxBlueprintBytes,
		MCPAppsEnabled:     false,
		MCPAppMaxHTMLBytes: DefaultMCPAppMaxHTMLBytes,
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
	return nil
}
