package meetings

import (
	"encoding/json"

	"github.com/anggasct/aura/internal/platform/operation"
)

const (
	GroupName = "meetings"

	operationStart         = "meetings.start"
	operationStop          = "meetings.stop"
	operationPause         = "meetings.pause"
	operationResume        = "meetings.resume"
	operationExtend        = "meetings.extend"
	operationNotesEdit     = "meetings.notes-edit"
	operationList          = "meetings.list"
	operationGet           = "meetings.get"
	operationTranscript    = "meetings.transcript"
	operationSearch        = "meetings.search"
	operationAsk           = "meetings.ask"
	operationFollowUpApply = "meetings.followup-apply"
	operationFollowUpSend  = "meetings.followup-send"
	operationErase         = "meetings.erase"
)

func intPtr(v int64) *int64 { return &v }

func fieldsOutput(kind operation.OutputKind, names ...string) operation.Output {
	fields := make([]operation.OutputField, 0, len(names))
	for _, name := range names {
		fields = append(fields, operation.OutputField{Name: name})
	}
	return operation.Output{Kind: kind, Fields: fields}
}

func captureModeEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: string(CaptureModeLocalDevice)},
		{Value: string(CaptureModeVisibleBot)},
	}
}

func listenerKindEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: ListenerKindBrowser},
		{Value: ListenerKindDeviceNode},
	}
}

func jurisdictionEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: JurisdictionOneParty},
		{Value: JurisdictionAllParty},
	}
}

func disclosureEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: DisclosureVerbalRoom},
		{Value: DisclosureVisibleBotBanner},
		{Value: DisclosureCalendarNoticeAndVerbal},
		{Value: DisclosureOnScreenIndicator},
	}
}

func pauseReasonEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: PauseReasonManual},
		{Value: PauseReasonPhoneCall},
		{Value: PauseReasonLateJoiner},
	}
}

func stopReasonEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: StopReasonNormal},
		{Value: StopReasonParticipantObjection},
	}
}

func noteActionEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: "add"},
		{Value: "edit"},
		{Value: "delete"},
	}
}

func noteKindEnumValues() []operation.EnumValue {
	return []operation.EnumValue{
		{Value: string(NoteItemDecision)},
		{Value: string(NoteItemActionItem)},
		{Value: string(NoteItemOpenQuestion)},
		{Value: string(NoteItemNote)},
	}
}

func Catalog() operation.Catalog {
	return operation.Catalog{
		Group: operation.Group{
			Name:    GroupName,
			Summary: "Consent-first meeting capture, live notes, private Q&A, synthesis, and approved follow-ups",
		},
		Descriptors: []operation.Descriptor{
			{
				ID:       operationStart,
				Summary:  "Start consent-attested local-device meeting listening",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitExternal,
				Params: []operation.Param{
					{Name: "title", Kind: operation.KindString, Summary: "meeting title", MaxLength: 200},
					{Name: "capture_mode", Kind: operation.KindEnum, Summary: "capture mode", Required: true, Enum: captureModeEnumValues()},
					{Name: "listener_kind", Kind: operation.KindEnum, Summary: "listener kind (browser or device_node)", Required: true, Enum: listenerKindEnumValues()},
					{Name: "listener_device_id", Kind: operation.KindString, Summary: "bound listener device id", Required: true, MinLength: 1, MaxLength: 128},
					{Name: "project_id", Kind: operation.KindString, Summary: "optional project id", MaxLength: 128},
					{Name: "calendar_event_ref", Kind: operation.KindString, Summary: "optional calendar event reference", MaxLength: 256},
					{Name: "confidential", Kind: operation.KindBoolean, Summary: "restrict speech and notes strictly to local-only mode", Default: json.RawMessage(`false`)},
					{Name: "jurisdiction_mode", Kind: operation.KindEnum, Summary: "consent jurisdiction mode", Enum: jurisdictionEnumValues()},
					{Name: "participants_notified", Kind: operation.KindBoolean, Summary: "attest that participants were notified", Required: true},
					{Name: "all_party_confirmed", Kind: operation.KindBoolean, Summary: "attest all-party consent confirmation", Default: json.RawMessage(`false`)},
					{Name: "disclosure_method", Kind: operation.KindEnum, Summary: "disclosure method used", Required: true, Enum: disclosureEnumValues()},
					{Name: "disclosure_hash", Kind: operation.KindString, Summary: "SHA-256 hash of the acknowledged server disclosure text", Required: true, MinLength: 64, MaxLength: 64},
					{Name: "disclosure_locale", Kind: operation.KindString, Summary: "disclosure BCP-47 locale", MaxLength: 32, Default: json.RawMessage(`"en"`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "title", "status", "capture_mode", "confidential", "started_at"),
			},
			{
				ID:       operationPause,
				Summary:  "Pause an active meeting capture for a late joiner, phone call, or manual break",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitExternal,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "reason", Kind: operation.KindEnum, Summary: "pause reason", Enum: pauseReasonEnumValues(), Default: json.RawMessage(`"manual"`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "status", "paused_at", "disclosure_text"),
			},
			{
				ID:       operationResume,
				Summary:  "Resume a paused meeting capture (requires fresh disclosure confirmation after late joiner)",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitExternal,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "reconfirmed", Kind: operation.KindBoolean, Summary: "confirm all participants agreed after late joiner", Default: json.RawMessage(`false`)},
					{Name: "disclosure_hash", Kind: operation.KindString, Summary: "SHA-256 hash of the re-read disclosure text", MaxLength: 64},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "status", "deadline_at"),
			},
			{
				ID:       operationExtend,
				Summary:  "Extend an active meeting duration by 30 minutes up to the 4-hour ceiling",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: fieldsOutput(operation.OutputRecord, "meeting_id", "deadline_at", "extension_count", "max_extensions_remaining", "cost_headroom_micros"),
			},
			{
				ID:       operationNotesEdit,
				Summary:  "Add, edit, or delete an owner-protected meeting note item",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitTransactional,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "action", Kind: operation.KindEnum, Summary: "edit action (add, edit, delete)", Required: true, Position: 2, Enum: noteActionEnumValues()},
					{Name: "item_id", Kind: operation.KindString, Summary: "note item id for edit or delete", MaxLength: 128},
					{Name: "kind", Kind: operation.KindEnum, Summary: "note item kind for add", Enum: noteKindEnumValues(), Default: json.RawMessage(`"note"`)},
					{Name: "text", Kind: operation.KindString, Summary: "note text", MaxLength: 2000},
					{Name: "owner_label", Kind: operation.KindString, Summary: "optional owner label", MaxLength: 128},
					{Name: "due_date", Kind: operation.KindString, Summary: "optional due date", MaxLength: 64},
					{Name: "expected_revision", Kind: operation.KindInteger, Summary: "optimistic lock revision for edit", Minimum: intPtr(1)},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "kind", "text", "revision", "deleted"),
			},
			{
				ID:       operationStop,
				Summary:  "Stop an active meeting capture normally or on participant objection",
				Exposure: operation.ExposureOwner,
				Risk:     operation.RiskChange,
				Commit:   operation.CommitExternal,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "reason", Kind: operation.KindEnum, Summary: "stop reason", Enum: stopReasonEnumValues(), Default: json.RawMessage(`"normal"`)},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "status", "stop_reason", "disposition_required", "draft_count"),
			},
			{
				ID:              operationList,
				Summary:         "List owner meetings with status, timestamps, and titles",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum rows to return", Minimum: intPtr(1), Maximum: intPtr(200), Default: json.RawMessage(`50`)},
				},
				Output: fieldsOutput(operation.OutputTable, "id", "title", "status", "capture_mode", "confidential", "started_at"),
			},
			{
				ID:              operationGet,
				Summary:         "Fetch meeting metadata, summary, decisions, action items, and follow-up drafts",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "title", "status", "executive_summary", "decisions", "open_questions", "action_items", "unclear_passages", "drafts"),
			},
			{
				ID:              operationTranscript,
				Summary:         "Read paginated diarized transcript segments with unclear flags",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "from_seq", Kind: operation.KindInteger, Summary: "starting sequence number", Minimum: intPtr(0), Default: json.RawMessage(`1`)},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum segments to return", Minimum: intPtr(1), Maximum: intPtr(1000), Default: json.RawMessage(`200`)},
				},
				Output: fieldsOutput(operation.OutputTable, "seq", "speaker_label", "start_ms", "end_ms", "text", "confidence", "unclear"),
			},
			{
				ID:              operationSearch,
				Summary:         "Full-text search across owner meeting transcripts",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "query", Kind: operation.KindString, Summary: "search query", Required: true, Position: 1, MinLength: 1, MaxLength: 256},
					{Name: "limit", Kind: operation.KindInteger, Summary: "maximum hits to return", Minimum: intPtr(1), Maximum: intPtr(100), Default: json.RawMessage(`25`)},
				},
				Output: fieldsOutput(operation.OutputTable, "meeting_id", "meeting_title", "seq", "speaker_label", "start_ms", "text", "unclear"),
			},
			{
				ID:              operationAsk,
				Summary:         "Answer a private on-screen owner question over a meeting transcript",
				Exposure:        operation.ExposureAgent,
				Risk:            operation.RiskRead,
				Commit:          operation.CommitNone,
				UntrustedOutput: true,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "question", Kind: operation.KindString, Summary: "private owner question", Required: true, Position: 2, MinLength: 1, MaxLength: 1000},
				},
				Output: fieldsOutput(operation.OutputRecord, "meeting_id", "question", "answer", "citations"),
			},
			{
				ID:           operationFollowUpApply,
				Summary:      "Apply an owner-only meeting follow-up draft (task, calendar_hold, goal_item)",
				Exposure:     operation.ExposureOwner,
				Risk:         operation.RiskChange,
				Commit:       operation.CommitExternal,
				Preview:      true,
				Confirmation: operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "draft_id", Kind: operation.KindString, Summary: "follow-up draft id", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "kind", "status", "effect_intent_id"),
			},
			{
				ID:            operationFollowUpSend,
				Summary:       "Send an external participant follow-up draft after fresh owner approval",
				Exposure:      operation.ExposureAgent,
				Risk:          operation.RiskChange,
				Commit:        operation.CommitExternal,
				FreshApproval: true,
				Sink:          true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
					{Name: "draft_id", Kind: operation.KindString, Summary: "follow-up draft id", Required: true, Position: 2, MinLength: 1, MaxLength: 128},
					{Name: "approval_token_id", Kind: operation.KindString, Summary: "approved fresh approval token id", MaxLength: 128},
				},
				Output: fieldsOutput(operation.OutputRecord, "id", "kind", "status", "approval_token_id", "effect_intent_id"),
			},
			{
				ID:            operationErase,
				Summary:       "Permanently erase a meeting, transcript, notes, drafts, and linked memory",
				Exposure:      operation.ExposureOwner,
				Risk:          operation.RiskDestructive,
				Commit:        operation.CommitTransactional,
				FreshApproval: true,
				Preview:       true,
				Confirmation:  operation.ConfirmPreviewUntilApply,
				Params: []operation.Param{
					{Name: "meeting_id", Kind: operation.KindString, Summary: "meeting id", Required: true, Position: 1, MinLength: 1, MaxLength: 128},
				},
				Output: fieldsOutput(operation.OutputRecord, "meeting_id", "erased"),
			},
		},
	}
}
