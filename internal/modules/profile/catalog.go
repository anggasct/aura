package profile

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "profile"

	operationAccept = "profile.accept"
	operationDelete = "profile.delete"
	operationList   = "profile.list"
	operationReject = "profile.reject"
	operationReview = "profile.review"
	operationSet    = "profile.set"
	operationShow   = "profile.show"

	maxFactIDBytes   = 128
	maxBatchFactIDs  = 32
	maxExpiresBytes  = 40
	reviewedFactsCap = 1000
)

func factIDParam() operation.Param {
	return operation.Param{Name: "id", Kind: operation.KindString, Summary: "fact id", Required: true, Position: 1, MinLength: 1, MaxLength: maxFactIDBytes}
}

func batchTargetParams() []operation.Param {
	return []operation.Param{
		{Name: "id", Kind: operation.KindString, Summary: "single fact id", Required: false, Position: 1, MinLength: 1, MaxLength: maxFactIDBytes},
		{Name: "ids", Kind: operation.KindStrings, Summary: "batch of 1-32 fact ids (mutually exclusive with id)", Required: false, MinLength: 1, MaxLength: maxFactIDBytes},
	}
}

func categoryEnum() []operation.EnumValue {
	values := make([]operation.EnumValue, 0, len(Categories))
	for _, category := range Categories {
		values = append(values, operation.EnumValue{Value: category})
	}
	return values
}

func statusEnum() []operation.EnumValue {
	statuses := []string{StatusCandidate, StatusActive, StatusRejected, StatusExpired, StatusDeleted}
	values := make([]operation.EnumValue, 0, len(statuses))
	for _, status := range statuses {
		values = append(values, operation.EnumValue{Value: status})
	}
	return values
}

func textOutput() operation.Output {
	return operation.Output{Kind: operation.OutputText}
}

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func setParams() []operation.Param {
	return []operation.Param{
		{Name: "category", Kind: operation.KindEnum, Summary: "fact category", Required: true, Enum: categoryEnum()},
		{
			Name: "key", Kind: operation.KindString, Summary: "fact key", Required: true, MinLength: 1, MaxLength: maxKeyChars,
			Bounds: []operation.SurfaceLength{{Surface: operation.SurfaceAgent, MaxLength: AgentKeyChars}},
		},
		{
			Name: "value", Kind: operation.KindString, Summary: "fact value", Required: true, MinLength: 1, MaxLength: maxValueChars,
			Bounds: []operation.SurfaceLength{{Surface: operation.SurfaceAgent, MaxLength: AgentValueChars}},
		},
		{Name: "expires_at", Kind: operation.KindString, Summary: "RFC3339 expiry in the future", MinLength: 1, MaxLength: maxExpiresBytes},
	}
}

func Catalog() operation.Catalog {
	needs := []string{"profile"}
	return operation.Catalog{
		Group: operation.Group{Name: GroupName, Summary: "Inspect and manage the learned owner profile"},
		Descriptors: []operation.Descriptor{
			{
				ID: operationAccept, Summary: "Accept a learned fact as owner-verified", Exposure: operation.ExposureAgent,
				Risk: operation.RiskTrustGrant, Commit: operation.CommitTransactional, UntrustedOutput: true, Preview: true, Confirmation: operation.ConfirmPreviewWithCode, TaintedGrant: operation.TaintedGrantInert, Needs: needs,
				Description: "Marks a candidate or learned fact owner-verified, which puts it into every owner turn, and prints the whole value it verified. A fact carrying a taint source prints a preview with a confirmation code and applies only with --apply <code>, clearing the taint source. A fact that another verified fact already holds the slot of is refused.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceAgent, Text: "Asks the owner for an exact approval card showing the full fact, its origin, taint source, and any unverified active fact it replaces. Approving the card immediately marks the fact owner-verified for every owner turn, clears its taint source, and retires redundant candidates. A fact that another verified fact already holds the slot of is refused."},
				},
				Params: []operation.Param{factIDParam()},
				Output: fieldsOutput(operation.OutputRecord, "accepted", "category", "key", "value", "origin"),
			},
			{
				ID: operationDelete, Summary: "Preview or delete one or more profile facts", Exposure: operation.ExposureAgent,
				Risk: operation.RiskDestructive, Commit: operation.CommitTransactional, Preview: true, Needs: needs,
				Description: "Deletes one or more profile facts (via id or 1-32 mutually exclusive ids) atomically in one transaction so they are never injected again, keeping deletion tombstones. One preview and approval card shows every target fact; batches too large to show whole are split or run from the CLI or chat command. Already deleted facts need nothing.",
				Params:      batchTargetParams(), Output: textOutput(),
			},
			{
				ID: operationList, Summary: "List profile facts", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileListResultTaints, Needs: needs,
				Description: "Lists the learned and owner-set facts with status, confidence, origin and the whole value. The values come from conversations, not from the owner alone.",
				Params: []operation.Param{
					{Name: "category", Kind: operation.KindEnum, Summary: "only facts of this category", Enum: categoryEnum()},
					{Name: "status", Kind: operation.KindEnum, Summary: "only facts in this status", Enum: statusEnum()},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "category", "key", "value", "status", "confidence", "origin", "verified", "conflicts_with"),
			},
			{
				ID: operationReject, Summary: "Reject one or more profile facts", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmRunDirectly, Needs: needs,
				Description: "Rejects one or more profile facts (via id or 1-32 mutually exclusive ids) atomically in one transaction so they are no longer injected into owner turns. Agent turns show one exact preview and approval card for all target facts; CLI and chat run directly.",
				Params:      batchTargetParams(), Output: textOutput(),
			},
			{
				ID: operationReview, Summary: "List facts that need review, conflicts first", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileReviewResultTaints, Needs: needs,
				Description: "Lists candidates and unverified active facts that wait for the owner, the ones that conflict with a verified fact first, with origin and the whole value. The values come from conversations, not from the owner alone.",
				Output:      fieldsOutput(operation.OutputTable, "state", "id", "category", "key", "value", "origin", "confidence", "conflicts_with", "taint_source"),
			},
			{
				ID: operationSet, Summary: "Set a profile fact", Exposure: operation.ExposureAgent,
				Risk: operation.RiskTrustGrant, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmRunDirectly, TaintedGrant: operation.TaintedGrantInert, Needs: needs,
				Description: "Stores an owner-verified fact, which is injected into every owner turn. A value that an agent proposed or that was rejected becomes owner-verified at once.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceAgent, Text: "Asks the owner for an exact approval card; approving immediately stores the fact as owner-verified (origin agent) for every owner turn and retires redundant candidates. Write key and value in concise English regardless of conversation language, preserving proper nouns, product names, and quoted terms as-is. The key takes up to 32 and the value up to 200 printable characters on one line, with no control, direction or prompt-marker characters, so the owner can read the whole fact on the approval card."},
				},
				Params: setParams(), Output: textOutput(),
			},
			{
				ID: operationShow, Summary: "Show one profile fact with its provenance", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileShowResultTaints, Needs: needs,
				Description: "Shows a fact with its status, origin, conflicts, the whole value and the evidence it was learned from. The value comes from conversations, not from the owner alone.",
				Params:      []operation.Param{factIDParam()},
				Output: fieldsOutput(operation.OutputRecord, "id", "category", "key", "value", "status", "origin", "verified", "confidence",
					"taint_source", "created", "conflicts_with", "expires_at", "evidence"),
			},
		},
	}
}

func profileListResultTaints(raw json.RawMessage) bool {
	var parsed struct {
		Rows []struct {
			Verified *bool `json:"verified"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Rows == nil {
		return true
	}
	for i := range parsed.Rows {
		if parsed.Rows[i].Verified == nil || !*parsed.Rows[i].Verified {
			return true
		}
	}
	return false
}

func profileShowResultTaints(raw json.RawMessage) bool {
	var parsed struct {
		Verified *bool `json:"verified"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Verified == nil {
		return true
	}
	return !*parsed.Verified
}

func profileReviewResultTaints(raw json.RawMessage) bool {
	var parsed struct {
		Rows []json.RawMessage `json:"rows"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Rows == nil {
		return true
	}
	return len(parsed.Rows) > 0
}
