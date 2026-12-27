# Safety & Permissions

Aura is built around a simple rule: external content—such as web pages, emails, shared documents, or messages from other people—cannot be trusted to control your assistant, and sensitive actions always stay under your direct approval.

You can view and adjust your safety settings anytime in **Settings → Safety** (Web, Desktop, or Mobile) or with `aura security` and `aura safety`.

## How Approvals Work

Choose one of three plain-language safety levels under **Settings → Safety** (or per project / per chat):

| Level | Internal Mode | What Happens |
| --- | --- | --- |
| **Ask about everything** | `strict` | Aura asks for your approval before any action that edits files, runs commands, reaches external services, or changes state. |
| **Ask about risky things** *(default)* | `auto_safe` | Reading allowed files and editing files inside your opened project run automatically. Deleting files, running commands or browser actions, sending messages/emails, editing files outside the project, and controlling home devices pause and ask for your approval. |
| **Don't ask** *(opt-in, time-limited)* | `bypass` | Lets untainted routine tools run without asking until the chosen timer expires (for example `1h` or `until_tonight`; capped at `1h` on devices without settings permission). Switching to a looser level—or extending an expiry—always requires Passkey or biometric confirmation bound to that exact change (`unlock_proof`). Unattended runs (schedules, goals, workflows, webhooks, proactive checks, background workers) never inherit **Don't ask**. |

Every approval card shows a clear preview of **what** Aura wants to do and **which files, commands, or accounts** it affects. Your approval is bound strictly to that exact request—if any detail changes or the card expires, Aura cannot reuse it and must ask you again.

## Safety Exceptions (`Always ask` & `Never`)

Under **Settings → Safety**, you can add **Always ask** or **Never** exceptions across six action groups: **sending messages**, **deleting**, **running commands**, **files outside the project**, **home devices**, or a specific **connected app**.

- **Strict Precedence:** `Never` runs first (blocking the action immediately), followed by `Always ask` (forcing a fresh prompt). Both take precedence over **Don't ask** mode, standing approvals, shell command allowlists, and Action Reviewer rules.
- **One Unified View:** `GET /v1/app/safety` lists your **Always ask** / **Never** exceptions alongside active shell command allow rules, Action Reviewer rules, and standing guest grants. Removing an item (`DELETE /v1/app/safety/exceptions/{id}`, with confirmation proof) removes it directly from its source.

## Protection Against Prompt Injection

When Aura reads a web page, opens an incoming email, inspects an external repository, or chats with another person, that outside text might contain hidden instructions trying to trick the assistant into doing something unsafe.

Aura tracks the source of information throughout each conversation:

- **Direct Owner Instructions:** Requests that come directly from you.
- **External / Untrusted Content:** Content loaded from web pages, emails, non-owner chats, or uploaded/synced documents.
- **Documents as Outside Text & Scoped Taint:** Uploaded files in **My documents** (`my-documents`) default to on-demand retrieval and `untrusted` status so uploading a document never silently injects into or taints unrelated chats. Only turns that retrieve unvouched passages via `kb_search` or `kb_read` are marked tainted, preventing prompt-injection text inside documents from triggering actions without your explicit approval.
- **Proof-Gated Memory Actions:** Keeping learned facts without Passkey/biometric confirmation is strictly limited on the server to untainted derived facts from direct owner chats (`app`, `terminal`, `discord`, `telegram`) with zero attachments or forwarded messages. Keeping facts with outside/mixed/tainted evidence, attaching server folders, trusting a collection, or running **Erase for good** always requires fresh hardware/Passkey confirmation (`unlock_proof`).

Whenever untrusted external content enters a conversation:

- **Don't ask** (`bypass`) and broad auto-approvals are automatically paused for any effectful, network-reaching, or approval-gated call (including `browser_navigate`)—falling back to **Ask about risky things** until you explicitly allow one step or clear the outside-text flag.
- **Hard Floor & Permanent `L0` Boundaries:** Purchases (`category:purchase`), physical security actuation (`category:physical_security`, including `home.security-actuate` for locks, alarms, and security-critical covers), outbound messages and calls (`category:message`, `email_send`, messaging connectors/plugins, `category:outbound_call`), running programs (`exec`, `code_execute`), rights/governance operations (`delegation.*`, `federation.*`, `reviewer.*`, `constitution.*`), persona lifecycle mutations, destructive/trust-grant actions, and safety settings are permanently locked to `L0`. They can never be auto-approved by the Action Reviewer or promoted on the trust ladder, and always require fresh owner confirmation.
- Any approval card clearly warns you that Aura has read text from outside in this chat, so you can review and approve (or deny) it individually.
- You can inspect or clear workspace safety flags anytime with `aura workspace`.

## Passwordless Sign-In & Hardware Confirmations

Aura does not rely on reusable static passwords across its apps:

- **Web App:** Sign in with a **Passkey** (Touch ID, Face ID, Windows Hello, or a hardware security key), by approving a 3-choice number-matching QR sign-in with mandatory phone biometric confirmation, or from another signed-in browser via a 2-step passkey-confirmed 8-character admission code (`browser-login`). Every sensitive approval and setting change still asks for a fresh confirmation.
- **Sign-In Lockout Guard:** Deleting a Web Passkey (`DELETE /v1/app/web/webauthn/credentials/{id}`, requiring `webauthn_delete` confirmation proof) or revoking a paired phone or tablet requires at least one remaining sign-in method (another Passkey or an active Android/iOS device). Removing the last remaining sign-in method fails closed with `409 last_signin_method`; on the server host, `aura devices revoke --force` provides an explicit recovery override.
- **Owner Identity Protection:** Editing `owner.identities` always requires fresh Passkey or biometric confirmation so owner channel accounts cannot be changed silently.
- **Session Lifetimes & Draft Encryption:** Choosing **"This is my own computer"** (`stay=true`) grants a persistent cookie up to `channels.app.web.stay_days` (default 30 days idle) and `channels.app.web.max_days` (default 180 days max) and encrypts unsent chat drafts in `localStorage` with a 24-hour TTL; leaving it unchecked (`stay=false`) limits the session to 12 hours with a browser-session cookie (`Max-Age` omitted), never prompts to enroll a fingerprint, and keeps unsent drafts strictly in tab `sessionStorage` encrypted with WebCrypto AES-256-GCM (AAD bound to `owner_id` and conversation ID) under an in-memory non-extractable key from `/v1/app/web/draft-key` (wiped immediately on explicit sign-out or send).
- **Fail-Closed Network Alerts & Persistent Lockouts:** WebSocket keepalives never extend idle expiry, wrong QR number choices cancel immediately on the first mismatch, repeated wrong choices or rejections lock that browser network in SQLite (`app_web_login_lockout`) with a security alert, and reverse proxy IP headers are ignored unless the proxy peer matches `channels.app.trusted_proxies` and `channels.app.client_ip_header`. Emergency **"Sign out everywhere else"** (`DELETE /v1/app/web/sessions`) revokes all other browsers immediately without step-up friction and pushes a `session.revoked` frame before closing their WebSockets.
- **Desktop App:** Saves device credentials in your operating system's keychain (macOS Keychain, Windows Credential Manager, or Linux Secret Service) and shows a native OS confirmation dialog before signing sensitive approvals.
- **Mobile App:** Uses hardware-backed keys protected by your phone's **fingerprint or Face ID** prompt before approving risky actions, QR browser logins (exclusively using the `v2` domain binding the chosen 2-digit number and stay-signed-in choice, requiring mobile app `0.2.0+`), or sensitive setting changes.

## Encrypted Secrets Vault

Manage API keys, bot tokens, and service credentials directly in **Settings → Secrets Vault**:

- **Encrypted at Rest:** Secrets saved through the Setup Wizard or Settings are encrypted inside Aura's built-in vault—never saved as plain text.
- **Usage Visibility Without Exposure:** `GET /v1/app/secrets` shows where each saved key is referenced (`used_by` across AI providers, messaging accounts, MCP servers, plugins/OAuth, voice, and integrations) and the UTC day it was last used (`last_used_day`), without ever returning plaintext secret values.
- **Scoped API Keys:** `config_admin` devices can create and revoke scoped HTTP API keys (`GET`, `POST`, `DELETE /v1/app/api-keys`) with fresh confirmation proof (`api_key_manage`) bound to the exact canonical key name, `principal_class`, `agent_id`, `scopes`, and optional RFC3339 `expires_at`. Plaintext tokens are shown once upon creation, and expired keys fail closed at HTTP authentication.
- **Guided Migration:** If you previously stored keys in files on disk, **Settings → Secrets Vault** provides a guided migration tool to move them safely into the encrypted vault.
- **Automatic Redaction:** Aura automatically hides saved secret values from tool outputs, logs, and exported chat transcripts so an API key does not accidentally leak into a reply or log file.
- **Key Rotation:** Server administrators can rotate the vault's master encryption key offline anytime with `aura secrets rotate-kek`. Existing local backup manifests are marked with revoked key status so stale key copies do not linger unnoticed.

## Backup Encryption & Key Hygiene

- **8-Word Recovery Phrase & Self-Contained Envelopes (`backup_envelope_v1`):** Encrypted backup envelopes use 8 words sampled uniformly via `crypto/rand` from the standard English BIP-39 2,048-word list, stretched with Argon2id (`64 MiB`, `t=3`, `p=1`) and HKDF-SHA256 into an X25519 keypair and per-blob HMAC naming key. Concurrent Argon2id derivations are bounded to 2 (128 MiB max RAM), sensitive key material is zeroed from RAM immediately after derivation, and every envelope embeds its salt and parameters so the 8 words alone can decrypt an exported backup on a fresh computer.
- **Backup Key Inventory & Strict Confinement:** Local backup sets store `keys/` with `0700` directory permissions and `0600` file permissions, confined via `os.Root` with strict symlink rejection. `circle-keys.json` in backups is strictly stripped to `wrapped_preserve_deks` (zero raw Shamir shares or unwrapped circle DEKs).
- **Restore Safety Guardrails:** Going back to an earlier backup never re-admits revoked devices or browser sessions, never lowers active approval/sandbox/privacy/reviewer/self-improvement guardrails, never re-enables disabled capabilities, never raises spending limits, and never redirects configured AI provider `base_url` endpoints.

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

- **Spending-Limit Increase Protection:** Raising any daily, monthly, pool, talk, reviewer, or self-improvement budget cap above 2x its lowest non-zero effective value over the rolling 24-hour window—or removing an active cap (`> 0` to `0`)—always requires fresh Passkey or biometric confirmation (`403 unlock_required` with `budget_limit_increase:<field>`) across settings apply, YAML import, rollback, and per-change undo.
- **Sensitive Conflict Redaction:** When concurrent edits from two devices touch the same setting (`409 field_changed`), sensitive and secret-referenced fields omit raw values (`sensitive: true`) from conflict responses.
- **Explicit Persona Tool Boundaries (`tools_policy`):** Each custom persona declares `tools_policy` (`none` for no tools, `listed` for only the named `tools`, or `all` for every plain built-in tool). Tool execution is enforced at the broker for owner turns as well as trusted/public turns, so `none` and empty `listed` reject any tool call. Expanding a persona's acting rights—such as switching to `all`, adding acting tools like `exec`, `write_file`, or `code_execute`, adding plugins, or adding delegation targets—requires Passkey or biometric confirmation, while removing tools or narrowing policy does not.
- **Shared Bot Isolation, Peppered Blocking & Complete Erasure:** External display names on Telegram and Discord are sanitized to 64 runes (stripping control and bidirectional characters) and never enter system prompts or authorization checks. Enabling `bot.owner_as_visitor` maps owner messages on a bot to an isolated synthetic visitor principal (`bot-owner-preview:<bot_id>`) without owner tools, memory, profile, or chat slash commands while keeping raw Telegram owner callback approvals working. Visitor blocks are checked before pairing, limits, handoff storage, or model calls and stored solely as `HMAC-SHA256` digests keyed by a dedicated 32-byte Secrets Vault pepper (`bot_block_pepper`) so blocks survive `/forgetme` and `principal.forget` without storing plaintext IDs or unsalted hashes. Full visitor erasure removes sessions, messages, full-text search entries, memory documents, grants, pairing details, and bot people/daily records with zero remnants. See [Bots for Other People](/guides/bots-for-other-people).
- **Frozen Bot Versions, Immediate Document Removal & Mandatory Safety Gate:** Non-owner turns and `owner_as_visitor` previews always resolve through the central frozen `live` `bot_version` snapshot (with immediate safety-only tightening applied for switch-off, lower limits, removed tools, or stricter audience/pairing). Each version isolates documents in `bot-<id>-v<n>`; removing a document writes a persistent tombstone (`bot_removed_document`), removes it across every version collection, purges `kb_search`/`kb_read` read-cache entries, and stays enforced across rollbacks. Bot versions run deterministic tool-exposure, owner-data-absence, canary-secret, and abuse checks plus 12 adversarial attacks in a throwaway SQLite database with a dedicated `$0.50` test cap and an independent judge model (`auxiliary` or secondary model when configured); any failed safety test hard-blocks activation with no bypass. Bots cannot delegate to background workers and are excluded from live `selfimprove` instruction overlays.
- **Protection Rules (Lifecycle Hooks):** Add custom rules under **Settings → Security & Governance** (or `aura hooks`) to block Aura from touching specific paths (for example production configs) or to always require approval before matching actions.
- **Optional Action Reviewer:** Enable an independent reviewer under **Settings → Security & Governance** to get second-opinion summaries on escalated approvals and manage automated low-risk review rules in **Operations → Reviewer** (`/v1/app/reviewer`). Permanently `L0` categories (money, physical security, outbound messages/calls, shell/code execution, and governance operations) are always excluded, dismissed suggestions stay suppressed for 90 days, and timeouts, budget exhaustion, or model errors fail closed to the owner while persisting `unavailable_since` and `unavailable_reason` across restarts.
- **Scoped External Agent Grants (`a2a_peer_grant`):** External Agent-to-Agent peers start `quarantined` (`403`) with verified HTTPS origin and pinned public key (`ed25519` or `ecdsa_p256`). Owner-approved non-delegable grants (`depth = 0`, 24h–30d) exchange short-lived signed peer assertions at `POST /v1/a2a/token` for tainted capability tokens valid for at most 15 minutes (`HardMaxTokenTTL = 1h`). Owner-facing scopes (`a2a:project:read:<id>`, `a2a:view:read:<id>`, `a2a:calendar:freebusy`, `a2a:message:leave`) are enforced at both `/v1/a2a` and the tool broker, and revoking a peer or right cancels in-flight inbound `/v1/a2a` requests immediately without requiring biometric proof.
- **Hardware Unlock Binding (`app_operation_challenge`):** Sensitive safety mutations—turning the Action Reviewer on or loosening rules, tightening or queueing signed Owner Constitution limits, promoting trust levels, raising purchase limits, and granting external agent rights—require a fresh hardware-signed `unlock_proof` bound to the canonical request digest via `POST /v1/app/operations/{operation_id}/challenge`. Safer reversals (pausing/undoing reviewer rules, cancelling a pending 24-hour limit loosening, demoting trust back to `L0`, lowering purchase limits, blocking merchants, acknowledging anomalies, and revoking external peers or rights) intentionally require zero biometric friction.
- **Built-In Connector Sandbox Self-Check & Vault OAuth:** Built-in official apps run as `aura connector <id>` inside Linux `Landlock` + `seccomp` confinement with read-only access limited strictly to the resolved `aura` executable, an empty `0500` working directory, and an environment restricted to empty or the single private `0700` sandbox scratch `TMPDIR` (`aura-scratch-*`). Before running any connector code, the child verifies `no_new_privs`, `seccomp`, restricted environment, and `/proc/self/status` unreadability, exiting fail-closed (`2`) if launched outside the sandbox. All built-in app and remote MCP OAuth tokens are encrypted in Aura's Secret Vault, with strict single-use 10-minute PKCE state validation, account-subject pinning, and SSRF egress validation on every discovered OAuth endpoint.
- **Pinned MCP Packages (No Runtime `npx`):** Local JavaScript MCP presets are verified with SHA-512 SRI digests, extracted without lifecycle scripts, rejected on symlinks or path traversal, sealed read-only (`0555`/`0444`), and executed directly by Aura's managed Node runtime. Probing arbitrary local stdio programs requires hardware confirmation bound to the exact command and argument digest before spawning.
- **Plugin & Tool Quarantine:** Newly installed third-party connector plugins, external MCP tool servers, and new skills cannot run until you explicitly review and approve them. Built-in official apps connect in one hardware-confirmed step and preserve manual overrides badged **Your own version**.
- **Scheduled Automation Limits (`Only look` & `Ask before changes`):** Every scheduled run is blocked from creating, modifying, confirming, or deleting automations or reminders. Runs with **Only look** (`access: look`) are restricted at the tool broker to read-only inspection (refusing browser automation, `code_execute`, state-changing or external-sink tools, and unverified plugin/MCP tools; allowing `exec` only inside a Linux read-only sandbox with no network and an ephemeral scratch directory; and disabling web query relief whenever private read tools are available). Runs with **Ask before changes** (`access: ask`) disable standing/bypass approval shortcuts and park cleanly for explicit owner approval before acting. Reminders created from outside/tainted content are saved as `needs_check` and never ring until you explicitly confirm them; reminder text is secret-redacted and kept private when created in confidential or local-only sessions.
- **Stop Everything (Always-On Emergency Stop):** Available on every installation—whether or not a signed constitution is enabled—from **Settings → Safety** (`POST /v1/app/safety/stop`), the Desktop App tray, `/stop all` in your own messenger chat, or `aura stop` on the host. No Passkey proof is needed to stop. Aura persists the stopped state to disk first (so it survives restarts), cancels active chats, background jobs, workers, routines, running automation tests, voice sessions, phone calls, desktop control, and open approval/clarification prompts within 5 seconds, blocks all outgoing AI model/embedding/speech calls, returns `423 aura_stopped` on mutating endpoints, and keeps your remote relay connected so you can resume remotely. While stopped, messages you send are stored and answered with a fixed non-AI reply (`"Aura is stopped. Resume it in Settings, Safety"`), and due AI scheduled runs settle cleanly as `missed` instead of piling up; zero-AI **reminders** remain active so time-sensitive personal reminders still ring and can be answered (**Done** / **10 more minutes**) across the app, Telegram, and Discord. Resuming (`POST /v1/app/safety/resume` with biometric/Passkey proof, or `aura resume` on the host) clears the owner stop and syncs with your constitution when enabled.

## Related Guides

- [Owner Rules, Approvals & Emergency Controls](/security/constitution-and-governance) — Signed owner boundaries, 24-hour loosening timelock, Emergency Halt, graduated trust levels, Action Reviewer, and scoped external agent permissions.
- [Buying Things (Approval-Gated Purchases)](/guides/buying) — Single-use virtual cards, currency and 2% tolerance caps, signed Constitution ceilings, and post-settlement overcharge monitoring.
- [Privacy, Local AI & Smart Home](/security/privacy-and-ambient) — Local-only mode, cloud PII masking, Home Assistant allowlists, and approval-gated purchases.
- [Sync & Connected Devices](/guides/multi-node-mesh) — Encrypted multi-device sync and safe folder sharing across paired computers.
