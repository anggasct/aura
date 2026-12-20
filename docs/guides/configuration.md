# Configuration & Zero-YAML Control Plane

Aura supports two complementary configuration workflows that share the exact same schema (`version: 1`, inspectable via `aura config schema`):

- **Zero-YAML Control Plane (`config_mode: ui`, default):** Manage models, personas, channels, security modes, schedules, and encrypted secrets from the Web Workspace (`/settings`) or Mobile App. Runtime edits are stored as versioned, auditable SQLite overlays on top of your base `aura.yaml`.
- **GitOps Locked (`config_mode: gitops_locked`):** Lock the host strictly to declarative YAML files on disk; control-plane mutations are rejected.

Use `aura config check` to validate any YAML edit, `aura config inspect` to print a redacted effective summary, and `aura config export` to emit deterministic effective YAML containing secret references only.

## Control Plane Mutability Tiers

Every field in the configuration schema is classified into one of three tiers:

| Tier | Name | Reload Behavior | Control Plane Policy |
| --- | --- | --- | --- |
| Tier 1 | `hot` | Applied live without restarting | Editable via Web Workspace / Mobile Control Plane |
| Tier 2 | `restart` | Requires server restart (some fields apply hot) | Sensitive fields require hardware / Passkey unlock proof (`on_lower`, `sensitive`, or `always`) |
| Tier 3 | `bootstrap` | Host bootstrap only | Read-only from the Control Plane: `version`, `storage.path`, `master_key_ref`, `bootstrap_listen`, `config_mode`, `safe_mode` |

If an overlay ever causes a startup issue, boot with `--safe-mode` to ignore the SQLite overlay and run `aura config rollback`.

## Secret References

Raw credentials must never be written into `aura.yaml`. Every credential field accepts a secret reference:

- `env://ENV_VAR_NAME` — read from process environment
- `file:///absolute/path/to/secret` — read from a host file
- `vault://<secret-name>` — read from Aura's host-encrypted SQLite vault (managed via `/settings/secrets` or Mobile)

## Models, Providers, Live Discovery & Routing

### Zero-Friction Model Discovery & Connection Testing

In the Web Workspace (`/settings/models`) and Mobile Control Plane, Aura supports provider-first setup with live model discovery and connectivity testing before saving a single line of YAML:

- **Live Model Discovery (`POST /v1/app/config/discover-models`):** Select a provider (**Anthropic**, **OpenAI**, **Google Gemini**, **OpenRouter**, **Local Ollama**, or custom OpenAI-compatible endpoint) and supply a `vault://` reference or transient credential to query available model IDs, display names, and context limits directly from the provider.
- **Connection Verification (`POST /v1/app/config/test-connection`):** Verify provider credentials, base URLs, and latency before activating a route.
- **Vault-First Secret Storage:** Credentials entered in the Setup Wizard or Control Plane are stored encrypted in SQLite as `vault://<name>`—never persisted in plaintext YAML.

### Model Protocols & Declarative Routing

Aura supports four chat/reasoning model protocols and four image protocols:

- **Chat/LLM Protocols:** `anthropic_messages`, `openai_responses`, `openai_chat_compat`, `gemini_native`
- **Image Protocols:** `gemini_imagen`, `openai_images`, `openai_compat_images`, `comfyui`

For adaptive **Edge / Fast / Deep** model routing, reasoning effort policies, and provider **Prompt Caching** (`capabilities.prompt_caching`), see [Agent Core — Multi-Provider LLM Routing & Adaptive Reasoning](/capabilities/agent-core#multi-provider-llm-routing-adaptive-reasoning).

```yaml
models:
  request_timeout: 120s
  streaming_idle_timeout: 60s
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-5-5
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: true
        reasoning: true
        context_tokens: 200000
        tokenizer: cl100k
        usage_reporting: true
    auxiliary:
      protocol: openai_chat_compat
      base_url: http://127.0.0.1:11434/v1
      model: qwen2.5:14b
      capabilities:
        streaming: true
        tools: true
        context_tokens: 32768
        tokenizer: cl100k
        egress_zone: local
  routing:
    agent: primary
    compression: auxiliary

model_routes:
  primary-ha:
    candidates: [primary, auxiliary]
    max_provider_attempts: 4
    retry_delay_budget: 20s
    circuit:
      failure_threshold: 3
      open_duration: 30s
      max_open_duration: 5m
```

Check active routes and circuit breaker states with `aura models`.

## Storage, Workspace & Checkpoints

`storage.path` and `tools.workspace` must be separate, non-nested absolute directories:

```yaml
storage:
  path: /var/lib/aura/data
  busy_timeout: 5s
  artifact_quota: 1GiB
  backup_directory: backups
  backup_retention: 14

tools:
  workspace: /var/lib/aura/workspace
  exec:
    timeout: 30s
    max_stdout_bytes: 65536
    max_stderr_bytes: 65536
  fetch:
    timeout: 30s
    max_redirects: 5
    max_encoded_bytes: 2097152
    max_decoded_bytes: 8388608
  web_search:
    provider: duckduckgo
    max_results: 5
  checkpoints:
    enabled: true
    max_per_session: 50
    retention: 336h0m0s
```

Optional ordered `tools.web_search.providers` chains support `searxng`, `brave`, `tavily`, and `duckduckgo` fallback. Native local Git tools (`tools.git.enabled: true`) are opt-in and disabled by default.

## Personas, Channels & Bindings

Define custom personas under `agents.definitions` and bind channel accounts or conversations to personas under `bindings`:

```yaml
owner:
  name: Owner
  language: en
  timezone: UTC
  identities:
    - "discord:123456789012345678"

channels:
  app:
    enabled: true
    listen_address: 127.0.0.1:8285
    public_base_url: https://aura.example.com
  http:
    enabled: false
    listen_address: 127.0.0.1:8284
  discord:
    enabled: false
  telegram:
    enabled: false
  slack:
    enabled: false
  email:
    enabled: false
  matrix:
    enabled: false
```

Inspect active definitions and bindings with `aura agents` and `aura bindings`.

## Security Modes & Lifecycle Hooks

```yaml
security:
  approval_mode: auto_safe   # strict | auto_safe | bypass
  sandbox_mode: enforce      # enforce | none

hooks:
  enabled: false
  max_stop_retries: 2
  default_timeout: 10s
  rules:
    - id: deny-prod-manifests
      event: pre_tool_use    # pre_tool_use | post_tool_use | stop
      mode: builtin_guard    # builtin_guard | script (requires 64-hex sha256 pin)
      match:
        tools: ["write_file", "edit_file"]
        path_globs: ["deploy/prod/**"]
      guard:
        action: deny         # deny | require_approval
        deny_path_globs: ["deploy/prod/**"]
        reason: "production manifests are protected"
```

## Runtime Delivery, Compaction, Memory & Embeddings

```yaml
runtime:
  delivery_mode: queue       # queue | steer | interrupt
  max_pending_steers: 8

memory:
  enabled: true
  embedding_enabled: false
  recall_token_budget: 2000

profile:
  enabled: true
  embedding_enabled: false
  max_context_facts: 20
  max_context_tokens: 1024

context:
  enabled: true
  recent_complete_turns: 10
  auto_compact:
    enabled: true
  micro_compact:
    enabled: true
    trigger_ratio: 0.65
```

FTS5 lexical recall is always on with zero external API calls. To enable opt-in semantic embeddings shared across `knowledge`, `memory`, and `profile`, configure `knowledge.embedding` with `api_style: gemini`, `openai`, or local `ollama`.

## Scheduler, Proactive Checks & Broadcast

```yaml
scheduler:
  enabled: true
  default_timezone: UTC
  occurrence_retention: 720h0m0s

proactive:
  enabled: false
  check_interval: 30m
  timezone: UTC
  morning_brief_time: "08:00"
  evening_brief_time: "20:00"
  enabled_sources:
    - approvals
    - workflows
    - schedule
    - email
    - goals
    - personal
    - nodes
    - smart_home

broadcast:
  timezone: UTC
  quiet_hours:
    enabled: false
    start: "23:00"
    end: "07:00"
  agent_notices_per_hour: 10
  max_digest_items: 20
```

## Interpreter Runtimes & Headless Browser

When built with `exec-linux`, `browser-linux`, or `native-linux` capability profiles, enable capabilities explicitly and tune resource bounds:

```yaml
capabilities:
  enabled:
    - exec-linux
    - code-interpreter
    - browser-linux

interpreter:
  timeout: 30s
  build_timeout: 60s
  max_memory_bytes: 512MiB
  max_processes: 64
  max_run_dir_bytes: 256MiB

browser:
  page_timeout: 30s
  action_timeout: 10s
  max_memory_bytes: 768MiB
  max_processes: 256
  allowed_ports: [80, 443]
```

Pinned interpreter runtimes (`python`, `javascript`, `go`) are managed via `aura interpreter list` and `aura interpreter install`.

## MCP Client & MCP Server

Aura acts both as an **MCP client** (connecting to external MCP servers configured under `mcp.servers`, reviewed with `aura mcp list` and `aura mcp trust`) and as an **MCP server** exposing strictly allowlisted non-host operations over stdio (`aura mcp serve`) or loopback HTTP (`/v1/mcp` on `channels.http`):

```yaml
mcp_server:
  enabled: false
  http_enabled: false
  allow_non_loopback: false
  daemon_url: http://127.0.0.1:8284/v1/mcp
  allow_operations:
    - memory.search
    - goals.list
    - kb.list
    - kb.show
  allow_approval_gated: false
  max_requests_per_minute: 60
```

## Budgets, Health & Telemetry

- **Usage Budgets (`usage`):** Track token, cache, reasoning, telephony, and image spend in USD micros with separate daily/monthly caps for general turns, proactive checks, self-improvement, reviewer, telephony, and image-generation pools.
- **Health Listener (`health`):** Default `127.0.0.1:8281`, queried by `aura status --probe live` or `--probe ready`.
- **OpenTelemetry (`telemetry`):** Supports `none`, `otlp_http`, `otlp_grpc`, and `stdout` trace/metric exporters with configurable `sample_ratio`.

See [Operations, Health, Budgets & Deployment](/operations/deployment-and-ops) for production monitoring, reverse proxy, and backup/restore runbooks, and `deploy/aura.example.yaml` in the repository for a full annotated production reference.
