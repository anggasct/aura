# Channels & Tools Matrix

Aura connects to your daily messaging apps and exposes a comprehensive catalog of built-in tools, paired device capabilities, MCP servers, skills, and out-of-process connector plugins—all mediated by the central `ToolBroker`.

::: tip Looking for Deep-Dive Guides?
- See [Channels, Webhooks & Broadcaster](/clients/channels) for setup details on Discord, Telegram, Slack, Matrix E2EE, Email, HTTP Chat API, Webhooks, and Broadcaster routing.
- See [Tools, Coding & Multimodal](/capabilities/tools-and-coding) for detailed guides on workspace coding tools, `/rewind`, Code Interpreter, Browser, Vision, Voice/Talk Mode, A2UI/MCP Apps Canvas, MCP, Skills, and Plugins.
:::

## Shipped Channels

All external channels are disabled by default and enabled explicitly via the [Zero-YAML Control Plane](/guides/configuration) or `aura.yaml`:

| Channel | Config Key | Highlights |
| --- | --- | --- |
| **First-Party App / Web / Desktop** | `channels.app` (`127.0.0.1:8285`) | Embedded [Web Workspace](/clients/web-workspace), [Desktop App](/clients/desktop), [Mobile App](/clients/mobile), multiplexed WebSocket (`/v1/app/realtime`), durable approvals, Talk Mode audio, A2UI/MCP canvas, push notifications (APNs, FCM, UnifiedPush), and native `app:owner` broadcast inbox |
| **Interactive Terminal** | `terminal` (`aura chat`) | Local TTY and `--plain` console with slash commands, inline approvals, clarifications, and crash-safe resume |
| **Discord** | `channels.discord` | Multi-account bot gateway, allowlisted IDs, auto-threads, media/vision, durable approvals, clarifications, slash commands, handoffs, and optional live voice (`voice-native` with Opus/AEAD/DAVE E2EE) |
| **Telegram** | `channels.telegram` | Durable long polling or authenticated webhook mode, allowlisted users/groups/forum topics, media/vision/voice, inline approval/clarification cards, non-blocking command progress, and broadcasts |
| **Slack** | `channels.slack` | Socket Mode and Events API with request signing, durable dedupe, thread formatting, media, effect receipts, and single-use approvals |
| **Email (IMAP/SMTP)** | `channels.email` | Per-persona IMAP polling with DMARC verification, thread sessions, Effect Journal SMTP replies, attachments, and `email_send` |
| **Matrix** | `channels.matrix` | Native Matrix sync with encrypted SQLite Olm/Megolm E2EE (`matrix-native` on Linux), media, and deterministic effect receipts |
| **HTTP Chat, A2A & MCP** | `channels.http` (`127.0.0.1:8284`) | OpenAI-compatible `/v1/chat/completions` & `/v1/models`, `/v1/approvals*`, `/v1/clarifications*`, `/v1/command-center/runs*` SSE, A2A federation, and optional HTTP `/v1/mcp` guarded by scoped API keys (`aura apikey`) |
| **Inbound Webhooks** | `webhook` | HMAC-signed inbound webhook listener with key rotation, replay-safe admission, status polling, and zero-LLM pre-check script triggers |
| **MCP Server (stdio)** | `mcp_server` (`aura mcp serve`) | Exposes strictly allowlisted non-host Aura operations to external MCP clients over stdio |

## Shipped Tools & Capabilities

### Filesystem, Git, LSP & Execution

- **Workspace Filesystem:** `read_file`, `write_file`, `edit_file`, atomic `multi_edit`, `delete_file`, `move_file`, `list_dir`, `grep_search`, `find_files`, and `inspect_image` confined strictly inside `tools.workspace` with automatic turn checkpoints (`/rewind`).
- **Native Local Git (`tools.git`, opt-in):** `git_status`, `git_diff`, `git_log`, `git_branch`, `git_commit`, and `git_push`.
- **Language Server Protocol (`lsp_query`):** Read-only sandboxed semantic code intelligence for **Go**, **TypeScript**, **Python**, **Rust**, **C++**, and **Bash**.
- **Shell Execution & Background Jobs (`exec-linux`):** Landlock/seccomp/cgroup contained execution (`aura exec`) plus supervised background jobs (`exec(background: true)`, `exec.jobs-*`).
- **Programmatic Batch Orchestration (`code_mode_run`):** Sandboxed Python 3 read-only batch tool calls over stdio JSON-RPC through `ToolBroker`.
- **Sandboxed Code Interpreter (`code-interpreter`):** Pinned **Python**, **JavaScript (Node.js)**, and **Go** runtimes (`code_execute`, `aura interpreter`) with zero network and atomic artifact extraction.
- **Headless Browser (`browser-linux`) & Desktop GUI (`desktop-linux`):** Pinned Chromium CDP (`aura browser`) and virtual or 5-gate opt-in live desktop automation (`aura desktop`).

### Web, Memory, Knowledge & Orchestration

- **Web Fetch & Search (`public-web`, `provider-search`):** Bounded HTML-to-Markdown `web_fetch` and zero-key DuckDuckGo `web_search` with optional ordered fallback (`searxng`, `brave`, `tavily`, `duckduckgo`).
- **Memory, Consolidation & Profile (`memory`, `profile`, `archive`):** FTS5 + hybrid semantic recall, idle Entity-Relation Graph & Procedural Playbooks, learned & static owner profiles, and signed/encrypted `aura-archive.v1` portability.
- **Knowledge Base (`kb`):** Local document collections with `auto` or `on_demand` retrieval, trusted digest vouching (`aura kb trust`), and optional Gemini/OpenAI/Ollama embeddings.
- **Planning, Workflows, Skills & Multi-Agent:** Plan Mode (`aura plan`), Todo lists (`aura todo`), Lasting Goals (`aura goals`), Declarative & Dynamic Workflows (`aura workflow`), `agentskills.io` Skills (`aura skills`), Subagents (`aura children`), Chief of Staff (`aura staff`), and Command Center (`aura center`).

### Multimodal & Real-World Integrations

- **Vision, Image Gen & Avatars:** Hardened vision decoder (`inspect_image`), multi-provider image generation (`aura images`), and 60fps audio-synced persona avatars (`aura avatar`).
- **Voice, Talk Mode, Telephony & Meetings:** Voice notes/TTS (`aura voice`), Discord live voice (`voice-native`), full-duplex Talk Mode (`aura talk`), two-direction telephony (`aura telephony`), and consent-first Meeting Companion (`aura meetings`).
- **Interactive Canvas (`canvas`):** Declarative A2UI v1 panels and origin-isolated MCP App iframes/WebViews.
- **Smart Home, Ambient Bus, Device Nodes & Purchases:** Home Assistant control (`aura home`), universal ambient spatial nodes (`aura ambient`), paired phone/desktop device nodes (`aura nodes`), and biometric-gated single-use virtual card purchases (`aura purchases`).

## First-Party Connector Plugins

Aura ships nine out-of-process connector plugins under `plugins/` that install into quarantine and require explicit owner review and approval (`aura plugin review` + `aura plugin approve`) before activating, with zero-downtime hot-reload (`aura plugin reload`) and optional signed curated registry discovery (`aura plugin search` / `aura plugin install`):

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
