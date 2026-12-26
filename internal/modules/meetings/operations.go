package meetings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/principal"
)

type Operations struct {
	service *Service
}

func NewOperations(service *Service) (*Operations, error) {
	if service == nil {
		return nil, newErr(ErrorCodeInvalidArgument, "meetings operations require service")
	}
	return &Operations{service: service}, nil
}

func (o *Operations) Bindings() []operation.Binding {
	return []operation.Binding{
		{ID: operationStart, Handle: o.handleStart},
		{ID: operationPause, Handle: o.handlePause},
		{ID: operationResume, Handle: o.handleResume},
		{ID: operationExtend, Handle: o.handleExtend},
		{ID: operationNotesEdit, Handle: o.handleNotesEdit},
		{ID: operationStop, Handle: o.handleStop},
		{ID: operationList, Handle: o.handleList},
		{ID: operationGet, Handle: o.handleGet},
		{ID: operationTranscript, Handle: o.handleTranscript},
		{ID: operationSearch, Handle: o.handleSearch},
		{ID: operationAsk, Handle: o.handleAsk},
		{ID: operationFollowUpApply, Handle: o.handleFollowUpApply, Preview: o.previewFollowUpApply},
		{ID: operationFollowUpSend, Handle: o.handleFollowUpSend, Preview: o.previewFollowUpSend},
		{ID: operationErase, Handle: o.handleErase, Preview: o.previewErase},
	}
}

func Behaviors() []operation.Behavior {
	return []operation.Behavior{
		{
			ID:      GroupName,
			Group:   GroupName,
			Summary: "Consent-first meeting capture with local-priority STT, zero-tool transcript isolation, and approval-gated follow-ups",
		},
	}
}

func (o *Operations) Behaviors() []operation.Behavior {
	if !o.service.Config().Enabled {
		return nil
	}
	return Behaviors()
}

func requireOwnerCaller(call *operation.Call) (string, error) {
	if call == nil {
		return "", newErr(ErrorCodeOwnerOnly, "meetings operations require an owner caller")
	}
	if call.Caller.Surface == operation.SurfaceCLI && call.Caller.Class == "" {
		ownerID := strings.TrimSpace(call.Caller.PrincipalID)
		if ownerID == "" {
			ownerID = defaultOwnerID
		}
		return ownerID, nil
	}
	if call.Caller.Class != principal.ClassOwner {
		return "", newErr(ErrorCodeOwnerOnly, "meetings operations are restricted to owner personas")
	}
	ownerID := strings.TrimSpace(call.Caller.PrincipalID)
	if ownerID == "" {
		ownerID = defaultOwnerID
	}
	return ownerID, nil
}

func marshalResult(v any) (operation.Result, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return operation.Result{}, wrapError(ErrorCodeUnavailable, "marshal meetings operation result", err)
	}
	return operation.Result{Data: raw}, nil
}

func wrapPreDispatch(err error) error {
	if err == nil {
		return nil
	}
	code, ok := fault.CodeOf[ErrorCode](err)
	if !ok {
		return err
	}
	switch code {
	case ErrorCodeInvalidArgument,
		ErrorCodeNotFound,
		ErrorCodeConflict,
		ErrorCodeOwnerOnly,
		ErrorCodeConsentRequired,
		ErrorCodeConfidentialLocalOnly,
		ErrorCodeBotRejected,
		ErrorCodeBotUnsupported,
		ErrorCodeDeviceNotPermitted,
		ErrorCodeListenerMismatch,
		ErrorCodeLocalSTTMissing,
		ErrorCodeLocalLLMMissing,
		ErrorCodeSTTMissing,
		ErrorCodeDisclosureStale,
		ErrorCodeNotCapturing,
		ErrorCodeMaxDurationReached,
		ErrorCodeDraftPayloadChanged,
		ErrorCodeNoteRevisionConflict,
		ErrorCodeApprovalRequired,
		ErrorCodeRetainAudioDisallowed,
		ErrorCodeDisabled:
		return operation.NotPerformed(code, err)
	default:
		return err
	}
}

func (o *Operations) handleStart(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		Title                string `json:"title"`
		CaptureMode          string `json:"capture_mode"`
		ListenerKind         string `json:"listener_kind"`
		ListenerDeviceID     string `json:"listener_device_id"`
		ProjectID            string `json:"project_id"`
		CalendarEventRef     string `json:"calendar_event_ref"`
		Confidential         bool   `json:"confidential"`
		JurisdictionMode     string `json:"jurisdiction_mode"`
		ParticipantsNotified bool   `json:"participants_notified"`
		AllPartyConfirmed    bool   `json:"all_party_confirmed"`
		DisclosureMethod     string `json:"disclosure_method"`
		DisclosureHash       string `json:"disclosure_hash"`
		DisclosureLocale     string `json:"disclosure_locale"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.start input", err))
	}
	m, err := o.service.StartMeeting(ctx, &StartMeetingRequest{
		OwnerID:          ownerID,
		AgentID:          call.Caller.AgentID,
		ProjectID:        in.ProjectID,
		Title:            in.Title,
		CaptureMode:      CaptureMode(in.CaptureMode),
		ListenerKind:     in.ListenerKind,
		ListenerDeviceID: in.ListenerDeviceID,
		CalendarEventRef: in.CalendarEventRef,
		Confidential:     in.Confidential,
		Consent: ConsentAttestation{
			JurisdictionMode:     in.JurisdictionMode,
			ParticipantsNotified: in.ParticipantsNotified,
			AllPartyConfirmed:    in.AllPartyConfirmed,
			DisclosureMethod:     in.DisclosureMethod,
			DisclosureHash:       in.DisclosureHash,
			DisclosureLocale:     in.DisclosureLocale,
			AttestedBy:           ownerID,
		},
	})
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"id":           m.ID,
		"title":        m.Title,
		"status":       m.Status,
		"capture_mode": m.CaptureMode,
		"confidential": m.Confidential,
		"started_at":   formatUTCNano(m.StartedAt),
	})
}

func (o *Operations) handlePause(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.pause input", err))
	}
	res, err := o.service.PauseMeeting(ctx, ownerID, in.MeetingID, in.Reason)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	pausedAt := ""
	if res.Meeting.PausedAt != nil {
		pausedAt = formatUTCNano(*res.Meeting.PausedAt)
	}
	discText := ""
	if res.Disclosure != nil {
		discText = res.Disclosure.DisclosureText
	}
	return marshalResult(map[string]any{
		"id":              res.Meeting.ID,
		"status":          res.Meeting.Status,
		"paused_at":       pausedAt,
		"disclosure_text": discText,
	})
}

func (o *Operations) handleResume(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID      string `json:"meeting_id"`
		Reconfirmed    bool   `json:"reconfirmed"`
		DisclosureHash string `json:"disclosure_hash"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.resume input", err))
	}
	m, err := o.service.ResumeMeeting(ctx, ownerID, in.MeetingID, in.Reconfirmed, in.DisclosureHash)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"id":          m.ID,
		"status":      m.Status,
		"deadline_at": formatNullableDeadline(m.DeadlineAt),
	})
}

func (o *Operations) handleExtend(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.extend input", err))
	}
	res, err := o.service.ExtendMeeting(ctx, ownerID, in.MeetingID)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"meeting_id":               res.MeetingID,
		"deadline_at":              formatUTCNano(res.DeadlineAt),
		"extension_count":          res.ExtensionCount,
		"max_extensions_remaining": res.MaxExtensionsRemaining,
		"cost_headroom_micros":     res.CostHeadroomMicros,
	})
}

func (o *Operations) handleNotesEdit(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID        string  `json:"meeting_id"`
		Action           string  `json:"action"`
		ItemID           string  `json:"item_id"`
		Kind             string  `json:"kind"`
		Text             *string `json:"text"`
		OwnerLabel       *string `json:"owner_label"`
		DueDate          *string `json:"due_date"`
		ExpectedRevision int64   `json:"expected_revision"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.notes-edit input", err))
	}
	switch in.Action {
	case "add":
		text := ""
		if in.Text != nil {
			text = *in.Text
		}
		ownerLabel := ""
		if in.OwnerLabel != nil {
			ownerLabel = *in.OwnerLabel
		}
		dueDate := ""
		if in.DueDate != nil {
			dueDate = *in.DueDate
		}
		kind := NoteItemKind(in.Kind)
		if kind == "" {
			kind = NoteItemNote
		}
		item, err := o.service.CreateNoteItem(ctx, ownerID, in.MeetingID, &CreateNoteItemRequest{
			Kind:       kind,
			Text:       text,
			OwnerLabel: ownerLabel,
			DueDate:    dueDate,
		})
		if err != nil {
			return operation.Result{}, wrapPreDispatch(err)
		}
		return marshalResult(map[string]any{
			"id":       item.ID,
			"kind":     item.Kind,
			"text":     item.Text,
			"revision": item.Revision,
			"deleted":  item.Deleted,
		})
	case "edit":
		item, err := o.service.UpdateNoteItem(ctx, ownerID, in.MeetingID, in.ItemID, &UpdateNoteItemRequest{
			Text:             in.Text,
			OwnerLabel:       in.OwnerLabel,
			DueDate:          in.DueDate,
			ExpectedRevision: in.ExpectedRevision,
		})
		if err != nil {
			return operation.Result{}, wrapPreDispatch(err)
		}
		return marshalResult(map[string]any{
			"id":       item.ID,
			"kind":     item.Kind,
			"text":     item.Text,
			"revision": item.Revision,
			"deleted":  item.Deleted,
		})
	case "delete":
		if err := o.service.DeleteNoteItem(ctx, ownerID, in.MeetingID, in.ItemID); err != nil {
			return operation.Result{}, wrapPreDispatch(err)
		}
		return marshalResult(map[string]any{
			"id":       in.ItemID,
			"kind":     "",
			"text":     "",
			"revision": 0,
			"deleted":  true,
		})
	default:
		return operation.Result{}, wrapPreDispatch(errorf(ErrorCodeInvalidArgument, "invalid notes-edit action %q", in.Action))
	}
}

func (o *Operations) handleStop(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		Reason    string `json:"reason"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.stop input", err))
	}
	res, err := o.service.StopMeeting(ctx, ownerID, in.MeetingID, in.Reason)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"id":                   res.Meeting.ID,
		"status":               res.Meeting.Status,
		"stop_reason":          res.Meeting.StopReason,
		"disposition_required": res.DispositionRequired,
		"draft_count":          len(res.Drafts),
	})
}

func (o *Operations) handleList(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Limit int `json:"limit"`
	}
	if len(call.Input) > 0 {
		if err := json.Unmarshal(call.Input, &in); err != nil {
			return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.list input", err)
		}
	}
	items, err := o.service.ListMeetings(ctx, ownerID, in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(items))
	for i := range items {
		m := &items[i]
		rows = append(rows, map[string]any{
			"id":           m.ID,
			"title":        m.Title,
			"status":       m.Status,
			"capture_mode": m.CaptureMode,
			"confidential": m.Confidential,
			"started_at":   formatUTCNano(m.StartedAt),
		})
	}
	return marshalResult(map[string]any{"rows": rows})
}

func (o *Operations) handleGet(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.get input", err)
	}
	detail, err := o.service.GetMeetingDetail(ctx, ownerID, in.MeetingID)
	if err != nil {
		return operation.Result{}, err
	}
	var summary string
	var decisions []DecisionItem
	var openQuestions []OpenQuestion
	var actionItems []ActionItem
	var unclearPassages []UnclearPassage
	if detail.Note != nil {
		summary = detail.Note.ExecutiveSummary
		decisions = detail.Note.Decisions
		openQuestions = detail.Note.OpenQuestions
		actionItems = detail.Note.ActionItems
		unclearPassages = detail.Note.UnclearPassages
	}
	return marshalResult(map[string]any{
		"id":                detail.Meeting.ID,
		"title":             detail.Meeting.Title,
		"status":            detail.Meeting.Status,
		"executive_summary": summary,
		"decisions":         decisions,
		"open_questions":    openQuestions,
		"action_items":      actionItems,
		"unclear_passages":  unclearPassages,
		"drafts":            detail.Drafts,
	})
}

func (o *Operations) handleTranscript(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		FromSeq   int64  `json:"from_seq"`
		Limit     int    `json:"limit"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.transcript input", err)
	}
	segs, err := o.service.GetTranscript(ctx, ownerID, in.MeetingID, in.FromSeq, in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(segs))
	for i := range segs {
		seg := &segs[i]
		rows = append(rows, map[string]any{
			"seq":           seg.Seq,
			"speaker_label": seg.SpeakerLabel,
			"start_ms":      seg.StartMS,
			"end_ms":        seg.EndMS,
			"text":          seg.Text,
			"confidence":    seg.Confidence,
			"unclear":       seg.Unclear,
		})
	}
	return marshalResult(map[string]any{"rows": rows})
}

func (o *Operations) handleSearch(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.search input", err)
	}
	hits, err := o.service.SearchTranscripts(ctx, ownerID, in.Query, in.Limit)
	if err != nil {
		return operation.Result{}, err
	}
	rows := make([]map[string]any, 0, len(hits))
	for i := range hits {
		h := &hits[i]
		rows = append(rows, map[string]any{
			"meeting_id":    h.MeetingID,
			"meeting_title": h.MeetingTitle,
			"seq":           h.Seq,
			"speaker_label": h.SpeakerLabel,
			"start_ms":      h.StartMS,
			"text":          h.Text,
			"unclear":       h.Unclear,
		})
	}
	return marshalResult(map[string]any{"rows": rows})
}

func (o *Operations) handleAsk(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, err
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		Question  string `json:"question"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.ask input", err)
	}
	resp, err := o.service.AskPrivateQuestion(ctx, ownerID, in.MeetingID, in.Question)
	if err != nil {
		return operation.Result{}, err
	}
	return marshalResult(map[string]any{
		"meeting_id": resp.MeetingID,
		"question":   resp.Question,
		"answer":     resp.Answer,
		"citations":  resp.Citations,
	})
}

func previewDigest(lines []string) string {
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

func (o *Operations) previewFollowUpApply(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		DraftID   string `json:"draft_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.followup-apply preview input", err)
	}
	draft, err := o.service.store.GetFollowUpDraft(ctx, ownerID, in.MeetingID, in.DraftID)
	if err != nil {
		return operation.Preview{}, err
	}
	if draft.IsExternalSink {
		return operation.Preview{}, newErr(ErrorCodeApprovalRequired, "external sink drafts must use meetings.followup-send")
	}
	lines := []string{
		fmt.Sprintf("Apply owner %s draft %q from meeting %s", draft.Kind, draft.Title, draft.MeetingID),
		fmt.Sprintf("kind: %s", draft.Kind),
		"title: " + draft.Title,
	}
	return operation.Preview{
		Lines:  lines,
		Digest: previewDigest(lines),
	}, nil
}

func (o *Operations) handleFollowUpApply(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		DraftID   string `json:"draft_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.followup-apply input", err))
	}
	draft, err := o.service.ApplyOwnerFollowUp(ctx, ownerID, in.MeetingID, in.DraftID)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"id":               draft.ID,
		"kind":             draft.Kind,
		"status":           draft.Status,
		"effect_intent_id": draft.EffectIntentID,
	})
}

func (o *Operations) previewFollowUpSend(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
		DraftID   string `json:"draft_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.followup-send preview input", err)
	}
	draft, err := o.service.store.GetFollowUpDraft(ctx, ownerID, in.MeetingID, in.DraftID)
	if err != nil {
		return operation.Preview{}, err
	}
	subject, body := extractDraftSubjectBody(draft.Title, draft.Payload)
	lines := []string{
		fmt.Sprintf("Send external %s follow-up %q to %s", draft.Kind, subject, strings.Join(draft.Recipients, ", ")),
		"recipients: " + strings.Join(draft.Recipients, ", "),
		"subject: " + subject,
		"body: " + body,
	}
	return operation.Preview{
		Lines:  lines,
		Digest: previewDigest(lines),
	}, nil
}

func (o *Operations) handleFollowUpSend(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID       string `json:"meeting_id"`
		DraftID         string `json:"draft_id"`
		ApprovalTokenID string `json:"approval_token_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.followup-send input", err))
	}
	draft, err := o.service.SendApprovedFollowUp(ctx, ownerID, in.MeetingID, in.DraftID, in.ApprovalTokenID)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"id":                draft.ID,
		"kind":              draft.Kind,
		"status":            draft.Status,
		"approval_token_id": draft.ApprovalTokenID,
		"effect_intent_id":  draft.EffectIntentID,
	})
}

func (o *Operations) previewErase(ctx context.Context, call *operation.Call) (operation.Preview, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Preview{}, err
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Preview{}, wrapError(ErrorCodeInvalidArgument, "decode meetings.erase preview input", err)
	}
	m, err := o.service.store.GetMeeting(ctx, ownerID, in.MeetingID)
	if err != nil {
		return operation.Preview{}, err
	}
	lines := []string{
		fmt.Sprintf("Permanently erase meeting %q (%s), all transcript segments, notes, drafts, and linked memory", m.Title, m.ID),
		fmt.Sprintf("delete meeting %s and cascade all child records", m.ID),
	}
	return operation.Preview{
		Lines:  lines,
		Digest: previewDigest(lines),
	}, nil
}

func (o *Operations) handleErase(ctx context.Context, call *operation.Call) (operation.Result, error) {
	ownerID, err := requireOwnerCaller(call)
	if err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	var in struct {
		MeetingID string `json:"meeting_id"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return operation.Result{}, wrapPreDispatch(wrapError(ErrorCodeInvalidArgument, "decode meetings.erase input", err))
	}
	if err := o.service.EraseMeeting(ctx, ownerID, in.MeetingID); err != nil {
		return operation.Result{}, wrapPreDispatch(err)
	}
	return marshalResult(map[string]any{
		"meeting_id": in.MeetingID,
		"erased":     true,
	})
}
