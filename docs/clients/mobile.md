# Mobile App

The Aura Mobile App brings your personal assistant, approvals, voice chat, and full server settings to **Android** and **iOS**. You can also optionally enable phone capabilities—such as camera capture, calendar, or location—so Aura can help with tasks on your phone under your direct control.

## Supported Platforms

- **Android (8.0+):** Available in two editions:
  - **Direct / FOSS Edition:** Includes full feature support, including optional owner-approved SMS capabilities and self-hosted UnifiedPush notifications.
  - **Play Store Edition:** Store-compliant build without restricted SMS permissions.
- **iOS:** Native iOS app with Apple Push Notifications and hardware-backed security.

## Biometric Approvals & Offline Security

- **Fingerprint & Face ID Approvals:** Approving risky tool actions, pairing devices, or changing sensitive settings uses a hardware-backed key protected by your phone's biometric prompt (or device PIN/passcode).
- **Optional App Lock:** Turn on App Lock in Mobile **Settings** to require biometrics whenever you reopen the app.
- **Encrypted Offline Cache:** Recent conversations, projects, pending approvals, and state are stored in an encrypted local database on your phone so you can browse history even when offline.

## Everyday Features

### 4-Step First Setup on Your Phone

- **Claim from a setup link:** Open an `aura://setup?...` link (or scan/paste it under **I have a link**) to claim your Aura server with your phone's fingerprint, face, or device PIN. If a setup link expires, Aura shows the `aura setup link` command to generate a new one.
- **Choose and prove an AI before continuing:** Aura automatically checks for local Ollama models on your computer (polling every 3 seconds while you open Ollama) or lets you connect **OpenAI**, **Anthropic**, **Google Gemini**, or **Another provider** (**OpenRouter**, **OpenCode Go**, or a custom web/home-network address with hardware confirmation). Before moving on, Aura runs a real test chat and tool check, shows the live reply, lets you switch models, and sets a daily spending limit (default $10/day, adjustable from $1 to $1,000, or a link to your provider's limits when pricing is unknown). API keys stay in memory only until saved on your server.
- **Two quick questions & single-confirmation finish:** Add your name (optional), confirm how Aura should ask before risky actions (**Ask about risky things** by default), verify your phone's time zone, and tap **Finish** once. Aura saves everything atomically, restarts cleanly, waits for the new server `boot_id`, and lands on **Ready** with quick next steps (**Turn on notifications**, **Connect Gmail or Calendar**, **Let Aura work in a folder**) and **Start chatting**.
- **Automatic resume:** If you sign in or reopen the app before an AI is configured, Aura resumes at Step 2 automatically (or lets non-admin devices know to finish setup on the device that owns Aura).

### Chat, Daily-Limit Card & Project-Grouped Drawer

- Open the navigation drawer to switch between **Projects** (with your chats neatly grouped per project) and **General** chats.
- When a daily or monthly spending limit stops a message, Chat displays an inline spending-limit card keeping your message intact—tap **Raise to $20 a day** (or the doubled monthly limit) to update the limit immediately without restarting and resend your kept message once, tap **Not now** to dismiss, or jump directly to **Settings → Budget** for scoped limits.
- Scroll smoothly back through long conversation histories, attach photos or files, run slash commands, switch message delivery modes (**Queue**, **Steer**, **Interrupt**), cancel active replies, see concise status notices when delegated specialists or background commands finish or ask a question (never shown as your own message), and choose whether coding tasks run on your server or a paired computer.
- View full rich message formatting inline—aligned scrollable **tables** with **Copy** and wide-table **Expand**, syntax-highlighted code blocks, color-coded unified **diffs**, semantic **callouts** (`NOTE`, `TIP`, `IMPORTANT`, `WARNING`, `CAUTION`), native **LaTeX math** equations, native **Mermaid diagrams** (`flowchart`, `sequenceDiagram`, `stateDiagram`, `pie`) with **Diagram / Source** toggle, interactive **Canvas** panels, and isolated external tool views—all rendered offline with zero external network fetches.

### Hands-Free Talk Mode & Persona Avatars

- Tap the voice button to start **Talk Mode** for natural, two-way voice chat with automatic speech detection, optional wake word, live vision capture, and instant interruption when you speak.
- Optional smooth animated persona avatars respond to voice activity while respecting your phone's battery state.

### Hub, Inbox & Operations

Open **Hub** for quick access to Aura's active tools and dashboards, using the exact same structure as the Web and Desktop apps:

- **Inbox:** Resolve pending readable action approvals (showing plain titles, full details, `"Aura says"` context on clean turns, outside-content warnings, and full-arguments loading guards before approving large requests) and open clarifications together under **Pending**, read scheduled briefs and alerts under **Updates**, and review **History**.
- **Live Agents:** Monitor, steer or interrupt, cancel, or retry running multi-agent tasks (`Delegated` personas and `Command Runs`).
- **Plugins:** Browse **Your Plugins** and categorized **Discover** shelves (Google Workspace, GitHub, CalDAV/CardDAV, and curated MCP presets), install plugins or add custom MCP servers, configure 1-time Google OAuth or token credentials in Aura Vault, complete PKCE OAuth browser sign-in with paste fallback, approve with **Enable for Aura**, and toggle per-persona access from the Details sheet.
- **Canvas:** Jump to active interactive panels and forms.
- **Aura Astral:** Supervise and control your opted-in Mac, Windows, and Linux desktops remotely—pick computers by friendly name, watch masked previews with exact target crosshairs, switch between **Guide** and **Co-Pilot**, pause/resume, trigger **Panic Stop All Desktops**, approve `desktop.commit` steps with hardware-backed **BiometricPrompt**, and compile completed sessions into quarantined skills with 1-tap **Review & Activate Skill**.
- **Operations (7 Tabs):** Manage **Schedules**, **Workflows**, **Handoffs**, **Goals**, **Memory & Vault**, **Active Nodes** (paired devices & Smart Home), and **Health & Evolution** (diagnostics, limitations, self-improvement, evals).

## Manage Your Server Right from Your Phone

Mobile **Settings** shares the **exact same 6 groups** as Web and Desktop (**This Device**, **Workspace**, **Connectivity**, **Governance & Safety**, **Fleet & Devices**, **System**) with direct navigation into every domain—no computer or config files needed:

- **Quick QR Onboarding & Encrypted Relay Pairing:** Scan the QR code from **Aura Desktop → Settings → This Device → Remote Access**, your terminal Setup Card, or Web App to pair over direct HTTPS or an end-to-end encrypted **Public Relay** (`Noise_NK_25519_AESGCM_SHA256`) or approve a Web Browser QR sign-in. While waiting for owner approval, Aura Mobile displays a two-digit **match number** derived from your phone's hardware key and server identity so you can verify both screens match before approving. All supported server capabilities are ready automatically out of the box.
  - **Hybrid Direct-First & Live Transport Badge:** When both direct HTTPS and a relay are configured, Aura Mobile tries direct HTTPS first (3-second connect budget) and seamlessly falls back to the encrypted relay if direct access is unreachable. **Settings → This Device** displays a live **Direct HTTPS** or **Encrypted Relay · E2EE** badge.
  - **Platform Note:** Encrypted Relay transport is active on Android; iOS connects over direct HTTPS while native Apple CryptoKit relay support is being finalized. See the [Public Encrypted Relay guide](/guides/public-relay).
- **Projects & Sessions:** Create projects, edit slugs and Station folder paths, filter chats by persona, and fork conversations directly from the session drawer.
- **Personas:** View, customize, enable/disable, or reset built-in personas (`Aura`, `Engineer`, `Reviewer`, `Researcher`), control **Show in Chat** visibility so everyday chat pickers stay clean, create custom personas from cross-domain starter templates, and select built-in tools, plugins, MCP servers, and knowledge collections using the visual Capabilities & Tools Picker.
- **Models & Budget:** Connect AI providers, discover models automatically, assign Primary/Fallback/Fast roles, view the usage spend ledger, and set spending caps.
- **Host Capabilities Checklist & Single-Confirmation `Save & Restart`:** All supported host capabilities are enabled automatically by default; turn off any capability to restrict access, use **Enable All Available** to restore full access on upgraded hosts, and apply changes under a single biometric prompt. While Aura restarts, Mobile polls `GET /v1/app/identity` every 2 seconds until the server returns a new `boot_id` (surviving temporary connection errors and `429` responses) and shows `"Aura hasn't come back yet"` with **Try again** if the server has not returned after 60 seconds.
- **1-Tap Server Updates & Rollback:** Open **Settings → System → Server Updates** to check for cryptographically signed Aura Server releases, apply updates on managed Linux hosts with a single biometric confirmation and live phase progress, or roll back to a previous verified backup. On Desktop-bundled, container, or manual hosts, Aura shows honest host-specific update instructions instead of a broken button.
- **Smooth Version Compatibility:** Mobile negotiates capabilities with your server automatically—showing inline server-update prompts for newer optional features, an actionable **Upgrade Aura Server** screen if the server protocol is too old, and an **Update Aura App** screen (preserving your paired credentials) whenever the server requires a newer mobile build.
- **Secrets Vault, Channels, Governance & Fleet:** Manage encrypted API keys, messaging channels, Action Reviewer, Fiduciary & Privacy (Emergency Halt, Trust Ladder, Estate Check-In), Active Sessions & Apps, Nodes, and encrypted Mesh sync.

## Optional Phone Capabilities (Device Node)

Your phone can optionally act as a paired **Device Node** for your Aura server. **Every capability is turned off by default**—you enable only what you want, and every use is logged (`aura nodes audit`):

- **Camera & Screen Capture:** Take a photo or share a screen snapshot when requested.
- **Location:** Check your current location or geofences.
- **Personal Productivity:** Read or update your calendar, look up contacts, read/copy clipboard text, or view incoming notifications.
- **SMS (Direct / FOSS Android build only):** Search messages or send an owner-approved SMS.

## Push Notifications

Receive instant alerts on your phone when Aura needs an approval, finishes a scheduled task, or sends an owner notice. Configure push transport under **Settings → Channels → App**:

- **iOS:** Apple Push Notification service (APNs)
- **Android:** Firebase Cloud Messaging (FCM) or self-hosted **UnifiedPush**
