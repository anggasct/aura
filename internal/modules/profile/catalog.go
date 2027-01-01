package profile

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "profile"

	operationAccept      = "profile.accept"
	operationConsolidate = "profile.consolidate"
	operationDate        = "profile.date"
	operationEntities    = "profile.entities"
	operationForget      = "profile.forget"
	operationList        = "profile.list"
	operationQuery       = "profile.query"
	operationReject      = "profile.reject"
	operationReview      = "profile.review"
	operationSet         = "profile.set"
	operationShow        = "profile.show"
	operationTimeline    = "profile.timeline"

	maxFactIDBytes       = 128
	maxBatchFactIDs      = 32
	maxTimestampBytes    = 40
	maxAgentIDBytes      = 64
	maxEntityFilterBytes = 128
	maxTopicFilterBytes  = 256
	reviewedFactsCap     = 1000
	defaultListLimit     = "50"
	maxListLimit         = 500
	defaultQueryLimit    = "20"
	maxQueryLimit        = 200
	defaultEntitiesLimit = "50"
	maxEntitiesLimit     = 200
	defaultTimelineLimit = "50"
	maxTimelineLimit     = 200
)

func int64Ptr(v int64) *int64 {
	return &v
}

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
	statuses := []string{StatusCandidate, StatusActive, StatusScheduled, StatusSuperseded, StatusRejected, StatusExpired, StatusDeleted}
	values := make([]operation.EnumValue, 0, len(statuses))
	for _, status := range statuses {
		values = append(values, operation.EnumValue{Value: status})
	}
	return values
}

func entityKindEnum() []operation.EnumValue {
	values := make([]operation.EnumValue, 0, len(EntityKinds))
	for _, kind := range EntityKinds {
		values = append(values, operation.EnumValue{Value: kind})
	}
	return values
}

func entitiesParamSchema() json.RawMessage {
	return json.RawMessage(`{"type":"array","maxItems":16,"description":"Linked entities for this fact.","items":{"type":"object","properties":{"kind":{"type":"string","enum":["person","place","project","thing","organization"]},"name":{"type":"string","minLength":1,"maxLength":128},"aliases":{"type":"array","maxItems":16,"items":{"type":"string","minLength":1,"maxLength":128}},"role":{"type":"string","enum":["subject","object","mentioned","related"]},"summary":{"type":"string","maxLength":500}},"required":["kind","name"],"additionalProperties":false}}`)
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
		{Name: "valid_from", Kind: operation.KindString, Summary: "RFC3339 validity start timestamp", MinLength: 1, MaxLength: maxTimestampBytes},
		{Name: "valid_until", Kind: operation.KindString, Summary: "RFC3339 validity end timestamp", MinLength: 1, MaxLength: maxTimestampBytes},
		{Name: "entities", Kind: operation.KindJSON, Summary: "optional JSON list of linked entities", Schema: entitiesParamSchema()},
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
				Description: "Marks a candidate or learned fact owner-verified, which puts it into every owner turn, and prints the whole value it verified. A fact carrying a taint source prints a preview with a confirmation code and applies only with --apply <code>, clearing the taint source. Pass supersede=true to supersede an existing verified fact in the same slot.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceAgent, Text: "Asks the owner for an exact approval card showing the full fact, validity dates, linked entities, origin, taint source, and any active fact it supersedes. Approving the card immediately marks the fact owner-verified, clears its taint source, and retires redundant candidates."},
				},
				Params: []operation.Param{
					factIDParam(),
					{Name: "supersede", Kind: operation.KindBoolean, Summary: "supersede an existing verified fact in the same slot"},
				},
				Output: fieldsOutput(operation.OutputRecord, "accepted", "category", "key", "value", "origin"),
			},
			{
				ID: operationConsolidate, Summary: "Run a temporal profile consolidation pass", Exposure: operation.ExposureOwner,
				Risk: operation.RiskChange, Commit: operation.CommitExternalIdempotent, ReachesNetwork: true, Needs: needs,
				Description: "Runs one temporal memory consolidation pass (expiry, duplicate merge, stale fading, tombstone sweep, and optional proactive-budgeted episode distillation and semantic supersession).",
				Params: []operation.Param{
					{Name: "agent", Kind: operation.KindString, Summary: "only consolidate this persona agent id", MinLength: 1, MaxLength: maxAgentIDBytes},
					{Name: "deterministic_only", Kind: operation.KindBoolean, Summary: "skip the proactive LLM pass and run deterministic consolidation only", Default: json.RawMessage(`false`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "outcome", "merged", "superseded", "distilled", "faded", "tombstone_blocked"),
			},
			{
				ID: operationDate, Summary: "Set or clear validity dates on a profile fact", Exposure: operation.ExposureAgent,
				Risk: operation.RiskTrustGrant, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmRunDirectly, TaintedGrant: operation.TaintedGrantInert, Needs: needs,
				Description: "Updates valid_from and valid_until on an active, scheduled, expired, or superseded profile fact and marks it owner-verified. A start that is still ahead schedules the fact. Candidates, rejected, and deleted facts are refused.",
				Params: []operation.Param{
					factIDParam(),
					{Name: "valid_from", Kind: operation.KindString, Summary: "RFC3339 validity start timestamp", MinLength: 1, MaxLength: maxTimestampBytes},
					{Name: "valid_until", Kind: operation.KindString, Summary: "RFC3339 validity end timestamp", MinLength: 1, MaxLength: maxTimestampBytes},
					{Name: "clear_valid_from", Kind: operation.KindBoolean, Summary: "clear valid_from"},
					{Name: "clear_valid_until", Kind: operation.KindBoolean, Summary: "clear valid_until"},
					{Name: "supersede", Kind: operation.KindBoolean, Summary: "supersede an existing verified active fact when reactivating"},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "status", "valid_from", "valid_until", "verified"),
			},
			{
				ID: operationEntities, Summary: "List or search linked profile entities", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileEntitiesResultTaints, Needs: needs,
				Description: "Lists normalized people, places, projects, things, and organizations linked to temporal profile facts within the persona scope.",
				Params: []operation.Param{
					{Name: "kind", Kind: operation.KindEnum, Summary: "filter by entity kind", Enum: entityKindEnum()},
					{Name: "query", Kind: operation.KindString, Summary: "search entity names, aliases, or summary", MinLength: 1, MaxLength: maxEntityFilterBytes},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum entities to return", Minimum: int64Ptr(1), Maximum: int64Ptr(maxEntitiesLimit), Default: json.RawMessage(defaultEntitiesLimit)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "agent", "kind", "name", "aliases", "summary", "fact_count", "unverified_fact_count", "taint_source"),
			},
			{
				ID: operationForget, Summary: "Forget profile facts by id, batch ids, entity, topic, or category", Exposure: operation.ExposureAgent,
				Risk: operation.RiskDestructive, Commit: operation.CommitTransactional, Preview: true, Needs: needs,
				Description: "Atomically deletes matching profile facts (via id, 1-32 ids, entity, topic, or category; matched entities are deleted in entity mode) and records source-cutoff tombstones so older conversations and background consolidation cannot re-learn them unless restated later.",
				Params: []operation.Param{
					{Name: "id", Kind: operation.KindString, Summary: "single fact id to forget", Position: 1, MinLength: 1, MaxLength: maxFactIDBytes},
					{Name: "ids", Kind: operation.KindStrings, Summary: "batch of 1-32 fact ids to forget", MinLength: 1, MaxLength: maxFactIDBytes},
					{Name: "entity", Kind: operation.KindString, Summary: "entity name or alias to forget", MinLength: 1, MaxLength: maxEntityFilterBytes},
					{Name: "topic", Kind: operation.KindString, Summary: "topic search terms to forget", MinLength: 1, MaxLength: maxTopicFilterBytes},
					{Name: "category", Kind: operation.KindEnum, Summary: "fact category to forget", Enum: categoryEnum()},
					{Name: "key", Kind: operation.KindString, Summary: "optional fact key when forgetting by category", MinLength: 1, MaxLength: maxKeyChars},
				},
				Output: textOutput(),
			},
			{
				ID: operationList, Summary: "List profile facts", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileListResultTaints, Needs: needs,
				Description: "Lists learned and owner-set facts with persona scope, validity dates, supersession links, status, confidence, origin, and value.",
				Params: []operation.Param{
					{Name: "category", Kind: operation.KindEnum, Summary: "only facts of this category", Enum: categoryEnum()},
					{Name: "status", Kind: operation.KindEnum, Summary: "only facts in this status", Enum: statusEnum()},
					{Name: "agent", Kind: operation.KindString, Summary: "filter by persona agent id", MinLength: 1, MaxLength: maxAgentIDBytes},
					{Name: "entity", Kind: operation.KindString, Summary: "only facts linked to this entity", MinLength: 1, MaxLength: maxEntityFilterBytes},
					{Name: "as_of", Kind: operation.KindString, Summary: "RFC3339 point-in-time validity filter", MinLength: 1, MaxLength: maxTimestampBytes},
					{Name: "include_history", Kind: operation.KindBoolean, Summary: "include superseded and expired facts"},
					{Name: "include_faded", Kind: operation.KindBoolean, Summary: "include faded low-confidence facts"},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum facts to return", Minimum: int64Ptr(1), Maximum: int64Ptr(maxListLimit), Default: json.RawMessage(defaultListLimit)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "agent", "category", "key", "value", "status", "valid_from", "valid_until", "superseded_by", "confidence", "origin", "verified", "faded", "conflicts_with"),
			},
			{
				ID: operationQuery, Summary: "Search temporal profile facts by time, topic, or entity", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileListResultTaints, Needs: needs,
				Description: "Searches profile facts valid at now or at a specific as_of timestamp, past or ahead, optionally filtered by query terms, entity, or category.",
				Params: []operation.Param{
					{Name: "query", Kind: operation.KindString, Summary: "search terms to match in facts", Position: 1, MinLength: 1, MaxLength: maxTopicFilterBytes},
					{Name: "entity", Kind: operation.KindString, Summary: "filter by linked entity name or alias", MinLength: 1, MaxLength: maxEntityFilterBytes},
					{Name: "category", Kind: operation.KindEnum, Summary: "only facts of this category", Enum: categoryEnum()},
					{Name: "as_of", Kind: operation.KindString, Summary: "RFC3339 timestamp to evaluate validity at", MinLength: 1, MaxLength: maxTimestampBytes},
					{Name: "include_history", Kind: operation.KindBoolean, Summary: "include past superseded and expired facts"},
					{Name: "include_faded", Kind: operation.KindBoolean, Summary: "include faded facts"},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum facts to return", Minimum: int64Ptr(1), Maximum: int64Ptr(maxQueryLimit), Default: json.RawMessage(defaultQueryLimit)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "agent", "category", "key", "value", "status", "valid_from", "valid_until", "superseded_by", "confidence", "verified", "faded"),
			},
			{
				ID: operationReject, Summary: "Reject one or more profile facts", Exposure: operation.ExposureAgent,
				Risk: operation.RiskChange, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmRunDirectly, Needs: needs,
				Description: "Rejects one or more profile facts (via id or 1-32 mutually exclusive ids) atomically in one transaction so they are no longer injected into owner turns. Agent turns show one exact preview and approval card for all target facts; CLI and chat run directly.",
				Params:      batchTargetParams(), Output: textOutput(),
			},
			{
				ID: operationReview, Summary: "List facts that need review, conflicts first", Exposure: operation.ExposureOwner,
				Risk: operation.RiskRead, Commit: operation.CommitNone, UntrustedOutput: true, Needs: needs,
				Description: "Lists candidates and unverified active or scheduled facts that wait for the owner, the ones that conflict with a verified fact first, with origin and the whole value. The values come from conversations, not from the owner alone.",
				Params: []operation.Param{
					{Name: "agent", Kind: operation.KindString, Summary: "filter by persona agent id", MinLength: 1, MaxLength: maxAgentIDBytes},
				},
				Output: fieldsOutput(operation.OutputTable, "state", "id", "category", "key", "value", "origin", "confidence", "conflicts_with", "taint_source"),
			},
			{
				ID: operationSet, Summary: "Set a profile fact", Exposure: operation.ExposureAgent,
				Risk: operation.RiskTrustGrant, Commit: operation.CommitTransactional, Preview: true, Confirmation: operation.ConfirmRunDirectly, TaintedGrant: operation.TaintedGrantInert, Needs: needs,
				Description: "Stores an owner-verified fact with optional validity dates and linked entities, superseding any prior open active fact in the same slot while preserving history. With a valid_from that is still ahead the fact is scheduled: what holds now stays in force until then. With a valid_until the fact is temporary: what it interrupts holds again afterwards. Earlier plans for other dates remain until they are forgotten or rejected.",
				Texts: []operation.SurfaceText{
					{Surface: operation.SurfaceAgent, Text: "Asks the owner for an exact approval card; approving stores the fact as owner-verified (origin agent), supersedes prior open active facts in the slot, links any named entities, and retires redundant candidates. Set valid_from for a change that starts later: what holds now stays in force until then. Set valid_until for something temporary, such as a trip: what holds now returns afterwards. The result names plans that still stand; reject one the owner has called off. Write key and value in concise English regardless of conversation language, preserving proper nouns, product names, and quoted terms as-is."},
				},
				Params: setParams(), Output: textOutput(),
			},
			{
				ID: operationShow, Summary: "Show one profile fact with its provenance", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileShowResultTaints, Needs: needs,
				Description: "Shows a fact with its persona scope, validity interval, supersession link, status, origin, conflicts, linked entities, and source evidence.",
				Params:      []operation.Param{factIDParam()},
				Output: fieldsOutput(operation.OutputRecord, "id", "agent", "category", "key", "value", "status", "origin", "verified", "confidence",
					"taint_source", "created", "valid_from", "valid_until", "superseded_by", "faded_at", "conflicts_with", "entities", "evidence"),
			},
			{
				ID: operationTimeline, Summary: "Show chronological fact history for a slot or entity", Exposure: operation.ExposureAgent,
				Risk: operation.RiskRead, Commit: operation.CommitNone, ResultTaint: profileListResultTaints, Needs: needs,
				Description: "Returns active, scheduled, superseded, and expired facts in chronological order for either a category+key slot or a named entity.",
				Params: []operation.Param{
					{Name: "category", Kind: operation.KindEnum, Summary: "fact category (used with key)", Enum: categoryEnum()},
					{Name: "key", Kind: operation.KindString, Summary: "fact key (used with category)", MinLength: 1, MaxLength: maxKeyChars},
					{Name: "entity", Kind: operation.KindString, Summary: "entity name or alias", MinLength: 1, MaxLength: maxEntityFilterBytes},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum timeline entries", Minimum: int64Ptr(1), Maximum: int64Ptr(maxTimelineLimit), Default: json.RawMessage(defaultTimelineLimit)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "agent", "category", "key", "value", "status", "valid_from", "valid_until", "superseded_by", "origin", "verified", "created_at"),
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

func profileEntitiesResultTaints(raw json.RawMessage) bool {
	var parsed struct {
		Rows []struct {
			TaintSource         string `json:"taint_source"`
			UnverifiedFactCount int    `json:"unverified_fact_count"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Rows == nil {
		return true
	}
	for i := range parsed.Rows {
		if parsed.Rows[i].TaintSource != "" || parsed.Rows[i].UnverifiedFactCount > 0 {
			return true
		}
	}
	return false
}
