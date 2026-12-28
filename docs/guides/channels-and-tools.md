# Supported Channels & Tools

This page gives a quick overview of every app, messaging channel, built-in tool, and connector plugin available in Aura. All supported built-in host capabilities (including pure-Go Matrix E2EE and pure-Go Discord Voice Channel on Linux) are compiled and enabled automatically on first install—and can be restricted anytime in **Settings → Security & Reviewer**—while external chat channels and third-party plugins stay off until you connect them in **Settings** or **Plugins**.

::: tip Looking for step-by-step guides?
- See [Messaging Channels & Notifications](/clients/channels) for details on Discord, Telegram, Slack, Matrix, Email, HTTP API, Webhooks, and Quiet Hours.
- See [Projects, Coding, Voice & Extensions](/capabilities/tools-and-coding) for details on Projects, `/rewind`, Git, Code Runner, Browser, Voice, Talk Mode, Canvas, Skills, MCP, and Plugins.
:::

## Supported Apps & Channels

| Channel | Where to Enable / Use | Highlights |
| --- | --- | --- |
| **Web, Desktop & Mobile Apps** | Built-in (`http://127.0.0.1:8285`) · **Settings → Channels → App** | Full chat, Projects, Coding Workbench, Live Agents, Canvas, Talk Mode, Approvals Inbox, Client Health Diagnostics, and Mobile Push Notifications (APNs, FCM, UnifiedPush) |
| **Terminal Console** | `aura chat` | Local command-line chat and `--plain` script mode with slash commands, inline approvals, and crash-safe resume |
| **Discord** | **Settings → Channels → Discord** | Multiple bot accounts, automatic threads, image attachments, interactive approval buttons, slash commands, and optional live voice channels |
| **Telegram** | **Settings → Channels → Telegram** | Long polling (no public IP needed) or webhook mode, private chats, groups, forum topics, voice notes, images, and inline approval buttons |
| **Slack** | **Settings → Channels → Slack** | Socket Mode (works behind firewalls) or Events API, thread replies, media support, and single-use approvals |
| **Email (IMAP/SMTP)** | **Settings → Channels → Email** | Per-persona inbox with sender authentication checks, threaded conversations, attachments, and approval-gated sending |
| **Matrix** | **Settings → Channels → Matrix** | End-to-end encrypted rooms and media support on Linux |
| **HTTP API** | **Settings → Channels → HTTP** | OpenAI-compatible chat API for IDE plugins and scripts (`POST /v1/chat/completions`), plus owner-only team group routes (`GET /v1/team/groups`, `GET /v1/team/groups/{id}`, `GET /v1/team/groups/{id}/events` SSE, `POST /v1/team/groups/{id}/message`, `POST /v1/team/groups/{id}/cancel`), guarded by scoped API keys (`aura apikey`) |
| **Incoming Webhooks** | **Settings → Runtime & Ops** | Signed triggers from CI, GitHub, or monitoring tools with duplicate protection and optional pre-check scripts |
| **MCP Server** | **Settings → Tools & Extensions** · `aura mcp serve` | Share strictly allowlisted safe Aura capabilities (such as memory or knowledge search) with other MCP-compatible apps |

## Built-In Tools & Capabilities

### Projects, Files & Coding

- **Multi-Project File Tools:** Read, create, edit, atomically multi-edit, move, delete, list, and search files strictly inside the folders attached to the active project, with automatic undo checkpoints (`/rewind`).
- **Local Git Tools (Opt-In):** Inspect status, diffs, and commit history, create branches, commit, and push—with preview approval cards before changing repository state.
- **Code Intelligence (LSP):** Look up definitions, references, types, and diagnostics for **Go**, **TypeScript**, **Python**, **Rust**, **C++**, and **Bash**.
- **Shell Commands & Background Jobs (Linux):** Run bounded commands and monitor background builds or test suites inside an OS sandbox.
- **Sandboxed Code Runner (Linux):** Run isolated **Python**, **JavaScript (Node.js)**, and **Go** scripts with internet access off by default and clean file/chart output.
- **Headless Browser & Desktop Control (Linux, Optional):** Isolated Chromium web automation and virtual or explicitly approved desktop automation.

### Web, Memory, Knowledge & Automation

- **Web Reading & Search:** Fetch public web pages and search with DuckDuckGo out of the box, or configure SearXNG, Brave Search, and Tavily fallback in **Settings → Tools & Extensions**.
- **Memory & Profile:** Built-in local conversation search, optional semantic search, idle topic graph and draft playbooks, static and learned owner profiles, and signed encrypted archive exports.
- **Personal Knowledge Base:** Index local Markdown, text, PDF, and office documents with automatic or on-demand retrieval and folder trust vouching.
- **Planning, Workflows & Multi-Agent:** Plan Mode (`/plan`), Todo lists (`/todo`), Lasting Goals (enabled by default with zero idle cost, mandatory `<= 1y` deadlines, structured `>= 15m` check cadences, and owner-only Inbox questions via `goals.answer`), Workflows & Routines (direct proposal saving with `workflow.save-proposal`, multi-start scheduling via `automation.starts.set`, fail-closed `acted`-guarded approval `redo`/`stop`, and per-routine serialization), Reusable Skills, Persona Delegation (enabled by default with isolated Git worktrees, live team group checklists in Telegram, Discord, and Terminal, direct owner-only clarification cards/prompts for `local_only` workers, and live steering), and Live Agents (Command Center).

### Voice, Vision & Real-World Integrations

- **Vision, Image Generation & Avatars:** Safe image inspection, multi-provider image generation (Google Imagen, OpenAI Images, ComfyUI), and optional animated persona avatars.
- **Voice, Talk Mode, Calls & Meetings:** Voice notes, spoken replies, hands-free Talk Mode, Discord live voice, optional voice calls with required AI disclosure, and consent-first Meeting Companion.
- **Interactive Canvas:** Rich tables, cards, and forms inline, plus isolated external tool views.
- **Smart Home, Sensors, Device Nodes & Purchases:** Home Assistant control, ambient sensor rules, paired phone/computer capabilities, and biometric-approved single-use virtual card purchases.

## Built-In Official Apps & Curated MCP Presets

Open **Plugins** (`/plugins` on Web/Desktop, **Hub → Plugins** on Mobile) to connect Aura's nine built-in official apps, curated MCP presets (**Context7**, **Playwright**, **Notion**, **Supabase**, **Linear**, **Brave Search**, **PostgreSQL**), custom remote or local MCP servers, and skills.

- **Single-binary built-in apps (Linux):** All nine official apps ship embedded directly inside the `aura` binary — no separate connector binaries or external registry downloads are required, and you can connect them in one hardware-confirmed step. On non-Linux hosts they appear as **Needs Linux**. Any manually installed connector override is preserved and badged **Your own version** until you choose to switch back to Aura's built-in version.
- **Encrypted Secret Vault OAuth & remote MCP OAuth:** Both built-in OAuth apps and remote OAuth MCP presets (such as **Notion** and **Linear**) store tokens encrypted inside Aura's Secret Vault. Remote MCP servers support static client IDs, OAuth Client ID Metadata Documents (`GET /v1/app/oauth/client-metadata.json`), RFC 7591 dynamic client registration, and RFC 8707 resource indicators.
- **Pinned managed Node presets (zero runtime `npx`):** Local JavaScript MCP presets (**Context7**, **Playwright**, **Supabase**, **Brave Search**, **PostgreSQL**) never run `npx` at runtime. Aura downloads pinned tarballs verified by SHA-512 SRI integrity hashes (with lifecycle scripts disabled) into read-only directories and runs them with Aura's managed Node runtime on Linux (`x86_64` and `arm64`). **Playwright** requires the `browser-linux` capability; **PostgreSQL** stores its connection string in Aura's Secret Vault and requires an explicit unconfined warning confirmation.
- See [Connecting Google Workspace Apps](/guides/connect-google) for the 4-step Google Cloud OAuth setup guide.

| Built-In App | What It Connects To |
| --- | --- |
| **Gmail** | Search, read, draft, and reply to Gmail threads |
| **GitHub** | Inspect issues, pull requests, and CI checks, plus approved write actions |
| **Google Calendar** | Check availability, read events, respond to invites, and create or update events |
| **Google Drive** | Search, read, and update Drive documents |
| **Google Sheets** | Read and update spreadsheet ranges |
| **Google Contacts** | Look up and manage contacts |
| **Google Tasks** | List and manage to-do lists and tasks |
| **CalDAV** | Standard CalDAV calendars (iCloud, Fastmail, Nextcloud, or custom HTTPS URL) |
| **CardDAV** | Standard CardDAV address books (iCloud, Fastmail, Nextcloud, or custom HTTPS URL) |
