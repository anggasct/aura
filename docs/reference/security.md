# Security & Containment Model

Aura is designed around a defense-in-depth threat model for a self-hosted personal AI agent: assume prompt injections can arrive through any external content (web pages, emails, chat messages, repositories, tool outputs), assume credentials must never leak into prompts or logs, and enforce explicit boundaries at every execution hop.

## Trust Labels & Prompt-Injection Taint Tracking

Every tool request carries an explicit provenance label (`internal/platform/approval`):

| Trust Label | Meaning |
| --- | --- |
| `owner_input` | Direct instruction from the verified owner |
| `trusted_configuration` | Originated from host-trusted configuration or policies |
| `untrusted_external` | Arrived from external sources (fetched web pages, emails, non-owner messages, external files) |
| `derived_untrusted` | Generated in a turn or session tainted by untrusted external data |

When a request is tainted (`untrusted_external` or `derived_untrusted`):

- Standing and scoped auto-approvals are restricted (`OffersScopedReason` returns `false`).
- Approval cards surface explicit untrusted-input warnings to the owner so a single tainted action can only be approved once after direct inspection.
- Workspace taint records can be inspected or cleared with `aura workspace`.

## Approval Modes & Cryptographic `ApprovalGrant` Binding

Aura supports three owner-configurable approval modes (`security.approval_mode`, changeable via `aura security approval` or Control Plane):

- **`strict`:** Require owner approval for effectful tool invocations.
- **`auto_safe` (default):** Allow safe read-only operations automatically while requiring approval for mutating, network-effectful, or sensitive actions.
- **`bypass`:** Owner opt-in override (lowering security posture requires explicit hardware/Passkey unlock in the Control Plane).

Every resolved approval produces an `ApprovalGrant` verified by the `ToolBroker` before execution:

- Bound to `principal_id`, `session_id`, `tool_name`, `tool_version`, `arguments_hash` (SHA-256 of canonical JSON arguments), `request_digest`, `capabilities_hash`, `policy_version`, `constraints` (`allow_network`, `max_output_bytes`, `timeout`), `expires_at`, and single-use `nonce`.
- Any argument mutation, policy change, or expiry invalidates the grant.

## Hardware-Verified Unlock & Device Authentication

Aura eliminates static passwords across its first-party clients:

- **Web Workspace (`channels.app`):** Uses **WebAuthn Passkeys** for passwordless login and approval/config unlock assertions, backed by `HttpOnly`, `SameSite=Strict` session cookies (`__Host-aura_session` over HTTPS, `aura_session` on loopback), strict `Origin` + `Sec-Fetch-Site` checks, and `X-Aura-CSRF` headers. Query-parameter tokens are rejected.
- **Desktop App (Tauri v2):** Stores device credentials and **Ed25519** signing keys in the OS Keychain, pins remote server Ed25519 fingerprints (`sha256:...`), enforces HTTPS for non-loopback hosts, and prompts native OS user-presence confirmation before signing unlock challenges.
- **Mobile App (Android / iOS):** Uses hardware-backed keys (Android KeyStore / StrongBox `ecdsa_p256` gated by `BiometricPrompt` `CryptoObject`; iOS hardware key storage) and verifies challenge nonces bound to exact approval digests.

## Secrets Vault & Redaction

- **No Raw Secrets in Config:** `aura.yaml` and `aura config export` accept and emit references only (`env://`, `file://`, `vault://`).
- **AES-256-GCM Envelope Encryption:** Secrets saved via the Control Plane are encrypted in SQLite with per-secret DEKs wrapped under a host KEK (`master_key_ref`, `AURA_MASTER_KEY_FILE`, or HKDF-SHA256 derived from the server's Ed25519 identity seed). Rotate KEKs offline with `aura secrets rotate-kek`.
- **Automatic Output Redaction:** The `ToolBroker` and transcript exporters scrub registered secret values from tool outputs, logs, and exported session transcripts.

## OS Sandbox Containment (Honest Posture)

When `security.sandbox_mode` is `enforce` (default):

### Linux (`exec-linux`, `browser-linux`, `native-linux`)

Aura spawns a dedicated sandbox child (`__aura-sandbox-child`) that negotiates and enforces kernel containment before exec'ing any tool or runtime:

- **User & Network Namespaces (`UserNS` / `NetNS`):** Isolates unprivileged child processes and enforces network-off execution by default (`AllowNetwork: false` unless explicitly granted).
- **Landlock LSM:** Restricts filesystem access to explicit read-only runtime roots (`/usr`, `/lib`, `/lib64`, `/bin`, plus profile-specific font/SSL/X11 roots for browser/desktop), scoped workspace paths, isolated run directories, and minimal devices (`/dev/null`, `/dev/urandom`).
- **seccomp-BPF:** Applies profile-specific syscall filters (`base`, `read_only`, `interpreter`, `browser`, `desktop`).
- **cgroup v2 & rlimits:** Enforces memory limits, PID ceilings, CPU quotas, file size limits, open file caps, close-range file descriptor hygiene, and run-directory byte limits.
- **Fail-Closed Negotiation:** If required Linux primitives are unavailable under `sandbox_mode: enforce`, execution refuses to run unconfined and `aura status` reports the exact missing kernel primitive.

### macOS & Windows

macOS and Windows do not provide Linux Landlock/seccomp-BPF. Aura compiles and runs in the `core` profile (`host_os_core` / `core-limited`) on those hosts and surfaces that posture transparently in `aura status` and the Desktop App containment badge.

## Guardrails: Hooks, Action Reviewer & Panic Kill-Switch

- **Declarative Lifecycle Hooks (`hooks`):** Evaluate `pre_tool_use`, `post_tool_use`, and `stop` rules using `builtin_guard` (path glob denies or forced approvals) or SHA-256-pinned scripts (`aura hooks`).
- **Independent Action Reviewer (`reviewer`):** Reviews low-risk agent actions against configurable safety rules, provides advisories on escalated approvals, and supports immediate pause/resume and rule undo (`aura reviewer` / `/ops/reviewer`).
- **Plugin Quarantine:** External plugins install into quarantine and cannot run until explicitly reviewed and approved (`aura plugin review` + `aura plugin approve`).
- **Panic Kill-Switch:** Available from the Desktop system tray (`Pause / Panic Kill-Switch`), Web Workspace Operations Hub (`/ops/panic`), and paired node controls—immediately cancels active turns, closes WebSocket streams, halts targeted remote execution (`remote_node_halted`), and stops supervised local daemons.

## Long-Horizon Governance, Privacy & Mesh Security

Explore Aura's extended sovereignty controls:

- **[Owner Constitution, Trust Ladder, Estate & Delegation](/security/constitution-and-governance):** Cryptographically signed Owner Constitution with Emergency Halt, L0–L2 Graduated Trust Ladder, Shamir GF(256) Estate Continuity, Action Reviewer, and RFC 8693 Delegated Agent Identity with signed `aura-receipt.v1` receipts.
- **[Privacy, Edge Local Intelligence & Ambient Bus](/security/privacy-and-ambient):** `hybrid` / `scrub_cloud` / `local_only` egress modes, pre-egress PII scrubbing, local SLM/NPU edge routing, deterministic ambient spatial node rules, Smart Home allowlists, and biometric-gated single-use virtual card purchases.
- **[Multi-Node E2EE Mesh & Paired Device Nodes](/guides/multi-node-mesh):** `mesh-envelope.v1` AES-256-GCM causal log replication, X25519 epoch key wrapping, and monotonic single-leader fencing.
