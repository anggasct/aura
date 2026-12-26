# Safety & Permissions

Aura is built around a simple rule: external content—such as web pages, emails, shared documents, or messages from other people—cannot be trusted to control your assistant, and sensitive actions always stay under your direct approval.

You can view and adjust your safety settings anytime in **Settings → Security & Governance** (Web, Desktop, or Mobile) or with `aura security`.

## How Approvals Work

Choose the approval mode that fits your comfort level under **Settings → Security & Governance**:

| Mode | What Happens |
| --- | --- |
| **Auto-Safe** *(default)* | Harmless read-only actions (like reading an allowed project file or checking status) run automatically. Editing files, running commands, sending messages, or making external changes pause and ask for your approval. |
| **Strict** | Aura asks for your approval before almost any action that modifies files, reaches external services, or runs tools. |
| **Bypass** *(opt-in)* | Lets tools run without asking. Switching to a lower safety mode requires Passkey or biometric confirmation. |

Every approval card shows a clear preview of **what** Aura wants to do and **which files, commands, or accounts** it affects. Your approval is bound strictly to that exact request—if any detail changes or the card expires, Aura cannot reuse it and must ask you again.

## Protection Against Prompt Injection

When Aura reads a web page, opens an incoming email, inspects an external repository, or chats with another person, that outside text might contain hidden instructions trying to trick the assistant into doing something unsafe.

Aura tracks the source of information throughout each conversation:

- **Direct Owner Instructions:** Requests that come directly from you.
- **External / Untrusted Content:** Content loaded from web pages, emails, non-owner chats, or external files.

Whenever untrusted external content enters a conversation:

- Standing or broad auto-approvals are automatically paused for that turn.
- Any approval card clearly warns you that the request came after reading external content, so you can review and approve (or deny) it individually.
- You can inspect or clear workspace safety flags anytime with `aura workspace`.

## Passwordless Sign-In & Hardware Confirmations

Aura does not rely on reusable static passwords across its apps:

- **Web App:** Sign in with a **Passkey** (Touch ID, Face ID, Windows Hello, or a hardware security key), by approving a 3-choice number-matching QR sign-in with mandatory phone biometric confirmation, or from another signed-in browser via a 2-step passkey-confirmed 8-character admission code (`browser-login`). Every sensitive approval and setting change still asks for a fresh confirmation.
- **Session Lifetimes & Draft Encryption:** Choosing **"Keep me signed in"** (`stay=true`) grants a persistent cookie up to `channels.app.web.stay_days` (default 30 days idle) and `channels.app.web.max_days` (default 180 days max); leaving it unchecked (`stay=false`) limits the session to 12 hours with a browser-session cookie (`Max-Age` omitted) and keeps unsent drafts strictly in tab `sessionStorage` encrypted under a key derived from the server's Vault master key (`/v1/app/web/draft-key`).
- **Fail-Closed Network Alerts & Persistent Lockouts:** WebSocket keepalives never extend idle expiry, wrong QR number choices cancel immediately on the first mismatch, repeated wrong choices or rejections lock that browser network in SQLite (`app_web_login_lockout`) with a security alert, and reverse proxy IP headers are ignored unless the proxy peer matches `channels.app.trusted_proxies` and `channels.app.client_ip_header`. Emergency **"Sign out everywhere else"** (`DELETE /v1/app/web/sessions`) revokes all other browsers immediately without step-up friction and pushes a `session.revoked` frame before closing their WebSockets.
- **Desktop App:** Saves device credentials in your operating system's keychain (macOS Keychain, Windows Credential Manager, or Linux Secret Service) and shows a native OS confirmation dialog before signing sensitive approvals.
- **Mobile App:** Uses hardware-backed keys protected by your phone's **fingerprint or Face ID** prompt before approving risky actions, QR browser logins, or sensitive setting changes.

## Encrypted Secrets Vault

Manage API keys, bot tokens, and service credentials directly in **Settings → Secrets Vault**:

- **Encrypted at Rest:** Secrets saved through the Setup Wizard or Settings are encrypted inside Aura's built-in vault—never saved as plain text.
- **Guided Migration:** If you previously stored keys in files on disk, **Settings → Secrets Vault** provides a guided migration tool to move them safely into the encrypted vault.
- **Automatic Redaction:** Aura automatically hides saved secret values from tool outputs, logs, and exported chat transcripts so an API key does not accidentally leak into a reply or log file.
- **Key Rotation:** Server administrators can rotate the vault's master encryption key offline anytime with `aura secrets rotate-kek`.

## Operating System Sandboxing (Linux vs. macOS & Windows)

When Aura runs shell commands, code scripts, or a headless browser, it isolates them from the rest of your system whenever your operating system supports it:

### Linux (Full OS Sandbox)

On Linux servers running with sandboxing enabled (the default), Aura restricts tool processes using Linux kernel isolation:

- **Filesystem Isolation (Landlock):** Tools can only access the specific project folders you attached and minimal read-only system files.
- **System Call Filtering (seccomp):** Blocks dangerous system calls tailored to each tool type (shell, code runner, browser, or virtual desktop).
- **Network Isolation:** Code scripts and isolated tools run with internet access turned off by default unless explicitly permitted.
- **Resource Limits (cgroups v2):** Enforces strict memory, CPU, process count, and disk space caps so a runaway script cannot freeze your machine.
- **Fail-Closed Safety:** If a required Linux sandbox feature is unavailable on your server while enforcement is on, Aura refuses to run the tool unconfined and tells you what is missing in `aura status`.

### macOS & Windows (Honest Core Posture)

macOS and Windows do not provide Linux's Landlock/seccomp kernel sandboxes. On those systems, Aura runs in its **Core** profile and clearly displays this status in `aura status` and in the Desktop App's status badge rather than pretending kernel isolation is active.

## Additional Safeguards

- **Protection Rules (Lifecycle Hooks):** Add custom rules under **Settings → Security & Governance** (or `aura hooks`) to block Aura from touching specific paths (for example production configs) or to always require approval before matching actions.
- **Optional Action Reviewer:** Enable an independent reviewer under **Settings → Security & Governance** to get second-opinion summaries on escalated approvals and manage automated low-risk review rules in **Operations → Reviewer**.
- **Plugin & Tool Quarantine:** Newly installed connector plugins, external MCP tool servers, and new skills cannot run until you explicitly review and approve them.
- **Panic Kill-Switch:** Available anytime in the Desktop App system tray and in **Operations → Panic**. One click cancels active tasks, closes live connections, halts remote execution on paired computers, and stops a local Aura server if running.

## Related Guides

- [Owner Rules, Approvals & Emergency Controls](/security/constitution-and-governance) — Signed owner boundaries, Emergency Halt, graduated trust levels, trusted circles, Action Reviewer, and short-lived permissions.
- [Privacy, Local AI & Smart Home](/security/privacy-and-ambient) — Local-only mode, cloud PII masking, Home Assistant allowlists, and approval-gated purchases.
- [Sync & Connected Devices](/guides/multi-node-mesh) — Encrypted multi-device sync and safe folder sharing across paired computers.
