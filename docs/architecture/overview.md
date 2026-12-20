# System Architecture

Aura is structured as a modular Go monolith compiled into a single binary (`cmd/aura`) with its own **Native Turn Harness** (`internal/platform/llm` + `internal/platform/turn/harness`, zero external agent-framework dependencies). Every CLI subcommand, chat channel, HTTP/WebSocket endpoint, scheduled job, and agent tool flows through shared platform primitives backed by one embedded SQLite database.

```mermaid
flowchart LR
    Clients["Clients & Channels<br/>Web SPA · Desktop · Mobile<br/>Terminal · Discord · Telegram · Slack<br/>Email · Matrix · HTTP/MCP · Webhooks"]
    Server["Aura Daemon (cmd/aura)"]
    Engine["Native Turn Harness & Durable Engine<br/>Sessions · Checkpoints · Compaction · Workflows"]
    Broker["Single ToolBroker<br/>Trust Labels · Approvals · Hooks<br/>Secret Redaction · Effect Journal"]
    Sandbox["Containment Layer<br/>Linux: Landlock + seccomp + UserNS + cgroups v2<br/>macOS/Windows: Core Host-OS Limits"]
    Store["SQLite Durable Store + Artifact Blobs<br/>Encrypted Secrets Vault · Mesh Causal Log"]
    Models["Model Providers & Adaptive Router<br/>Anthropic · OpenAI · Gemini · Local Edge/Ollama"]

    Clients --> Server
    Server --> Engine
    Engine --> Models
    Engine --> Broker
    Broker --> Sandbox
    Engine --> Store
    Broker --> Store
```

## Codebase Layout

The Go codebase under `internal/` is divided into four strict layers enforced by `make arch-check`:

| Layer | Path | Responsibility |
| --- | --- | --- |
| Entrypoint & Composition | `cmd/aura`, `internal/cli`, `internal/app` | CLI root, global flags, dependency wiring, operation command registry, config loading & reload |
| Platform Core | `internal/platform/*` | Durable turn engine, SQLite storage, `ToolBroker`, approval engine, sandbox, secrets vault, capability registry, model routing, hooks, privacy egress, telemetry, usage budgets |
| Feature Modules | `internal/modules/*` | Domain tools & services (filesystem, git, LSP, shell exec, code interpreter, browser, desktop GUI, memory, knowledge, profile, skills, workflows, command center, staff, goals, schedule, proactive, smart home, meetings, telephony, mesh, nodes, plugins, MCP) |
| Channels | `internal/channels/*` | First-party app/Web Workspace server (`:8285`), HTTP chat/A2A/MCP (`:8284`), Discord, Telegram, Slack, Email, Matrix, Terminal, and Webhooks |
| Node Companion & Plugins | `internal/nodeclient`, `plugins/*` | Outbound desktop node companion (`aura node`) and out-of-process connector plugins (`cmd/aura-connector-*`) |

All CLI leaf commands are generated from the unified `operation` registry (`internal/platform/operation`), ensuring consistent schemas, JSON output (`--json`), and policy exposure across CLI, Web Workspace, Mobile, and MCP server surfaces.

## SQLite Durable Runtime

Aura uses pure-Go SQLite (`modernc.org/sqlite`) with explicit schema migrations (`aura storage upgrade`) and a content-addressed artifact store:

- **Durable Sessions & Turns:** Every user message, model turn, tool call, approval card, clarification, and completion event is recorded sequentially in SQLite. Crashed turns recover cleanly on restart without losing state.
- **Deterministic Replay & Forking:** Sessions can be forked at any sequence boundary (`aura sessions fork`), replayed offline without calling an LLM (`aura sessions replay`), compacted into durable summaries (`aura sessions compact`), or exported with secret redaction (`aura sessions export`).
- **Workspace Checkpoints & Rewind:** Before mutating workspace files, Aura can capture bounded workspace snapshots (`tools.checkpoints`) so you can atomically rewind both conversation and workspace state (`aura sessions rewind`).
- **Online Backups & Integrity Verification:** `aura storage backup` produces verified online backups of SQLite and artifact manifests; `aura storage verify`, `aura storage reconcile`, `aura storage gc`, and offline `aura storage restore` protect long-term durability.
- **Portable Archives:** `aura archive` exports and verifies signed (`ed25519`) and optionally encrypted (`x25519-hkdf-sha256-aes256gcm-chunked`) canonical archives.

## Single-Broker `ToolBroker` & Effect Journal

No module or channel executes an agent tool directly. All built-in tools, operation tools, MCP tools, and connector plugins execute through a single `internal/platform/toolbroker` boundary:

1. **Capability Gate:** Verifies the required capability is compiled into the binary, enabled in config, and has its runtime dependency satisfied.
2. **Trust Label & Taint Evaluation:** Tracks data provenance across `owner_input`, `trusted_configuration`, `untrusted_external`, and `derived_untrusted`. Untrusted content restricts standing/scoped grants and injects explicit warnings into approval cards.
3. **Lifecycle Hooks (`pre_tool_use` / `post_tool_use` / `stop`):** Runs declarative `builtin_guard` or SHA-256-pinned `script` rules before and after execution.
4. **Durable Approvals:** Evaluates `security.approval_mode` (`strict`, `auto_safe`, or `bypass`) and tool rules. When approval is required, Aura persists a durable approval card and pauses the turn until the owner resolves it (with cryptographic proof binding tool name, arguments hash, request digest, capabilities hash, policy version, and constraints).
5. **Effect Journal:** Records external side effects with idempotency keys so retries or crash recovery never silently duplicate irreversible actions. Unreconciled effects can be inspected and resolved via `aura effects`.
6. **Secret Redaction & Output Bounding:** Scrubs registered secrets from tool outputs and spills oversized outputs into bounded artifacts with head/tail previews.

## Capability Profiles & Containment Posture

Aura distinguishes strictly between what is compiled into the binary and what the host OS can enforce:

| Host OS | Containment Posture | Enforced Mechanisms |
| --- | --- | --- |
| **Linux** (`exec-linux`, `browser-linux`, `native-linux`) | `linux_landlock` (`linux-sandbox`) | Landlock filesystem rules (read-only system/runtime roots, scoped workspace R/W, `/dev/null` / `/dev/urandom`), seccomp-BPF syscall filters (profile-specific for base, interpreter, browser, desktop), cgroup v2 (`pids` and `memory` limits + CPU quota), POSIX rlimits, isolated run directories, and explicit environment allowlisting |
| **macOS & Windows** | `host_os_core` (`core-limited`) | Runs in the `core` profile without Linux kernel Landlock/seccomp isolation. The Desktop App and runtime status surfaces explicitly display this honest posture (`Core Profile — Host-OS Sandbox Limited; Full Landlock Isolation on Linux`) rather than claiming kernel sandboxing that does not exist |

When `security.sandbox_mode` is `enforce` (the default), sandboxed execution fails closed if required Linux containment primitives cannot be negotiated.

## Secrets Vault & Zero-YAML Overlay

Aura separates static host bootstrap settings from runtime-managed settings and secrets:

- **Secret References Only in Config:** `aura.yaml` and config exports never contain raw API keys or tokens. Secrets are referenced via `env://VAR`, `file:///abs/path`, or `vault://<name>`.
- **Host-Encrypted Vault:** Secrets added through the Web Workspace or Mobile Control Plane are encrypted at rest in SQLite using per-secret Data Encryption Keys (DEKs) wrapped with AES-256-GCM under a Key Encryption Key (KEK). The KEK is derived from `master_key_ref`, `AURA_MASTER_KEY_FILE`, or the server's Ed25519 identity seed via HKDF-SHA256, and can be rotated offline with `aura secrets rotate-kek`.
- **Two-Layer Config Resolution:** Base YAML configuration merges with versioned SQLite control-plane overlays (unless `config_mode: gitops_locked` or `--safe-mode` is active). Every overlay revision is auditable and reversible with `aura config rollback`.
