# Channels, Webhooks & Broadcaster

Every messaging channel, terminal console, HTTP endpoint, and inbound webhook in Aura feeds into the exact same **Durable Turn Engine** and **ToolBroker**. Channels are pure transports—never separate agent runtimes or duplicate state stores.

## One Runtime, Many Personas & Principals

Aura is designed for a single operator running multiple specialized personas (`agents.definitions`) across multiple bot accounts and channels:

- **Principal Classes (`owner`, `trusted`, `public`):** Every incoming message resolves its principal class once at ingress (via `owner.identities`, channel allowlists, or DM pairing grants managed with `aura pairing`) and stamps it permanently onto the durable turn descriptor.
- **Capability Ceilings:** `public` ⊂ `trusted` ⊂ `owner`. Owner-private data (static owner profile, learned profile, owner memory) is **never** attached for non-owner principals. Non-owner approval requests route exclusively to the owner.
- **Scored Bindings (`bindings`):** Route messages deterministically to personas by specificity (`user > thread > channel > guild > account default`) and inspect routing with `aura bindings`.
- **Portable Chat Commands:** Common slash commands (`/help`, `/status`, `/session`, `/new`, `/cancel`, `/skill`, `/skill-create`, `/plan`, `/todo`, `/rewind`, `/security`) work consistently across supported chat channels.
- **Safe Public Service:** Personas opened to non-owners support per-principal token budgets, turn rate limits, DM pairing, operator handoff (`aura handoff`), `/forgetme` erasure (`aura principal`), and pre-admission persona evaluations (`aura persona eval`).

## Interactive Terminal Console (`aura chat`)

Aura's local-first TTY interface with zero network requirements beyond your model provider:

```bash
aura chat
aura chat --persona engineer --session my-work
aura chat --plain     # Line-oriented plain mode for scripts & accessibility
```

- Streams model output with bounded backpressure, inline interactive approval prompts (bound one-shot to exact argument digests), inline `ask_question` clarification prompts, slash commands, and clean crash/restart resume.

## Discord Gateway (`channels.discord`)

Full-featured multi-account Discord bot gateway with durable resume and rich interactive controls:

- **Multi-Account & Thread Ownership:** Run multiple Discord bots (`channels.discord.accounts[]`) mapped via `bindings[]`. Mentioning Aura in a guild channel creates one dedicated public thread with in-thread replies (falling back cleanly to the channel on thread errors).
- **Durable Approvals & Clarifications:** Renders restart-safe interactive buttons for tool approvals (`ad:` cards), workflow proposals, and `ask_question` clarifications (`aq:` cards).
- **Media, Coalesced Edits & Link-Preview Safety:** Handles hardened vision image attachments (with denied-identity no-fetch gating), coalesced streaming edits, live Command Center progress checklists, and suppresses link previews by default (`link_previews: false`; tainted text never renders link previews).
- **Live Voice Channels (`voice-native`):** Built with `make build-voice-native` (`CGO_ENABLED=1`, `libopus`), Aura joins Discord voice channels with AEAD transport encryption, DAVE end-to-end encryption, and pre-decode owner SSRC isolation so only the verified owner's audio stream is decoded.

## Telegram Gateway (`channels.telegram`)

Supports both **durable long polling** (zero public IP needed) and authenticated **webhook mode** with graceful drain:

- **Private Chats, Allowlisted Groups & Forum Topics:** Owner private chats, paired users, and allowlisted groups/topics with HTML formatting, typing/presence indicators, and media/vision/voice-note intake.
- **Interactive Inline UX:** Restart-safe inline keyboard cards for tool approvals, workflow proposals, and `ask_question` clarifications, plus non-blocking slash command progress updates for long-running operations like compaction.
- **Owner Broadcasts:** Native broadcast destination with quiet-hours release and link-preview suppression.

## Slack Gateway (`channels.slack`)

Authenticated dual-transport Slack Bot Gateway supporting both **Socket Mode** (outbound WebSocket, ideal behind NAT/firewalls) and **Events API** (HTTP request signing verification):

- Durable message deduplication, thread-aware formatting, media intake, Effect Journal delivery receipts, and single-use cryptographic approval tokens.

## Matrix E2EE Gateway (`channels.matrix`)

Native Matrix/Element protocol gateway (`matrix-native` capability profile on Linux):

- Dedicated encrypted SQLite crypto store, directional **Olm/Megolm** end-to-end encryption, crash-safe `/sync` cursors, media handling, and deterministic effect receipts.

## Email Inbox Channel (`channels.email`)

Per-persona authenticated IMAP/SMTP email gateway:

- **Sender Authentication:** Evaluates DMARC sender authentication on incoming mail and maps email threads cleanly to durable sessions.
- **Durable SMTP Outbox:** Outgoing replies and opt-in `email_send` tool calls execute through the Effect Journal with reconcilers to avoid duplicate sends after transient SMTP errors.
- **Safety Boundaries:** Quoted and forwarded email content automatically marks the session tainted; supports attachments, public gates, owner approvals, operator handoff, and principal erasure.

## OpenAI-Compatible HTTP Chat API (`channels.http`)

Serve Aura personas to external apps, IDE plugins, and scripts on `channels.http.listen_address` (default `127.0.0.1:8284`):

- **Scoped Persona-Bound API Keys (`aura apikey`):** Hashed keys scoped to specific personas and principal permissions.
- **Standard Endpoints:**
  - `GET /v1/models` — lists available personas exposed over HTTP
  - `POST /v1/chat/completions` — supports both non-streaming JSON and streaming **SSE** responses with keepalives, disconnect cancellation, bounded untrusted client history, and key-principal session isolation.
- **Operator & Protocol Endpoints on `channels.http`:** Also hosts owner `/v1/approvals*`, `/v1/clarifications*`, `/v1/command-center/runs*` (SSE), A2A federation endpoints, and optional HTTP MCP (`/v1/mcp`).

## Inbound HMAC Webhooks (`webhook`)

Trigger Aura turns, workflows, or zero-LLM pre-check scripts from CI/CD pipelines, GitHub, monitoring alerts, or automation tools:

- **Cryptographic Verification & Rotation:** Validates HMAC signatures with published test vectors, bounded request parsing, per-key `accept_until` rotation windows, rate limiting, and fail-closed empty-secret keyrings.
- **Replay-Safe Durable Admission:** Persists `webhook_execution` rows with idempotency keys—exact replays return the original execution record while changed bodies with a reused key return a conflict error.
- **Status Polling & Zero-LLM Triggers:** Query execution state via authenticated `GET /webhook/executions/{id}`, or attach a sandboxed zero-LLM script trigger so noisy webhook events filter out at `$0` token cost.

## Channel Broadcaster (`broadcast` · `aura broadcast`)

Aura's unified outbound notification engine delivers proactive briefs, cron summaries, health alerts, and agent notices reliably across **Discord**, **Telegram**, and the native **`app` Inbox** (Web Workspace, Desktop, and Mobile push):

```yaml
broadcast:
  timezone: UTC
  quiet_hours:
    enabled: true
    start: "23:00"
    end: "07:00"
  max_digest_items: 20
  max_digest_bytes: 12000
  max_attempts: 3
  min_dispatch_gap: 5s
  agent_notices_per_hour: 10
  agent_notices_per_session_hour: 3
  destinations:
    inbox: "app:owner"
    ops_tg: "telegram:main:123456789"
    ops_dc: "discord:main:dm:123456789012345678"
  fallback:
    ops_tg: "app:owner"
  owner_destination: inbox
```

- **Native `app` Inbox Delivery (`app:owner`):** Delivers real-time activity frames over `/v1/app/realtime` to connected Web/Desktop/Mobile clients **and** automatically enqueues push notifications (`FCM`, `APNs`, or `UnifiedPush`) for paired mobile devices.
- **DST-Exact Quiet Hours & Digests:** Non-urgent notices arriving during quiet hours are held durably until quiet hours end and consolidated into deterministic digests; `urgent` alerts bypass quiet hours immediately.
- **Effect-Linked Reliability & Fallback:** Every delivery links to an Effect Journal receipt with bounded retries, automatic fallback routing on definitive delivery failure, and `unknown`-stop semantics on ambiguous network outcomes (inspectable and reconcilable via `aura broadcast`).
