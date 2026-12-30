# Mobile App

The Aura Mobile App brings your personal assistant, approvals, voice chat, and full server settings to **Android** and **iOS**. You can also optionally enable phone capabilities—such as camera capture, calendar, or location—so Aura can help with tasks on your phone under your direct control.

## Supported Platforms

- **Android (8.0+):** Available in two editions:
  - **Direct download:** Includes full feature support, including optional owner-approved SMS capabilities.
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
- Scroll smoothly back through long conversation histories, attach photos or files, run slash commands, switch message delivery modes (**Queue**, **Steer**, **Interrupt**), cancel active replies, follow big jobs right in the chat with live team work cards and cross-chat attention notices, and choose whether coding tasks run on your server or a paired computer.
- View full rich message formatting inline—aligned scrollable **tables** with **Copy** and wide-table **Expand**, syntax-highlighted code blocks, color-coded unified **diffs**, semantic **callouts** (`NOTE`, `TIP`, `IMPORTANT`, `WARNING`, `CAUTION`), native **LaTeX math** equations, native **Mermaid diagrams** (`flowchart`, `sequenceDiagram`, `stateDiagram`, `pie`) with **Diagram / Source** toggle, interactive **Canvas** panels, and isolated external tool views—all rendered offline with zero external network fetches.

Chats are listed newest first: a chat moves to the top when a new message arrives in it. Chats that automations and alerts make on their own are not listed among your conversations.

### Hands-Free Talk Mode & Persona Avatars

- Tap the voice button to start **Talk Mode** for natural, two-way voice chat with automatic speech detection, optional wake word, live vision capture, and instant interruption when you speak.
- Optional smooth animated persona avatars respond to voice activity while respecting your phone's battery state.

### Hub, Inbox & Operations

Open **Inbox** directly from the top bar or drawer to handle everything waiting for you across Aura in one place, and open **Hub** for Aura's active tools and dashboards:

- **Inbox (`Needs you`, `Updates`, `Done`):**
  - **Needs you:** Handles every request waiting for a decision—action permissions, questions from Aura or team specialists, device and guest pairing, purchases, bot visitor hand-overs, paused team spending limits, routines/workflows, goals, self-improvements, uncertain outside actions (**Yes, it was sent** / **No, it wasn't** with biometric confirmation and **Open the chat**), and repeatedly failing automations (**Fix it with Aura** / **Pause it**). Every request uses plain language with full details, `"Aura says"` context on clean turns, clear warnings when outside content is present, reviewer advice, collapsible **Technical details**, a **Show everything** guard that keeps **Allow** disabled until large requests are loaded, native system biometric confirmation on **Allow**, a **Tell Aura what to do instead** follow-up bar after **Don't allow**, and shared request cards inside the active chat. Phones without approval rights display cards read-only with **Decide this on your computer**.
  - **Updates:** Shows morning/evening briefs open and finished jobs, ready changes, and notices compactly with one action (**See result**, **See the changes**, or **Read all**) plus a calm unread dot. Items mark themselves read across your devices after 1 second in view (or via **Mark all read**). Tap **Ask about it** to open a new chat with an empty message box and the update attached as a quotation—never pasting outside text into your own message.
  - **Done:** Lists active standing permissions and command allow-rules first with **Stop allowing**, summarizes routine actions **Allowed by the reviewer** (**Show those**), and keeps 30 days of decisions with plain wording, time, and deciding device. Eligible file-changing turns offer **Go back to before this** with a full-folder preview (safely warning if work is currently running or files changed since preview) and immediate **Undo**.
  - **Notification Deep-Linking & Live Sync:** Tapping a push notification—even from a cold start or for an item past page 1—opens that exact item directly (or opens Inbox with `"This was already decided"` if settled elsewhere). Counts, chat **Needs you** badges, and concurrent decisions stay synchronized live across devices, with an encrypted read-only snapshot available offline.
- **Team (`Working now` and `Personas`):** Open **Team** directly from the drawer (or **Hub**) to follow big jobs across every chat. Every job appears both as a live work card anchored in its chat and on **Team**, with inline answers, permissions, spending-limit controls (**Allow $1 more** / **Finish**), separate-copy change actions (**Use these changes**, **See them first**, **Throw away**), private local-only readers (**Kept on this computer**), and a full task detail view (**What it is doing**, **What Aura asked for**, **Result**, follow-up note with **Send** / **Interrupt now**, and collapsible **Technical details**). Under **Working now**, **Needs you** and **Working** rows are always visible, while the **Finished today** section lists today's finished work in your configured time zone (newest first, up to 5 rows initially with **Show all N** / **Show fewer**, clearing cleanly after midnight). When another chat needs your attention, Chat displays an inline notice naming that chat and jumps straight to the card; tapping a team push notification opens the exact group, and cached team state stays readable offline.
- **Plugins:** Browse **Your Plugins** and categorized **Discover** shelves (Google Workspace, GitHub, CalDAV/CardDAV, and curated MCP presets), install plugins or add custom MCP servers, configure 1-time Google OAuth or token credentials in Aura Vault, complete PKCE OAuth browser sign-in with paste fallback, approve with **Enable for Aura**, and toggle per-persona access from the Details sheet.
- **Canvas:** Jump to active interactive panels and forms.
- **Aura Astral:** Supervise and control your opted-in Mac, Windows, and Linux desktops remotely—pick computers by friendly name, watch masked previews with exact target crosshairs, switch between **Guide** and **Co-Pilot**, pause/resume, trigger **Panic Stop All Desktops**, approve `desktop.commit` steps with hardware-backed **BiometricPrompt**, and compile completed sessions into quarantined skills with 1-tap **Review & Activate Skill**.
- **Operations (7 Tabs):** Manage **Schedules**, **Workflows**, **Handoffs**, **Goals**, **Memory & Vault**, **Active Nodes** (paired devices & Smart Home), and **Health & Evolution** (diagnostics, limitations, self-improvement, evals).

## Manage Your Server Right from Your Phone

Mobile **Settings** shares the **exact same 6 groups** as Web and Desktop (**This Device**, **Workspace**, **Connectivity**, **Governance & Safety**, **Fleet & Devices**, **System**) with direct navigation into every domain—no computer or config files needed:

- **Quick QR Onboarding & Encrypted Relay Pairing:** Scan the QR code from **Settings → Phones and computers** on Aura Web or Desktop, your terminal (`aura devices pair`), or open a verified Android App Link (`https://<services host>/p#...`, defaulting to `aura-relay.kirana.dev` and configurable or omitted via `AURA_SERVICES_HOST`). The camera scanner, Android App Links, and **Paste a link instead** share one parser supporting `https://<services host>/p#...` (both pairing links and `mode=web-login` browser sign-in links), `aura://pair?...`, `aura://setup?...`, and `aura://web-login?...` while refusing foreign hosts. While waiting for owner approval on your computer (polling until `expires_at`), Aura Mobile displays the computer's name and two-digit **match number** so you can confirm both screens match, and surfaces clear recovery actions for expired or already-used codes, camera permission, offline computers (`4404`, with automatic reconnect), unreachable relay, identity mismatch, rejected/unanswered requests, app-update prompts (`426`), and later disconnects.
  - **3-Choice Browser Sign-In Approval:** Scanning a browser sign-in QR code (either `https://<services host>/p#mode=web-login&...` or `aura://web-login?...`) verifies your server's fingerprint before making any network request, then shows the browser name, plain-language home vs. outside-home network indicator, stay-signed-in choice, collapsible **Technical details**, three shuffled 2-digit number choices, and **It's not me**. Tapping the matching number requires hardware biometric confirmation bound to the chosen number and stay-signed-in flag; a wrong choice immediately ends the code so it cannot be retried, and **It's not me** blocks the browser and links directly to who is signed in.
  - **Hybrid Direct-First & Live Transport Badge:** When both direct HTTPS and a relay are configured, Aura Mobile tries direct HTTPS first (3-second connect budget) and seamlessly falls back to the encrypted relay if direct access is unreachable. **Settings → This Device** displays a live **Direct HTTPS** or **Encrypted Relay · E2EE** badge.
  - **Automatic Moving Relay Address:** After connecting, Aura Mobile checks `GET /v1/app/relay/status` and stores an updated relay address automatically only after verifying the server's cryptographic identity through the new host (refusing any host whose identity differs).
  - **Platform Note:** Encrypted Relay transport is active on Android; iOS connects over direct HTTPS while native Apple CryptoKit relay support is being finalized. See the [Public Encrypted Relay guide](/guides/public-relay).
- **Projects & Sessions:** Create projects, edit slugs and Station folder paths, filter chats by persona, and fork conversations directly from the session drawer.
- **Personas:** View, customize, enable/disable, or reset the built-in personas (`Aura`, `General`), control **Show in Chat** visibility (General is a worker only and never appears in chat) so everyday chat pickers stay clean, create custom personas from cross-domain starter templates, and select built-in tools, plugins, MCP servers, and knowledge collections using the visual Capabilities & Tools Picker.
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
- **SMS (Direct download Android build only):** Search messages or send an owner-approved SMS.

## Push Notifications

Receive end-to-end encrypted alerts on your phone when Aura needs an approval, asks a question, receives an incoming call, finishes a long task, or sends a reminder or brief.

- **Per-Phone Consent & Automatic Setup:** Right after connecting your phone (or anytime under **Settings → This Device → Notifications**), Aura asks whether you want notifications on that phone and shows a live preview of what an alert looks like. Allowing notifications registers only that phone (requiring only the `notifications` permission, so it also works on non-admin phones and file-managed servers). Turning notifications off deletes that phone's push registration while keeping the phone connected.
- **End-to-End Encrypted Transport (RFC 8291 / `aes128gcm`):** Every Android notification is encrypted on your Aura server with a per-phone P-256 key pair and 16-byte secret stored in encrypted device storage (readable while locked after first unlock). Aura negotiates delivery automatically via `GET /v1/app/device/push/options` in order:
  1. **Aura's notification service (gateway + Google FCM):** Your phone registers its Google token directly with the gateway and gives your Aura server only a sealed handle bound to your server's key. Your Aura server never sees the Google token, and neither Aura's service nor Google can read the title, text, event type, or reference.
  2. **Your own Firebase project (`channels.app.push.fcm`):** Used automatically when you build your own Android app and configure a matching `project_id` on your server.
  3. **UnifiedPush:** Automatically uses an installed UnifiedPush distributor app through the official UnifiedPush connector with automatic server **VAPID** signing—no manual endpoint URL pasting needed.
  - Android builds compile cleanly without `google-services.json` or the Google Services Gradle plugin (including empty `AURA_SERVICES_HOST=` builds), falling through automatically to UnifiedPush or in-app Inbox delivery when Firebase configuration is omitted.
- **Honest Delivery, Live Server Quiet Hours & Foreground Awareness:**
  - **One quiet-hours policy on the server:** Quiet hours are controlled live on the server (`broadcast.quiet_hours`) in your time zone—questions, approvals, incoming calls, and test notifications come through, while finished jobs and briefs wait until quiet hours end.
  - **Per-phone foreground tracking:** An open browser or Desktop window never silences your phone; only a phone currently open in the foreground is skipped. Questions decided elsewhere are dismissed silently (`resolved`).
  - **Delivery confirmation & test:** Shown notifications send an acknowledgement (`POST /v1/app/device/push/ack`) so **Send a test** (both during pairing and in **Settings → Notifications**) confirms live end-to-end delivery within 30 seconds, ignoring quiet hours. Urgent alerts that no phone displays within 2 minutes (20 seconds for calls) fall back to your connected messenger.
  - **Automatic lifecycle hygiene:** Aura refreshes push handles weekly in the background, clears registration on next launch if system notification permission is revoked, and deletes the Google push token when a phone is disconnected.
- **iOS:** Apple Push Notification service (APNs) stays content-free while native iOS encryption is deferred.
