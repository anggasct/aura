# Web Workspace

Aura embeds a unified React + Vite single-page application (`web/workspace/`) directly inside the Go binary and serves it from the first-party app listener (`channels.app`, default `127.0.0.1:8285`). No separate web server or Node runtime is required in production.

## Passwordless Authentication & Session Security

The Web Workspace never stores bearer tokens in `localStorage` or accepts tokens in URL query parameters (`?access_token=` and `?token=` are rejected except on the unclaimed `/setup` page).

- **First-Run Claim (`/setup`):** Claims ownership on an unclaimed server using the 15-minute one-time setup token (`POST /v1/app/setup/claim`), then permanently disables setup endpoints (`410 Gone`).
- **Device Pairing (`/pair`):** Pairs an additional browser using a short-lived setup code generated via `aura devices pair` (`POST /v1/app/pair/redeem`) and owner approval.
- **WebAuthn Passkey Login (`/login`):** Enrolled browsers sign in passwordlessly using WebAuthn (`POST /v1/app/web/auth/login/begin` and `/finish`).
- **Hardened Cookie Sessions:** After pairing or Passkey login, Aura issues an `HttpOnly`, `SameSite=Strict` session cookie:
  - `__Host-aura_session` with `Secure; Path=/` over HTTPS (`https://aura.example.com` or direct TLS)
  - `aura_session` on loopback (`http://127.0.0.1:8285` / `http://localhost:8285`)
- **CSRF & Origin Enforcement:** Every mutating browser request (`POST`, `PUT`, `PATCH`, `DELETE`) validates `Origin`, `Sec-Fetch-Site` (`same-origin` or `none`), and the derived `X-Aura-CSRF` header.
- **Real-Time WebSocket Multiplexing:** A single authenticated WebSocket (`/v1/app/realtime`) multiplexes `chat`, `approval`, `canvas`, `activity`, `audio`, and `system` streams with automatic reconnect and catch-up sync.

## Workspace Surfaces

### Chat & Zero-Bloat Composer (`/chat`)

- **Persona & Session Management:** Switch personas, search and filter sessions, create new chats, rename titles, fork sessions at durable event boundaries, and delete sessions.
- **Zero-Bloat Composer:**
  - Inline **slash commands** backed by `/v1/app/commands`
  - **File attachments** uploaded via `POST /v1/app/attachments` (up to `channels.app.max_upload_bytes`, default 25 MiB)
  - **Turn hints:** speed tier (`fast` / `deep`), reasoning effort (`low` / `medium` / `high`), and skill selection
  - **Turn delivery modes:** switch per session between `queue`, `steer`, and `interrupt`, or cancel an active turn mid-flight
  - **Execution target selector:** route coding and shell operations to the primary host or an online paired Executor/Standalone desktop node and workspace allowlist

### Command Center (`/agents`)

Live multi-agent orchestration view for Command Center runs and delegated child workers, showing active runs, worker status, message traces, and steering or cancellation controls.

### Interactive A2UI & MCP App Canvas (`/canvas`)

Renders agent-driven interactive UI panels in two modes:

- **A2UI Panels:** Declarative native UI components rendered directly inside the workspace with structured interaction callbacks.
- **Sandboxed MCP Apps:** Isolated `iframe` surfaces (`MCPAppFrame`) for interactive MCP tool UIs with strict origin isolation.

### Coding Workbench (Side Drawer)

Collapsible right-hand workspace drawer integrated alongside Chat with four tabs:

| Tab | Capability |
| --- | --- |
| `files` | Browse the configured workspace tree and inspect file contents |
| `diff` | Review unified diffs and worktree changes in a dedicated diff viewer |
| `checkpoints` | Inspect workspace turn checkpoints, preview a rewind operation, and atomically roll back chat + workspace state |
| `logs` | Inspect structured tool execution logs and error diagnostics for the active session |

### Zero-YAML Control Plane (`/settings/*`)

Manage host configuration and encrypted vault secrets from the browser without hand-editing YAML (unless locked by `config_mode: gitops_locked` or `--safe-mode`):

- **Models (`/settings/models`):** Configure provider definitions, capabilities, and routing.
- **Personas (`/settings/personas`):** Manage agent definitions, prompts, and model routes.
- **Nodes (`/settings/nodes`):** Inspect paired devices, roles, workspace allowlists, and online presence.
- **Mesh (`/settings/mesh`):** Inspect E2EE mesh status, key epochs, peers, and leader lease state.
- **Secrets (`/settings/secrets`):** Write or rotate host-encrypted `vault://` secrets (values are never echoed back).
- **Channels (`/settings/channels`):** Configure messaging channels (Discord, Telegram, Slack, Email, Matrix, HTTP).
- **Security (`/settings/security`):** View and update approval/sandbox modes and Passkey credentials.
- **Broadcast (`/settings/broadcast`):** Configure owner notification quiet hours, timezone, and digest limits.
- **Advanced (`/settings/advanced`):** Schema-driven patch preview with field-level tier classification, diff review, and hardware/Passkey unlock for sensitive fields.
- **Revisions (`/settings/revisions`):** Audit historical SQLite configuration overlay revisions and roll back cleanly.

### Operations Hub (`/ops/*`)

Centralized operator console with six tabs:

- **Inbox (`/ops/inbox`):** Resolve pending durable **Approvals** (`approve`, `deny`, `allow_standing`, `allow_scoped`) with WebAuthn Passkey or Ed25519 unlock proofs, answer **Clarifications**, and receive native `app:owner` **Broadcasts**.
- **Nodes (`/ops/nodes`):** Monitor paired desktop/mobile nodes, workspace availability, sandbox posture, and jump directly into a node-targeted chat.
- **Reviewer (`/ops/reviewer`):** Pause, resume, or undo independent [Action Reviewer](/security/constitution-and-governance#independent-action-reviewer-reviewer) rules.
- **Schedules (`/ops/schedules`):** Inspect recurring `cron` jobs, live run history, and scheduled runs.
- **Goals (`/ops/goals`):** Track durable owner goals and approval envelopes.
- **Panic (`/ops/panic`):** Trigger immediate stop/cancel controls during unexpected agent activity.

### Talk Mode Drawer

Low-latency voice interaction drawer streaming binary audio frames over `/v1/app/realtime` with live user and assistant transcripts.

## Enabling the Web Workspace

```yaml
channels:
  app:
    enabled: true
    listen_address: 127.0.0.1:8285
    public_base_url: https://aura.example.com # or http://127.0.0.1:8285 for local-only
```

Legacy `/admin` URLs automatically redirect to `/settings`.
