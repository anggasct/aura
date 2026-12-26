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

When Aura runs file tools, shell commands, code scripts, or a headless browser—either on the main server or on a connected device—what holds the action depends on the operating system and the tool:

| Operating System / State | File Tools (`read_file`, `write_file`, etc.) | Commands (`exec`, `code_execute`) | Status Reported |
| --- | --- | --- | --- |
| **Linux (with full OS sandbox)** | Confined to opened folders via `os.Root` | Held inside opened folders by Landlock, seccomp, namespaces, and cgroups v2 (no network) | `locked` (`linux_landlock`) |
| **Linux (missing cgroups v2 / Landlock)** | Confined to opened folders via `os.Root` | Not OS-sandboxed; refuses `locked` commands and requires explicit approval for `open` commands | `open` (e.g. `cgroup_v2_missing`, `landlock_unavailable`) |
| **macOS** | Confined to opened folders via `os.Root` | Not OS-sandboxed; can reach everything your account can reach and requires explicit approval | `open` (`macos_unconfined`) |
| **Windows** | Confined to opened folders via `os.Root` | Not OS-sandboxed; can reach everything your account can reach and requires explicit approval | `open` (`windows_unconfined`) |

### Linux (Full OS Sandbox & Canary Verification)

On Linux servers and Linux device nodes running with sandboxing enabled, Aura restricts tool processes using Linux kernel isolation:

- **Filesystem Isolation (Landlock):** Tools can only access the specific project folders you attached and minimal read-only system files.
- **System Call Filtering (seccomp):** Blocks dangerous system calls tailored to each tool type (shell, code runner, browser, or virtual desktop).
- **Network Isolation:** Code scripts and isolated tools run with internet access turned off by default unless explicitly permitted.
- **Resource Limits (cgroups v2):** Enforces strict memory, CPU, process count, and disk space caps so a runaway script cannot freeze your machine.
- **Live Canary Verification:** Connected Linux devices run a real isolation canary in an isolated temporary directory on connect, after folder changes, and once a day—attempting both an outside read and an outside write and verifying both fail with `EACCES`/`EPERM`.
- **Fail-Closed Safety:** If a required Linux sandbox feature is unavailable while enforcement is on, Aura refuses to run `locked` commands unconfined (`containment_unavailable`) and surfaces the exact missing requirement in `aura status`, `aura node status`, and device approval cards.

### macOS & Windows (Honest `open` / Core Posture)

macOS and Windows do not provide Linux's Landlock/seccomp kernel sandboxes. On those systems (and on Linux hosts without delegated cgroups v2 or Landlock):

- File tools still check and enforce the opened folder boundary using kernel-enforced directory roots (`os.Root`).
- Shell and code commands (`exec`, `code_execute`) run with `open` containment (`host_os_core`). Aura displays this status honestly in `aura status`, `aura node status`, and approval cards rather than pretending kernel isolation is active.
- Every `open` command requires explicit owner confirmation (unless Full access / Bypass mode or whole-device access applies) and displays a clear warning: *"This command can reach everything of your account on &lt;device&gt;, not only your folders."*

## Additional Safeguards

- **Explicit Persona Tool Boundaries (`tools_policy`):** Each custom persona declares `tools_policy` (`none` for no tools, `listed` for only the named `tools`, or `all` for every plain built-in tool). Tool execution is enforced at the broker for owner turns as well as trusted/public turns, so `none` and empty `listed` reject any tool call. Expanding a persona's acting rights—such as switching to `all`, adding acting tools like `exec`, `write_file`, or `code_execute`, adding plugins, or adding delegation targets—requires Passkey or biometric confirmation, while removing tools or narrowing policy does not.
- **Protection Rules (Lifecycle Hooks):** Add custom rules under **Settings → Security & Governance** (or `aura hooks`) to block Aura from touching specific paths (for example production configs) or to always require approval before matching actions.
- **Optional Action Reviewer:** Enable an independent reviewer under **Settings → Security & Governance** to get second-opinion summaries on escalated approvals and manage automated low-risk review rules in **Operations → Reviewer**.
- **Built-In Connector Sandbox Self-Check & Vault OAuth:** Built-in official apps run as `aura connector <id>` inside Linux `Landlock` + `seccomp` confinement with read-only access limited strictly to the resolved `aura` executable, an empty `0500` working directory, and an empty environment. Before running any connector code, the child verifies `no_new_privs`, `seccomp`, empty environment, and `/proc/self/status` unreadability, exiting fail-closed (`2`) if launched outside the sandbox. All built-in app and remote MCP OAuth tokens are encrypted in Aura's Secret Vault, with strict single-use 10-minute PKCE state validation, account-subject pinning, and SSRF egress validation on every discovered OAuth endpoint.
- **Pinned MCP Packages (No Runtime `npx`):** Local JavaScript MCP presets are verified with SHA-512 SRI digests, extracted without lifecycle scripts, rejected on symlinks or path traversal, sealed read-only (`0555`/`0444`), and executed directly by Aura's managed Node runtime. Probing arbitrary local stdio programs requires hardware confirmation bound to the exact command and argument digest before spawning.
- **Plugin & Tool Quarantine:** Newly installed third-party connector plugins, external MCP tool servers, and new skills cannot run until you explicitly review and approve them. Built-in official apps connect in one hardware-confirmed step and preserve manual overrides badged **Your own version**.
- **Panic Kill-Switch:** Available anytime in the Desktop App system tray and in **Operations → Panic**. One click cancels active tasks, closes live connections, halts remote execution on paired computers, and stops a local Aura server if running.

## Related Guides

- [Owner Rules, Approvals & Emergency Controls](/security/constitution-and-governance) — Signed owner boundaries, Emergency Halt, graduated trust levels, trusted circles, Action Reviewer, and short-lived permissions.
- [Privacy, Local AI & Smart Home](/security/privacy-and-ambient) — Local-only mode, cloud PII masking, Home Assistant allowlists, and approval-gated purchases.
- [Sync & Connected Devices](/guides/multi-node-mesh) — Encrypted multi-device sync and safe folder sharing across paired computers.
