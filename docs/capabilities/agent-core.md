# Agent Core, Harness & Orchestration

Aura's runtime is built around a single pure-Go **Native Turn Harness** and an in-binary **SQLite Durable Runtime**. Every conversation turn—whether triggered from the Web Workspace, Mobile App, Terminal, Discord, Telegram, Email, a cron schedule, an inbound webhook, or a child agent—executes through the same bounded, crash-recoverable lifecycle.

```mermaid
flowchart TB
    Trigger["Ingress Trigger<br/>Clients · Channels · Cron · Webhooks · Subagents"] --> Engine["Durable Turn Engine<br/>Session Queue · Delivery Mode · Taint"]
    Engine --> Harness["Native Turn Harness<br/>Context Assembly · Compaction · Tool Loop"]
    Harness --> Router["Model Router & Adaptive Adapter<br/>Edge / Fast / Deep · Failover · Prompt Cache"]
    Harness --> Broker["Single ToolBroker<br/>Policy · Approvals · Hooks · Effect Journal"]
    Harness --> Orch["Orchestration<br/>Subagents · Command Center · Chief of Staff · Workflows"]
    Engine --> SQLite[("Embedded SQLite (WAL)<br/>Events · Durable Journal · Checkpoints")]
```

## Native Turn Harness

Aura implements its own canonical LLM and turn execution harness (`internal/platform/llm` and `internal/platform/turn/harness`) with zero external agent-framework dependencies:

- **Unified Turn Lifecycle:** Enforces one active turn per session with globally bounded concurrency (default: 4 active turns, 64 pending turns, 5-minute turn deadline, and 30-second shutdown drain/cancel reserve).
- **Parallel Read-Only Tool Calls:** When a model emits multiple read-only tool calls in a single response, the harness allocates deterministic per-call journal sequences and executes read-only calls side by side while serializing mutating or approval-gated calls safely.
- **Live Turn Event Bus:** Committed events (including `tool.requested`, streaming deltas, approvals, clarifications, and terminal statuses) stream in real time to subscribed WebSocket, Terminal, and channel surfaces while SQLite remains the authoritative source of truth.
- **Deterministic Post-Turn Hooks:** Memory projection, usage accounting, and summary updates execute once inside a journaled post-turn action—even when a turn is cancelled—preventing double-counting or orphaned background tasks.
- **Interactive Clarification (`ask_question`):** When the agent needs structured disambiguation from the owner, it invokes the built-in `ask_question` durable wait tool, pausing cleanly across Telegram/Discord inline buttons, Web/Mobile cards, HTTP `/v1/clarifications*`, or Terminal prompts and resuming safely even across a process restart.

## Durable SQLite Runtime

Aura requires **zero external database or orchestration servers**. Both application state and the durable execution journal live inside one embedded SQLite database (`modernc.org/sqlite`, WAL mode, checksummed monotonic migrations):

- **Crash-Safe Turns & Recovery:** Every model call, tool invocation, approval wait, and channel delivery is journaled. If the process is killed mid-turn or mid-approval, Aura resumes deterministically on restart without re-running already-settled side effects.
- **Switchable Turn Delivery Modes:** Control how incoming messages behave while a turn is already running (`runtime.delivery_mode`, overridable per session via `aura sessions mode` or the client composer):
  - `queue` (default): FIFO queue behind the active turn.
  - `steer`: Inject follow-up guidance into the active turn at the next step boundary (bounded by `runtime.max_pending_steers`, default `8`).
  - `interrupt`: Cancel the in-flight turn cleanly and immediately begin a new turn with the latest message.
- **Session Fork, Replay & Transcript:** Branch any session at an exact sequence number (`aura sessions fork`), run provider-free deterministic replays (`aura sessions replay`), inspect bounded transcripts (`aura sessions transcript`), or export secret-redacted records (`aura sessions export`).

## Multi-Provider LLM Routing & Adaptive Reasoning

Aura models providers through explicit protocol adapters—never guessing undocumented API behavior:

| Protocol Key | Target Providers | Capabilities Supported |
| --- | --- | --- |
| `anthropic_messages` | Anthropic Claude | Streaming, tools, deferred tools, vision, reasoning, prompt caching, usage reporting |
| `openai_responses` | OpenAI Responses API | Streaming, tools, native `tool_search`, vision, reasoning effort, prompt caching, usage reporting |
| `openai_chat_compat` | OpenAI-compatible gateways, OpenRouter, Ollama, vLLM, LM Studio | Streaming, tools, structured output, vision, local/LAN egress zones |
| `gemini_native` | Google Gemini API | Streaming, tools, vision, audio, reasoning, prompt caching, usage reporting |

### Fallback Routes & Circuit Breakers (`model_routes`)

Configure multi-candidate routes with bounded retries, per-provider circuit breakers, and per-request cost caps (`cost_budget_usd`):

```yaml
model_routes:
  primary-ha:
    candidates: [primary, fallback]
    max_provider_attempts: 4
    retry_delay_budget: 20s
    cost_budget_usd: 0.50
    circuit:
      failure_threshold: 3
      open_duration: 30s
      max_open_duration: 5m
```

If a turn requires vision or tool capabilities, Aura filters ineligible candidates before opening a network connection and fails closed (`model_capability_unsupported`) rather than silently downgrading. Inspect live routes and reset open circuit breakers via `aura models`.

### Adaptive Edge / Fast / Deep Routing & Effort Policy

Aura's `models.adaptive` router automatically balances latency, privacy, and reasoning depth per turn and per tool iteration:

```yaml
models:
  adaptive:
    enabled: true
    edge_route: local-edge        # Optional on-device / local SLM route
    fast_route: fast-haiku        # Low-latency route for simple turns
    deep_route: deep-sonnet       # High-capability route for complex turns
    offline_fallback_to_edge: true
    short_prompt_runes: 300
    max_fast_history_messages: 12
    escalate_on_tool_iteration: 2
    escalate_on_fast_failure: true
    force_deep_tools: ["code_execute", "multi_edit", "workflow_propose"]
    force_deep_origins: ["workflow"]
```

- **Automatic Escalation:** Simple turns start on `fast_route`; turns with complex prompts, deep history, active skills, capability requirements, repeated tool iterations, or fast-route errors automatically escalate to `deep_route`.
- **Owner & Privacy Overrides:** Users can pin `fast`, `deep`, or `edge` tier hints and `low` / `medium` / `high` reasoning effort from the Web/Mobile composer. Personas or sessions in `local_only` privacy mode stay strictly pinned to `edge_route`.

## Prompt Caching & Context Compression

Long-running personal agents accumulate large system instructions, tool catalogs, and conversation histories. Aura minimizes latency and token burn through three coordinated layers:

1. **Provider Prompt Caching (`capabilities.prompt_caching`):** Sets stable cache prefixes and deterministic `promptCacheKey` markers across Anthropic, OpenAI, and Gemini adapters, keeping ephemeral turn metadata (like runtime budget headers and recalled memory) outside the cached prefix so cache hit ratios remain high. Cache read and cache write token costs are tracked separately (`micros_per_cache_token` / `micros_per_cache_write_token`).
2. **Micro-Compaction (`context.micro_compact`):** Once a turn's context crosses `trigger_ratio` (default `0.65`), Aura replaces older oversized tool outputs (beyond `keep_recent_tool_steps`, default `4`, and larger than `min_mask_bytes`, default `2048`) with compact head previews (`head_preview_bytes: 256`) and artifact references—reclaiming tokens without calling a summarizer LLM.
3. **Structured Auto-Compaction (`context.auto_compact` & `aura sessions compact`):** When uncompacted history grows beyond `summary.max_source_tokens` (default `32768`) or `high_water_ratio` (`0.9`), Aura runs parallel structured JSON range summarization using the `compression` model route (`models.routing.compression`), preserving atomic tool-call groups, recent complete turns (`recent_complete_turns: 10`), and provenance metadata. Every turn also sees an ephemeral `[runtime_budget ...]` line so the agent can trigger `sessions.compact` proactively.

## Multi-Agent Orchestration: Subagents, Chief of Staff & Command Center

Aura provides three complementary multi-agent patterns, all constrained by strict capability attenuation and budget ceilings:

| Pattern | CLI / Operations | Best For | Key Guardrails |
| --- | --- | --- | --- |
| **Subagent Runner** | `aura children` | Bounded single-hop background delegation (`children.max_depth: 1`, `max_active_per_parent: 2`) | Strict grant attenuation (child never exceeds parent ceiling), atomic budget reservation, lineage-bound approvals, recursive cancel |
| **Chief of Staff** | `aura staff` | One coordinator persona delegating in parallel to specialist personas listed in `agents.definitions[].delegates_to` | Bounded fan-out (`staff.max_fan_out: 4`), durable `ask_coordinator` clarification loop, specialist approval attribution, standing-grant block on delegated actions |
| **Agent Command Center** | `aura center` · Web `/agents` · HTTP `/v1/command-center/runs*` | Multi-worker orchestrated runs with shared message board, step checklists, and adversarial verification | Coordinator/worker board with `@mention` wakeups, anti-loop `max_wakeup_depth`, monotonic taint propagation, isolated read-only verifier gate, run token/cost caps (`max_tokens_per_run`, `max_cost_micros_per_run`), live Telegram/Discord/Terminal/Web checklists |

## Declarative & Dynamic Workflows

Workflows let Aura execute reliable, multi-step processes that survive restarts, wait for external events or human approvals, and run without turning the LLM into the state machine (`workflows.definitions_dir`):

- **First-Class Step Kinds:**
  - `agent` — Persona-pinned, read-only unattended agent step with journaled output.
  - `tool` — Deterministic tool execution inside the persona's ceiling under recorded approval.
  - `wait` — Durable timer or external signal wait (outputs taint automatically).
  - `approval` — Durable owner approval gate bound to exact plan digest.
  - `workflow` — Composed child workflow (validated at load time for unknown targets, cycles, and depth `<= 3`).
- **Dynamic Selection, Proposal & Routines:** With opt-in workflow tools (`workflow_list`, `workflow_start`, `workflow_status`, `workflow_cancel`, `workflow_propose`, `workflow_save_routine`), an agent can propose a new declarative workflow plan rendered with a SHA-256 digest and send an owner Approve/Reject card. Once approved, workflows can be saved as reusable versioned routines (`routine_<slug>`) and scheduled via `aura cron`.
- **CLI Control:** Validate, inspect, start, monitor, approve proposals, or cancel runs with `aura workflow`.

## Cron Scheduler, Zero-LLM Triggers, Goals & Proactive Checks

### Durable Cron Scheduler (`aura cron`)

Schedule recurring prompt turns, workflow runs, or zero-LLM scripts with DST-exact IANA timezone iteration (`scheduler.default_timezone`):

```bash
aura cron list
aura cron runs <job-id>
aura cron run-now <job-id>
aura cron pause <job-id>
aura cron resume <job-id>
```

- **Taint Isolation for Scheduled Jobs:** Every scheduled occurrence runs in its own isolated session. Prompt jobs can specify `web_only` context (no private memory, profile, or knowledge attached; bounded per-run web caps) so unattended web checks cannot exfiltrate private data.
- **Zero-LLM Script Triggers:** Attach a SHA-256-pinned skill script to a cron job or inbound webhook. Aura executes the script inside Linux `ProfileInterpreter` (network-off, read-only staged script) before invoking any LLM: if the script emits `noop`, the occurrence settles at **$0 token cost**; otherwise it routes to `direct_broadcast` or a tainted agent turn.

### Lasting Goals (`aura goals`)

Track long-running multi-session owner objectives with structured plans, explicit approval envelopes, progress tracking, and periodic review surfaced in Web `/ops/goals` and Mobile.

### Proactive Checks & Morning/Evening Briefs (`aura proactive`)

Run silent background checks on an interval (`proactive.check_interval`, default `30m`) across configurable sources (`approvals`, `workflows`, `schedule`, `email`, `goals`, `personal`, `nodes`, `smart_home`):

- **Scheduled Briefings:** Delivers consolidated morning (`morning_brief_time: "08:00"`) and evening (`evening_brief_time: "20:00"`) digests respecting broadcast quiet hours and suppression rules.
- **Two-Tier Conditional Triggers:** Cheap deterministic/fast checks run first; only actionable anomalies escalate to deeper analysis or owner notifications.
- **Isolated Spend Pool:** Proactive checks draw from their own dedicated budget caps (`usage.proactive_daily_budget_micros` / `usage.proactive_monthly_budget_micros`) so background monitoring can never exhaust your interactive chat budget.
