# Web App

Aura includes a built-in Web App that runs automatically whenever `aura server` is running (by default at `http://127.0.0.1:8285`). You do not need to install a separate web server to use it.

## Signing In & Pairing Browsers

Aura avoids static passwords in favor of device pairing and Passkeys:

- **First-Time Setup (`/setup`):** Open the single-use setup link printed when Aura starts (the link secret is stripped from the address bar immediately) to walk through a 4-step setup:
  1. **Make it yours:** Claim ownership and enroll a Passkey (Touch ID, Face ID, Windows Hello, or a hardware security key; if cancelled or unsupported, you can continue and add a Passkey from the Ready screen or **Settings → Security & Reviewer**). If your link expired or is missing, run `aura setup link` on the host computer and paste the new link.
  2. **Choose an AI & verify a live reply:** Aura detects local Ollama models automatically (polling every 3 seconds when Ollama is not yet running) or lets you connect **OpenAI**, **Anthropic**, **Google Gemini**, **OpenRouter**, **OpenCode Go**, or a **Custom address** (with home-network confirmation for local/LAN addresses). Before continuing, Aura runs a real live chat and tool check (`POST /v1/app/ai/check`, cancellable anytime), shows the live reply, lets you switch models, and sets a default **$10/day** spending limit for priced online models (editable from $1 to $1,000, or links to provider limits when a model's price is unknown).
  3. **Two quick questions:** Optionally enter your name, pick your safety preference (default **Ask about risky things**), confirm your auto-detected device time zone, and press **Finish** once to save and restart Aura while the page waits automatically for the new `boot_id`.
  4. **Ready:** Jump straight into **Start chatting** or follow optional next steps (**Connect your phone**, **Connect Gmail or Calendar**, or **Let Aura work in a folder**). If you claimed Aura without finishing AI setup, reloading or signing back in resumes automatically at Step 2.
- **Adding Another Browser or Device:** Open `/login` on the new browser (legacy `/pair` redirects to `/login`) and scan the QR code with your phone or enter an 8-character code from **Settings → Active Sessions & Apps → Let another browser in**. To pair a phone or desktop computer, generate a 5-minute pairing code from **Settings → This Device → Phones and computers** (or `aura devices pair`), compare the two-digit **match number** shown on both screens, review the plain-word abilities on the approval card, and approve from an existing device.
- **Calm Sign-In (`/login`, `/login?help`, `/login?key`):**
  - Open `/login` on desktop or mobile browsers to sign in without passwords. Aura discovers origin capabilities via `/v1/app/web/login-options` without leaking server hostnames or whether any credentials exist.
  - On browsers where you already enrolled fingerprint/biometric sign-in (`aura.passkey_hint`), **Sign in with fingerprint** appears first (with Conditional UI active in the background); otherwise a phone QR code + two-digit verification number appears first, auto-renewing seamlessly up to 10 times while the tab is visible (with a 15-second overlap grace window) before pausing with **Show a new code**.
  - On mobile browsers, `/login` opens an app-first view offering **Open in the Aura app** / **Get the Aura app** with a one-tap **Sign in here instead** fallback so phone users are never trapped scanning their own screen.
  - Check **This is my own computer** (`stay=true`) for a rolling persistent session (`channels.app.web.stay_days` / `max_days`), encrypted 24-hour `localStorage` chat draft preservation, and an optional post-login **Next time with your fingerprint?** prompt (`/login?key`, asked at most once every 30 days and never on insecure HTTP or shared computers). Leave it unchecked on shared computers (`stay=false`) for a browser-session cookie capped at 12 hours and tab-only `sessionStorage` AES-256-GCM encrypted drafts (`/v1/app/web/draft-key`), automatically wiped when you sign out or send your message.
  - Open **I can't sign in** (`/login?help`) to sign in using an 8-character code from another signed-in browser (**Settings → Active Sessions & Apps → Let another browser in**), your phone, or a 16-character host recovery code from `aura web login`.
  - Returning to a protected page preserves your destination path, query, and `#anchor` safely across sign-in while rejecting open-redirect targets. Signing out other browsers immediately delivers a live `session.revoked` notice (`Signed out from elsewhere`) to affected tabs.

To access the Web App remotely over the internet, place Aura behind an HTTPS reverse proxy (such as Caddy or Nginx) and set your public HTTPS address in **Settings → Channels → App**. See [Running & Maintaining Aura](/operations/deployment-and-ops) for examples.

## Main Workspace Views

### Chat (`/chat`)

- **Quiet Left Rail & Resizable Split Panes:** Conversations are organized under **Pinned**, **Projects** (with attached folders), and **Conversations** (for everyday General chats) with subtle relative timestamps, **Working** / **Needs you** status marks under chat names when background team work is active, search, persona filter, rename, fork, move, and delete actions. Deleting a chat asks you to confirm first, and asks again before also deleting chats forked from it. Drag the divider on either the left rail or right Workbench pane to resize widths (persisted locally; double-click to reset).
- **Newest first:** A chat moves to the top when a new message arrives in it. Chats that automations and alerts make on their own (including proactive, smart home and ambient alerts) are not listed among your conversations.
- **Clean Reading Stage, In-Chat Team Work Cards, Rich Message Rendering, Spending-Limit Cards & Collapsed Tool Activity:** Full-width scrolling stage with centered prose, grouped and collapsed-by-default tool activity rows (`Used N tools`), anchored **Team work cards** right where Aura splits up a bigger job (showing live task progress, inline questions and permission approvals, **Show it now** / **Stop** while checking, **Allow $1 more** / **Finish with these N** when paused at a spending limit, **Try again** / **Continue** on failures or stopped work, **Kept on this computer** + **Read** for local-only results, **Not checked** when verification is unavailable, and **Use these changes** / **See them first** / **Throw away** for separate-copy changes), a calm top notice with **Answer** or **Review** whenever work in another chat needs your input, smooth streaming, one-click message **Copy** / **Retry**, inline **spending-limit cards** when a daily or monthly limit stops a reply (offering one-click **Raise to $20 a day** / monthly equivalent to double the cap and resend your kept message once, or **Open Budget Settings** for pool/principal/scope caps), and a topbar **Persona Switcher**. Messages render full GitHub-Flavored Markdown—including aligned tables with horizontal scrolling and one-click **Copy / CSV**, ordered and nested lists, task checklists, strikethrough, syntax-highlighted code blocks with **Wrap** and **Copy**, color-coded unified **diffs**, semantic **callouts** (`NOTE`, `TIP`, `IMPORTANT`, `WARNING`, `CAUTION`), inline and display **LaTeX math** (rendered locally via KaTeX without misparsing currency), and inline **Mermaid diagrams** (`flowchart`, `sequenceDiagram`, `stateDiagram`, `pie`) with a **Diagram / Source** toggle. Raw HTML is never executed and external Markdown image URLs are never auto-fetched.
- **Smart Chat Composer & `Tune`:**
  - Type `/` to run **slash commands** (such as `/plan`, `/todo`, `/rewind`, `/skill`, `/new`, or `/cancel`).
  - **Attach files and images** (up to 25 MiB per upload by default).
  - Open **Tune** to pick **Fast** or **Deep** speed, reasoning effort (**Auto / Off / Low / Medium / High / Max**), activate a **Skill** from the live picker, or switch how new messages behave while Aura is replying (**Queue**, **Steer**, or **Interrupt**).
  - Choose whether file and shell tasks run on your main Aura server or on an online paired computer.

### Coding Workbench (Collapsible Side Pane)

Collapsed by default during everyday General chats (toggle from the top-right header icon) and opens automatically when working in a folder-attached Project or reviewing diffs:

| Tab | What You Can Do |
| --- | --- |
| **Files** | Browse all folders attached to the project and view files—including a **`Preview | Raw`** toggle for rendered Markdown (`.md`) documents |
| **Diff** | Review file edits side by side |
| **Checkpoints** | View automatic snapshots taken before edits, preview a rewind, and restore both chat and files together |
| **Logs** | Inspect tool activity and error details for the current conversation |

### Team (`/team`)

Follow multi-step work across all chats in one place (visiting `/agents` redirects here automatically). **Working now** groups work into **Needs you**, **Working**, and **Finished today**, with a top-right **Stop everything** action whenever background work is running; the **Personas** tab opens **Settings → Personas**. **Needs you** and **Working** always show every active item; **Finished today** lists work completed today in your time zone (newest first), showing at most 5 items until you choose **Show all** (and folding back with **Show fewer** or when you leave the page). Completed rows leave Team after midnight while their cards and answers remain in their chats. Select any task to open its detail view (`/team/{group}/{position}`), where you can see **What it is doing**, **What Aura asked for**, and the **Result** (including full local-only outputs kept on your computer), send follow-up notes with **"Tell … something"** (**Send next** by default, or **Interrupt now** from the send options menu), **Try again** or **Stop**, review and apply or discard separate-copy changes (**Use these changes**, **See them first**, **Throw away**), jump straight back with **Open chat**, or expand **Technical details** for merge strategy options and diagnostics.

### Plugins Hub (`/plugins`)

Browse, install, approve, and connect extensions directly from the top-level **Plugins** sidebar item without touching the CLI or YAML:

- **Your Plugins & Filters:** Filter installed **Connectors**, **MCP Servers**, and **Skills** with live search and clear status badges (`Connected`, `Needs Sign-In`, `Needs Setup`, `Needs Approval`, `Trusted`).
- **Categorized Discover & Curated MCP Presets:** Browse official **Google Workspace** connectors, **Developer Tools** (GitHub), **Personal & Open Standards** (CalDAV, CardDAV), and one-click **Curated MCP Presets** (**Context7**, **Playwright**, **Notion**, **Supabase**, **Linear**, **Figma**, **Brave Search**, **PostgreSQL**), or use **+ Add** to configure a custom MCP server or install a plugin by registry ID.
- **In-App Connect & 1-Time Google Workspace OAuth:** Store your self-hosted Google OAuth Client ID and Secret once in Aura's encrypted Secret Vault (`vault://aura_google_client_id` / `vault://aura_google_client_secret`) to authorize Gmail, Drive, Calendar, Sheets, Contacts, and Tasks via browser PKCE OAuth2 (with paste-callback fallback), or enter GitHub and CalDAV/CardDAV credentials in-app with automatic hot-reload.
- **Review & Approve + Enable for Aura:** Open **Details** on any plugin or MCP server to inspect declared tools (`Read` vs `Requires Approval`) and network egress hosts, approve with **"Enable for Aura"** checked by default, and toggle per-persona access anytime.

### Canvas (`/canvas`)

View interactive cards, tables, charts, and forms created by Aura during a conversation, as well as isolated interactive views provided by external tools.

### Talk Mode Drawer

Open the **Talk Mode** drawer for hands-free, two-way voice conversation right in your browser, with live transcripts of both your speech and Aura's replies.

## Inbox (`/inbox`) & Operations (`/operations`)

Web, Desktop, and Mobile share the exact same separation between **Inbox** (things waiting on you) and **Operations** (running systems):

- **Inbox (`/inbox`):** Three tabs—**Needs you** (`/inbox`, also openable at `/inbox/{kind}/{id}` and mirrored directly inside the matching Chat thread), **Updates** (`/inbox/updates`), and **Done** (`/inbox/done`):
  - **Needs you:** Everything waiting on your decision in one ordered queue—action permissions (with plain titles, outside-content warnings, `"Allow for 7 days"` for trusted callers, and `"Tell Aura what to do instead"` on deny), device and guest pairing, purchase approvals, Aura and team questions, visitor hand-offs, paused team spend limits, workflow proposals and approval steps, goal plans/budget pauses, self-improvement proposals, uncertain external actions (confirm whether it happened with hardware unlock), and repeatedly failing schedules (with **Fix it with Aura** or **Pause it**). Live WebSocket `inbox.changed` updates keep the navigation badge, the session list **Needs you** markers, and an open Inbox tab current across devices. Changes made outside the app (a command in the terminal, a request from a guest, a wait that runs out) show up within a few seconds (up to half a minute while the server is busy).
  - **Updates:** Finished long jobs, ready file changes, failed background work, briefs, notices, failed server updates, finished or failed goals, and finished improvements stored directly on your Aura server for 30 days (up to 1,000 items, including full text for private work)—whether or not a phone is connected. Briefs open directly; other rows appear as compact one-line summaries with a single action (**See result**, **See the changes**, **Read all**, or **Ask about it**), an unseen dot (not a number), automatic seen marking after one second in view plus **Mark all read**, and **Ask about it** which opens a new chat showing the update as an attached quotation with an empty message box so outside content is never pasted into your own words.
  - **Done:** Your last 30 days of settled decisions and returned hand-offs, active standing permissions with one-click **Stop allowing**, an Action Reviewer 30-day summary (**Show those**), and **Go back to before this** workspace + chat rewind (blocked safely if another run is touching the same workspace, refreshed if files change during review, and backed by an immediate **Undo** checkpoint).
- **Operations (`/operations`):** Seven interactive tabs—**Schedules** (run now, pause/resume, confirm), **Workflows** (inspect, approve steps, cancel, review proposals), **Handoffs** (reply/release), **Goals** (inspect, check, pause/resume, approve, cancel), **Memory & Vault** (search, knowledge graph, playbooks, cryptographic forget), **Active Nodes** (paired computers, emergency stop, Spatial Bus, Smart Home), and **Health & Evolution** (diagnostics, client error log, limitations, self-improvement proposals, evals).

## Unified Settings (`/settings/*`)

Web, Desktop, and Mobile share the **exact same 6-group Settings hierarchy**—zero YAML editing required (and single-confirmation **Save & Restart** whenever a change requires a server restart):

| Group | Domains |
| --- | --- |
| **This Device** | **Appearance & Chat** (`Graphite` / `Stone` / `Pine`, `System` / `Dark` / `Light`, default follow-up mode, local Talk preferences), **Aura Astral**, and **Phones and computers** (4-step **Connect your phone** flow using Aura's connection service, a custom relay, or your own verified HTTPS address, auto-renewing QR codes with **"Copy a link instead"**, two-digit match-number confirmation, automatic post-pairing **Test notification** verification that survives page reloads, connected phone Rename/Send a test/Turn off notifications/Disconnect controls, **Use Aura's service for notifications** toggle with plain-language **Learn more** privacy summary, and **Connection** summary with Pause, Turn off affected-phones warning, and Technical details). *(Desktop app updates appear in the Settings header banner.)* |
| **Workspace** | **Projects**, **Models & Budget** (provider auto-discovery, 1-click Primary/Fallback/Fast, spend caps & usage ledger), **Personas** (view, edit, enable/disable, or reset the built-ins **Aura** and **General**, control **Show in Chat** visibility (General is a worker only and never appears in chat), create custom personas from starter templates, and pick built-in tools, plugins, MCP servers, and knowledge bases with visual presets and category toggles), **Memory & Knowledge** |
| **Connectivity** | **Channels** (with inline encrypted secret creation), **Voice & Media**, **Tools & Extensions** (includes live Plugins, MCP & Federation trust), **Proactive & Broadcast** |
| **Governance & Safety** | **Secrets Vault**, **Security & Reviewer** (Admin Mode, Passkeys, live **Host Capabilities Checklist** with all supported capabilities enabled by default plus **Enable All Available** and single-confirmation **Save & Restart**, live Action Reviewer rules/suggestions/decisions), **Fiduciary & Privacy** (Emergency Halt & Resume, Constitution, Trust Ladder, Estate Check-In, Delegation Grants, PII Scrub Tester), **Self-Improvement** |
| **Fleet & Devices** | **Active Sessions & Apps** (Web sessions + **Let another browser in** 2-step fingerprint-confirmed admission + paired Mobile/Desktop rename/grant/revoke, live encrypted phone notification status & test notifications, and direct link to **Phones and computers** where you can also toggle **Use Aura's service for notifications**), **Nodes**, **Mesh & Sync** (`Sync Now`, peer approve/revoke, leader failover) |
| **System** | **Operations & Runtime** (includes **Aura Server Updates** with 1-click Passkey-confirmed updates, live progress, rollback, and host-specific guidance for containers or Desktop sidecars), **All Settings** (searchable full schema inspector + dry-run diff + YAML import/export), **Revisions** (immutable config history & rollback) |

### Automatic Workspace Reload After Server Updates

Because the Web App is embedded directly inside your Aura Server binary, open browser tabs watch server version headers automatically. As soon as your server updates (or reports a newer minimum workspace version), Aura displays a **Reload Web Workspace** banner so you can refresh into the matching UI in one click without losing your session. Whenever you trigger a server restart (**Save & Restart** or **Restart**), the Web and Desktop workspace polls `GET /v1/app/identity` every 2 seconds until the server's `boot_id` changes—treating temporary connection errors and `429` responses as still starting—and shows `"Aura hasn't come back yet"` with a **Try again** button after 60 seconds.
