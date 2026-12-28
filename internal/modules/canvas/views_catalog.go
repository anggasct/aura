package canvas

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	ViewsGroupName = "views"

	operationViewsKeep          = "views.keep"
	operationViewsProposeKeep   = "views.propose-keep"
	operationViewsList          = "views.list"
	operationViewsGet           = "views.get"
	operationViewsUpdate        = "views.update"
	operationViewsDelete        = "views.delete"
	operationViewsRenew         = "views.renew"
	operationViewsConfirm       = "views.confirm"
	operationViewsCommitRefresh = "views.commit-refresh"
)

func viewsGetResultTaint(raw json.RawMessage) bool {
	var out struct {
		Tainted bool `json:"tainted"`
		View    *struct {
			Tainted bool `json:"tainted"`
		} `json:"view"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return true
	}
	if out.Tainted {
		return true
	}
	return out.View != nil && out.View.Tainted
}

func ViewsCatalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    ViewsGroupName,
			Summary: "Keep, inspect, renew, and manage saved views",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:          operationViewsKeep,
				Summary:     "Keep a panel, table, or blueprint as a saved view",
				Description: "Creates an owner-owned saved view with versioned a2ui.v1 content.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "saved view title", Required: true, Position: 1, MinLength: 1, MaxLength: MaxTitleRunes},
					{Name: "panel_id", Kind: operation.KindString, Summary: "source panel id", MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "blueprint", Kind: operation.KindJSON, Summary: "a2ui.v1 blueprint JSON object", Schema: a2uiBlueprintParamSchema()},
					{Name: "markdown", Kind: operation.KindString, Summary: "markdown table or list content", MaxLength: 65536},
					{Name: "project_id", Kind: operation.KindString, Summary: "optional project id", MaxLength: 128},
					{Name: "session_id", Kind: operation.KindString, Summary: "optional origin session id", MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "state"},
						{Name: "current_version"},
						{Name: "tainted"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:            operationViewsProposeKeep,
				Summary:       "Offer to keep a panel as a saved view",
				Description:   "Shows an inline Keep it / Not now offer for a panel without creating a saved view.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskRead,
				Commit:        operation.CommitNone,
				Surfaces:      []operation.Surface{operation.SurfaceAgent},
				SurfaceReason: "only agent turns propose keeping an active chat panel as a saved view",
				Params: []operation.Param{
					{Name: "panel_id", Kind: operation.KindString, Summary: "panel id to offer keeping", Required: true, Position: 1, MinLength: 1, MaxLength: MaxPanelIDBytes},
					{Name: "title", Kind: operation.KindString, Summary: "suggested saved view title", MaxLength: MaxTitleRunes},
					{Name: "reason", Kind: operation.KindString, Summary: "short explanation", MaxLength: 240},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "panel_id"},
						{Name: "title"},
						{Name: "proposed"},
					},
				},
			},
			{
				ID:          operationViewsList,
				Summary:     "List owner saved views",
				Description: "Returns summary cards for saved views owned by the owner.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "project_id", Kind: operation.KindString, Summary: "optional project filter", MaxLength: 128},
					{Name: "q", Kind: operation.KindString, Summary: "optional search query", MaxLength: 128},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum items to return", Minimum: int64Ptr(1), Maximum: int64Ptr(200)},
				},
				Output: operation.Output{
					Kind: operation.OutputTable,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "state"},
						{Name: "current_version"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:          operationViewsGet,
				Summary:     "Get details of a saved view",
				Description: "Loads a saved view and propagates taint when the view came from untrusted content.",
				Exposure:    operation.ExposureAgent,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				ResultTaint: viewsGetResultTaint,
				Params: []operation.Param{
					{Name: "view_id", Kind: operation.KindString, Summary: "saved view id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "state"},
						{Name: "current_version"},
						{Name: "tainted"},
						{Name: "taint_source"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:          operationViewsUpdate,
				Summary:     "Update saved view metadata or budget cap",
				Description: "Renames a saved view, moves it to a project, or adjusts its monthly budget cap.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "view_id", Kind: operation.KindString, Summary: "saved view id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "title", Kind: operation.KindString, Summary: "new title", MinLength: 1, MaxLength: MaxTitleRunes},
					{Name: "project_id", Kind: operation.KindString, Summary: "project id", MaxLength: 128},
					{Name: "max_monthly_cost_micros", Kind: operation.KindInteger, Summary: "monthly budget cap in micros", Minimum: int64Ptr(1)},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "title"},
						{Name: "project_id"},
						{Name: "max_monthly_cost_micros"},
						{Name: "state"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:           operationViewsDelete,
				Summary:      "Delete a saved view and its linked schedule",
				Description:  "Permanently removes a saved view, its versions, drafts, and linked renewal schedule.",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskDestructive,
				Commit:       operation.CommitTransactional,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "view_id", Kind: operation.KindString, Summary: "saved view id to delete", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "deleted"},
						{Name: "id"},
					},
				},
			},
			{
				ID:          operationViewsRenew,
				Summary:     "Manually renew a saved view",
				Description: "Triggers a read-only refresh for a saved view under the overlap lock.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskRead,
				Commit:      operation.CommitNone,
				Params: []operation.Param{
					{Name: "view_id", Kind: operation.KindString, Summary: "saved view id to renew", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "view_id"},
						{Name: "occurrence_id"},
						{Name: "state"},
					},
				},
			},
			{
				ID:          operationViewsConfirm,
				Summary:     "Confirm a saved view created from outside text",
				Description: "Clears needs_check on a saved view so renewal can run while preserving taint provenance.",
				Exposure:    operation.ExposureOwner,
				Risk:        operation.RiskChange,
				Commit:      operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "view_id", Kind: operation.KindString, Summary: "saved view id to confirm", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "id"},
						{Name: "state"},
						{Name: "tainted"},
						{Name: "updated_at"},
					},
				},
			},
			{
				ID:            operationViewsCommitRefresh,
				Summary:       "Commit refreshed data for an updating saved view",
				Description:   "Validates a refreshed blueprint during an active view renewal run, committing data-only updates or holding structural changes as a proposal.",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitTransactional,
				Surfaces:      []operation.Surface{operation.SurfaceAgent},
				SurfaceReason: "only active saved view renewal agent turns commit refreshed blueprints",
				Params: []operation.Param{
					{Name: "view_id", Kind: operation.KindString, Summary: "saved view id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "blueprint", Kind: operation.KindJSON, Summary: "refreshed a2ui.v1 blueprint JSON", Schema: a2uiBlueprintParamSchema()},
					{Name: "summary", Kind: operation.KindString, Summary: "short summary of what changed", MaxLength: 240},
					{Name: "unchanged", Kind: operation.KindBoolean, Summary: "true when underlying data did not change"},
				},
				Output: operation.Output{
					Kind: operation.OutputRecord,
					Fields: []operation.OutputField{
						{Name: "view_id"},
						{Name: "committed"},
						{Name: "unchanged"},
						{Name: "current_version"},
						{Name: "has_pending_proposal"},
						{Name: "state"},
					},
				},
			},
		},
	}
}
