package config

import (
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/anggasct/aura/internal/channels/slack"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/modules/archive"
	"github.com/anggasct/aura/internal/modules/knowledge"
	"github.com/anggasct/aura/internal/modules/mcp"
	"github.com/anggasct/aura/internal/modules/meetings"
	"github.com/anggasct/aura/internal/modules/mesh"
	"github.com/anggasct/aura/internal/modules/proactive"
	"github.com/anggasct/aura/internal/modules/search"
	"github.com/anggasct/aura/internal/modules/selfimprove"
	auraagent "github.com/anggasct/aura/internal/platform/agent"
	"github.com/anggasct/aura/internal/platform/hooks"
	"github.com/anggasct/aura/internal/platform/model"
	"github.com/anggasct/aura/internal/platform/privacy"
	"github.com/anggasct/aura/internal/platform/security"
	"github.com/anggasct/aura/internal/platform/speech"
	"github.com/anggasct/aura/internal/platform/trigger"
	"github.com/anggasct/aura/internal/platform/turn"
	runtimeingress "github.com/anggasct/aura/internal/platform/turn/ingress"
)

type schemaEnrichment struct {
	Label  string
	Help   string
	Unit   string
	Widget string
	Order  int
	Enum   []string
	Min    *float64
	Max    *float64
}

func numPtr(v float64) *float64 {
	return &v
}

func allModelProtocols() []string {
	out := slices.Concat(model.ProtocolNames(), model.ImageProtocolNames())
	return out
}

func selfImproveAllZoneLevels() []string {
	return []string{
		selfimprove.LevelOff,
		selfimprove.LevelProposeOnly,
		selfimprove.LevelBuildAndApprove,
		selfimprove.LevelAutoIfProven,
	}
}

func selfImproveConfigZoneLevels() []string {
	return []string{
		selfimprove.LevelOff,
		selfimprove.LevelProposeOnly,
	}
}

func effortLevels() []string {
	return []string{
		"auto",
		string(runtimeingress.EffortOff),
		string(runtimeingress.EffortLow),
		string(runtimeingress.EffortMedium),
		string(runtimeingress.EffortHigh),
		string(runtimeingress.EffortMax),
	}
}

func privacyModes() []string {
	return []string{
		string(privacy.ModeHybrid),
		string(privacy.ModeScrubCloud),
		string(privacy.ModeLocalOnly),
	}
}

func privacyClasses() []string {
	return []string{
		privacy.ClassEmail,
		privacy.ClassPhone,
		privacy.ClassCard,
		privacy.ClassIBAN,
		privacy.ClassNationalID,
	}
}

func proactiveSources() []string {
	return []string{
		proactive.SourceApprovals,
		proactive.SourceWorkflows,
		proactive.SourceSchedule,
		proactive.SourceEmail,
		proactive.SourceWeb,
		proactive.SourceMCP,
		proactive.SourceGoals,
		proactive.SourcePersonal,
		proactive.SourceNodes,
		proactive.SourceSmartHome,
	}
}

func schemaEnrichmentRegistry() map[string]schemaEnrichment {
	return map[string]schemaEnrichment{
		"models":                 {Label: "Models", Help: "Model definitions, provider presets, adaptive routing, and request timeouts.", Order: 10},
		"model_routes":           {Label: "Model Routes", Help: "Named fallback chains, circuit thresholds, and retry budgets for model calls. Bind the auxiliary route to a fast, non-reasoning model for background summarization and compaction.", Order: 11},
		"usage":                  {Label: "Usage & Budgets", Help: "Currency and daily/monthly spend caps across primary and background pools.", Order: 12},
		"agents":                 {Label: "Personas", Help: "Persona definitions, model routes, soul prompts, tool scopes, and limits.", Order: 20},
		"bindings":               {Label: "Channel Bindings", Help: "Route specific Discord, Telegram, or Email conversations to named personas.", Order: 21},
		"staff":                  {Label: "Persona Delegation", Help: "Parallel persona delegation limits, clarification timeouts, and default token budgets.", Order: 22},
		"children":               {Label: "Background Worker Limits", Help: "Internal worker concurrency, nesting depth, and timeout caps shared by delegated personas and Command Center.", Order: 23},
		"command_center":         {Label: "Command Center", Help: "Coordinated multi-worker run limits, cost caps, verification rounds, and retention.", Order: 24},
		"channels":               {Label: "Channels", Help: "Messaging transports: Discord, Telegram, Slack, Matrix, Email, App, and HTTP.", Order: 30},
		"self_improvement":       {Label: "Self-Improvement", Help: "Autonomous improvement cycles, per-zone autonomy levels, budgets, and benchmark gate.", Order: 40},
		"limitations":            {Label: "Limitations & Evals", Help: "Limitation reporting limits, capability evaluation settings, and benchmark gates.", Order: 41},
		"owner":                  {Label: "Owner Profile", Help: "Owner identity, preferred name, timezone, language, and standing preferences.", Order: 50},
		"memory":                 {Label: "Memory", Help: "Long-term memory recall budgets, TTLs, and background consolidation.", Order: 51},
		"profile":                {Label: "User Profile", Help: "Structured fact extraction, confidence decay, and context injection limits.", Order: 52},
		"context":                {Label: "Context Compaction", Help: "Conversation window management, micro-compaction, and automatic summarization.", Order: 53},
		"knowledge":              {Label: "Knowledge & Embeddings", Help: "Knowledge base context mode, embedding model configuration, and reranking.", Order: 54},
		"skills":                 {Label: "Skills", Help: "Skill roots, automatic selection, token budgets, and quarantine retention.", Order: 55},
		"plan":                   {Label: "Execution Plans", Help: "Multi-step planning limits and plan approval expiration.", Order: 56},
		"speech":                 {Label: "Speech (STT & TTS)", Help: "Speech-to-text, text-to-speech, voice notes, and Discord live voice settings.", Order: 60},
		"talk":                   {Label: "Live Talk", Help: "Realtime duplex voice and vision session adapters and cost limits.", Order: 61},
		"vision":                 {Label: "Vision", Help: "Inbound image decoding limits, detail level, and metadata stripping.", Order: 62},
		"image_generation":       {Label: "Image Generation", Help: "Image synthesis routing, quality defaults, daily quotas, and C2PA preservation.", Order: 63},
		"meetings":               {Label: "Meetings", Help: "Meeting transcription, jurisdiction consent mode, retention, and cost caps.", Order: 64},
		"telephony":              {Label: "Telephony", Help: "Voice call provider integration, call duration/budget caps, and number blocks.", Order: 65},
		"tools":                  {Label: "Tools", Help: "Shell execution, web search, fetch, git, checkpoints, and read cache.", Order: 70},
		"workflows":              {Label: "Workflows", Help: "Workflow definitions directory, step concurrency, timeouts, and generated limits.", Order: 71},
		"mcp":                    {Label: "MCP Clients", Help: "External Model Context Protocol servers, transports, OAuth/static auth, and circuits.", Order: 72},
		"mcp_server":             {Label: "MCP Server", Help: "Expose selected Aura operations over MCP stdio or HTTP.", Order: 73},
		"federation":             {Label: "Federation (A2A)", Help: "Agent-to-Agent client/server enablement, payload caps, and task timeouts.", Order: 74},
		"plugins":                {Label: "Plugins", Help: "Desired connector plugins and plugin hot-reload polling intervals.", Order: 75},
		"registry":               {Label: "Plugin Registry", Help: "Signed plugin index URL, trusted public keys, and archive download caps.", Order: 76},
		"interpreter":            {Label: "Code Interpreter", Help: "Sandboxed code execution timeouts, memory/process caps, and output limits.", Order: 80},
		"browser":                {Label: "Browser Sandbox", Help: "Headless browser isolation, allowed ports, MIME filters, and resource caps.", Order: 81},
		"desktop":                {Label: "Desktop Control", Help: "Virtual and live-node desktop automation, perception limits, preview FPS, and safety caps.", Order: 82},
		"lsp":                    {Label: "Language Servers (LSP)", Help: "Code intelligence server profiles, binary checksums, and request timeouts.", Order: 83},
		"code_mode":              {Label: "Code Mode", Help: "Sandboxed programmatic tool-batch execution caps and memory/process limits.", Order: 84},
		"broadcast":              {Label: "Broadcast & Quiet Hours", Help: "Notification destinations, fallbacks, quiet hours, and digest limits.", Order: 90},
		"proactive":              {Label: "Proactive Monitor", Help: "Background check cadence, morning/evening briefs, sources, and alert thresholds.", Order: 91},
		"scheduler":              {Label: "Scheduler", Help: "Cron/scheduled job engine timezone, catch-up grace window, and retention.", Order: 92},
		"goals":                  {Label: "Goals", Help: "Long-horizon goal tracking cadence, active caps, and per-goal budgets.", Order: 93},
		"security":               {Label: "Security", Help: "Tool approval mode and OS sandbox enforcement policy.", Order: 100},
		"reviewer":               {Label: "Action Reviewer", Help: "Automated zero-tool approval reviewer, advisory mode, daily digest, and budgets.", Order: 101},
		"access":                 {Label: "Access & Principal Budgets", Help: "Standing grant TTL, approval timeouts, and trusted/public rate budgets.", Order: 102},
		"capabilities":           {Label: "Capabilities", Help: "Explicitly enabled host capabilities unlocked for Aura tools.", Order: 103},
		"capabilities.enabled":   {Label: "Enabled Capabilities", Help: "Select which compiled host capabilities Aura may use.", Order: 1},
		"capabilities.enabled[]": {Label: "Capability", Help: "Compiled host capability name.", Enum: builtinCapabilityNames()},
		"delegation":             {Label: "Delegation Tokens", Help: "Scoped delegation token TTLs, depth limits, signing algorithm, and key rotation.", Order: 104},
		"constitution":           {Label: "Constitution", Help: "Cryptographically anchored owner constitution and dead-man switch grace period.", Order: 105},
		"hooks":                  {Label: "Policy Hooks", Help: "Pre/post tool use and stop guardrails or verified hook scripts.", Order: 106},
		"purchases":              {Label: "Purchases", Help: "Virtual-card purchase limits, issuer provider, biometric approval, and TTLs.", Order: 107},
		"nodes":                  {Label: "Companion Nodes", Help: "Paired companion node command timeouts, media limits, and event retention.", Order: 110},
		"ambient":                {Label: "Ambient Sensing", Help: "Ambient node event ingestion rates, payload limits, and actuation timeouts.", Order: 111},
		"canvas":                 {Label: "Canvas & A2UI", Help: "Interactive canvas blueprint caps and MCP Apps HTML limits.", Order: 112},
		"smarthome":              {Label: "Smart Home", Help: "Home Assistant endpoint, credentials, comfort range, and rate limits.", Order: 113},
		"privacy":                {Label: "Privacy & PII Scrubbing", Help: "Cloud egress PII scrubbing, local NER entity extraction, and custom redact terms.", Order: 120},
		"mesh":                   {Label: "Sync Mesh", Help: "End-to-end encrypted multi-node mesh role, relay URL, and clock-skew bounds.", Order: 121},
		"archive":                {Label: "Encrypted Archive", Help: "Encrypted backup archive directory, chunk size, signing/encryption algorithms, and keys.", Order: 122},
		"sync":                   {Label: "Git Sync", Help: "Periodic git synchronization for skills and config templates.", Order: 123},
		"logging":                {Label: "Logging", Help: "Live daemon log verbosity level and output encoding format.", Order: 130},
		"resilience":             {Label: "Resilience", Help: "Transient tool retry backoff, dependency circuit defaults, and quarantine alerts.", Order: 131},
		"terminal":               {Label: "Terminal TUI", Help: "Interactive terminal refresh rate, input limits, and approval handling.", Order: 132},
		"health":                 {Label: "Health & Probes", Help: "Health probe listener, check cadence, disk thresholds, and backup freshness alerts.", Order: 133},
		"diagnostics":            {Label: "Client Diagnostics", Help: "Self-hosted client crash intake, retention limits, and optional GlitchTip/Sentry forwarding.", Order: 134},
		"telemetry":              {Label: "Telemetry (OTel)", Help: "OpenTelemetry exporter, endpoint, sampling ratio, and queue sizing.", Order: 135},
		"server":                 {Label: "HTTP Server", Help: "Core daemon HTTP bind host and port.", Order: 136},
		"webhook":                {Label: "Webhooks", Help: "Inbound signed webhook listener, keys, replay protection, and trigger routes.", Order: 137},
		"runtime":                {Label: "Turn Runtime", Help: "Turn concurrency, delivery mode, loop guards, and shutdown timeouts.", Order: 140},
		"replay":                 {Label: "Turn Replay", Help: "Deterministic turn replay capture caps and transcript limits.", Order: 141},
		"storage":                {Label: "Storage & Backups", Help: "SQLite connection settings, artifact quota, and automated backup schedule.", Order: 142},
		"version":                {Label: "Schema Version", Help: "Bootstrap configuration schema version (read-only).", Order: 900},
		"config_mode":            {Label: "Config Mode", Help: "Bootstrap ownership mode: ui or gitops_locked (read-only).", Order: 901, Enum: []string{ConfigModeUI, ConfigModeGitOpsLocked}},
		"master_key_ref":         {Label: "Master Key Ref", Help: "Bootstrap KEK reference for encrypting the secret vault (read-only).", Order: 902},
		"bootstrap_listen":       {Label: "Bootstrap Listen", Help: "Bootstrap network bind address used during unclaimed setup (read-only).", Order: 903},

		"self_improvement.enabled":                     {Label: "Enable Self-Improvement", Help: "Run scheduled proposal and curation cycles automatically.", Order: 1},
		"self_improvement.benchmark_gate_enabled":      {Label: "Benchmark Gate", Help: "Require A/B benchmark verification before promoting proposals.", Order: 2},
		"self_improvement.zones":                       {Label: "Autonomy Zones", Help: "Per-zone autonomy level controlling whether proposals require approval or auto-promote when proven.", Order: 3},
		"self_improvement.zones.skills":                {Label: "Skills Zone", Help: "Autonomy level for creating and updating skills.", Order: 1, Enum: selfImproveAllZoneLevels()},
		"self_improvement.zones.routines":              {Label: "Routines Zone", Help: "Autonomy level for creating and updating workflow routines.", Order: 2, Enum: selfImproveAllZoneLevels()},
		"self_improvement.zones.instructions":          {Label: "Instructions Zone", Help: "Autonomy level for persona instruction overlays.", Order: 3, Enum: selfImproveAllZoneLevels()},
		"self_improvement.zones.curation":              {Label: "Curation Zone", Help: "Autonomy level for retiring stale skills and routines.", Order: 4, Enum: selfImproveAllZoneLevels()},
		"self_improvement.zones.configuration":         {Label: "Configuration Zone", Help: "Autonomy level for config patch proposals (hard-capped at propose_only).", Order: 5, Enum: selfImproveConfigZoneLevels()},
		"self_improvement.max_proposals_per_cycle":     {Label: "Max Proposals / Cycle", Help: "Maximum proposals generated in a single improvement cycle.", Order: 4, Min: numPtr(1), Max: numPtr(5)},
		"self_improvement.per_proposal_budget_micros":  {Label: "Per-Proposal Budget", Help: "Maximum USD budget spent proving and reviewing a single proposal ($0.05 to $5.00).", Unit: "usd_micros", Widget: "usd_micros", Order: 5, Min: numPtr(50000), Max: numPtr(5000000)},
		"self_improvement.cycle_interval":              {Label: "Proposal Cycle Interval", Help: "How often to scan open limitations for new proposals (5m to 168h).", Order: 6},
		"self_improvement.curation_interval":           {Label: "Curation Interval", Help: "How often to audit stale skills and routines (1h to 720h).", Order: 7},
		"self_improvement.pass_interval":               {Label: "Scheduler Pass Interval", Help: "Background tick cadence for expiry sweeps and cycle checks (30s to 1h).", Order: 8},
		"self_improvement.approval_ttl":                {Label: "Approval TTL", Help: "How long pending proposal approval cards stay open before expiring (1h to 720h).", Order: 9},
		"self_improvement.proposer_model_route":        {Label: "Proposer Model Route", Help: "Optional model route for drafting improvement proposals.", Widget: "model_route", Order: 10},
		"self_improvement.reviewer_model_route":        {Label: "Reviewer Model Route", Help: "Optional model route for independent proposal review.", Widget: "model_route", Order: 11},
		"self_improvement.destination_alias":           {Label: "Notification Destination", Help: "Broadcast destination alias for self-improvement notices.", Widget: "broadcast_alias", Order: 12},
		"self_improvement.stale_skill_days":            {Label: "Stale Skill Days", Help: "Days of inactivity before a skill becomes eligible for curation.", Unit: "days", Order: 13, Min: numPtr(7), Max: numPtr(365)},
		"self_improvement.stale_routine_days":          {Label: "Stale Routine Days", Help: "Days of inactivity before a routine becomes eligible for curation.", Unit: "days", Order: 14, Min: numPtr(7), Max: numPtr(365)},
		"self_improvement.reject_cooldown_occurrences": {Label: "Reject Cooldown Occurrences", Help: "New limitation occurrences required before re-proposing a rejected idea.", Order: 15, Min: numPtr(1), Max: numPtr(1000)},
		"self_improvement.log_retention":               {Label: "Cycle Log Retention", Help: "How long self-improvement cycle logs are retained.", Order: 16},

		"security.approval_mode": {Label: "Approval Mode", Help: "Controls which tool executions require owner approval.", Order: 1, Enum: []string{string(security.ApprovalModeStrict), string(security.ApprovalModeAutoSafe), string(security.ApprovalModeBypass)}},
		"security.sandbox_mode":  {Label: "Sandbox Mode", Help: "OS-level filesystem and process confinement mode.", Order: 2, Enum: []string{string(security.SandboxModeEnforce), string(security.SandboxModeNone)}},

		"logging.level":  {Label: "Log Level", Help: "Minimum severity emitted to daemon logs.", Order: 1, Enum: []string{"debug", "info", "warn", "error"}},
		"logging.format": {Label: "Log Format", Help: "Structured JSON or human-readable text log encoding.", Order: 2, Enum: []string{"text", "json"}},

		"diagnostics.enabled":        {Label: "Enable Diagnostics", Help: "Accept scrubbed client crash and error reports from paired owner devices.", Order: 1},
		"diagnostics.retention_days": {Label: "Retention Days", Help: "Days to retain client error groups and sample events before pruning.", Unit: "days", Order: 2, Min: numPtr(1), Max: numPtr(365)},
		"diagnostics.max_groups":     {Label: "Max Error Groups", Help: "Maximum deduplicated client error groups retained in SQLite.", Order: 3, Min: numPtr(50), Max: numPtr(2000)},
		"diagnostics.sentry_dsn_ref": {Label: "GlitchTip / Sentry DSN Ref", Help: "Optional secret reference for async scrubbed forwarding to a self-hosted GlitchTip or Sentry instance.", Order: 4},

		"privacy.mode":              {Label: "Privacy Mode", Help: "Default privacy posture for turns and notifications (hybrid, scrub_cloud, or local_only).", Enum: privacyModes(), Order: 0},
		"privacy.egress_scrub":      {Label: "Scrub Cloud Egress", Help: "Automatically redact configured PII classes before sending prompts to cloud models.", Order: 1},
		"privacy.local_ner_enabled": {Label: "Local NER Pass", Help: "Run a local edge model to extract names and addresses before cloud egress.", Order: 2},
		"privacy.local_ner_timeout": {Label: "Local NER Timeout", Help: "Maximum wait for local NER extraction (500ms to 30s).", Order: 3},
		"privacy.classes":           {Label: "PII Classes", Help: "Built-in sensitive data classes scrubbed from cloud requests.", Order: 4},
		"privacy.classes[]":         {Label: "PII Class", Enum: privacyClasses()},
		"privacy.custom_terms":      {Label: "Custom Scrub Terms", Help: "Additional non-secret phrases to redact before cloud egress.", Order: 5},

		"telemetry.exporter":     {Label: "Telemetry Exporter", Help: "Destination for OpenTelemetry metrics and traces.", Order: 1, Enum: []string{"none", "stdout", "otlp_grpc", "otlp_http"}},
		"telemetry.sample_ratio": {Label: "Sample Ratio", Help: "Trace sampling probability from 0.0 to 1.0.", Min: numPtr(0), Max: numPtr(1)},
		"telemetry.queue_size":   {Label: "Queue Size", Help: "Buffered telemetry span queue depth.", Min: numPtr(1)},

		"channels.telegram.accounts[].mode":            {Label: "Delivery Mode", Help: "Long polling or HTTPS webhook delivery.", Enum: []string{telegram.ModePolling, telegram.ModeWebhook}},
		"channels.telegram.max_attachment_bytes":       {Label: "Max Attachment Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(20971520)},
		"channels.telegram.webhook.max_body_bytes":     {Label: "Webhook Max Body Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(1048576)},
		"channels.telegram.webhook.max_connections":    {Label: "Webhook Max Connections", Min: numPtr(1), Max: numPtr(100)},
		"channels.slack.mode":                          {Label: "Connection Mode", Help: "Socket Mode (outbound WebSocket) or HTTP Events API.", Enum: []string{slack.ModeSocket, slack.ModeHTTP}},
		"channels.slack.max_body_bytes":                {Label: "Max Body Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(1048576)},
		"channels.slack.max_file_bytes":                {Label: "Max File Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(52428800)},
		"channels.email.accounts[].imap.port":          {Label: "IMAP Port", Min: numPtr(1), Max: numPtr(65535)},
		"channels.email.accounts[].smtp.port":          {Label: "SMTP Port", Min: numPtr(1), Max: numPtr(65535)},
		"channels.email.max_attachment_bytes":          {Label: "Max Attachment Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(26214400)},
		"channels.discord.max_attachment_bytes":        {Label: "Max Attachment Bytes", Unit: "bytes", Min: numPtr(1)},
		"channels.discord.thread_auto_archive_minutes": {Label: "Thread Auto-Archive", Unit: "minutes", Min: numPtr(60)},
		"channels.http.max_body_bytes":                 {Label: "Max Body Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(10485760)},
		"channels.http.requests_per_minute":            {Label: "Requests / Minute", Min: numPtr(1), Max: numPtr(600)},
		"channels.http.max_concurrent_per_key":         {Label: "Max Concurrent / Key", Min: numPtr(1), Max: numPtr(32)},
		"channels.http.max_history_messages":           {Label: "Max History Messages", Min: numPtr(0), Max: numPtr(200)},
		"channels.http.max_history_bytes":              {Label: "Max History Bytes", Unit: "bytes", Min: numPtr(0), Max: numPtr(1048576)},
		"channels.app.max_devices":                     {Label: "Max Paired Devices", Min: numPtr(1), Max: numPtr(64)},
		"channels.app.max_ws_per_device":               {Label: "Max WebSockets / Device", Min: numPtr(1), Max: numPtr(16)},
		"channels.app.max_upload_bytes":                {Label: "Max Upload Bytes", Unit: "bytes", Min: numPtr(1024), Max: numPtr(104857600)},
		"channels.app.requests_per_minute":             {Label: "Requests / Minute", Min: numPtr(1), Max: numPtr(1200)},
		"channels.app.phone_address":                   {Label: "Phone HTTPS Address", Help: "Direct HTTPS address used by Aura Mobile without changing the web passkey origin."},
		"channels.app.push.gateway_allowed":            {Label: "Use Aura's service for notifications", Help: "Allow paired phones to receive encrypted notifications through Aura's push service."},
		"channels.app.relay":                           {Label: "Encrypted Remote Relay", Help: "Opt-in outbound end-to-end encrypted relay tunnel for zero-config mobile remote access."},
		"channels.app.relay.enabled":                   {Label: "Enable Remote Relay", Help: "Connect outbound to an encrypted relay server so paired mobile apps can reach this device without inbound ports.", Order: 1},
		"channels.app.relay.url":                       {Label: "Relay Server URL", Help: "WebSocket URL (wss://...) of the public or self-hosted relay server.", Order: 2},
		"channels.app.relay.reconnect_min_backoff":     {Label: "Reconnect Min Backoff", Help: "Initial delay before reconnecting after an outbound relay disconnect (500ms to 30s).", Order: 3},
		"channels.app.relay.reconnect_max_backoff":     {Label: "Reconnect Max Backoff", Help: "Maximum backoff delay between outbound relay reconnect attempts (5s to 5m).", Order: 4},
		"channels.app.relay.max_concurrent_clients":    {Label: "Max Concurrent Relay Clients", Help: "Maximum simultaneous end-to-end encrypted mobile sessions over the relay.", Order: 5, Min: numPtr(1), Max: numPtr(16)},
		"channels.app.web":                             {Label: "Web Sign-In Sessions", Help: "Session lifetime limits when 'Keep me signed in' is enabled on the web workspace."},
		"channels.app.web.stay_days":                   {Label: "Keep Signed In Idle Days", Help: "Idle sliding expiry in days when 'Keep me signed in' is enabled (1 to 90).", Unit: "days", Min: numPtr(1), Max: numPtr(90), Order: 1},
		"channels.app.web.max_days":                    {Label: "Keep Signed In Max Days", Help: "Hard maximum lifetime in days when 'Keep me signed in' is enabled (1 to 365).", Unit: "days", Min: numPtr(1), Max: numPtr(365), Order: 2},
		"channels.app.trusted_proxies":                 {Label: "Trusted Reverse Proxies", Help: "CIDR ranges or IPs of reverse proxies trusted to forward client IP headers."},
		"channels.app.client_ip_header":                {Label: "Client IP Header", Help: "HTTP header trusted from reverse proxies to identify the originating browser network.", Enum: []string{"", "X-Forwarded-For", "X-Real-IP", "CF-Connecting-IP", "True-Client-IP", "Forwarded"}},
		"channels.matrix.max_media_bytes":              {Label: "Max Media Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(26214400)},
		"channels.matrix.sync_timeline_limit":          {Label: "Sync Timeline Limit", Min: numPtr(1), Max: numPtr(100)},

		"models.definitions.*.protocol":                       {Label: "Protocol", Help: "Wire protocol spoken by this model endpoint.", Enum: allModelProtocols()},
		"models.definitions.*.capabilities.egress_zone":       {Label: "Egress Zone", Help: "Whether this model runs locally or sends data to a cloud provider.", Enum: []string{model.EgressZoneCloud, model.EgressZoneLocal}},
		"models.definitions.*.capabilities.context_tokens":    {Label: "Context Window", Unit: "tokens", Min: numPtr(1)},
		"models.definitions.*.custom.protocol":                {Label: "Protocol", Enum: allModelProtocols()},
		"models.definitions.*.custom.auth_scheme":             {Label: "Auth Scheme", Enum: []string{model.ProviderAuthBearer}},
		"models.definitions.*.custom.session_behavior":        {Label: "Session Behavior", Enum: []string{model.ProviderSessionNone, model.ProviderSessionOpencode}},
		"models.providers.*.protocol":                         {Label: "Protocol", Enum: allModelProtocols()},
		"models.providers.*.auth_scheme":                      {Label: "Auth Scheme", Enum: []string{model.ProviderAuthBearer}},
		"models.providers.*.session_behavior":                 {Label: "Session Behavior", Enum: []string{model.ProviderSessionNone, model.ProviderSessionOpencode}},
		"models.routing.*":                                    {Label: "Task Model Route", Widget: "model_route"},
		"models.adaptive.edge_route":                          {Label: "Edge Route", Help: "Local edge model route for private/offline turns.", Widget: "model_route"},
		"models.adaptive.fast_route":                          {Label: "Fast Route", Help: "Low-latency model route for simple turns.", Widget: "model_route"},
		"models.adaptive.deep_route":                          {Label: "Deep Route", Help: "High-capability model route for complex reasoning turns.", Widget: "model_route"},
		"models.adaptive.effort.default":                      {Label: "Default Effort", Help: "Default reasoning effort level for adaptive turns.", Enum: effortLevels()},
		"models.adaptive.short_prompt_runes":                  {Label: "Short Prompt Runes", Min: numPtr(32), Max: numPtr(4096)},
		"models.adaptive.max_fast_history_messages":           {Label: "Max Fast History Messages", Min: numPtr(0), Max: numPtr(200)},
		"models.adaptive.escalate_on_tool_iteration":          {Label: "Escalate On Tool Iteration", Min: numPtr(1), Max: numPtr(20)},
		"model_routes.*.max_provider_attempts":                {Label: "Max Provider Attempts", Min: numPtr(1), Max: numPtr(16)},
		"model_routes.*.cost_budget_usd":                      {Label: "Route Cost Budget", Unit: "usd", Min: numPtr(0)},
		"model_routes.*.circuit.failure_threshold":            {Label: "Failure Threshold", Min: numPtr(1), Max: numPtr(50)},
		"usage.daily_budget_micros":                           {Label: "Daily Budget", Help: "Maximum daily spend across primary turns.", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.monthly_budget_micros":                         {Label: "Monthly Budget", Help: "Maximum monthly spend across primary turns.", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.proactive_daily_budget_micros":                 {Label: "Proactive Daily Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.proactive_monthly_budget_micros":               {Label: "Proactive Monthly Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.self_improvement_daily_budget_micros":          {Label: "Self-Improvement Daily Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.self_improvement_monthly_budget_micros":        {Label: "Self-Improvement Monthly Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.consolidation_daily_budget_micros":             {Label: "Consolidation Daily Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"usage.consolidation_monthly_budget_micros":           {Label: "Consolidation Monthly Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"agents.definitions[].audience":                       {Label: "Audience", Help: "Trust boundary of principals allowed to talk to this persona.", Enum: []string{auraagent.AudienceOwner, auraagent.AudienceTrusted, auraagent.AudiencePublic}},
		"agents.definitions[].tools_policy":                   {Label: "Tools Policy", Help: "Control whether this persona uses no tools, only listed tools, or all plain built-in tools.", Enum: []string{auraagent.ToolsPolicyNone, auraagent.ToolsPolicyListed, auraagent.ToolsPolicyAll}},
		"agents.definitions[].memory_scope":                   {Label: "Memory Scope", Help: "Isolated per-persona memory or shared memory across personas.", Enum: []string{auraagent.MemoryScopePersona, auraagent.MemoryScopeShared}},
		"agents.definitions[].group_context":                  {Label: "Group Context", Help: "Per-principal or shared conversation context in group chats.", Enum: []string{auraagent.GroupContextPerPrincipal, auraagent.GroupContextShared}},
		"agents.definitions[].privacy_mode":                   {Label: "Privacy Mode", Help: "Override cloud egress privacy handling for this persona.", Enum: privacyModes()},
		"agents.definitions[].reasoning_effort":               {Label: "Reasoning Effort", Help: "Default reasoning effort level for this persona.", Enum: effortLevels()},
		"agents.definitions[].knowledge_context_mode":         {Label: "Knowledge Context Mode", Help: "Inject knowledge automatically or only on explicit retrieval.", Enum: []string{turn.KnowledgeContextModeAuto, turn.KnowledgeContextModeOnDemand}},
		"agents.definitions[].model_route":                    {Label: "Model Route", Widget: "model_route"},
		"agents.definitions[].adaptive_routing.fast_route":    {Label: "Fast Route", Widget: "model_route"},
		"agents.definitions[].adaptive_routing.deep_route":    {Label: "Deep Route", Widget: "model_route"},
		"agents.definitions[].evals.behavior.judge_route":     {Label: "Judge Model Route", Widget: "model_route"},
		"agents.definitions[].evals.behavior.min_score":       {Label: "Minimum Eval Score", Min: numPtr(0), Max: numPtr(1)},
		"agents.definitions[].bot.messages_per_person":        {Label: "Messages Per Person Per Day", Help: "Daily message limit per visitor before pausing replies until tomorrow.", Min: numPtr(0), Max: numPtr(float64(auraagent.MaxBotMessagesPerPerson))},
		"agents.definitions[].bot.spend_per_day_micros":       {Label: "Bot Daily Spending Limit", Help: "Maximum daily model spend for this bot in USD micros.", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0), Max: numPtr(float64(auraagent.MaxBotSpendPerDayMicros))},
		"agents.definitions[].bot.first_message":              {Label: "First Message Disclosure", Help: "Automated assistant and privacy disclosure sent once to each new visitor."},
		"agents.definitions[].bot.owner_as_visitor":           {Label: "Treat Me Like Everyone Else", Help: "Map owner messages to this bot as an isolated visitor preview without owner tools or memory."},
		"agents.definitions[].bot.auto_go_live_synced":        {Label: "Auto-Go-Live Synced Docs", Help: "Allow synced folder or URL document refreshes to go live automatically when secret/PII scanning is clean and all tests pass."},
		"bindings[].channel":                                  {Label: "Channel", Enum: []string{auraagent.BindingChannelDiscord, auraagent.BindingChannelTelegram, auraagent.BindingChannelEmail}},
		"staff.max_fan_out":                                   {Label: "Max Parallel Delegations", Help: "Maximum personas delegated concurrently in one request.", Min: numPtr(1), Max: numPtr(8)},
		"staff.max_clarifications_per_child":                  {Label: "Max Clarifications / Run", Min: numPtr(1), Max: numPtr(10)},
		"staff.default_budget_tokens":                         {Label: "Default Budget", Unit: "tokens", Min: numPtr(16000), Max: numPtr(1000000)},
		"staff.min_budget_tokens_floor":                       {Label: "Minimum Budget Floor", Unit: "tokens", Min: numPtr(4000), Max: numPtr(256000)},
		"staff.default_tool_calls":                            {Label: "Default Tool Calls", Help: "Default maximum tool calls per delegated task.", Min: numPtr(1), Max: numPtr(1000)},
		"staff.group_max_cost_micros":                         {Label: "Group Spending Limit", Help: "Default spending limit per delegated team work group in USD micros.", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(100000), Max: numPtr(100000000)},
		"staff.group_max_duration":                            {Label: "Group Round Duration", Help: "Maximum active duration per delegation round excluding wait time."},
		"staff.max_checks":                                    {Label: "Max Checks / Group", Help: "Maximum read-only checks allowed for one team work group.", Min: numPtr(1), Max: numPtr(10)},
		"children.max_active_per_parent":                      {Label: "Max Active / Parent", Min: numPtr(1), Max: numPtr(64)},
		"children.max_active_global":                          {Label: "Max Active Global", Min: numPtr(1), Max: numPtr(256)},
		"children.max_depth":                                  {Label: "Max Nesting Depth", Min: numPtr(1), Max: numPtr(8)},
		"children.recovery":                                   {Label: "Crash Recovery", Enum: []string{"interrupt"}},
		"command_center.max_active_runs_per_session":          {Label: "Max Active Runs / Session", Min: numPtr(1), Max: numPtr(3)},
		"command_center.max_active_runs_global":               {Label: "Max Active Runs Global", Min: numPtr(1), Max: numPtr(16)},
		"command_center.max_workers_per_run":                  {Label: "Max Workers / Run", Min: numPtr(1), Max: numPtr(12)},
		"command_center.max_messages_per_run":                 {Label: "Max Messages / Run", Min: numPtr(8), Max: numPtr(512)},
		"command_center.max_steps_per_run":                    {Label: "Max Steps / Run", Min: numPtr(3), Max: numPtr(24)},
		"command_center.max_tokens_per_run":                   {Label: "Max Tokens / Run", Unit: "tokens", Min: numPtr(1000), Max: numPtr(10000000)},
		"command_center.max_cost_micros_per_run":              {Label: "Max Cost / Run", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0), Max: numPtr(500000000)},
		"command_center.max_wakeup_depth":                     {Label: "Max Wakeup Depth", Min: numPtr(1), Max: numPtr(8)},
		"command_center.max_verification_rounds":              {Label: "Max Verification Rounds", Min: numPtr(1), Max: numPtr(5)},
		"broadcast.owner_destination":                         {Label: "Owner Destination", Help: "Default broadcast destination alias for owner alerts.", Widget: "broadcast_alias"},
		"broadcast.agent_notices_per_hour":                    {Label: "Agent Notices / Hour", Min: numPtr(1), Max: numPtr(60)},
		"broadcast.agent_notices_per_session_hour":            {Label: "Agent Notices / Session Hour", Min: numPtr(1), Max: numPtr(60)},
		"broadcast.max_attempts":                              {Label: "Max Delivery Attempts", Min: numPtr(1), Max: numPtr(20)},
		"broadcast.max_digest_items":                          {Label: "Max Digest Items", Min: numPtr(1), Max: numPtr(100)},
		"broadcast.max_digest_bytes":                          {Label: "Max Digest Bytes", Unit: "bytes", Min: numPtr(256)},
		"proactive.enabled":                                   {Label: "Enable Proactive Monitor", Help: "Run background source checks and scheduled briefs.", Order: 1},
		"proactive.check_interval":                            {Label: "Check Interval", Help: "Cadence between proactive monitor passes (1m to 24h).", Order: 2},
		"proactive.timezone":                                  {Label: "Timezone", Help: "IANA timezone for morning and evening brief schedules.", Order: 3},
		"proactive.destination_alias":                         {Label: "Destination Alias", Help: "Broadcast destination alias for briefs and alerts.", Widget: "broadcast_alias", Order: 4},
		"proactive.morning_brief_time":                        {Label: "Morning Brief Time", Help: "24-hour HH:MM local time for the morning brief.", Order: 5},
		"proactive.evening_brief_time":                        {Label: "Evening Brief Time", Help: "24-hour HH:MM local time for the evening brief.", Order: 6},
		"proactive.enabled_sources":                           {Label: "Enabled Sources", Help: "Data sources monitored during proactive checks.", Order: 7},
		"proactive.enabled_sources[]":                         {Label: "Proactive Source", Enum: proactiveSources()},
		"proactive.brief_topics":                              {Label: "Brief Topics", Help: "Custom focus topics included in scheduled briefs.", Order: 8},
		"proactive.source_failure_alert_threshold":            {Label: "Source Failure Alert Threshold", Min: numPtr(1), Max: numPtr(100), Order: 9},
		"proactive.pass_interval":                             {Label: "Pass Tick Interval", Help: "Background tick interval checking schedules (5s to 1h).", Order: 10},
		"proactive.log_retention":                             {Label: "Check Log Retention", Order: 11},
		"scheduler.day_reminder_time":                         {Label: "Day Reminder Time", Help: "Default 24-hour HH:MM local time used when a reminder names a day without a time.", Order: 4},
		"scheduler.max_cost_per_run_micros":                   {Label: "Max Cost / Run", Help: "Default maximum USD spend allowed for one scheduled run.", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(1), Order: 5},
		"scheduler.max_parked_runs_per_owner":                 {Label: "Max Parked Runs", Help: "Maximum scheduled runs waiting on owner permission at the same time.", Min: numPtr(1), Max: numPtr(100), Order: 6},
		"scheduler.test_timeout":                              {Label: "Test Timeout", Help: "Maximum duration for a dry-run test of an automation (5s to 10m).", Order: 7},
		"goals.destination_alias":                             {Label: "Destination Alias", Widget: "broadcast_alias"},
		"goals.deadline_risk_ratio":                           {Label: "Deadline Risk Ratio", Min: numPtr(0.05), Max: numPtr(0.5)},
		"goals.max_active_goals":                              {Label: "Max Active Goals", Min: numPtr(1), Max: numPtr(100)},
		"goals.default_goal_budget_micros":                    {Label: "Default Goal Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(100000), Max: numPtr(1000000000)},
		"goals.max_goal_budget_micros":                        {Label: "Max Goal Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(100000), Max: numPtr(1000000000)},
		"reviewer.enabled":                                    {Label: "Enable Action Reviewer", Help: "Evaluate eligible approval requests automatically against owner rules.", Order: 1},
		"reviewer.model_route":                                {Label: "Reviewer Model Route", Help: "Model route used for zero-tool approval review.", Widget: "model_route", Order: 2},
		"reviewer.advisory_on_escalated":                      {Label: "Advisory On Escalated", Help: "Attach a concise risk assessment to owner-mandatory approval cards.", Order: 3},
		"reviewer.max_output_tokens":                          {Label: "Max Output Tokens", Unit: "tokens", Min: numPtr(64), Max: numPtr(4096)},
		"reviewer.budget.daily_cap_micros":                    {Label: "Daily Budget Cap", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"reviewer.budget.monthly_cap_micros":                  {Label: "Monthly Budget Cap", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0)},
		"reviewer.suggestions.threshold":                      {Label: "Suggestion Threshold", Min: numPtr(1), Max: numPtr(100)},
		"reviewer.suggestions.window_days":                    {Label: "Suggestion Window", Unit: "days", Min: numPtr(1), Max: numPtr(365)},
		"resilience.tool_retry.max_attempts":                  {Label: "Max Retry Attempts", Min: numPtr(1), Max: numPtr(5)},
		"resilience.tool_retry.multiplier":                    {Label: "Backoff Multiplier", Min: numPtr(1), Max: numPtr(4)},
		"resilience.tool_retry.jitter":                        {Label: "Jitter Ratio", Min: numPtr(0), Max: numPtr(0.5)},
		"resilience.dependency_circuit.failure_threshold":     {Label: "Failure Threshold", Min: numPtr(1), Max: numPtr(50)},
		"resilience.dependency_circuit.max_restarts":          {Label: "Max Restarts", Min: numPtr(1), Max: numPtr(20)},
		"memory.max_documents":                                {Label: "Max Recalled Documents", Min: numPtr(1), Max: numPtr(50)},
		"memory.recall_token_budget":                          {Label: "Recall Token Budget", Unit: "tokens", Min: numPtr(1), Max: numPtr(8000)},
		"memory.recall_window":                                {Label: "Chat Recall Window", Help: "How long Aura recalls old chats: 720h (30 days), 8760h (1 year), or 0s (forever)."},
		"memory.consolidation.batch_size":                     {Label: "Consolidation Batch Size", Min: numPtr(1), Max: numPtr(200)},
		"memory.consolidation.max_graph_context_tokens":       {Label: "Max Graph Context Tokens", Unit: "tokens", Min: numPtr(0), Max: numPtr(4000)},
		"memory.consolidation.max_playbook_context_tokens":    {Label: "Max Playbook Context Tokens", Unit: "tokens", Min: numPtr(0), Max: numPtr(4000)},
		"profile.max_context_facts":                           {Label: "Max Context Facts", Min: numPtr(1), Max: numPtr(1000)},
		"profile.max_context_tokens":                          {Label: "Max Context Tokens", Unit: "tokens", Min: numPtr(1), Max: numPtr(128000)},
		"profile.extraction_queue_capacity":                   {Label: "Extraction Queue Capacity", Min: numPtr(1), Max: numPtr(10000)},
		"profile.candidate_min_confidence":                    {Label: "Candidate Min Confidence", Min: numPtr(0), Max: numPtr(1)},
		"profile.consolidation_batch_size":                    {Label: "Consolidation Batch Size", Min: numPtr(1), Max: numPtr(100)},
		"profile.fade_max_confidence":                         {Label: "Fade Max Confidence", Min: numPtr(0), Max: numPtr(0.99)},
		"context.conservative_estimator_ratio":                {Label: "Conservative Estimator Ratio", Min: numPtr(0.01), Max: numPtr(0.99)},
		"context.high_water_ratio":                            {Label: "High Water Ratio", Min: numPtr(0.01), Max: numPtr(0.99)},
		"context.micro_compact.trigger_ratio":                 {Label: "Micro-Compact Trigger Ratio", Min: numPtr(0.01), Max: numPtr(0.99)},
		"context.micro_compact.min_stride_pressure_ratio":     {Label: "Min Stride Pressure Ratio", Help: "Minimum estimated context budget ratio required before stride-based micro-compaction masks older tool outputs.", Min: numPtr(0), Max: numPtr(0.99)},
		"context.micro_compact.keep_recent_tool_steps":        {Label: "Keep Recent Tool Steps", Min: numPtr(1), Max: numPtr(32)},
		"context.micro_compact.batch_stride":                  {Label: "Batch Stride", Min: numPtr(1), Max: numPtr(16)},
		"context.micro_compact.min_mask_bytes":                {Label: "Min Mask Bytes", Unit: "bytes", Min: numPtr(512), Max: numPtr(65536)},
		"context.micro_compact.head_preview_bytes":            {Label: "Head Preview Bytes", Unit: "bytes", Min: numPtr(64), Max: numPtr(1024)},
		"context.summary.max_concurrency":                     {Label: "Summary Max Concurrency", Min: numPtr(1), Max: numPtr(8)},
		"context.summary.max_retries":                         {Label: "Summary Max Retries", Min: numPtr(0), Max: numPtr(2)},
		"knowledge.context_mode":                              {Label: "Context Mode", Help: "Inject matching knowledge automatically or only on explicit lookup.", Enum: []string{knowledge.ContextModeAuto, knowledge.ContextModeOnDemand}},
		"knowledge.embedding.api_style":                       {Label: "Embedding API Style", Enum: []string{knowledge.EmbeddingAPIStyleOpenAI, knowledge.EmbeddingAPIStyleGemini, knowledge.EmbeddingAPIStyleOllama}},
		"knowledge.embedding.role_style":                      {Label: "Embedding Role Style", Enum: []string{knowledge.EmbeddingRoleNone, knowledge.EmbeddingRoleInputType, knowledge.EmbeddingRolePrefix}},
		"knowledge.embedding.dimensions":                      {Label: "Embedding Dimensions", Min: numPtr(1), Max: numPtr(8192)},
		"knowledge.embedding.batch_size":                      {Label: "Embedding Batch Size", Min: numPtr(1), Max: numPtr(256)},
		"knowledge.rerank.api_style":                          {Label: "Rerank API Style", Enum: []string{knowledge.RerankAPIStyleCohere, knowledge.RerankAPIStyleVoyage, knowledge.RerankAPIStyleTEI}},
		"knowledge.rerank.max_candidates":                     {Label: "Rerank Max Candidates", Min: numPtr(1), Max: numPtr(200)},
		"skills.max_indexed_skills":                           {Label: "Max Indexed Skills", Min: numPtr(1), Max: numPtr(4096)},
		"skills.max_instruction_tokens":                       {Label: "Max Instruction Tokens", Unit: "tokens", Min: numPtr(1), Max: numPtr(128000)},
		"skills.max_resource_bytes":                           {Label: "Max Resource Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(1073741824)},
		"plan.max_steps":                                      {Label: "Max Steps", Min: numPtr(1), Max: numPtr(50)},
		"plan.max_step_title_bytes":                           {Label: "Max Step Title Bytes", Unit: "bytes", Min: numPtr(16), Max: numPtr(512)},
		"limitations.agent_reports_per_hour":                  {Label: "Agent Reports / Hour", Min: numPtr(1), Max: numPtr(60)},
		"limitations.agent_reports_per_session_hour":          {Label: "Agent Reports / Session Hour", Min: numPtr(1), Max: numPtr(60)},
		"limitations.approval_friction_threshold":             {Label: "Approval Friction Threshold", Min: numPtr(2), Max: numPtr(50)},
		"limitations.max_occurrences_per_entry":               {Label: "Max Occurrences / Entry", Min: numPtr(5), Max: numPtr(500)},
		"limitations.eval.judge_route":                        {Label: "Eval Judge Route", Widget: "model_route"},
		"limitations.eval.default_budget_micros":              {Label: "Default Eval Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0), Max: numPtr(50000000)},
		"limitations.eval.max_cases_per_run":                  {Label: "Max Cases / Run", Min: numPtr(1), Max: numPtr(200)},
		"limitations.eval.min_score":                          {Label: "Minimum Score", Min: numPtr(0.01), Max: numPtr(1)},
		"limitations.eval.regression_tolerance":               {Label: "Regression Tolerance", Min: numPtr(0), Max: numPtr(0.5)},
		"limitations.eval.agent_proposals_per_hour":           {Label: "Agent Eval Proposals / Hour", Min: numPtr(1), Max: numPtr(30)},
		"limitations.eval.agent_proposals_per_session_hour":   {Label: "Agent Eval Proposals / Session Hour", Min: numPtr(1), Max: numPtr(30)},
		"limitations.benchmark.default_trials":                {Label: "Default Trials", Min: numPtr(1), Max: numPtr(10)},
		"limitations.benchmark.default_budget_micros":         {Label: "Default Benchmark Budget", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0), Max: numPtr(50000000)},
		"limitations.benchmark.max_fixtures_per_run":          {Label: "Max Fixtures / Run", Min: numPtr(1), Max: numPtr(200)},
		"limitations.benchmark.gate.max_pass_at_1_drop":       {Label: "Max Pass@1 Drop", Min: numPtr(0), Max: numPtr(0.5)},
		"limitations.benchmark.gate.max_pass_pow_k_drop":      {Label: "Max Pass^k Drop", Min: numPtr(0), Max: numPtr(0.5)},
		"limitations.benchmark.gate.max_loop_rate_increase":   {Label: "Max Loop Rate Increase", Min: numPtr(0), Max: numPtr(0.5)},
		"limitations.benchmark.gate.max_cache_hit_ratio_drop": {Label: "Max Cache Hit Ratio Drop", Min: numPtr(0), Max: numPtr(0.5)},
		"limitations.benchmark.gate.max_cost_increase_ratio":  {Label: "Max Cost Increase Ratio", Min: numPtr(0), Max: numPtr(2)},
		"limitations.benchmark.gate.min_cost_delta_micros":    {Label: "Min Cost Delta", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(0), Max: numPtr(1000000)},
		"limitations.benchmark.gate.min_target_pass_at_1":     {Label: "Min Target Pass@1", Min: numPtr(0.01), Max: numPtr(1)},
		"speech.providers.*.protocol":                         {Label: "Speech Protocol", Enum: []string{string(speech.ProtocolOpenAIAudioCompat), string(speech.ProtocolElevenLabs), string(speech.ProtocolGeminiAudio)}},
		"speech.providers.*.auth":                             {Label: "Auth Header Scheme", Enum: []string{string(speech.AuthBearer), string(speech.AuthXIAPIKey), string(speech.AuthGoogHeader), string(speech.AuthNone)}},
		"speech.tts.reply_mode":                               {Label: "TTS Reply Mode", Enum: []string{speech.ReplyModeOff, speech.ReplyModeInboundVoice, speech.ReplyModeAlways}},
		"speech.tts.format":                                   {Label: "TTS Audio Format", Enum: []string{speech.FormatOggOpus, speech.FormatMP3, speech.FormatWAV}},
		"speech.tts.speed":                                    {Label: "TTS Speed", Min: numPtr(0.5), Max: numPtr(2)},
		"speech.tts.max_input_chars":                          {Label: "TTS Max Input Chars", Min: numPtr(64), Max: numPtr(4096)},
		"speech.voice_notes.max_concurrency":                  {Label: "Voice Notes Concurrency", Min: numPtr(1), Max: numPtr(16)},
		"talk.realtime.adapter":                               {Label: "Realtime Adapter", Enum: []string{"cascade", "openai_realtime", "gemini_live", "generic_omni_ws"}},
		"talk.realtime.vision_max_fps":                        {Label: "Vision Max FPS", Unit: "fps", Min: numPtr(1), Max: numPtr(2)},
		"talk.realtime.vision_max_frame_bytes":                {Label: "Vision Max Frame Bytes", Unit: "bytes", Min: numPtr(1024), Max: numPtr(131072)},
		"talk.realtime.barge_in_cutoff_ms":                    {Label: "Barge-In Cutoff", Unit: "milliseconds", Min: numPtr(50), Max: numPtr(5000)},
		"talk.realtime.omni_ws.reconnect_max_attempts":        {Label: "Reconnect Max Attempts", Min: numPtr(0), Max: numPtr(10)},
		"talk.realtime.omni_ws.circuit_breaker_failures":      {Label: "Circuit Breaker Failures", Min: numPtr(1), Max: numPtr(50)},
		"vision.detail":                                       {Label: "Vision Detail", Enum: []string{"auto", "low", "high"}},
		"vision.providers.*.detail":                           {Label: "Provider Vision Detail", Enum: []string{"auto", "low", "high"}},
		"image_generation.default_quality":                    {Label: "Default Quality", Enum: []string{"draft", "standard", "high"}},
		"image_generation.max_images_per_request":             {Label: "Max Images / Request", Min: numPtr(1), Max: numPtr(4)},
		"image_generation.default_count":                      {Label: "Default Image Count", Min: numPtr(1), Max: numPtr(4)},
		"image_generation.max_images_per_day":                 {Label: "Max Images / Day", Min: numPtr(1), Max: numPtr(1000)},
		"image_generation.max_output_bytes":                   {Label: "Max Output Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(67108864)},
		"image_generation.max_output_dimension":               {Label: "Max Output Dimension", Unit: "px", Min: numPtr(64), Max: numPtr(8192)},
		"image_generation.max_output_pixels":                  {Label: "Max Output Pixels", Min: numPtr(4096), Max: numPtr(67108864)},
		"image_generation.route.primary":                      {Label: "Primary Image Route", Widget: "model_route"},
		"meetings.default_jurisdiction_mode":                  {Label: "Jurisdiction Consent Mode", Enum: []string{meetings.JurisdictionOneParty, meetings.JurisdictionAllParty}},
		"meetings.min_segment_confidence":                     {Label: "Min Segment Confidence", Min: numPtr(0), Max: numPtr(1)},
		"meetings.max_session_cost_micros":                    {Label: "Max Session Cost", Unit: "usd_micros", Widget: "usd_micros", Min: numPtr(1000), Max: numPtr(100000000)},
		"telephony.provider.kind":                             {Label: "Telephony Provider", Enum: []string{"", "twilio", "telnyx", "sip_ws"}},
		"purchases.issuer.provider":                           {Label: "Card Issuer Provider", Enum: []string{"", "stripe_issuing", "privacy", "lithic"}},
		"mesh.role":                                           {Label: "Mesh Node Role", Help: "Consensus and replication role in the Aura mesh.", Enum: []string{mesh.RolePrimary, mesh.RoleStandby, mesh.RoleMobileEdge, mesh.RoleWitness}},
		"mesh.max_pending_entries":                            {Label: "Max Pending Entries", Min: numPtr(1), Max: numPtr(65536)},
		"mesh.max_frame_bytes":                                {Label: "Max Frame Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(16777216)},
		"mesh.pad_bucket_bytes":                               {Label: "Pad Bucket Bytes", Unit: "bytes", Min: numPtr(256), Max: numPtr(16777216)},
		"archive.chunk_size":                                  {Label: "Chunk Size", Unit: "bytes", Min: numPtr(65536), Max: numPtr(16777216)},
		"archive.rebuild_batch_size":                          {Label: "Rebuild Batch Size", Min: numPtr(1), Max: numPtr(1000)},
		"archive.retired_public_keys[].status":                {Label: "Key Status", Enum: []string{archive.KeyStatusActive, archive.KeyStatusRetired, archive.KeyStatusRevoked}},
		"sync.include[]":                                      {Label: "Sync Path Pattern", Enum: []string{"skills/**", "config-templates/**"}},
		"mcp.servers[].transport":                             {Label: "MCP Transport", Enum: []string{mcp.TransportStdio, mcp.TransportStreamableHTTP, mcp.TransportLegacySSE}},
		"mcp_server.max_requests_per_minute":                  {Label: "Max Requests / Minute", Min: numPtr(1), Max: numPtr(600)},
		"federation.max_payload_bytes":                        {Label: "Max Payload Bytes", Unit: "bytes", Min: numPtr(1024), Max: numPtr(10485760)},
		"registry.max_index_bytes":                            {Label: "Max Index Bytes", Unit: "bytes", Min: numPtr(65536), Max: numPtr(16777216)},
		"registry.max_archive_bytes":                          {Label: "Max Archive Bytes", Unit: "bytes", Min: numPtr(1048576), Max: numPtr(134217728)},
		"browser.allowed_ports[]":                             {Label: "Allowed Port", Min: numPtr(1), Max: numPtr(65535)},
		"desktop.default_target":                              {Label: "Default Target", Enum: []string{"virtual", "node"}},
		"desktop.virtual.display_backend":                     {Label: "Display Backend", Enum: []string{"xvfb", "wayland_headless"}},
		"desktop.virtual.allowed_ports[]":                     {Label: "Allowed Port", Min: numPtr(1), Max: numPtr(65535)},
		"desktop.safety.max_actions_per_minute":               {Label: "Max Actions / Minute", Min: numPtr(1), Max: numPtr(180)},
		"desktop.astral.default_live_mode":                    {Label: "Default Live Mode", Enum: []string{"guide", "copilot"}},
		"desktop.astral.max_batch_steps":                      {Label: "Max Batch Steps", Min: numPtr(1), Max: numPtr(5)},
		"desktop.astral.adaptive_fps_active":                  {Label: "Adaptive Active FPS", Min: numPtr(1), Max: numPtr(2)},
		"desktop.astral.adaptive_fps_motion_burst":            {Label: "Adaptive Motion Burst FPS", Min: numPtr(1), Max: numPtr(5)},
		"desktop.astral.motion_burst_duration":                {Label: "Motion Burst Duration", Help: "Maximum duration (1s to 5s) of elevated motion-verification frame bursts."},
		"desktop.grounding.preset":                            {Label: "Visual Grounding Preset", Enum: []string{"cloud_live", "hybrid_turbo", "local_only"}},
		"desktop.grounding.local_endpoint_url":                {Label: "Local Grounder Endpoint URL", Help: "OpenAI-compatible local or homelab vision server URL (http:// or https://)."},
		"desktop.grounding.grounder_node_id":                  {Label: "Homelab Grounder Node ID", Help: "Paired desktop node with vision.grounder enabled for split-compute grounding (mutually exclusive with local_endpoint_url)."},
		"desktop.grounding.local_model":                       {Label: "Local Vision Model", Help: "Vision model served by your local or homelab server (for example Qwen3-VL or UI-TARS)."},
		"desktop.grounding.local_api_key_ref":                 {Label: "Local Grounder API Key"},
		"desktop.grounding.allow_lan_local_http":              {Label: "Allow LAN / Homelab Local HTTP", Help: "Permit RFC1918 LAN and paired mesh endpoints in addition to loopback."},
		"desktop.grounding.confidence_threshold":              {Label: "Local Grounding Confidence Threshold", Min: numPtr(0.50), Max: numPtr(0.99)},
		"desktop.grounding.timeout":                           {Label: "Local Grounding Timeout", Help: "Timeout (1s to 15s) before local grounding aborts or falls back to Cloud Live."},
		"code_mode.max_script_bytes":                          {Label: "Max Script Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(262144)},
		"code_mode.max_tool_calls":                            {Label: "Max Tool Calls", Min: numPtr(1), Max: numPtr(100)},
		"code_mode.max_batch_size":                            {Label: "Max Batch Size", Min: numPtr(1), Max: numPtr(16)},
		"code_mode.max_parallel_calls":                        {Label: "Max Parallel Calls", Min: numPtr(1), Max: numPtr(8)},
		"code_mode.max_inner_request_bytes":                   {Label: "Max Inner Request Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(262144)},
		"code_mode.max_inner_result_bytes":                    {Label: "Max Inner Result Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(262144)},
		"code_mode.max_output_bytes":                          {Label: "Max Output Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(262144)},
		"code_mode.max_concurrent_runs":                       {Label: "Max Concurrent Runs", Min: numPtr(1), Max: numPtr(16)},
		"code_mode.max_processes":                             {Label: "Max Processes", Min: numPtr(4), Max: numPtr(64)},
		"ambient.max_payload_bytes":                           {Label: "Max Payload Bytes", Unit: "bytes", Min: numPtr(1024), Max: numPtr(262144)},
		"ambient.per_node_rate_per_sec":                       {Label: "Per-Node Rate / Sec", Min: numPtr(1), Max: numPtr(100)},
		"ambient.per_node_burst":                              {Label: "Per-Node Burst", Min: numPtr(1), Max: numPtr(500)},
		"ambient.global_queue_cap":                            {Label: "Global Queue Cap", Min: numPtr(64), Max: numPtr(16384)},
		"ambient.max_escalations_per_hour":                    {Label: "Max Escalations / Hour", Min: numPtr(1), Max: numPtr(1000)},
		"canvas.max_tree_depth":                               {Label: "Max Tree Depth", Min: numPtr(1), Max: numPtr(16)},
		"canvas.max_nodes":                                    {Label: "Max Nodes", Min: numPtr(1), Max: numPtr(512)},
		"canvas.max_blueprint_bytes":                          {Label: "Max Blueprint Bytes", Unit: "bytes", Min: numPtr(1024), Max: numPtr(1048576)},
		"canvas.mcp_app_max_html_bytes":                       {Label: "MCP App Max HTML Bytes", Unit: "bytes", Min: numPtr(1024), Max: numPtr(2097152)},
		"nodes.max_events_per_minute":                         {Label: "Max Events / Minute", Min: numPtr(10), Max: numPtr(1200)},
		"nodes.max_event_batch":                               {Label: "Max Event Batch", Min: numPtr(1), Max: numPtr(200)},
		"nodes.max_photo_bytes":                               {Label: "Max Photo Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(26214400)},
		"nodes.max_clip_bytes":                                {Label: "Max Clip Bytes", Unit: "bytes", Min: numPtr(1), Max: numPtr(52428800)},
		"nodes.max_clip_seconds":                              {Label: "Max Clip Seconds", Unit: "seconds", Min: numPtr(1), Max: numPtr(30)},
		"smarthome.destination_alias":                         {Label: "Destination Alias", Widget: "broadcast_alias"},
		"smarthome.event_rate_limit_per_entity":               {Label: "Event Rate Limit / Entity", Min: numPtr(1), Max: numPtr(120)},
		"smarthome.event_rate_burst":                          {Label: "Event Rate Burst", Min: numPtr(1), Max: numPtr(60)},
		"smarthome.comfort_temp_min_c":                        {Label: "Comfort Min Temp", Unit: "celsius", Min: numPtr(5), Max: numPtr(30)},
		"smarthome.comfort_temp_max_c":                        {Label: "Comfort Max Temp", Unit: "celsius", Min: numPtr(10), Max: numPtr(35)},
		"constitution.dead_man_grace_hours":                   {Label: "Dead-Man Grace Hours", Unit: "hours", Min: numPtr(72), Max: numPtr(720)},
		"constitution.notice_mail.host":                       {Label: "Mail server for your people"},
		"constitution.notice_mail.port":                       {Label: "Mail server port", Min: numPtr(0), Max: numPtr(65535)},
		"constitution.notice_mail.username":                   {Label: "Mail sign-in name"},
		"constitution.notice_mail.from":                       {Label: "Send from address"},
		"constitution.notice_mail.password_ref":               {Label: "Mail password"},
		"delegation.signing_key_alg":                          {Label: "Signing Key Algorithm", Enum: []string{"ed25519", "ecdsa_p256", "ml_dsa_65"}},
		"hooks.max_stop_retries":                              {Label: "Max Stop Retries", Min: numPtr(0), Max: numPtr(5)},
		"hooks.rules[].event":                                 {Label: "Hook Event", Enum: []string{string(hooks.EventPreToolUse), string(hooks.EventPostToolUse), string(hooks.EventStop)}},
		"hooks.rules[].mode":                                  {Label: "Rule Mode", Enum: []string{string(hooks.ModeBuiltinGuard), string(hooks.ModeScript)}},
		"hooks.rules[].failure_policy":                        {Label: "Failure Policy", Enum: []string{string(hooks.FailureClosed), string(hooks.FailureOpen)}},
		"hooks.rules[].guard.action":                          {Label: "Guard Action", Enum: []string{"deny", "require_approval"}},
		"health.disk_warning_percent":                         {Label: "Disk Warning Percent", Unit: "percent", Min: numPtr(1), Max: numPtr(99)},
		"health.disk_critical_percent":                        {Label: "Disk Critical Percent", Unit: "percent", Min: numPtr(1), Max: numPtr(99)},
		"server.port":                                         {Label: "Server Port", Min: numPtr(1), Max: numPtr(65535)},
		"storage.backup_at":                                   {Label: "Nightly Backup Time", Help: "Local wall-clock time in HH:MM (24-hour) format."},
		"storage.backup_every":                                {Label: "Backup Frequency", Enum: []string{"daily", "weekly"}},
		"storage.backup_retention":                            {Label: "Backup Retention Count", Min: numPtr(3), Max: numPtr(30)},
		"runtime.delivery_mode":                               {Label: "Delivery Mode", Help: "How concurrent inbound messages interact with an active turn.", Enum: []string{string(turn.DeliveryModeQueue), string(turn.DeliveryModeSteer), string(turn.DeliveryModeInterrupt)}},
		"runtime.max_pending_steers":                          {Label: "Max Pending Steers", Min: numPtr(1), Max: numPtr(64)},
		"runtime.max_consecutive_tool_errors":                 {Label: "Max Consecutive Tool Errors", Min: numPtr(1)},
		"runtime.max_loop_nudges":                             {Label: "Max Loop Nudges", Min: numPtr(0), Max: numPtr(3)},
		"terminal.plain_approval":                             {Label: "Plain Terminal Approval", Enum: []string{"deny"}},
		"webhook.requests_per_minute":                         {Label: "Requests / Minute", Min: numPtr(1)},
		"webhook.triggers[].mode":                             {Label: "Trigger Mode", Enum: []string{trigger.ModeLLMTurn, trigger.ModeDirectBroadcast}},
		"webhook.triggers[].destination":                      {Label: "Broadcast Destination", Widget: "broadcast_alias"},
		"workflows.max_concurrent_steps":                      {Label: "Max Concurrent Steps", Min: numPtr(1)},
		"tools.fetch.max_redirects":                           {Label: "Max Redirects", Min: numPtr(0), Max: numPtr(10)},
		"tools.fetch.web_only_fetches_per_run":                {Label: "Web-Only Fetches / Run", Min: numPtr(0), Max: numPtr(50)},
		"tools.fetch.tainted_fetches_per_turn":                {Label: "Tainted Fetches / Turn", Min: numPtr(0), Max: numPtr(20)},
		"tools.git.max_diff_bytes":                            {Label: "Max Diff Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(262144)},
		"tools.git.max_diff_lines":                            {Label: "Max Diff Lines", Min: numPtr(10), Max: numPtr(5000)},
		"tools.git.max_log_entries":                           {Label: "Max Log Entries", Min: numPtr(1), Max: numPtr(200)},
		"tools.git.max_output_bytes":                          {Label: "Max Output Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(262144)},
		"tools.exec.background.max_concurrent_global":         {Label: "Max Concurrent Global", Min: numPtr(1), Max: numPtr(64)},
		"tools.exec.background.max_concurrent_per_session":    {Label: "Max Concurrent / Session", Min: numPtr(1), Max: numPtr(16)},
		"tools.exec.background.max_output_bytes":              {Label: "Max Output Bytes", Unit: "bytes", Min: numPtr(4096), Max: numPtr(1048576)},
		"tools.exec.background.max_processes":                 {Label: "Max Processes", Min: numPtr(8), Max: numPtr(4096)},
		"tools.exec.background.max_open_files":                {Label: "Max Open Files", Min: numPtr(64), Max: numPtr(65536)},
		"tools.web_search.provider":                           {Label: "Search Provider", Enum: append([]string{""}, search.Providers()...)},
		"tools.web_search.providers[].provider":               {Label: "Search Provider", Enum: search.Providers()},
		"tools.web_search.max_results":                        {Label: "Max Search Results", Min: numPtr(1), Max: numPtr(20)},
		"tools.web_search.web_only_queries_per_run":           {Label: "Web-Only Queries / Run", Min: numPtr(0), Max: numPtr(20)},
		"tools.web_search.tainted_queries_per_turn":           {Label: "Tainted Queries / Turn", Min: numPtr(0), Max: numPtr(20)},
		"access.budgets.trusted.max_tokens_per_day":           {Label: "Trusted Max Tokens / Day", Unit: "tokens", Min: numPtr(1)},
		"access.budgets.trusted.max_turns_per_minute":         {Label: "Trusted Max Turns / Minute", Min: numPtr(1)},
		"access.budgets.public.max_tokens_per_day":            {Label: "Public Max Tokens / Day", Unit: "tokens", Min: numPtr(1)},
		"access.budgets.public.max_turns_per_minute":          {Label: "Public Max Turns / Minute", Min: numPtr(1)},
	}
}

var loadEnrichedSchemaEntries = sync.OnceValue(schemaEnrichmentRegistry)

func enrichSchemaNode(s *jsonschema.Schema, path string) {
	if s == nil || path == "" {
		return
	}
	if s.Extra == nil {
		s.Extra = map[string]any{}
	}
	entry, found := loadEnrichedSchemaEntries()[path]
	if found {
		if len(entry.Enum) > 0 && s.Type == "string" {
			vals := make([]any, len(entry.Enum))
			for i, v := range entry.Enum {
				vals[i] = v
			}
			s.Enum = vals
		}
		if entry.Min != nil && (s.Type == "integer" || s.Type == "number") {
			v := *entry.Min
			s.Minimum = &v
		}
		if entry.Max != nil && (s.Type == "integer" || s.Type == "number") {
			v := *entry.Max
			s.Maximum = &v
		}
		if entry.Help != "" {
			s.Description = entry.Help
			s.Extra["x-aura-help"] = entry.Help
		}
		if entry.Unit != "" {
			s.Extra["x-aura-unit"] = entry.Unit
		}
		if entry.Widget != "" {
			s.Extra["x-aura-widget"] = entry.Widget
		}
		if entry.Order > 0 {
			s.Extra["x-aura-order"] = entry.Order
		}
	}

	label := entry.Label
	if label == "" {
		label = deriveSchemaLabel(path)
	}
	s.Extra["x-aura-label"] = label

	if _, hasUnit := s.Extra["x-aura-unit"]; !hasUnit {
		if inferred := inferFieldUnit(path, s); inferred != "" {
			s.Extra["x-aura-unit"] = inferred
		}
	}
}

func inferFieldUnit(path string, s *jsonschema.Schema) string {
	if s == nil || (s.Type != "integer" && s.Type != "number") {
		return ""
	}
	key := leafSchemaKey(path)
	switch {
	case strings.HasSuffix(key, "_micros"):
		return "usd_micros"
	case strings.HasSuffix(key, "_usd"):
		return "usd"
	case strings.HasSuffix(key, "_days"):
		return "days"
	case strings.HasSuffix(key, "_hours"):
		return "hours"
	case strings.HasSuffix(key, "_minutes"):
		return "minutes"
	case strings.HasSuffix(key, "_seconds"):
		return "seconds"
	case strings.HasSuffix(key, "_ms"):
		return "milliseconds"
	case strings.HasSuffix(key, "_tokens"):
		return "tokens"
	case strings.HasSuffix(key, "_bytes"):
		return "bytes"
	case strings.HasSuffix(key, "_percent"):
		return "percent"
	case strings.HasSuffix(key, "_hz"):
		return "hz"
	case strings.HasSuffix(key, "_fps"):
		return "fps"
	case strings.HasSuffix(key, "_px"):
		return "px"
	default:
		return ""
	}
}

func leafSchemaKey(path string) string {
	cleaned := strings.TrimSuffix(path, "[]")
	cleaned = strings.TrimSuffix(cleaned, ".*")
	if idx := strings.LastIndexByte(cleaned, '.'); idx >= 0 {
		cleaned = cleaned[idx+1:]
	}
	return strings.TrimSuffix(cleaned, "[]")
}

func schemaAcronym(lower string) (string, bool) {
	switch lower {
	case "a2a":
		return "A2A", true
	case "a2ui":
		return "A2UI", true
	case "api":
		return "API", true
	case "apns":
		return "APNs", true
	case "c2pa":
		return "C2PA", true
	case "ca":
		return "CA", true
	case "cas":
		return "CAS", true
	case "comfyui":
		return "ComfyUI", true
	case "cpu":
		return "CPU", true
	case "dms":
		return "DMs", true
	case "dom":
		return "DOM", true
	case "e164":
		return "E.164", true
	case "env":
		return "Env", true
	case "fcm":
		return "FCM", true
	case "fps":
		return "FPS", true
	case "ha":
		return "HA", true
	case "hlc":
		return "HLC", true
	case "html":
		return "HTML", true
	case "http":
		return "HTTP", true
	case "hz":
		return "Hz", true
	case "id":
		return "ID", true
	case "ids":
		return "IDs", true
	case "imap":
		return "IMAP", true
	case "json":
		return "JSON", true
	case "lan":
		return "LAN", true
	case "llm":
		return "LLM", true
	case "lsp":
		return "LSP", true
	case "mcp":
		return "MCP", true
	case "mime":
		return "MIME", true
	case "ms":
		return "ms", true
	case "ner":
		return "NER", true
	case "oauth":
		return "OAuth", true
	case "pii":
		return "PII", true
	case "psp":
		return "PSP", true
	case "px":
		return "px", true
	case "rfc7009":
		return "RFC 7009", true
	case "sha256":
		return "SHA-256", true
	case "smtp":
		return "SMTP", true
	case "ssh":
		return "SSH", true
	case "stt":
		return "STT", true
	case "tls":
		return "TLS", true
	case "ttl":
		return "TTL", true
	case "tts":
		return "TTS", true
	case "ui":
		return "UI", true
	case "url":
		return "URL", true
	case "usd":
		return "USD", true
	case "ws":
		return "WS", true
	default:
		return "", false
	}
}

func deriveSchemaLabel(path string) string {
	key := leafSchemaKey(path)
	if key == "" || key == "*" {
		return "Entry"
	}
	parts := strings.Split(key, "_")
	words := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		lower := strings.ToLower(part)
		if acr, ok := schemaAcronym(lower); ok {
			words = append(words, acr)
			continue
		}
		runes := []rune(lower)
		runes[0] = unicode.ToUpper(runes[0])
		words = append(words, string(runes))
	}
	if len(words) == 0 {
		return key
	}
	return strings.Join(words, " ")
}
