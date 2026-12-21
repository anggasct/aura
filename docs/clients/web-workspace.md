# Web App

Aura includes a built-in Web App that runs automatically whenever `aura server` is running (by default at `http://127.0.0.1:8285`). You do not need to install a separate web server to use it.

## Signing In & Pairing Browsers

Aura avoids static passwords in favor of device pairing and Passkeys:

- **First-Time Setup (`/setup`):** When you start Aura for the first time, open the one-time setup link printed in your terminal to claim ownership and enroll a Passkey (Touch ID, Face ID, Windows Hello, or a hardware security key). Once claimed, the setup page is permanently closed.
- **Adding Another Browser (`/pair`):** Generate a 5-minute pairing code from **Settings → Devices & Nodes** or by running `aura devices pair`, enter it on `/pair`, and approve the new browser from an existing device.
- **Passkey Sign-In (`/login`):** Paired browsers sign in quickly with a Passkey and use protected browser sessions with real-time live updates for chat, approvals, and notifications.

To access the Web App remotely over the internet, place Aura behind an HTTPS reverse proxy (such as Caddy or Nginx) and set your public HTTPS address in **Settings → Channels → App**. See [Running & Maintaining Aura](/operations/deployment-and-ops) for examples.

## Main Workspace Views

### Chat (`/chat`)

- **Projects & Sessions Sidebar:** Conversations are organized by **Projects** (with their attached folders) and **General** (for everyday chats without project folders). Search chats, start a new conversation, rename titles, fork a chat from an earlier message, or switch personas anytime.
- **Smart Chat Composer:**
  - Type `/` to run **slash commands** (such as `/plan`, `/todo`, `/rewind`, `/skill`, `/new`, or `/cancel`).
  - **Attach files and images** (up to 25 MiB per upload by default).
  - Pick **Fast** or **Deep** speed, **Low / Medium / High** reasoning effort, or activate a **Skill** for the current message.
  - Switch how new messages behave while Aura is replying (**Queue**, **Steer**, or **Interrupt**), or cancel an active reply mid-stream.
  - Choose whether file and shell tasks run on your main Aura server or on an online paired computer.

### Coding Workbench (Side Drawer)

When chatting inside a project, open the collapsible **Coding Workbench** drawer on the right:

| Tab | What You Can Do |
| --- | --- |
| **Files** | Browse all folders attached to the project and view file contents |
| **Diff** | Review file edits side by side |
| **Checkpoints** | View automatic snapshots taken before edits, preview a rewind, and restore both chat and files together |
| **Logs** | Inspect tool activity and error details for the current conversation |

### Live Agents (`/agents`)

Watch coordinated multi-agent runs in real time, see each worker's progress and message board, send steering notes, or cancel a run.

### Canvas (`/canvas`)

View interactive cards, tables, charts, and forms created by Aura during a conversation, as well as isolated interactive views provided by external tools.

### Talk Mode Drawer

Open the **Talk Mode** drawer for hands-free, two-way voice conversation right in your browser, with live transcripts of both your speech and Aura's replies.

## Inbox & Operations (`/ops/*`)

Monitor everything happening in Aura from one place:

- **Inbox & Approvals (`/ops/inbox`):** Approve or deny pending action requests (with Passkey confirmation for sensitive actions), answer Aura's clarifying questions, and read notifications—including scheduled task updates and daily briefs.
- **Nodes (`/ops/nodes`):** Check online status and allowed folders for paired desktop and mobile devices, or jump straight into a chat targeting a specific computer.
- **Health (`/ops/health`):** View Aura's self-hosted client error and crash log across your Web, Desktop, and Mobile apps, filter by status or severity, inspect details, and mark issues resolved or ignored—with zero third-party error tracking.
- **Reviewer (`/ops/reviewer`):** Pause, resume, or undo rules used by the optional Action Reviewer.
- **Schedules (`/ops/schedules`):** Inspect recurring scheduled tasks and recent run history.
- **Goals (`/ops/goals`):** Track long-running personal goals and their permission limits.
- **Panic (`/ops/panic`):** Immediately stop active tasks and remote execution if something unexpected happens.

## Settings (`/settings/*`)

Manage all everyday settings directly from your browser without editing files by hand (unless you have intentionally locked your server to file-only mode):

| Section | What You Configure |
| --- | --- |
| **Projects** | Create projects, attach one or more local or remote folders, set read-only permissions, and define default instructions |
| **Models & Budget** | Connect AI providers, discover models automatically, assign Primary/Fallback/Fast roles, and set daily/monthly spending limits |
| **Personas & Staff** | Create assistant personas, choose animated avatars, configure channel routing, and set up subagents or specialists |
| **Secrets Vault** | Store and update encrypted API keys and bot tokens (values are never shown back in plain text), plus guided migration for older file-based secrets |
| **Channels** | Connect Discord, Telegram, Slack, Matrix, Email, Mobile push notifications, and the HTTP API |
| **Self-Improvement** | Turn optional self-improvement on or off, choose per-area approval levels, and set proposal budgets |
| **Memory & Knowledge** | Manage your static owner profile, memory retention, semantic embeddings, knowledge base retrieval, and skills |
| **Voice & Media** | Configure speech-to-text, text-to-speech, Talk Mode, image inspection, image generation, calls, and meetings |
| **Tools & Extensions** | Enable Git tools, web search providers, workflows, external MCP servers, connector plugins, code runner, and browser tools |
| **Broadcast & Proactive** | Set quiet hours, notification destinations, morning/evening briefs, scheduled tasks, and goals |
| **Security & Governance** | Adjust approval mode, sandbox protection, Passkeys, Action Reviewer, owner rules, lifecycle hooks, and purchase limits |
| **Devices & Nodes** | Manage paired devices, workspace allowlists, ambient sensors, canvas, and Home Assistant integration |
| **Mesh & Sync** | Configure encrypted multi-device sync, cloud privacy scrubbing, backup archives, and Git sync |
| **Runtime & Ops** | Adjust client diagnostics, logging, retries, default message delivery mode, health checks, and storage |
| **Advanced Inspector** | Form-based editor across all settings with dry-run diff previews and YAML import/export |
| **Revisions** | View every saved settings change and roll back to an earlier revision anytime |
