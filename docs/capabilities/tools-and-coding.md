# Tools, Coding & Multimodal

Every built-in tool, code runtime, browser session, voice pipeline, MCP server, skill, and connector plugin in Aura executes through the central `ToolBroker`. Capabilities are compiled and enabled explicitly so you only expose the tools appropriate for your host.

## Built-In Workspace & Coding Tools

### Confined Workspace Filesystem (`internal/modules/filesystem`)

All file operations are confined strictly inside `tools.workspace` (via `openat2` / root-handle confinement on Linux) with symlink-escape protection and taint tracking:

| Tool | Purpose |
| --- | --- |
| `read_file` | Bounded file reads with line ranges and encoding safety |
| `write_file` | Create or overwrite files inside the workspace |
| `edit_file` | Targeted single-file patch edits |
| `multi_edit` | **Atomic multi-file edits**—validates all hunks and applies changes cleanly as one logical operation |
| `delete_file` / `move_file` | Safe workspace file deletion and rename/move |
| `list_dir` / `find_files` / `grep_search` | Fast directory listing, glob discovery, and content search |
| `inspect_image` | Safe workspace or current-session artifact image inspection through the hardened vision decoder |

### Workspace Checkpoints & `/rewind`

When `tools.checkpoints.enabled: true` (default), Aura snapshots affected workspace files before mutating tool calls (bounded by `max_per_session: 50`, `retention: 336h`, `max_file_bytes: 10 MiB`, `max_snapshot_bytes: 256 MiB`):

- Preview and atomically roll back both conversation state and workspace files using `/rewind` in chat, the **Checkpoints** tab in the Web Workspace Coding Workbench, or `aura sessions rewind`.
- Combine with **Plan Mode** (`aura plan` / `/plan`) and **Session Todo Checklists** (`aura todo` / `/todo`) to force a read-only planning and approval phase before executing multi-file edits.

### Native Local Git Tools (`tools.git`, opt-in)

Disabled by default so chat-only deployments stay uncluttered; enable `tools.git.enabled: true` for coding workspaces:

- **Read Tools:** `git_status`, `git_diff` (bounded by `max_diff_bytes` / `max_diff_lines`), and `git_log` (`max_log_entries`) run under read-only Linux Landlock confinement.
- **Mutating Tools:** `git_branch`, `git_commit`, and `git_push` (controlled by `allow_push` and optional `ssh_identity_file`) present preview approval cards, enforce push egress checks, and redact secrets from output.

### Language Server Protocol (`lsp_query`)

`lsp_query` provides semantic code intelligence (definitions, references, hover types, diagnostics, symbols) inside sandboxed read-only language server profiles for:

- **Go** · **TypeScript** · **Python** · **Rust** · **C++** · **Bash**

### Shell Execution & Background Jobs (`shellexec`)

Requires the `exec-linux` capability on Linux (confined by Landlock, seccomp-BPF, cgroup v2, and rlimits):

- **Foreground Execution:** Runs bounded commands (`tools.exec.timeout: 30s`, `max_stdout_bytes: 64 KiB`, `max_stderr_bytes: 64 KiB`) with allowlist management via `aura exec`.
- **Background Jobs (`exec(background: true)`):** Supervises long-running builds, servers, or test suites with cgroup limits, UTF-8 ring buffers, reactive completion wakeups (`WakeupDepth` anti-loop protection), and `exec.jobs-list` / `exec.jobs-status` / `exec.jobs-stop` operations.

### Programmatic Batch Tool Orchestration ("Code Mode")

Owner opt-in `code_mode_run` lets the agent run a short Python 3 orchestration script inside Linux `sandbox.ProfileInterpreter` (zero direct network, zero workspace mount) that calls multiple permitted read-only tools in one round-trip over stdio JSON-RPC (`aura.call`, `aura.batch`, `aura.list_tools`, `aura.output`). Every inner call still passes through `ToolBroker`, fails closed on effectful/approval-gated/recursive calls, and propagates dynamic taint monotonically.

## Sandboxed Code Interpreter (`code_execute`)

Requires the `exec-linux` build profile with `code-interpreter` enabled (`capabilities.enabled: ["code-interpreter"]`):

- **Pinned Runtimes:** Executes verified **Python**, **JavaScript (Node.js)**, and **Go** toolchains installed explicitly via:

```bash
aura interpreter list
aura interpreter install python --archive /path/to/pinned-archive.tar.gz
```

- **Strict Isolation:** Runs with network disabled (`AllowNetwork: false`), ephemeral `0700` staged run directories, cgroup `memory.max` (`512 MiB` default) and `pids.max` (`64` default), bounded run timeouts (`30s` / `60s` build), and atomic artifact extraction for generated files, charts, and CSV outputs.

## Headless Browser Automation & Desktop Computer Use

### Headless Browser (`browser-linux`)

Requires `PROFILE=browser-linux` with `browser-linux` enabled and the pinned Chromium runtime installed (`aura browser install` / `aura browser status`):

- Controlled via Chrome DevTools Protocol (CDP) inside a dedicated browser seccomp/Landlock/cgroup profile (`max_memory_bytes: 768 MiB`, `max_processes: 256`, `cpu_quota_percent: 200`).
- Enforces SSRF-safe egress and explicit `allowed_ports: [80, 443]`, `page_timeout: 30s`, `action_timeout: 10s`, `max_dom_bytes: 48 KiB`, `max_screenshot_bytes: 16 MiB`, `max_download_bytes: 16 MiB`, and strict `allowed_download_mime_types`.
- Web content is always marked `untrusted_external`, automatically tainting the session to prevent prompt-injection exfiltration.

### Desktop Computer Use (`desktop-linux`)

Managed under `aura desktop`:

- Defaults to an isolated headless virtual desktop (`sandbox.ProfileDesktop`).
- Opt-in live desktop control through a paired Device Node requires a 5-gate enablement sequence, AT-SPI2/AX/UIA accessibility perception, L0 commit approval cards with masked crosshair previews, vault-sealed secret typing, and a `<50ms` physical/mobile panic kill-switch.

## Vision Inspection, Image Generation & Avatars

### Hardened Vision Inspection (`vision`)

Governs both channel image attachments (Discord, Telegram, Web/Mobile, Email, Terminal) and the built-in `inspect_image` tool:

- **Hostile-Input Decoder:** Rejects spoofed MIME types, truncated files, polyglots, decompression/pixel bombs, excessive dimensions or frames, and decode timeouts before bytes ever reach an LLM.
- **Deterministic Hygiene:** Applies EXIF orientation, strips metadata, downscales aspect-preserving via pinned Lanczos3 when needed, and stores canonical metadata-only `image_ref.v1` references backed by content-addressed artifacts.
- **Capability-Aware Routing:** Verifies the selected model supports `vision: true` before reading or transmitting image bytes across all four LLM protocols (`anthropic_messages`, `openai_responses`, `openai_chat_compat`, `gemini_native`).

### Image Generation & Animated Avatars

- **Image Generation (`aura images`):** Multi-provider `ImageGenerationPort` supporting `gemini_imagen`, `openai_images`, `openai_compat_images`, and self-hosted `comfyui`, bounded by a dedicated `usage.PoolImageGen` budget, hardened vision output validation, and Ed25519 + C2PA provenance metadata exposed in `/v1/app/images`.
- **Animated Visual Presence (`aura avatar`):** On-device 60fps procedural/vector avatar renderer synced to 7 presence states and `<=20 Hz` audio visemes, governed by signed-consent anti-impersonation controls.

## Voice Interaction, Live Talk Mode, Telephony & Meetings

| Capability | CLI / Surface | Highlights |
| --- | --- | --- |
| **Voice Notes & TTS** | `aura voice` · Telegram · Discord · Mobile | Pure-Go speech platform supporting STT transcription, TTS synthesis, and per-session spoken reply preferences |
| **Discord Live Voice** | `voice-native` build (`make build-voice-native`) | Native Discord voice channels with `libopus`, AEAD transport, DAVE E2EE, and pre-decode owner SSRC isolation |
| **Full-Duplex Talk Mode** | `aura talk` · Web Drawer · Mobile `VoiceOverlayScreen` | Provider-agnostic `RealtimeMultimodalPort` over `HubStreamAudio`, streaming sentence-chunked TTS, server + on-device PCM16 VAD, wake-word standby, live vision frames, and true barge-in interruption (`interrupt_speech` / `cancel_turn`) |
| **Telephony** | `aura telephony` | Two-direction calls (app-native primary + SIP/PSTN fallback), E.164 validation & emergency blocklist, fail-closed AI disclosure gate, zero silent recording, live listen-in/takeover, dedicated `PoolTelephony` budget |
| **Meeting Companion** | `aura meetings` | Consent-first dual capture, local-priority STT with fail-closed secret screening, zero-tool untrusted-transcript synthesis, private Q&A, and approval-gated follow-up drafts |

## Interactive A2UI & Sandboxed MCP Apps Canvas

Aura renders rich interactive surfaces beyond plain Markdown chat via `aura canvas`, Web `/canvas`, and Mobile inline canvas views:

- **Declarative A2UI (`a2ui.v1`):** The agent emits typed, schema-validated UI panels (cards, tables, forms, KPIs, interactive actions) rendered natively in React (Web/Desktop) and Jetpack Compose (Mobile) with structured callback routing back to the session.
- **Sandboxed MCP Apps:** External MCP servers that provide interactive HTML/JS app UIs render strictly inside origin-isolated iframes (`MCPAppFrame` on Web/Desktop) and sandboxed WebViews (`MCPAppWebView` on Mobile) with strict anti-spoofing isolation—never sharing session cookies or approval authority with the host workspace.

## MCP Client, MCP Server & A2A Federation

### MCP Client (`mcp.servers` · `aura mcp`)

Connect Aura to external Model Context Protocol servers over **stdio** (executed inside Linux sandbox sessions when available), **Streamable HTTP** (with auth & SSRF egress bounds), or opt-in legacy **SSE**:

- **Pre-Spawn Trust-On-First-Use (TOFU):** New or modified MCP tool catalogs are hashed and quarantined until explicitly reviewed and approved via `aura mcp list` and `aura mcp trust`—preventing rug-pull tool description injection.
- **Deferred Tool Discovery (`tool_search`):** When connecting large MCP or plugin catalogs (300–1,000+ tools), enable `capabilities.deferred_tools: true` on models that support it. Aura keeps the static prompt prefix compact and exposes `tool_search` so the model discovers and hydrates only the exact schemas needed for the active turn—preserving prompt cache hits.

### MCP Server (`mcp_server` · `aura mcp serve`) & A2A Federation (`aura federation`)

Expose Aura itself as an MCP server over stdio (`aura mcp serve`) or loopback HTTP (`/v1/mcp` on `channels.http`) strictly limited to an explicit `allow_operations` list (never exposing host-only secret operations) and optional rate limits (`max_requests_per_minute`). Use `aura federation` to manage authenticated Agent-to-Agent (A2A) peers and delegated cross-agent tasks over `channels.http`.

## Skills Engine (`agentskills.io` · `aura skills`)

Reusable domain instructions and scripts follow the open `agentskills.io` format under `skills.roots`:

- **Quarantine & Review:** Discovered or agent-authored skills (`/skill-create`) enter quarantine until reviewed and pinned by digest (`aura skills`).
- **Session Activation:** Activate skills on demand via `/skill <name>` or allow automatic selection (`skills.auto_select: true`), bounded by `max_instruction_tokens` (`5000`) and `max_session_context_tokens` (`15000`) as untrusted derived context.
- **Sandboxed Skill Scripts:** Approved skills with `shell.execute` grants can run pinned scripts via `skill_run_script` inside Linux `ProfileInterpreter` confinement.

## Plugin Platform & Curated Registry (`aura plugin`)

Aura extends to external services through **out-of-process connector plugins** (zero in-process dynamic code loading):

- **First-Party Connectors Included:** `gmail`, `github`, `google-calendar`, `google-drive`, `google-sheets`, `google-contacts`, `google-tasks`, `caldav`, and `carddav`.
- **Signed Curated Registry (`registry`):** Search and install plugins and skills from an Ed25519-signed catalog (`aura plugin search` / `aura plugin install`) with anti-rollback serials, pinned-DNS HTTPS downloads, streaming SHA-256 verification, mandatory quarantine (`review` + `approve`), and air-gap toggle (`registry.enabled: false`).
- **Zero-Downtime Hot-Reload:** Adding, approving, disabling, or reloading plugins (`aura plugin reload` or Unix `SIGHUP`) swaps `ToolBroker` and approval catalogs atomically while gracefully draining in-flight plugin/MCP calls (`plugins.hot_reload.drain_grace`, default `15s`)—zero daemon restarts required.
- **Runtime Self-Healing:** Every MCP server and connector plugin is wrapped by per-dependency circuit breakers, exponential restart backoff, and crash-loop quarantine so a misbehaving integration degrades cleanly without taking down Aura.
