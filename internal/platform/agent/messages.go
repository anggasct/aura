package agent

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	policy "github.com/anggasct/aura/internal/platform/approval"
	"github.com/anggasct/aura/internal/platform/fault"
	"golang.org/x/text/language"
)

const (
	DefaultMessageLanguage = "en"
	MessageLanguageID      = "id"

	MinCommandSummaryRunes = 3
	MaxCommandSummaryRunes = 256

	commandSummaryKeyPrefix = "command_summary_"
)

const (
	PersonaPlaceholder   = "{persona}"
	CountPlaceholder     = "{count}"
	CommandPlaceholder   = "{command}"
	SkillPlaceholder     = "{skill}"
	UsagePlaceholder     = "{usage}"
	ActionPlaceholder    = "{action}"
	ToolPlaceholder      = "{tool}"
	RequesterPlaceholder = "{requester}"
	RunPlaceholder       = "{run}"
	DurationPlaceholder  = "{duration}"
	ScopePlaceholder     = "{scope}"
	TimePlaceholder      = "{time}"
	DateTimePlaceholder  = "{date_time}"
	IDPlaceholder        = "{id}"
	NumberPlaceholder    = "{n}"
	SurfacePlaceholder   = "{surface}"
)

const (
	MessagePairingCode                 = "pairing_code"
	MessagePairingPending              = "pairing_pending"
	MessagePairingLocked               = "pairing_locked"
	MessagePairingAskedOwner           = "pairing_asked_owner"
	MessageWaitingForOwner             = "waiting_for_owner"
	MessageApprovalTimeout             = "approval_timeout"
	MessageApprovalDenied              = "approval_denied"
	MessageBudgetExhausted             = "budget_exhausted"
	MessageRateLimited                 = "rate_limited"
	MessageNotPermitted                = "not_permitted"
	MessageHandoffOpen                 = "handoff_open"
	MessageHandoffClosed               = "handoff_closed"
	MessageHandoffTimeoutClosed        = "handoff_timeout_closed"
	MessageForgetmeConfirm             = "forgetme_confirm"
	MessageForgetmeDone                = "forgetme_done"
	MessageForgetmeStopping            = "forgetme_stopping"
	MessageUnavailable                 = "unavailable"
	MessagePersonaRetired              = "persona_retired"
	MessageWorkflowSucceeded           = "workflow_succeeded"
	MessageWorkflowFailed              = "workflow_failed"
	MessageWorkflowCancelled           = "workflow_cancelled"
	MessageTurnFailed                  = "turn_failed"
	MessageTurnTimeout                 = "turn_timeout"
	MessageTurnEmpty                   = "turn_empty"
	MessageStatusWorking               = "status_working"
	MessageStatusStillWorking          = "status_still_working"
	MessageStatusStopped               = "status_stopped"
	MessageButtonStop                  = "button_stop"
	MessageCommandNew                  = "command_new"
	MessageCommandSessionCurrent       = "command_session_current"
	MessageCommandSessionSwitched      = "command_session_switched"
	MessageCommandStatusPersona        = "command_status_persona"
	MessageCommandIdle                 = "command_idle"
	MessageCommandStatusRunning        = "command_status_running"
	MessageCommandStatusRunningQueued  = "command_status_running_queued"
	MessageCommandCancelled            = "command_cancelled"
	MessageCommandDenied               = "command_denied"
	MessageCommandGuestsOnly           = "command_guests_only"
	MessageCommandUnavailable          = "command_unavailable"
	MessageCommandScope                = "command_scope"
	MessageSessionNotSwitchable        = "session_not_switchable"
	MessageSkillUnavailable            = "skill_unavailable"
	MessageCommandFailed               = "command_failed"
	MessageCommandUsage                = "command_usage"
	MessageCommandUnknown              = "command_unknown"
	MessageCommandHelpHeader           = "command_help_header"
	MessageCommandSummaryHelp          = "command_summary_help"
	MessageCommandSummaryForgetme      = "command_summary_forgetme"
	MessageCommandSummaryStatus        = "command_summary_status"
	MessageCommandSummarySession       = "command_summary_session"
	MessageCommandSummaryNew           = "command_summary_new"
	MessageCommandSummaryCancel        = "command_summary_cancel"
	MessageCommandSummaryRewind        = "command_summary_rewind"
	MessageCommandSummaryStop          = "command_summary_stop"
	MessageCommandSummarySkill         = "command_summary_skill"
	MessageCommandSummaryFast          = "command_summary_fast"
	MessageCommandSummaryDeep          = "command_summary_deep"
	MessageCommandSummaryEffort        = "command_summary_effort"
	MessageCommandSummaryArchive       = "command_summary_archive"
	MessageCommandSummaryMesh          = "command_summary_mesh"
	MessageCommandSummaryConstitution  = "command_summary_constitution"
	MessageCommandSummaryLimits        = "command_summary_limits"
	MessageCommandSummaryAttachments   = "command_summary_attachments"
	MessageCommandSummaryBroadcast     = "command_summary_broadcast"
	MessageCommandSummaryBrowser       = "command_summary_browser"
	MessageCommandSummaryDesktop       = "command_summary_desktop"
	MessageCommandSummaryCanvas        = "command_summary_canvas"
	MessageCommandSummaryViews         = "command_summary_views"
	MessageCommandSummaryImages        = "command_summary_images"
	MessageCommandSummaryCenter        = "command_summary_center"
	MessageCommandSummaryChildren      = "command_summary_children"
	MessageCommandSummaryStaff         = "command_summary_staff"
	MessageCommandSummaryEffects       = "command_summary_effects"
	MessageCommandSummaryEvals         = "command_summary_evals"
	MessageCommandSummaryBenchmarks    = "command_summary_benchmarks"
	MessageCommandSummaryHandoff       = "command_summary_handoff"
	MessageCommandSummaryCron          = "command_summary_cron"
	MessageCommandSummaryReminder      = "command_summary_reminder"
	MessageCommandSummaryAutomation    = "command_summary_automation"
	MessageCommandSummaryKB            = "command_summary_kb"
	MessageCommandSummaryLimitations   = "command_summary_limitations"
	MessageCommandSummaryMCP           = "command_summary_mcp"
	MessageCommandSummaryMemory        = "command_summary_memory"
	MessageCommandSummaryPlugin        = "command_summary_plugin"
	MessageCommandSummaryProfile       = "command_summary_profile"
	MessageCommandSummaryProjects      = "command_summary_projects"
	MessageCommandSummaryPurchases     = "command_summary_purchases"
	MessageCommandSummarySkills        = "command_summary_skills"
	MessageCommandSummaryWorkflow      = "command_summary_workflow"
	MessageCommandSummaryAgents        = "command_summary_agents"
	MessageCommandSummaryAPIAccess     = commandSummaryKeyPrefix + "apikey"
	MessageCommandSummaryBindings      = "command_summary_bindings"
	MessageCommandSummaryGrants        = "command_summary_grants"
	MessageCommandSummaryInterpreter   = "command_summary_interpreter"
	MessageCommandSummaryModels        = "command_summary_models"
	MessageCommandSummaryOwner         = "command_summary_owner"
	MessageCommandSummaryPairing       = "command_summary_pairing"
	MessageCommandSummaryPersona       = "command_summary_persona"
	MessageCommandSummaryPrincipal     = "command_summary_principal"
	MessageCommandSummaryPrivacy       = "command_summary_privacy"
	MessageCommandSummarySync          = "command_summary_sync"
	MessageCommandSummaryUsage         = "command_summary_usage"
	MessageCommandSummaryAura          = "command_summary_aura"
	MessageCommandSummaryConfig        = "command_summary_config"
	MessageCommandSummarySessions      = "command_summary_sessions"
	MessageCommandSummaryStorage       = "command_summary_storage"
	MessageCommandSummaryExec          = "command_summary_exec"
	MessageCommandSummarySecurity      = "command_summary_security"
	MessageCommandSummarySafety        = "command_summary_safety"
	MessageCommandSummaryHooks         = "command_summary_hooks"
	MessageCommandSummaryPlan          = "command_summary_plan"
	MessageCommandSummaryTodo          = "command_summary_todo"
	MessageCommandSummaryProactive     = "command_summary_proactive"
	MessageCommandSummaryGoals         = "command_summary_goals"
	MessageCommandSummaryHome          = "command_summary_home"
	MessageCommandSummaryAmbient       = "command_summary_ambient"
	MessageCommandSummaryAvatar        = "command_summary_avatar"
	MessageCommandSummaryMeetings      = "command_summary_meetings"
	MessageCommandSummaryTalk          = "command_summary_talk"
	MessageCommandSummaryTelephony     = "command_summary_telephony"
	MessageCommandSummaryFederation    = "command_summary_federation"
	MessageCommandSummaryDelegation    = "command_summary_delegation"
	MessageCommandSummaryVoice         = "command_summary_voice"
	MessageCommandSummaryDevices       = "command_summary_devices"
	MessageCommandSummaryNodes         = "command_summary_nodes"
	MessageCommandSummaryImprove       = "command_summary_improve"
	MessageCommandSummaryReviewer      = "command_summary_reviewer"
	MessageCommandSummaryBot           = "command_summary_bot"
	MessageApprovalSummary             = "approval_summary"
	MessageApprovalActionExec          = "approval_action_exec"
	MessageApprovalActionCodeExecute   = "approval_action_code_execute"
	MessageApprovalActionWriteFile     = "approval_action_write_file"
	MessageApprovalActionEditFile      = "approval_action_edit_file"
	MessageApprovalActionGitHubCreate  = "approval_action_github_create_pr"
	MessageApprovalActionGitHubMerge   = "approval_action_github_merge"
	MessageApprovalActionGitHubComment = "approval_action_github_comment"
	MessageApprovalActionEmailSend     = "approval_action_email_send"
	MessageApprovalActionBrowserClick  = "approval_action_browser_click"
	MessageApprovalActionBrowserFill   = "approval_action_browser_fill"
	MessageApprovalActionGeneric       = "approval_action_generic"
	MessageApprovalRequestedBy         = "approval_requested_by"
	MessageApprovalWorkflowRun         = "approval_workflow_run"
	MessageApprovalUntrustedInput      = "approval_untrusted_input"
	MessageButtonApprove               = "button_approve"
	MessageButtonReject                = "button_reject"
	MessageButtonAllowFor              = "button_allow_for"
	MessageButtonAlwaysAllow           = "button_always_allow"
	MessageDurationDays                = "duration_days"
	MessageDurationDay                 = "duration_day"
	MessageDurationHours               = "duration_hours"
	MessageCardApproved                = "card_approved"
	MessageCardApprovedRun             = "card_approved_run"
	MessageCardAllowedFor              = "card_allowed_for"
	MessageCardAllowedScoped           = "card_allowed_scoped"
	MessageCardRejected                = "card_rejected"
	MessageCardExpired                 = "card_expired"
	MessageCardCancelled               = "card_cancelled"
	MessageCardUndecided               = "card_undecided"
	MessageCardViaSurface              = "card_via_surface"
	MessageProposalSummary             = "proposal_summary"
	MessageProposalTooLong             = "proposal_too_long"
)

var (
	placeholderPattern  = regexp.MustCompile(`\{[A-Za-z0-9_]+\}`)
	supportedBundleTags = []language.Tag{language.English, language.Indonesian}
	supportedBundleKeys = []string{DefaultMessageLanguage, MessageLanguageID}
	bundleMatcher       = language.NewMatcher(supportedBundleTags)
)

var bundleOnlyMessages = map[string]bool{
	MessageApprovalActionExec:          true,
	MessageApprovalActionCodeExecute:   true,
	MessageApprovalActionWriteFile:     true,
	MessageApprovalActionEditFile:      true,
	MessageApprovalActionGitHubCreate:  true,
	MessageApprovalActionGitHubMerge:   true,
	MessageApprovalActionGitHubComment: true,
	MessageApprovalActionEmailSend:     true,
	MessageApprovalActionBrowserClick:  true,
	MessageApprovalActionBrowserFill:   true,
	MessageApprovalActionGeneric:       true,
	MessageApprovalUntrustedInput:      true,
}

var messagePlaceholders = map[string][]string{
	MessagePairingCode:                {PairingCodePlaceholder},
	MessageWorkflowSucceeded:          {WorkflowGoalPlaceholder},
	MessageWorkflowFailed:             {WorkflowGoalPlaceholder},
	MessageWorkflowCancelled:          {WorkflowGoalPlaceholder},
	MessageCommandStatusPersona:       {PersonaPlaceholder},
	MessagePersonaRetired:             {PersonaPlaceholder},
	MessageCommandStatusRunningQueued: {CountPlaceholder},
	MessageCommandUnavailable:         {CommandPlaceholder},
	MessageCommandScope:               {CommandPlaceholder},
	MessageSkillUnavailable:           {SkillPlaceholder},
	MessageCommandFailed:              {CommandPlaceholder},
	MessageCommandUsage:               {CommandPlaceholder, UsagePlaceholder},
	MessageApprovalSummary:            {PersonaPlaceholder, ActionPlaceholder},
	MessageApprovalActionGeneric:      {ToolPlaceholder},
	MessageApprovalRequestedBy:        {RequesterPlaceholder},
	MessageApprovalWorkflowRun:        {RunPlaceholder},
	MessageButtonAllowFor:             {DurationPlaceholder},
	MessageButtonAlwaysAllow:          {ScopePlaceholder},
	MessageDurationDays:               {NumberPlaceholder},
	MessageDurationHours:              {NumberPlaceholder},
	MessageCardApproved:               {TimePlaceholder},
	MessageCardApprovedRun:            {RunPlaceholder, DateTimePlaceholder},
	MessageCardAllowedFor:             {DurationPlaceholder, TimePlaceholder},
	MessageCardAllowedScoped:          {ScopePlaceholder, TimePlaceholder},
	MessageCardRejected:               {TimePlaceholder},
	MessageCardExpired:                {TimePlaceholder},
	MessageCardCancelled:              {TimePlaceholder},
	MessageCardUndecided:              {DateTimePlaceholder},
	MessageCardViaSurface:             {SurfacePlaceholder},
	MessageProposalSummary:            {PersonaPlaceholder, IDPlaceholder},
	MessageProposalTooLong:            {IDPlaceholder, CommandPlaceholder},
}

var messageBundles = map[string]map[string]string{
	DefaultMessageLanguage: {
		MessagePairingCode:                 "To talk with me, ask the owner to approve this pairing code: " + PairingCodePlaceholder,
		MessagePairingPending:              "A pairing request is already pending. Please wait for the owner.",
		MessagePairingLocked:               "Too many pairing attempts. Please try again later.",
		MessagePairingAskedOwner:           "I've asked the owner. You'll get an answer here.",
		MessageWaitingForOwner:             "One moment, I am checking with the owner.",
		MessageApprovalTimeout:             "The owner did not respond in time, so the request was cancelled. Please try again later.",
		MessageApprovalDenied:              "The owner declined this request.",
		MessageBudgetExhausted:             "Your daily quota is used up. Please try again tomorrow.",
		MessageRateLimited:                 "You are sending messages too quickly. Please wait a moment.",
		MessageNotPermitted:                "That is not available here.",
		MessageHandoffOpen:                 "I have passed this conversation to the owner, who will reply here.",
		MessageHandoffClosed:               "The owner has handed the conversation back to me.",
		MessageHandoffTimeoutClosed:        "The owner hasn't answered yet. I'm here again",
		MessageForgetmeConfirm:             "This erases your conversations and data with me. Send /forgetme confirm to proceed.",
		MessageForgetmeDone:                "Your data has been erased.",
		MessageForgetmeStopping:            "Your workflow runs are being stopped. Please send /forgetme confirm again in a minute.",
		MessageUnavailable:                 "This assistant is not available right now.",
		MessagePersonaRetired:              "{persona} is no longer a separate assistant. Aura answers this chat from now on.",
		MessageWorkflowSucceeded:           "Done: " + WorkflowGoalPlaceholder,
		MessageWorkflowFailed:              "Sorry, " + WorkflowGoalPlaceholder + " could not be completed.",
		MessageWorkflowCancelled:           WorkflowGoalPlaceholder + " was cancelled.",
		MessageTurnFailed:                  "Sorry, something went wrong and I could not finish this. Please try again.",
		MessageTurnTimeout:                 "Sorry, this took too long and I had to stop. Please try again, maybe with a smaller request.",
		MessageTurnEmpty:                   "Sorry, I could not put an answer together. Please try again or rephrase.",
		MessageStatusWorking:               "Working…",
		MessageStatusStillWorking:          "Still working…",
		MessageStatusStopped:               "⏹ Stopped",
		MessageButtonStop:                  "Stop",
		MessageCommandNew:                  "Started a new conversation.",
		MessageCommandSessionCurrent:       "This is the current conversation. Send /new to start a fresh one.",
		MessageCommandSessionSwitched:      "Switched to that conversation.",
		MessageCommandStatusPersona:        "Persona: " + PersonaPlaceholder,
		MessageCommandIdle:                 "Nothing is running.",
		MessageCommandStatusRunning:        "Working on a request.",
		MessageCommandStatusRunningQueued:  "Working on a request; " + CountPlaceholder + " more waiting.",
		MessageCommandCancelled:            "Stopped the current request.",
		MessageCommandDenied:               "That command is only available to the owner.",
		MessageCommandGuestsOnly:           "That command is not available to the owner.",
		MessageCommandUnavailable:          "/" + CommandPlaceholder + " only works in the terminal.",
		MessageCommandScope:                "Use /" + CommandPlaceholder + " inside an Aura thread or a DM.",
		MessageSessionNotSwitchable:        "That conversation can't be used here.",
		MessageSkillUnavailable:            "Skill " + SkillPlaceholder + " is not available.",
		MessageCommandFailed:               "/" + CommandPlaceholder + " failed; check aura status.",
		MessageCommandUsage:                "Usage: /" + CommandPlaceholder + " " + UsagePlaceholder,
		MessageCommandUnknown:              "Unknown command. Try /help.",
		MessageCommandHelpHeader:           "Commands:",
		MessageCommandSummaryHelp:          "Show available commands",
		MessageCommandSummaryForgetme:      "Erase your conversations and data with this bot",
		MessageCommandSummaryStatus:        "Show the current conversation status",
		MessageCommandSummarySession:       "Show or switch the current conversation",
		MessageCommandSummaryNew:           "Start a new conversation",
		MessageCommandSummaryCancel:        "Stop the current request",
		MessageCommandSummaryRewind:        "Rewind chat and workspace to a checkpoint",
		MessageCommandSummaryStop:          "Stop everything Aura is doing",
		MessageCommandSummarySkill:         "Activate a skill",
		MessageCommandSummaryFast:          "Force the fast model tier for this turn",
		MessageCommandSummaryDeep:          "Force the deep model tier for this turn",
		MessageCommandSummaryEffort:        "run this turn with a specific reasoning effort",
		MessageCommandSummaryArchive:       "Manage portable canonical archives",
		MessageCommandSummaryMesh:          "Manage multi-node E2EE mesh sync and leader fencing",
		MessageCommandSummaryConstitution:  "Owner constitution and estate",
		MessageCommandSummaryLimits:        "Translate and inspect signed owner limits",
		MessageCommandSummaryAttachments:   "List, read, and share file attachments across owner sessions",
		MessageCommandSummaryBroadcast:     "Inspect and send proactive owner notifications",
		MessageCommandSummaryBrowser:       "Manage pinned headless browser runtime and active session",
		MessageCommandSummaryDesktop:       "Operate virtual or opt-in desktop GUIs safely",
		MessageCommandSummaryCanvas:        "Present, update, list, and dismiss native interactive canvas panels",
		MessageCommandSummaryViews:         "Keep, inspect, renew, and manage saved views",
		MessageCommandSummaryImages:        "Generate, edit, list, and inspect AI-generated image artifacts",
		MessageCommandSummaryCenter:        "Inspect, steer, and cancel Command Center runs",
		MessageCommandSummaryChildren:      "Inspect and manage durable child agent runs",
		MessageCommandSummaryStaff:         "Delegate tasks to specialist personas and manage clarifications",
		MessageCommandSummaryEffects:       "Inspect and resolve durable external effects",
		MessageCommandSummaryEvals:         "Manage and run Aura capability evaluation cases",
		MessageCommandSummaryBenchmarks:    "Capture replay trajectory fixtures and run A/B regression benchmarks",
		MessageCommandSummaryHandoff:       "Inspect, reply to, and release handed-off sessions",
		MessageCommandSummaryCron:          "Manage scheduled recurring jobs",
		MessageCommandSummaryReminder:      "Create one-time and repeating reminders",
		MessageCommandSummaryAutomation:    "Draft schedules and reminders from plain language",
		MessageCommandSummaryKB:            "Manage knowledge collections",
		MessageCommandSummaryLimitations:   "Inspect, report, and triage recorded Aura limitations",
		MessageCommandSummaryMCP:           "Review configured MCP servers and their trust state",
		MessageCommandSummaryMemory:        "Inspect and forget projected session memory",
		MessageCommandSummaryPlugin:        "Install, review and approve plugins",
		MessageCommandSummaryProfile:       "Inspect and manage the learned owner profile",
		MessageCommandSummaryProjects:      "Manage owner projects and attached workspace folders",
		MessageCommandSummaryPurchases:     "Prepare, approve, and reconcile owner purchases",
		MessageCommandSummarySkills:        "Inspect and review agent skills",
		MessageCommandSummaryWorkflow:      "Validate and run declarative workflows",
		MessageCommandSummaryAgents:        "Inspect registered agent definitions",
		MessageCommandSummaryAPIAccess:     "Manage API keys for the HTTP chat channel",
		MessageCommandSummaryBindings:      "Inspect persona channel bindings",
		MessageCommandSummaryGrants:        "Inspect and revoke owner standing grants",
		MessageCommandSummaryInterpreter:   "Manage pinned code interpreter runtimes",
		MessageCommandSummaryModels:        "Inspect model routes and circuit breaker states",
		MessageCommandSummaryOwner:         "Inspect the owner principal and migrate owner keys",
		MessageCommandSummaryPairing:       "Approve and manage DM pairing requests",
		MessageCommandSummaryPersona:       "Inspect personas and run persona evaluations",
		MessageCommandSummaryPrincipal:     "Inspect and erase people who talk to your personas",
		MessageCommandSummaryPrivacy:       "Inspect privacy egress zones and test PII scrubbing",
		MessageCommandSummarySync:          "Synchronize reviewed text assets with a Git remote",
		MessageCommandSummaryUsage:         "Inspect model spend, entries, prices, and reconcile reservations",
		MessageCommandSummaryAura:          "Inspect Aura status, diagnostics, and version",
		MessageCommandSummaryConfig:        "Validate configuration and inspect the config schema",
		MessageCommandSummarySessions:      "Fork, replay, and export durable sessions",
		MessageCommandSummaryStorage:       "Inspect and reconcile local storage",
		MessageCommandSummaryExec:          "Manage auto-approved exec command prefixes",
		MessageCommandSummarySecurity:      "Manage owner approval and sandbox modes",
		MessageCommandSummarySafety:        "Stop or resume Aura across all channels",
		MessageCommandSummaryHooks:         "Inspect and test declarative lifecycle hooks",
		MessageCommandSummaryPlan:          "Plan-then-approve-then-execute mode",
		MessageCommandSummaryTodo:          "Inspect or clear the session todo checklist",
		MessageCommandSummaryProactive:     "Manage proactive checks, briefs, triggers, and budget",
		MessageCommandSummaryGoals:         "Manage lasting owner goals, plans, approval envelopes, and execution status",
		MessageCommandSummaryHome:          "Observe and control allowed Home Assistant devices",
		MessageCommandSummaryAmbient:       "Manage ambient device and spatial nodes, zero-LLM rules, and safe actuation",
		MessageCommandSummaryAvatar:        "Manage per-persona animated avatar presence and likeness consent records",
		MessageCommandSummaryMeetings:      "Consent-first meeting capture, live notes, private Q&A, synthesis, and approved follow-ups",
		MessageCommandSummaryTalk:          "Manage realtime Talk Mode preferences and active voice sessions",
		MessageCommandSummaryTelephony:     "Manage two-direction voice telephony calls, disclosure policies, and live call controls",
		MessageCommandSummaryFederation:    "Manage A2A federation peers and delegated tasks",
		MessageCommandSummaryDelegation:    "Manage delegated agent grants, ephemeral tokens, and signed action receipts",
		MessageCommandSummaryVoice:         "Inspect voice configuration, transcribe audio, synthesize speech, and manage spoken reply preferences",
		MessageCommandSummaryDevices:       "Pair, inspect, rename, grant capabilities, and revoke first-party app devices",
		MessageCommandSummaryNodes:         "Use paired phone and desktop device capabilities",
		MessageCommandSummaryImprove:       "Inspect and control Aura's measured runtime self-improvement loop",
		MessageCommandSummaryReviewer:      "Manage independent action reviewer rules and digests",
		MessageCommandSummaryBot:           "Manage bot versions, tests, and documents",
		MessageApprovalSummary:             PersonaPlaceholder + " wants to " + ActionPlaceholder + ":",
		MessageApprovalActionExec:          "run a command",
		MessageApprovalActionCodeExecute:   "run code",
		MessageApprovalActionWriteFile:     "write a file",
		MessageApprovalActionEditFile:      "edit a file",
		MessageApprovalActionGitHubCreate:  "open a pull request",
		MessageApprovalActionGitHubMerge:   "merge a pull request",
		MessageApprovalActionGitHubComment: "post a comment on GitHub",
		MessageApprovalActionEmailSend:     "send an email",
		MessageApprovalActionBrowserClick:  "click a web page element",
		MessageApprovalActionBrowserFill:   "fill a web page field",
		MessageApprovalActionGeneric:       "use " + ToolPlaceholder,
		MessageApprovalRequestedBy:         "Asked by " + RequesterPlaceholder,
		MessageApprovalWorkflowRun:         "Workflow run " + RunPlaceholder,
		MessageApprovalUntrustedInput:      policy.UntrustedInputNotice,
		MessageButtonApprove:               "Approve",
		MessageButtonReject:                "Reject",
		MessageButtonAllowFor:              "Allow for " + DurationPlaceholder,
		MessageButtonAlwaysAllow:           "Always allow " + ScopePlaceholder,
		MessageDurationDays:                NumberPlaceholder + " days",
		MessageDurationDay:                 "1 day",
		MessageDurationHours:               NumberPlaceholder + " hours",
		MessageCardApproved:                "✅ Approved · " + TimePlaceholder,
		MessageCardApprovedRun:             "✅ Approved · run " + RunPlaceholder + " · " + DateTimePlaceholder,
		MessageCardAllowedFor:              "✅ Allowed for " + DurationPlaceholder + " · " + TimePlaceholder,
		MessageCardAllowedScoped:           "✅ Always allowed (" + ScopePlaceholder + ") · " + TimePlaceholder,
		MessageCardRejected:                "❌ Rejected · " + TimePlaceholder,
		MessageCardExpired:                 "⌛ Expired · " + TimePlaceholder,
		MessageCardCancelled:               "⏹ Cancelled · " + TimePlaceholder,
		MessageCardUndecided:               "⚠️ Could not be decided · " + DateTimePlaceholder,
		MessageCardViaSurface:              "via " + SurfacePlaceholder,
		MessageProposalSummary:             PersonaPlaceholder + " proposes a workflow (" + IDPlaceholder + "):",
		MessageProposalTooLong:             "Workflow proposal " + IDPlaceholder + " is too long for a card. Review it with " + CommandPlaceholder + " and approve it there.",
	},
	MessageLanguageID: {
		MessagePairingCode:                 "Untuk ngobrol denganku, minta pemilik menyetujui kode pairing ini: " + PairingCodePlaceholder,
		MessagePairingPending:              "Permintaan pairing sudah menunggu. Tunggu pemilik, ya.",
		MessagePairingLocked:               "Terlalu banyak percobaan pairing. Coba lagi nanti.",
		MessagePairingAskedOwner:           "Aku sudah menanyakan pemilik. Kamu akan mendapat jawaban di sini.",
		MessageWaitingForOwner:             "Sebentar, aku tanya pemilik dulu.",
		MessageApprovalTimeout:             "Pemilik belum menjawab, jadi permintaan ini dibatalkan. Coba lagi nanti.",
		MessageApprovalDenied:              "Pemilik menolak permintaan ini.",
		MessageBudgetExhausted:             "Kuota harianmu sudah habis. Coba lagi besok.",
		MessageRateLimited:                 "Pesannya terlalu cepat. Tunggu sebentar, ya.",
		MessageNotPermitted:                "Itu tidak tersedia di sini.",
		MessageHandoffOpen:                 "Percakapan ini sudah kuteruskan ke pemilik, nanti pemilik yang membalas di sini.",
		MessageHandoffClosed:               "Pemilik sudah menyerahkan percakapan ini kembali kepadaku.",
		MessageHandoffTimeoutClosed:        "Pemilik belum membalas. Aku kembali di sini.",
		MessageForgetmeConfirm:             "Ini akan menghapus percakapan dan datamu bersamaku. Kirim /forgetme confirm untuk lanjut.",
		MessageForgetmeDone:                "Datamu sudah dihapus.",
		MessageForgetmeStopping:            "Workflow-mu sedang dihentikan. Kirim /forgetme confirm lagi sebentar lagi.",
		MessageUnavailable:                 "Asisten ini sedang tidak tersedia.",
		MessagePersonaRetired:              "{persona} bukan lagi asisten tersendiri. Mulai sekarang Aura yang menjawab chat ini.",
		MessageWorkflowSucceeded:           "Selesai: " + WorkflowGoalPlaceholder,
		MessageWorkflowFailed:              "Maaf, " + WorkflowGoalPlaceholder + " tidak bisa diselesaikan.",
		MessageWorkflowCancelled:           WorkflowGoalPlaceholder + " dibatalkan.",
		MessageTurnFailed:                  "Maaf, ada yang salah dan aku tidak bisa menyelesaikannya. Coba lagi, ya.",
		MessageTurnTimeout:                 "Maaf, ini terlalu lama jadi aku hentikan. Coba lagi, mungkin dengan permintaan yang lebih kecil.",
		MessageTurnEmpty:                   "Maaf, aku belum bisa menyusun jawabannya. Coba lagi atau ulangi dengan kata lain.",
		MessageStatusWorking:               "Sedang mengerjakan…",
		MessageStatusStillWorking:          "Masih mengerjakan…",
		MessageStatusStopped:               "⏹ Dihentikan",
		MessageButtonStop:                  "Hentikan",
		MessageCommandNew:                  "Percakapan baru dimulai.",
		MessageCommandSessionCurrent:       "Ini percakapan yang sedang aktif. Kirim /new untuk mulai yang baru.",
		MessageCommandSessionSwitched:      "Sudah pindah ke percakapan itu.",
		MessageCommandStatusPersona:        "Persona: " + PersonaPlaceholder,
		MessageCommandIdle:                 "Tidak ada yang sedang berjalan.",
		MessageCommandStatusRunning:        "Sedang mengerjakan permintaan.",
		MessageCommandStatusRunningQueued:  "Sedang mengerjakan permintaan; " + CountPlaceholder + " lagi menunggu.",
		MessageCommandCancelled:            "Permintaan yang berjalan dihentikan.",
		MessageCommandDenied:               "Perintah itu hanya untuk pemilik.",
		MessageCommandGuestsOnly:           "Perintah itu tidak tersedia untuk pemilik.",
		MessageCommandUnavailable:          "/" + CommandPlaceholder + " hanya bisa dipakai di terminal.",
		MessageCommandScope:                "Pakai /" + CommandPlaceholder + " di dalam thread Aura atau DM.",
		MessageSessionNotSwitchable:        "Percakapan itu tidak bisa dipakai di sini.",
		MessageSkillUnavailable:            "Skill " + SkillPlaceholder + " tidak tersedia.",
		MessageCommandFailed:               "/" + CommandPlaceholder + " gagal; cek aura status.",
		MessageCommandUsage:                "Cara pakai: /" + CommandPlaceholder + " " + UsagePlaceholder,
		MessageCommandUnknown:              "Perintah tidak dikenal. Coba /help.",
		MessageCommandHelpHeader:           "Perintah:",
		MessageCommandSummaryHelp:          "Tampilkan daftar perintah",
		MessageCommandSummaryForgetme:      "Hapus percakapan dan datamu dengan bot ini",
		MessageCommandSummaryStatus:        "Tampilkan status percakapan saat ini",
		MessageCommandSummarySession:       "Tampilkan atau ganti percakapan saat ini",
		MessageCommandSummaryNew:           "Mulai percakapan baru",
		MessageCommandSummaryCancel:        "Hentikan permintaan yang berjalan",
		MessageCommandSummaryRewind:        "Kembalikan percakapan dan workspace ke checkpoint",
		MessageCommandSummaryStop:          "Hentikan semua yang sedang dikerjakan Aura",
		MessageCommandSummarySkill:         "Aktifkan skill",
		MessageCommandSummaryFast:          "Gunakan tier model cepat untuk giliran ini",
		MessageCommandSummaryDeep:          "Gunakan tier model mendalam untuk giliran ini",
		MessageCommandSummaryEffort:        "jalankan giliran ini dengan tingkat penalaran tertentu",
		MessageCommandSummaryArchive:       "Kelola arsip memori kanonik",
		MessageCommandSummaryMesh:          "Kelola sinkronisasi mesh E2EE multi-node dan fencing pemimpin",
		MessageCommandSummaryConstitution:  "Konstitusi pemilik dan warisan digital",
		MessageCommandSummaryLimits:        "Terjemahkan dan periksa batas pemilik yang ditandatangani",
		MessageCommandSummaryAttachments:   "Lihat, baca, dan bagikan lampiran file antar sesi pemilik",
		MessageCommandSummaryBroadcast:     "Periksa dan kirim notifikasi proaktif pemilik",
		MessageCommandSummaryBrowser:       "Kelola runtime browser headless dan sesi aktif",
		MessageCommandSummaryDesktop:       "Operasikan GUI desktop virtual atau opt-in secara aman",
		MessageCommandSummaryCanvas:        "Tampilkan, perbarui, lihat, dan tutup panel kanvas interaktif native",
		MessageCommandSummaryViews:         "Simpan, periksa, perbarui, dan kelola tampilan tersimpan",
		MessageCommandSummaryImages:        "Buat, edit, lihat daftar, dan periksa artefak gambar buatan AI",
		MessageCommandSummaryCenter:        "Periksa, arahkan, dan batalkan run Command Center",
		MessageCommandSummaryChildren:      "Periksa dan kelola run child agent",
		MessageCommandSummaryStaff:         "Delegasikan tugas ke persona spesialis dan kelola klarifikasi",
		MessageCommandSummaryEffects:       "Periksa dan selesaikan efek eksternal",
		MessageCommandSummaryEvals:         "Kelola dan jalankan evaluasi kapabilitas Aura",
		MessageCommandSummaryBenchmarks:    "Tangkap fixture replay trajektori dan jalankan tolok ukur regresi A/B",
		MessageCommandSummaryHandoff:       "Periksa, balas, dan lepaskan percakapan handoff",
		MessageCommandSummaryCron:          "Kelola tugas terjadwal berulang",
		MessageCommandSummaryReminder:      "Buat pengingat sekali jalan dan berulang",
		MessageCommandSummaryAutomation:    "Susun jadwal dan pengingat dari bahasa sehari-hari",
		MessageCommandSummaryKB:            "Kelola koleksi pengetahuan",
		MessageCommandSummaryLimitations:   "Periksa, laporkan, dan triase keterbatasan Aura yang tercatat",
		MessageCommandSummaryMCP:           "Tinjau server MCP dan status kepercayaannya",
		MessageCommandSummaryMemory:        "Periksa dan hapus memori percakapan",
		MessageCommandSummaryPlugin:        "Pasang, tinjau, dan setujui plugin",
		MessageCommandSummaryProfile:       "Periksa dan kelola profil pemilik",
		MessageCommandSummaryPurchases:     "Siapkan, setujui, dan rekonsiliasi pembelian pemilik",
		MessageCommandSummarySkills:        "Periksa dan tinjau skill agen",
		MessageCommandSummaryWorkflow:      "Validasi dan jalankan workflow deklaratif",
		MessageCommandSummaryAgents:        "Periksa definisi agen yang terdaftar",
		MessageCommandSummaryAPIAccess:     "Kelola kunci API untuk kanal HTTP chat",
		MessageCommandSummaryBindings:      "Periksa binding kanal persona",
		MessageCommandSummaryGrants:        "Periksa dan cabut izin tetap pemilik",
		MessageCommandSummaryInterpreter:   "Kelola runtime interpreter kode",
		MessageCommandSummaryModels:        "Periksa rute model dan status circuit breaker",
		MessageCommandSummaryOwner:         "Periksa principal pemilik dan migrasi kunci pemilik",
		MessageCommandSummaryPairing:       "Setujui dan kelola permintaan pairing DM",
		MessageCommandSummaryPersona:       "Periksa persona dan jalankan evaluasi persona",
		MessageCommandSummaryPrincipal:     "Periksa dan hapus data pengguna yang berbicara dengan persona",
		MessageCommandSummaryPrivacy:       "Periksa zona egress privasi dan uji penyaringan PII",
		MessageCommandSummarySync:          "Sinkronkan aset teks yang ditinjau dengan Git remote",
		MessageCommandSummaryUsage:         "Periksa penggunaan model, biaya, harga, dan rekonsiliasi reservasi",
		MessageCommandSummaryAura:          "Periksa status, diagnostik, dan versi Aura",
		MessageCommandSummaryConfig:        "Validasi konfigurasi dan periksa skema konfigurasi",
		MessageCommandSummarySessions:      "Cabangkan, putar ulang, dan ekspor sesi",
		MessageCommandSummaryStorage:       "Periksa dan rekonsiliasi penyimpanan lokal",
		MessageCommandSummaryExec:          "Kelola awalan perintah exec yang disetujui otomatis",
		MessageCommandSummarySecurity:      "Kelola mode persetujuan dan sandbox pemilik",
		MessageCommandSummarySafety:        "Hentikan atau lanjutkan Aura di semua kanal",
		MessageCommandSummaryHooks:         "Periksa dan uji hook siklus hidup deklaratif",
		MessageCommandSummaryPlan:          "Mode rencana, persetujuan, lalu eksekusi bertahap",
		MessageCommandSummaryTodo:          "Lihat atau bersihkan daftar todo sesi aktif",
		MessageCommandSummaryProactive:     "Kelola pemeriksaan proaktif, ringkasan, pemicu, dan anggaran",
		MessageCommandSummaryGoals:         "Kelola tujuan jangka panjang, rencana, amplop persetujuan, dan status eksekusi",
		MessageCommandSummaryHome:          "Pantau dan kendalikan perangkat Home Assistant yang diizinkan",
		MessageCommandSummaryAmbient:       "Kelola node perangkat dan spasial ambien, aturan tanpa LLM, dan aktuasi aman",
		MessageCommandSummaryAvatar:        "Kelola kehadiran avatar animasi per persona dan catatan persetujuan kemiripan",
		MessageCommandSummaryMeetings:      "Rekam rapat berbasis persetujuan, catatan langsung, tanya jawab privat, ringkasan, dan tindak lanjut disetujui",
		MessageCommandSummaryTalk:          "Kelola preferensi Talk Mode real-time dan sesi suara aktif",
		MessageCommandSummaryTelephony:     "Kelola panggilan telepon suara dua arah, kebijakan pengungkapan AI, dan kontrol panggilan langsung",
		MessageCommandSummaryFederation:    "Kelola peer federasi A2A dan tugas yang didelegasikan",
		MessageCommandSummaryDelegation:    "Kelola izin delegasi agen, token sementara, dan tanda terima tindakan bertanda tangan",
		MessageCommandSummaryVoice:         "Lihat konfigurasi suara, transkripsi audio, sintesis ucapan, dan atur preferensi balasan suara",
		MessageCommandSummaryDevices:       "Pasangkan, periksa, ubah nama, beri izin, dan cabut perangkat aplikasi pihak pertama",
		MessageCommandSummaryNodes:         "Gunakan kapabilitas perangkat ponsel dan desktop yang terpasang",
		MessageCommandSummaryImprove:       "Periksa dan kendalikan loop self-improvement runtime terukur Aura",
		MessageCommandSummaryProjects:      "Kelola proyek pemilik dan folder ruang kerja yang terpasang",
		MessageCommandSummaryReviewer:      "Kelola aturan dan ringkasan peninjau aksi independen",
		MessageCommandSummaryBot:           "Kelola versi, pengujian, dan dokumen bot",
		MessageApprovalSummary:             PersonaPlaceholder + " mau " + ActionPlaceholder + ":",
		MessageApprovalActionExec:          "menjalankan perintah",
		MessageApprovalActionCodeExecute:   "menjalankan kode",
		MessageApprovalActionWriteFile:     "menulis file",
		MessageApprovalActionEditFile:      "mengedit file",
		MessageApprovalActionGitHubCreate:  "membuat pull request",
		MessageApprovalActionGitHubMerge:   "menggabungkan pull request",
		MessageApprovalActionGitHubComment: "mengirim komentar di GitHub",
		MessageApprovalActionEmailSend:     "mengirim email",
		MessageApprovalActionBrowserClick:  "mengklik elemen halaman web",
		MessageApprovalActionBrowserFill:   "mengisi kolom halaman web",
		MessageApprovalActionGeneric:       "memakai " + ToolPlaceholder,
		MessageApprovalRequestedBy:         "Diminta oleh " + RequesterPlaceholder,
		MessageApprovalWorkflowRun:         "Workflow run " + RunPlaceholder,
		MessageApprovalUntrustedInput:      "input tidak tepercaya: isi dari luar kendalimu membentuk permintaan ini, jadi hanya bisa disetujui sekali",
		MessageButtonApprove:               "Izinkan",
		MessageButtonReject:                "Tolak",
		MessageButtonAllowFor:              "Izinkan " + DurationPlaceholder,
		MessageButtonAlwaysAllow:           "Selalu izinkan " + ScopePlaceholder,
		MessageDurationDays:                NumberPlaceholder + " hari",
		MessageDurationDay:                 "1 hari",
		MessageDurationHours:               NumberPlaceholder + " jam",
		MessageCardApproved:                "✅ Diizinkan · " + TimePlaceholder,
		MessageCardApprovedRun:             "✅ Disetujui · run " + RunPlaceholder + " · " + DateTimePlaceholder,
		MessageCardAllowedFor:              "✅ Diizinkan " + DurationPlaceholder + " · " + TimePlaceholder,
		MessageCardAllowedScoped:           "✅ Selalu diizinkan (" + ScopePlaceholder + ") · " + TimePlaceholder,
		MessageCardRejected:                "❌ Ditolak · " + TimePlaceholder,
		MessageCardExpired:                 "⌛ Kedaluwarsa · " + TimePlaceholder,
		MessageCardCancelled:               "⏹ Dibatalkan · " + TimePlaceholder,
		MessageCardUndecided:               "⚠️ Tidak bisa diputuskan · " + DateTimePlaceholder,
		MessageCardViaSurface:              "melalui " + SurfacePlaceholder,
		MessageProposalSummary:             PersonaPlaceholder + " mengusulkan workflow (" + IDPlaceholder + "):",
		MessageProposalTooLong:             "Usulan workflow " + IDPlaceholder + " terlalu panjang untuk kartu. Periksa dengan " + CommandPlaceholder + " lalu setujui di sana.",
	},
}

func DefaultMessage(key string) string {
	return messageBundles[DefaultMessageLanguage][key]
}

func IsBundleOnlyMessage(key string) bool {
	return bundleOnlyMessages[key]
}

func CommandSummaryKey(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	return commandSummaryKeyPrefix + strings.ReplaceAll(strings.ToLower(trimmed), "-", "_")
}

func IsCommandSummaryMessage(key string) bool {
	return strings.HasPrefix(key, commandSummaryKeyPrefix) && len(key) > len(commandSummaryKeyPrefix)
}

func PersonaMessageDefaults() map[string]string {
	return maps.Clone(messageBundles[DefaultMessageLanguage])
}

func MessagePlaceholders(key string) []string {
	return slices.Clone(messagePlaceholders[key])
}

func selectMessageBundle(raw string) (bundle map[string]string, fallback string) {
	if raw == "" {
		return messageBundles[DefaultMessageLanguage], ""
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return messageBundles[DefaultMessageLanguage], raw
	}
	_, idx, conf := bundleMatcher.Match(tag)
	if (conf == language.Exact || conf == language.High) && sameBaseLanguage(tag, supportedBundleTags[idx]) {
		return messageBundles[supportedBundleKeys[idx]], ""
	}
	return messageBundles[DefaultMessageLanguage], tag.String()
}

func sameBaseLanguage(tag, candidate language.Tag) bool {
	base, conf := tag.Base()
	if conf != language.Exact {
		return false
	}
	wantBase, _ := candidate.Base()
	return base == wantBase
}

func validateMessagePlaceholders(key, value string) error {
	required := messagePlaceholders[key]
	for _, placeholder := range required {
		if !strings.Contains(value, placeholder) {
			return fault.New(ErrorCodePersonaInvalid, "must contain "+placeholder)
		}
	}
	for _, found := range placeholderPattern.FindAllString(value, -1) {
		if !slices.Contains(required, found) {
			return fault.New(ErrorCodePersonaInvalid, "must not contain "+found)
		}
	}
	return nil
}
