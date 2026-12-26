package appchannel

import "context"

type ChatModelOption struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	Provider   string `json:"provider,omitempty"`
	EgressZone string `json:"egress_zone"`
	Reasoning  bool   `json:"reasoning"`
	Vision     bool   `json:"vision"`
	Tools      bool   `json:"tools"`
	Available  bool   `json:"available"`
	Reason     string `json:"reason,omitempty"`
}

type ChatOptionsCatalog interface {
	ModelsAvailable(ctx context.Context, agentID string, localOnly bool) []ChatModelOption
	PacesAvailable(ctx context.Context, agentID, selectedModel string) []string
	ValidateModel(ctx context.Context, agentID, modelID string, localOnly bool) (ChatModelOption, error)
	IsLocalOnly(ctx context.Context, agentID string) bool
}
