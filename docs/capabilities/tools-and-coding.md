# Projects, Coding, Voice & Extensions

Aura can work with your local files and code, search the web, talk with you by voice, display interactive panels, and connect to external services like Gmail, GitHub, and Google Calendar. Every action goes through the same approval and permission system, and you choose which capabilities are enabled.

## Multi-Project Workspaces

Instead of limiting Aura to a single folder, you can organize your work into **Projects**—each with its own folders, chats, and optional instructions:

1. Open **Settings → Projects** (or click **New Project** in the chat sidebar on Web, Desktop, or Mobile).
2. Name your project, pick an optional color or icon, and optionally set a default persona, default AI model, or standing project instructions (such as coding conventions or tone).
3. Attach one or more folders—either from your Aura server or from an approved folder on a paired laptop or desktop computer—and choose whether each folder is **Read-Only** or **Read/Write**.

Chats started inside a project stay grouped under that project in your sidebar, while general conversations live under **General**. Aura can only read or edit files inside the folders attached to the active project.

### Coding Workbench & Undo Checkpoints (`/rewind`)

When working in a project in the Web or Desktop App, open the **Coding Workbench** side drawer alongside your chat:

- **Files:** Browse all folders attached to your project and inspect files.
- **Diff:** Review file edits clearly before or after Aura makes changes.
- **Checkpoints:** Before Aura modifies project files, it automatically saves a snapshot checkpoint. Use `/rewind` in chat (or click **Checkpoints** in the workbench) to preview and roll back both the conversation and your files together.
- **Logs:** Review tool activity and error details for the active chat.

You can also use **Plan Mode** (`/plan`) to ask Aura to write out a read-only plan for your approval before making edits, and **Todo Checklists** (`/todo`) to track multi-step tasks.

## Coding Tools: Git, Code Intelligence & Sandboxed Execution

Enable or customize coding tools under **Settings → Tools & Extensions**:

- **Built-In Git Tools (Opt-In):** Turn on local Git support when you want Aura to check `git status`, view diffs and commit history, create branches, commit changes, or push. Mutating Git actions show a preview approval card first and hide any secrets from command output.
- **Code Intelligence (LSP):** Aura can look up symbol definitions, references, types, and compiler diagnostics for **Go**, **TypeScript**, **Python**, **Rust**, **C++**, and **Bash** inside read-only sandboxes.
- **Shell Commands & Background Jobs (Linux):** On Linux servers built with shell support, Aura can run bounded commands inside an OS sandbox and supervise longer builds or test suites in the background. You can manage allowed commands and stop background jobs anytime.
- **Sandboxed Code Runner (Linux):** Run isolated **Python**, **JavaScript (Node.js)**, and **Go** scripts with internet access turned off by default and strict memory/time limits—great for data analysis, calculations, charts, or CSV processing.
- **Batch Read-Only Scripts (Opt-In):** For complex inspections, Aura can optionally run a short sandboxed script that batches multiple read-only tool lookups together in a single step, while still checking every permission.

## Web Search, Browsing & Desktop Control

- **Web Reading & Search:** Aura can fetch public web pages and search the web using DuckDuckGo right out of the box—no search API key needed. If you prefer **SearXNG**, **Brave Search**, or **Tavily**, configure them and set a fallback order in **Settings → Tools & Extensions**.
- **Headless Web Browser (Linux, Optional):** On Linux hosts built with browser support, Aura can open pages, interact with sites, and take screenshots inside an isolated headless Chromium browser with strict memory, port, and download limits. Content read from the web is always treated as untrusted so hidden instructions on a webpage cannot trigger unsafe actions.
- **Desktop Control (Optional):** Supports an isolated virtual desktop on Linux, or opt-in control of a paired computer screen behind a multi-step safety opt-in, visual approval previews before actions, and an instant Panic stop button.

## Vision, Image Generation & Persona Avatars

Manage media features under **Settings → Voice & Media**:

- **Image Inspection:** Attach screenshots, receipts, diagrams, or photos in chat (Web, Desktop, Mobile, Discord, Telegram, Email, or Terminal). Aura checks images safely before sending them to a vision-capable model and strips unnecessary file metadata.
- **Image Generation & Editing:** Connect **Google Imagen**, **OpenAI Images**, an OpenAI-compatible image endpoint, or a self-hosted **ComfyUI** server to generate or edit images with its own separate budget limit, 384px thumbnails, FTS5 prompt search, cost/time estimates, cancellation, IPTC/C2PA AI provenance metadata, and gallery persistence across chat deletion. See [Saved Views & Pictures](/guides/saved-views).
- **Animated Avatars:** Optionally enable smooth, audio-synced visual avatars for your personas under **Settings → Personas**.

## Voice, Live Talk Mode, Calls & Meetings

Configure speech and audio options under **Settings → Voice & Media**:

| Feature | Where to Use It | What It Does |
| --- | --- | --- |
| **Voice Notes & Spoken Replies** | Telegram, Discord, Mobile, Web | Transcribes your voice messages to text and can reply with spoken audio. |
| **Hands-Free Talk Mode** | Web App, Desktop App, Mobile App | Live two-way voice conversation with automatic speech detection, live transcripts, optional wake word, and natural interruption when you start speaking. |
| **Discord Live Voice** | Discord (built into standard Linux binary) | Join your private Discord voice channel with pure-Go Opus encrypted audio and owner-only voice isolation (no CGO required). |
| **Voice Calls (Telephony)** | Optional setup in **Settings → Voice & Media** | Make or receive calls with required AI disclosure, no silent recording, live listen-in or takeover, and a dedicated spending cap. |
| **Meeting Companion** | Optional setup in **Settings → Voice & Media** | Consent-first meeting notes with local-priority transcription, private Q&A during or after a meeting, and approval-gated follow-up drafts. |

## Interactive Canvas & Saved Views

When plain text is not enough, Aura can open interactive views in chat panels and let you keep them as **Saved Views** (see [Saved Views & Pictures](/guides/saved-views)):

- **Interactive Panels & Forms:** Aura can display structured cards, tables, charts, metrics, progress indicators, checklists, and forms inside a chat. Keeping a panel creates an owner-owned saved view with version history, cross-device form drafts, optional read-only (`access: look`) scheduled refresh, and pure-Go CSV/PNG/PDF export.
- **Isolated External App Views:** External MCP integrations that include interactive web views run inside zero-network sandboxed frames (`connect-src 'none'`, AST-stripped HTML comments and inline handlers, private closure bridge nonces, user-activation checks, and rate limiting) with scriptless static snapshots if the app disconnects.

## Skills, External Tools (MCP) & Connector Plugins

Extend Aura safely from the top-level **Plugins** hub (`/plugins` on Web/Desktop, **Hub → Plugins** on Mobile) or **Settings → Tools & Extensions**:

- **Reusable Skills:** Skills are reusable playbooks of domain instructions (and optional sandboxed scripts) that you can activate in any chat with `/skill <name>` or let Aura pick automatically. Any new or AI-drafted skill starts quarantined until you review and approve it.
- **External Tool Servers (MCP) & Curated Presets:** Connect Aura to external Model Context Protocol (MCP) tool servers over local commands or HTTPS using one-click curated presets (**Context7**, **Playwright**, **Notion**, **Supabase**, **Linear**, **Figma**, **Brave Search**, **PostgreSQL**) or custom entries. Aura reviews and locks tool definitions when you first approve a server so a remote tool cannot silently change its behavior later. You can also expose selected safe Aura features (like searching your memory or knowledge base) to other MCP-compatible apps.
- **Official Connector Plugins & In-App Connect:** Connect Aura to your everyday accounts with separate, isolated connector plugins:
  - **Gmail** · **GitHub** · **Google Calendar** · **Google Drive** · **Google Sheets** · **Google Contacts** · **Google Tasks** · **CalDAV** · **CardDAV**
  - Plugins install quarantined until you review their declared tools and network egress hosts and approve them (with **Enable for Aura** selected by default). Authorize Google Workspace plugins in-app via browser PKCE OAuth2 after a 1-time shared Google OAuth setup in Aura's Secret Vault, enter GitHub or CalDAV/CardDAV credentials directly into the Vault modal, or use `aura plugin login <name>` on the CLI. Plugins reload cleanly without restarting Aura, and any misbehaving plugin is automatically isolated so the rest of your assistant stays up and running.
