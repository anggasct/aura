package appchannel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	"github.com/anggasct/aura/internal/platform/configcontrol"
	"github.com/anggasct/aura/internal/platform/durable"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/turn"
)

const inboxEffectMarkOpID = "inbox.effect.mark"

type InboxQuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

type InboxQuestionStep struct {
	ID               string                `json:"id,omitempty"`
	Header           string                `json:"header,omitempty"`
	Prompt           string                `json:"prompt"`
	Options          []InboxQuestionOption `json:"options,omitempty"`
	MultiSelect      bool                  `json:"multi_select,omitempty"`
	AllowFreeText    bool                  `json:"allow_free_text,omitempty"`
	RecommendedIndex *int                  `json:"recommended_index,omitempty"`
}

type InboxQuestionDetail struct {
	Kind           string              `json:"kind"`
	TokenID        string              `json:"token_id"`
	Prompt         string              `json:"prompt"`
	Questions      []InboxQuestionStep `json:"questions,omitempty"`
	Role           string              `json:"role,omitempty"`
	DelegationID   string              `json:"delegation_id,omitempty"`
	GroupID        string              `json:"group_id,omitempty"`
	Answer         string              `json:"answer,omitempty"`
	TimedOut       bool                `json:"timed_out,omitempty"`
	DeliveryStatus string              `json:"delivery_status,omitempty"`
}

type InboxVisitorDetail struct {
	SessionID      string `json:"session_id"`
	Channel        string `json:"channel,omitempty"`
	Account        string `json:"account,omitempty"`
	PrincipalID    string `json:"principal_id,omitempty"`
	Reason         string `json:"reason,omitempty"`
	ReplyChannelID string `json:"reply_channel_id,omitempty"`
	ReplyThreadID  string `json:"reply_thread_id,omitempty"`
}

type InboxTeamLimitDetail struct {
	GroupID      string  `json:"group_id"`
	Title        string  `json:"title,omitempty"`
	Goal         string  `json:"goal,omitempty"`
	SpentMicros  int64   `json:"spent_micros,omitempty"`
	BudgetMicros int64   `json:"budget_micros,omitempty"`
	Reason       string  `json:"reason,omitempty"`
	ExtendPrompt string  `json:"extend_prompt,omitempty"`
	SpentUSD     float64 `json:"spent_usd,omitempty"`
	CapUSD       float64 `json:"cap_usd,omitempty"`
}

type InboxWorkflowDetail struct {
	ProposalID   string `json:"proposal_id,omitempty"`
	RunID        string `json:"run_id,omitempty"`
	StepID       string `json:"step_id,omitempty"`
	DefinitionID string `json:"definition_id,omitempty"`
	Version      int    `json:"version,omitempty"`
	Name         string `json:"name,omitempty"`
	PlanText     string `json:"plan_text,omitempty"`
	Goal         string `json:"goal,omitempty"`
}

type InboxGoalDetail struct {
	GoalID       string `json:"goal_id"`
	PlanRevision int    `json:"plan_revision,omitempty"`
	PlanDigest   string `json:"plan_digest,omitempty"`
	Status       string `json:"status"`
	Summary      string `json:"summary,omitempty"`
	PauseReason  string `json:"pause_reason,omitempty"`
	BudgetMicros int64  `json:"budget_micros,omitempty"`
}

type InboxImprovementDetail struct {
	ProposalID    string `json:"proposal_id"`
	Kind          string `json:"kind,omitempty"`
	Zone          string `json:"zone,omitempty"`
	TargetKey     string `json:"target_key,omitempty"`
	Rationale     string `json:"rationale,omitempty"`
	ApprovalToken string `json:"approval_token,omitempty"`
}

type InboxPurchaseDetail struct {
	Merchant    string `json:"merchant,omitempty"`
	Amount      string `json:"amount,omitempty"`
	Currency    string `json:"currency,omitempty"`
	Summary     string `json:"summary,omitempty"`
	Destination string `json:"destination,omitempty"`
}

type InboxDeviceDetail struct {
	DeviceID     string   `json:"device_id,omitempty"`
	DeviceName   string   `json:"device_name,omitempty"`
	DeviceClass  string   `json:"device_class,omitempty"`
	Channel      string   `json:"channel,omitempty"`
	PrincipalID  string   `json:"principal_id,omitempty"`
	MatchNumber  string   `json:"match_number,omitempty"`
	Abilities    []string `json:"abilities,omitempty"`
	CodeRequired bool     `json:"code_required,omitempty"`
}

type InboxUnsureDetail struct {
	IntentID   string     `json:"intent_id"`
	ToolName   string     `json:"tool_name"`
	Target     string     `json:"target,omitempty"`
	State      string     `json:"state"`
	Resolution string     `json:"resolution,omitempty"`
	Reason     string     `json:"reason,omitempty"`
	StuckSince *time.Time `json:"stuck_since,omitempty"`
}

type InboxAutomationDetail struct {
	JobID               string     `json:"job_id"`
	Name                string     `json:"name"`
	Prompt              string     `json:"prompt,omitempty"`
	WorkflowID          string     `json:"workflow_id,omitempty"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
	LastError           string     `json:"last_error,omitempty"`
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
}

type InboxMeetingExpiringDetail struct {
	MeetingID    string    `json:"meeting_id"`
	Title        string    `json:"title"`
	ExpiresAt    time.Time `json:"expires_at"`
	Confidential bool      `json:"confidential"`
}

type InboxUpdateDetail struct {
	Kind    string     `json:"kind"`
	Ref     string     `json:"ref,omitempty"`
	Text    string     `json:"text,omitempty"`
	Private bool       `json:"private,omitempty"`
	SeenAt  *time.Time `json:"seen_at,omitempty"`
	Unseen  bool       `json:"unseen"`
}

type InboxReviewerSummary struct {
	Signal         string   `json:"signal,omitempty"`
	Summary        string   `json:"summary,omitempty"`
	MatchedRuleIDs []string `json:"matched_rule_ids,omitempty"`
	Flagged        bool     `json:"flagged,omitempty"`
}

type InboxRewindInfo struct {
	SessionID     string    `json:"session_id"`
	TurnID        string    `json:"turn_id"`
	CheckpointID  string    `json:"checkpoint_id"`
	EventSequence uint64    `json:"event_sequence"`
	WorkspaceRoot string    `json:"workspace_root"`
	Label         string    `json:"label,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

type InboxTechnicalDetails struct {
	TokenID       string `json:"token_id,omitempty"`
	ToolName      string `json:"tool_name,omitempty"`
	EffectID      string `json:"effect_id,omitempty"`
	Digest        string `json:"digest,omitempty"`
	PreviewDigest string `json:"preview_digest,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	TurnID        string `json:"turn_id,omitempty"`
	CheckpointID  string `json:"checkpoint_id,omitempty"`
	Producer      string `json:"producer,omitempty"`
	Extra         string `json:"extra,omitempty"`
}

type InboxItem struct {
	ID               string                      `json:"id"`
	Kind             string                      `json:"kind"`
	Group            string                      `json:"group"`
	Status           string                      `json:"status"`
	Title            string                      `json:"title"`
	Subtitle         string                      `json:"subtitle,omitempty"`
	Summary          string                      `json:"summary,omitempty"`
	Why              string                      `json:"why,omitempty"`
	Risk             string                      `json:"risk,omitempty"`
	Impact           string                      `json:"impact,omitempty"`
	Note             string                      `json:"note,omitempty"`
	PreviewLines     []string                    `json:"preview_lines,omitempty"`
	OutsideContent   bool                        `json:"outside_content,omitempty"`
	OutsideLabel     string                      `json:"outside_label,omitempty"`
	FullViewRequired bool                        `json:"full_view_required,omitempty"`
	UnlockRequired   bool                        `json:"unlock_required,omitempty"`
	CanAllowStanding bool                        `json:"can_allow_standing,omitempty"`
	RuleLabel        string                      `json:"rule_label,omitempty"`
	StandingRuleKind string                      `json:"standing_rule_kind,omitempty"`
	ActorName        string                      `json:"actor_name,omitempty"`
	ProjectID        string                      `json:"project_id,omitempty"`
	ProjectName      string                      `json:"project_name,omitempty"`
	SessionID        string                      `json:"session_id,omitempty"`
	SessionTitle     string                      `json:"session_title,omitempty"`
	SessionMissing   bool                        `json:"session_missing,omitempty"`
	TurnID           string                      `json:"turn_id,omitempty"`
	CreatedAt        time.Time                   `json:"created_at"`
	ExpiresAt        *time.Time                  `json:"expires_at,omitempty"`
	DecidedAt        *time.Time                  `json:"decided_at,omitempty"`
	DecidedByDevice  string                      `json:"decided_by_device,omitempty"`
	TokenID          string                      `json:"token_id,omitempty"`
	PreviewDigest    string                      `json:"preview_digest,omitempty"`
	RequestDigest    string                      `json:"request_digest,omitempty"`
	Question         *InboxQuestionDetail        `json:"question,omitempty"`
	Visitor          *InboxVisitorDetail         `json:"visitor,omitempty"`
	TeamLimit        *InboxTeamLimitDetail       `json:"team_limit,omitempty"`
	Workflow         *InboxWorkflowDetail        `json:"workflow,omitempty"`
	Goal             *InboxGoalDetail            `json:"goal,omitempty"`
	Improvement      *InboxImprovementDetail     `json:"improvement,omitempty"`
	Purchase         *InboxPurchaseDetail        `json:"purchase,omitempty"`
	Device           *InboxDeviceDetail          `json:"device,omitempty"`
	Unsure           *InboxUnsureDetail          `json:"unsure,omitempty"`
	Automation       *InboxAutomationDetail      `json:"automation,omitempty"`
	MeetingExpiring  *InboxMeetingExpiringDetail `json:"meeting_expiring,omitempty"`
	Update           *InboxUpdateDetail          `json:"update,omitempty"`
	Reviewer         *InboxReviewerSummary       `json:"reviewer,omitempty"`
	Rewind           *InboxRewindInfo            `json:"rewind,omitempty"`
	Technical        *InboxTechnicalDetails      `json:"technical,omitempty"`
}

type InboxStandingRule struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	Rule       string     `json:"rule"`
	Scope      string     `json:"scope,omitempty"`
	Label      string     `json:"label"`
	ProjectID  string     `json:"project_id,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  *time.Time `json:"expires_at,omitempty"`
	Revocable  bool       `json:"revocable"`
	ToolName   string     `json:"tool_name,omitempty"`
	Pattern    string     `json:"pattern,omitempty"`
	GrantKeyID string     `json:"grant_key_id,omitempty"`
}

type InboxDoneSummary struct {
	StandingRules        []InboxStandingRule `json:"standing_rules"`
	ReviewerDecisions30d int                 `json:"reviewer_decisions_30d"`
}

type InboxListRequest struct {
	OwnerID   string
	View      string
	SessionID string
	Cursor    string
	Limit     int
}

type InboxListResponse struct {
	View          string            `json:"view"`
	Needs         int               `json:"needs"`
	UpdatesUnseen int               `json:"updates_unseen"`
	Items         []InboxItem       `json:"items"`
	NextCursor    string            `json:"next_cursor,omitempty"`
	Unavailable   []string          `json:"unavailable,omitempty"`
	DoneSummary   *InboxDoneSummary `json:"done_summary,omitempty"`
}

type InboxItemResponse struct {
	Item    *InboxItem `json:"item"`
	Settled bool       `json:"settled"`
}

type InboxCounts struct {
	Needs         int      `json:"needs"`
	UpdatesUnseen int      `json:"updates_unseen"`
	Unavailable   []string `json:"unavailable,omitempty"`
}

type InboxAboutContext struct {
	Text        string
	Detail      string
	Tainted     bool
	TaintSource string
}

type InboxService interface {
	Open(ctx context.Context, req InboxListRequest) (InboxListResponse, error)
	Count(ctx context.Context, ownerID string) (InboxCounts, error)
	Get(ctx context.Context, ownerID, kind, id string) (InboxItemResponse, error)
	MarkUpdatesSeen(ctx context.Context, ownerID string, ids []string, allBefore *time.Time) (int64, error)
	ResolveAbout(ctx context.Context, ownerID, inboxUpdateID, automationID string) (InboxAboutContext, error)
	SessionNeedsCounts(ctx context.Context, ownerID string) (map[string]int, error)
	Subscribe(fn func(ownerID string)) func()
	// MarkAnnounced is called before inbox.changed is published.
	MarkAnnounced(ctx context.Context, ownerID string)
}

type inboxSeenRequest struct {
	IDs       []string `json:"ids,omitempty"`
	AllBefore string   `json:"all_before,omitempty"`
}

type InboxEffects interface {
	Get(ctx context.Context, id string) (*effect.Intent, error)
	ResolveByOperator(ctx context.Context, req *effect.OperatorResolutionRequest) (*effect.Intent, error)
}

type inboxChangedPayload struct {
	Needs         int `json:"needs"`
	UpdatesUnseen int `json:"updates_unseen"`
}

type inboxEffectChallengeRequest struct {
	Outcome   string `json:"outcome,omitempty"`
	Succeeded *bool  `json:"succeeded,omitempty"`
}

type inboxEffectChallengeResponse struct {
	*appdevice.OperationChallenge
	WebAuthnOptions *configcontrol.WebAuthnRequestOptions `json:"webauthn_options,omitempty"`
}

type inboxEffectMarkRequest struct {
	Outcome       string                       `json:"outcome,omitempty"`
	Succeeded     *bool                        `json:"succeeded,omitempty"`
	RequestDigest string                       `json:"request_digest,omitempty"`
	PreviewDigest string                       `json:"preview_digest,omitempty"`
	UnlockProof   *durable.ApprovalUnlockProof `json:"unlock_proof,omitempty"`
}

type inboxEffectMarkResponse struct {
	Resolved  bool   `json:"resolved"`
	IntentID  string `json:"intent_id"`
	State     string `json:"state"`
	Succeeded bool   `json:"succeeded"`
	Reason    string `json:"reason"`
}

func (h *Handler) handleGetInbox(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	view := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("view")))
	if view == "updates" {
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
	} else {
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
	}
	if h.inbox == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "inbox is unavailable")
		return
	}
	limit := 0
	if rawLimit := strings.TrimSpace(r.URL.Query().Get("limit")); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed <= 0 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "limit must be a positive integer")
			return
		}
		limit = parsed
	}
	res, err := h.inbox.Open(r.Context(), InboxListRequest{
		OwnerID:   dev.OwnerID,
		View:      view,
		SessionID: strings.TrimSpace(r.URL.Query().Get("session_id")),
		Cursor:    strings.TrimSpace(r.URL.Query().Get("cursor")),
		Limit:     limit,
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	if !dev.HasCapability(appdevice.CapabilityApprovals) {
		res.Needs = 0
	}
	if !dev.HasCapability(appdevice.CapabilityChat) {
		res.UpdatesUnseen = 0
	}
	if res.Items == nil {
		res.Items = []InboxItem{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) routeInbox(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, tail string) {
	tail = strings.TrimPrefix(tail, "/")
	if tail == "seen" {
		if r.Method != http.MethodPost {
			writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
			return
		}
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
		h.handleInboxSeen(w, r, dev)
		return
	}
	if strings.HasPrefix(tail, "effects/") {
		rest := strings.TrimPrefix(tail, "effects/")
		switch {
		case strings.HasSuffix(rest, "/challenge") && r.Method == http.MethodPost:
			if !requireCap(w, dev, appdevice.CapabilityApprovals) {
				return
			}
			id := strings.TrimSuffix(rest, "/challenge")
			if id == "" || strings.Contains(id, "/") {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "inbox effect endpoint not found")
				return
			}
			h.handleInboxEffectChallenge(w, r, dev, id)
			return
		case strings.HasSuffix(rest, "/mark") && r.Method == http.MethodPost:
			if !requireCap(w, dev, appdevice.CapabilityApprovals) {
				return
			}
			id := strings.TrimSuffix(rest, "/mark")
			if id == "" || strings.Contains(id, "/") {
				writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "inbox effect endpoint not found")
				return
			}
			h.handleInboxEffectMark(w, r, dev, id)
			return
		default:
			writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "inbox effect endpoint not found")
			return
		}
	}

	if r.Method != http.MethodGet {
		writeAppError(w, http.StatusMethodNotAllowed, ErrorCodeInvalidArgument, "method not allowed")
		return
	}
	parts := strings.SplitN(tail, "/", 3)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
		writeAppError(w, http.StatusNotFound, ErrorCodeNotFound, "inbox item not found")
		return
	}
	if parts[0] == "update" || parts[0] == "meeting_expiring" {
		if !requireCap(w, dev, appdevice.CapabilityChat) {
			return
		}
	} else {
		if !requireCap(w, dev, appdevice.CapabilityApprovals) {
			return
		}
	}
	if h.inbox == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "inbox is unavailable")
		return
	}
	res, err := h.inbox.Get(r.Context(), dev.OwnerID, parts[0], parts[1])
	if err != nil {
		writeFaultError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) handleInboxSeen(w http.ResponseWriter, r *http.Request, dev *appdevice.Device) {
	if h.inbox == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "inbox is unavailable")
		return
	}
	var body inboxSeenRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	allBeforeRaw := strings.TrimSpace(body.AllBefore)
	hasIDs := len(body.IDs) > 0
	hasBefore := allBeforeRaw != ""
	if hasIDs == hasBefore {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "provide either ids or all_before")
		return
	}
	if hasIDs {
		if len(body.IDs) > 100 {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "ids must contain at most 100 items")
			return
		}
		for _, id := range body.IDs {
			if strings.TrimSpace(id) == "" {
				writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "ids must not contain empty values")
				return
			}
		}
	}
	var allBefore *time.Time
	if hasBefore {
		parsed, err := time.Parse(time.RFC3339Nano, allBeforeRaw)
		if err != nil {
			writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "all_before must be RFC3339Nano")
			return
		}
		u := parsed.UTC()
		allBefore = &u
	}
	if _, err := h.inbox.MarkUpdatesSeen(r.Context(), dev.OwnerID, body.IDs, allBefore); err != nil {
		writeFaultError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func parseEffectMarkOutcome(outcome string, succeededPtr *bool) (succeeded bool, label string, ok bool) {
	if succeededPtr != nil {
		if *succeededPtr {
			return true, "succeeded", true
		}
		return false, "failed", true
	}
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "succeeded", "happened", "success":
		return true, "succeeded", true
	case "failed", "did_not_happen", "not_happened", "fail":
		return false, "failed", true
	default:
		return false, "", false
	}
}

func inboxEffectDigests(intent *effect.Intent, outcome string) (requestDigest, previewDigest string) {
	reqSum := sha256.Sum256([]byte(inboxEffectMarkOpID + "\x00" + intent.ID + "\x00" + outcome))
	prevSum := sha256.Sum256([]byte(intent.ID + "\x00" + intent.Provider + "\x00" + intent.Operation + "\x00" + string(intent.State)))
	return hex.EncodeToString(reqSum[:]), hex.EncodeToString(prevSum[:])
}

func (h *Handler) authorizeInboxEffect(ctx context.Context, dev *appdevice.Device, id string) (*effect.Intent, error) {
	if h.inboxEffects == nil {
		return nil, fault.New(ErrorCodeUnavailable, "effect resolution is unavailable")
	}
	intent, err := h.inboxEffects.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if intent == nil {
		return nil, fault.New(ErrorCodeNotFound, "effect intent not found")
	}
	sessionID := strings.TrimSpace(intent.SessionID)
	if sessionID == "" || h.sessions == nil {
		return nil, fault.New(ErrorCodeForbidden, "effect intent access denied")
	}
	sess, sErr := h.sessions.Get(ctx, sessionID)
	if sErr != nil || sess.OwnerID == "" || sess.OwnerID != dev.OwnerID {
		return nil, fault.New(ErrorCodeForbidden, "effect intent access denied")
	}
	if intent.State != effect.StateUnknown {
		return nil, fault.New(ErrorCodeConflict, "effect is no longer in unknown state")
	}
	return intent, nil
}

func (h *Handler) handleInboxEffectChallenge(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	var body inboxEffectChallengeRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	_, outcomeLabel, ok := parseEffectMarkOutcome(body.Outcome, body.Succeeded)
	if !ok {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "outcome must be succeeded or failed")
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	intent, err := h.authorizeInboxEffect(r.Context(), dev, id)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	reqDigest, prevDigest := inboxEffectDigests(intent, outcomeLabel)
	challenge, err := h.store.IssueOperationChallenge(r.Context(), inboxEffectMarkOpID, dev.ID, reqDigest, prevDigest)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	resp := inboxEffectChallengeResponse{OperationChallenge: challenge}
	if msg, msgErr := appdevice.BuildOperationUnlockMessage(inboxEffectMarkOpID, dev.ID, reqDigest, prevDigest, challenge.Nonce); msgErr == nil {
		resp.WebAuthnOptions = h.buildUnlockWebAuthnOptions(r.Context(), dev, msg)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) handleInboxEffectMark(w http.ResponseWriter, r *http.Request, dev *appdevice.Device, id string) {
	var body inboxEffectMarkRequest
	if !decodeJSONBody(w, r, &body) {
		return
	}
	succeeded, outcomeLabel, ok := parseEffectMarkOutcome(body.Outcome, body.Succeeded)
	if !ok {
		writeAppError(w, http.StatusBadRequest, ErrorCodeInvalidArgument, "outcome must be succeeded or failed")
		return
	}
	if body.UnlockProof == nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofRequired, "hardware unlock proof is required")
		return
	}
	if h.store == nil {
		writeAppError(w, http.StatusServiceUnavailable, ErrorCodeUnavailable, "device store is unavailable")
		return
	}
	intent, err := h.authorizeInboxEffect(r.Context(), dev, id)
	if err != nil {
		writeFaultError(w, err)
		return
	}
	reqDigest, prevDigest := inboxEffectDigests(intent, outcomeLabel)
	if got := strings.TrimSpace(body.RequestDigest); got != "" && got != reqDigest {
		writeAppError(w, http.StatusConflict, ErrorCodePreviewStale, "effect state changed; refresh before confirming")
		return
	}
	if got := strings.TrimSpace(body.PreviewDigest); got != "" && got != prevDigest {
		writeAppError(w, http.StatusConflict, ErrorCodePreviewStale, "effect state changed; refresh before confirming")
		return
	}
	if err := h.store.VerifyAndConsumeOperationUnlock(r.Context(), &appdevice.OperationUnlockRequest{
		OperationID:   inboxEffectMarkOpID,
		DeviceID:      dev.ID,
		RequestDigest: reqDigest,
		PreviewDigest: prevDigest,
		Proof:         body.UnlockProof,
	}); err != nil {
		writeAppError(w, http.StatusForbidden, ErrorCodeUnlockProofInvalid, "unlock proof is invalid, expired, or already used")
		return
	}
	safeErr := ""
	if !succeeded {
		safeErr = "owner_marked_failed"
	}
	resolved, err := h.inboxEffects.ResolveByOperator(r.Context(), &effect.OperatorResolutionRequest{
		IntentID:      id,
		Succeeded:     succeeded,
		SafeErrorCode: safeErr,
		OwnerID:       dev.OwnerID,
		Reason:        "owner checked",
	})
	if err != nil {
		writeFaultError(w, err)
		return
	}
	h.broadcastInboxChanged(r.Context(), dev.OwnerID)
	writeJSON(w, http.StatusOK, inboxEffectMarkResponse{
		Resolved:  true,
		IntentID:  resolved.ID,
		State:     string(resolved.State),
		Succeeded: succeeded,
		Reason:    "owner checked",
	})
}

const inboxChangedTimeout = 2 * time.Second

func (h *Handler) broadcastInboxChanged(ctx context.Context, ownerID string) {
	if h == nil || h.inbox == nil || h.hub == nil || strings.TrimSpace(ownerID) == "" {
		return
	}
	// Separate deadlines: a MarkAnnounced held up by another writer must not
	// leave Count an expired context, which would publish zero counts.
	markCtx, cancelMark := context.WithTimeout(context.WithoutCancel(ctx), inboxChangedTimeout)
	defer cancelMark()
	h.inbox.MarkAnnounced(markCtx, ownerID)
	countCtx, cancelCount := context.WithTimeout(context.WithoutCancel(ctx), inboxChangedTimeout)
	defer cancelCount()
	counts, err := h.inbox.Count(countCtx, ownerID)
	if err != nil {
		return
	}
	raw, err := json.Marshal(inboxChangedPayload{
		Needs:         counts.Needs,
		UpdatesUnseen: counts.UpdatesUnseen,
	})
	if err != nil {
		return
	}
	_ = h.hub.Publish(ownerID, &turn.HubFrame{
		Stream:  turn.HubStreamSystem,
		Type:    "inbox.changed",
		Payload: raw,
	})
}

func filterInboxChangedFrame(dev *appdevice.Device, frame *turn.HubFrame) (turn.HubFrame, bool) {
	if frame == nil {
		return turn.HubFrame{}, false
	}
	if frame.Stream != turn.HubStreamSystem || frame.Type != "inbox.changed" {
		return *frame, true
	}
	hasApprovals := dev != nil && dev.HasCapability(appdevice.CapabilityApprovals)
	hasChat := dev != nil && dev.HasCapability(appdevice.CapabilityChat)
	if !hasApprovals && !hasChat {
		return turn.HubFrame{}, false
	}
	if hasApprovals && hasChat {
		return *frame, true
	}
	var payload inboxChangedPayload
	if len(frame.Payload) > 0 {
		_ = json.Unmarshal(frame.Payload, &payload)
	}
	if !hasApprovals {
		payload.Needs = 0
	}
	if !hasChat {
		payload.UpdatesUnseen = 0
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return turn.HubFrame{}, false
	}
	cp := *frame
	cp.Payload = raw
	return cp, true
}
