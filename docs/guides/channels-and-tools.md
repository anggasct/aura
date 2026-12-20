# Channels & Tools

Aura connects to your daily messaging tools and exposes a comprehensive catalog of built-in tools, paired device capabilities, MCP servers, and out-of-process connector plugins—all mediated by the central `ToolBroker`.

## Shipped Channels

All external channels are disabled by default and enabled explicitly in `aura.yaml` or via the Control Plane:

| Channel | Config Key | Capabilities |
| --- | --- | --- |
| **First-Party App / Web / Desktop** | `channels.app` (`127.0.0.1:8285`) | Embedded Web Workspace SPA, Desktop App, Mobile App, real-time WebSocket multiplexing (`/v1/app/realtime`), durable approvals, Talk Mode audio, canvas panels, push notifications (APNs, FCM, UnifiedPush) |
| **Interactive Terminal** | `terminal` (`aura chat`) | Local TTY and `--plain` console with slash commands, inline approvals, clarifications, and session resume |
| **Discord** | `channels.discord` | Multi-account bot gateway, allowlisted user IDs, threads, media attachments, durable approvals, clarifications, slash commands, handoffs, and optional live voice (`voice-native`) |
| **Telegram** | `channels.telegram` | Long polling or webhook mode, allowlisted user IDs, group controls, media, inline durable approval cards, menus, and owner broadcasts |
| **Slack** | `channels.slack` | Socket mode / HTTP events with request signing verification, thread formatting, media, and interactive approvals |
| **Email (IMAP/SMTP)** | `channels.email` | Authenticated IMAP polling with durable cursors, SMTP outbox with reconciliation, attachments, and owner notices |
| **Matrix** | `channels.matrix` | Native Matrix sync and E2EE support (`matrix-native` capability on Linux), media, and message formatting |
| **HTTP Chat, A2A & MCP** | `channels.http` (`127.0.0.1:8284`) | OpenAI-compatible `/v1/chat/completions` & `/v1/models`, durable approvals/clarifications, Command Center control, Agent-to-Agent (A2A) federation, and optional HTTP `/v1/mcp` guarded by scoped API keys (`aura apikey`) |
| **Webhooks** | `webhook` | Signed inbound webhook listener with keyring verification, rate limiting, and zero-LLM trigger dispatch |
| **MCP Server (stdio)** | `mcp_server` (`aura mcp serve`) | Exposes allowlisted read/safe Aura operations to external MCP clients over stdio |

## Shipped Tools & Capabilities

### Filesystem & Coding

- **Workspace Filesystem (`internal/modules/filesystem`):** `read_file`, `write_file`, `edit_file`, `multi_edit`, `delete_file`, `move_file`, `list_dir`, `grep_search`, `find_files`, and `inspect_image` scoped strictly inside `tools.workspace` with automatic turn checkpoints (`tools.checkpoints`).
- **Native Local Git (`tools.git`, opt-in):** `git_status`, `git_diff`, `git_log`, `git_branch`, `git_commit`, and `git_push` (with configurable diff limits, timeouts, and optional `ssh_identity_file`).
- **Language Server Protocol (`lsp`):** Semantic code intelligence (`lsp_query`) with built-in language profiles for **Go**, **TypeScript**, **Python**, **Rust**, **C++**, and **Bash**.

### Sandboxed Execution, Browser & Desktop Automation

- **Shell Execution (`exec-linux`):** Contained command execution with allowlists (`aura exec`), output truncation, and Linux Landlock/seccomp/cgroup enforcement.
- **Code Interpreter (`code-interpreter`):** Executes pinned **Python**, **JavaScript (Node.js)**, and **Go** runtimes inside isolated, network-off run directories with bounded artifacts (`aura interpreter`).
- **Headless Browser (`browser-linux`):** Pinned Chromium runtime controlled via CDP with proxy/port filtering (`allowed_ports: [80, 443]`), DOM/screenshot/download byte limits, and MIME-type allowlists (`aura browser`).
- **Desktop GUI Automation (`desktop-linux`):** Virtual or opt-in Linux desktop GUI control managed under `aura desktop`.

### Web, Memory, Knowledge & Planning

- **Web Fetch & Search (`public-web`, `provider-search`):** Bounded HTML-to-Markdown `fetch` with redirect/size limits, and zero-key DuckDuckGo web search with optional ordered fallback (`searxng`, `brave`, `tavily`, `duckduckgo`).
- **Memory & User Profile (`memory`, `profile`):** Durable session memory summaries, FTS5 lexical recall, background consolidation, and learned owner profile facts (inspectable and forgettable via `aura memory` and `aura profile`).
- **Knowledge Base (`kb`):** Local document collections with full-text search and optional semantic embeddings (`gemini`, `openai`, or local `ollama`).
- **Planning, Goals, Workflows & Skills:** Structured `plan` / `todo` checklists, durable `goals`, declarative multi-step `workflow` definitions, reusable `skills`, specialist `staff` delegation, and multi-worker `center` (Command Center) runs.

### Real-World Integrations

- **Smart Home (`smarthome`):** Observe and control allowlisted **Home Assistant** entities (`aura home`).
- **Consent-First Meetings (`meetings`):** Live meeting capture, private Q&A, structured synthesis, and owner-approved follow-ups (`aura meetings`).
- **Voice, Talk Mode & Telephony (`voice`, `talk`, `telephony`):** Speech transcription/synthesis, real-time bidirectional Talk Mode, and two-direction voice telephony calls with disclosure policies and live call controls.
- **Ambient & Paired Device Nodes (`ambient`, `nodes`):** Universal ambient spatial devices with zero-LLM rules, plus paired phone and desktop device capabilities (camera, screen capture, location, contacts, calendar, clipboard, notifications, SMS on `directFoss`, and desktop named actions).
- **Purchases (`purchases`):** Prepare, approve, execute, and reconcile owner-approved purchases with single-use virtual cards.
- **Image Generation (`image_generation`):** Generate and edit image artifacts via `gemini_imagen`, `openai_images`, `openai_compat_images`, or `comfyui`.

## First-Party Connector Plugins

Aura ships nine out-of-process connector plugins under `plugins/` that install into quarantine and require explicit owner review and approval (`aura plugin review` + `aura plugin approve`) before activating:

| Plugin | Binary | Purpose |
| --- | --- | --- |
| `gmail` | `aura-connector-gmail` | Search, read, compose, and reply to Gmail threads |
| `github` | `aura-connector-github` | Inspect issues, pull requests, CI checks, and approved write actions |
| `google-calendar` | `aura-connector-google-calendar` | Read calendars, check free/busy, respond to, and create/update events |
| `google-drive` | `aura-connector-google-drive` | Search, read, and write Drive documents |
| `google-sheets` | `aura-connector-google-sheets` | Read and update A1 ranges in Google Sheets |
| `google-contacts` | `aura-connector-google-contacts` | Query and manage Google Contacts |
| `google-tasks` | `aura-connector-google-tasks` | List and manage Google Tasks |
| `caldav` | `aura-connector-caldav` | Standard CalDAV calendar read/write |
| `carddav` | `aura-connector-carddav` | Standard CardDAV contacts read/write |

Authorize OAuth2 or browser-session plugins securely with `aura plugin login <name>`.
