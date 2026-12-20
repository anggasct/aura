# Privacy, Edge Local Intelligence & Ambient Bus

Aura gives you fine-grained control over what leaves your machine, pairs local edge models with cloud models cleanly, and extends your agent into physical spaces and home automation through a deterministic, safety-leased ambient bus.

## Privacy Egress Modes & Pre-Egress PII Scrubbing (`privacy`)

Configure global and per-persona egress privacy rules so sensitive personal information is scrubbed—or kept 100% local—before any prompt touches a cloud LLM provider:

| Privacy Mode | Behavior |
| --- | --- |
| `hybrid` (default) | Normal adaptive routing across local edge and cloud providers |
| `scrub_cloud` | Deterministically scrubs PII before sending prompts to non-local cloud providers and restores placeholders locally where safe |
| `local_only` | **Hard egress block:** Pins every turn exclusively to a local model (`egress_zone: local` / `models.adaptive.edge_route`); never sends prompt data to any external cloud provider |

```yaml
privacy:
  egress_scrub: true
  local_ner_enabled: false
  local_ner_timeout: 5s
  classes:
    - email
    - phone
    - card
    - iban
    - national_id
  custom_terms:
    - "Project-Codename-Alpha"
```

- **Strict Monotonic Resolution:** If either global `privacy.egress_scrub` or a persona/session mode requests stronger protection, Aura always resolves to the strictest mode (`local_only > scrub_cloud > hybrid`).
- **Built-In + Optional Local NER Scrubbing:** Scrubs structured PII classes (`email`, `phone`, `card`, `iban`, `national_id`) plus owner-defined `custom_terms` (validated at boot to ensure raw secrets are never put in `custom_terms`), and can optionally augment regex detection with a local NER pass bounded by `local_ner_timeout`.
- **Verify Before Deploying:** Inspect active egress posture and dry-run scrubbing directly from the CLI:

```bash
aura privacy status
aura privacy test-scrub --text "Reach me at alice@example.com or +1-555-0100"
```

## Hybrid On-Device Edge Local Intelligence

Combine a local SLM/NPU server (such as **Ollama**, **llama.cpp**, or **vLLM** running on loopback or LAN with `egress_zone: local`) with cloud frontier models using `models.adaptive`:

```yaml
models:
  definitions:
    local-edge:
      protocol: openai_chat_compat
      base_url: http://127.0.0.1:11434/v1
      model: qwen2.5:14b
      capabilities:
        streaming: true
        tools: true
        context_tokens: 32768
        tokenizer: cl100k
        egress_zone: local
  adaptive:
    enabled: true
    edge_route: local-edge
    fast_route: fast-cloud
    deep_route: deep-cloud
    offline_fallback_to_edge: true
```

- **Offline Resilience:** When `offline_fallback_to_edge: true`, cloud outages fail over cleanly to `edge_route` so local workflows continue uninterrupted.
- **Privacy-Pinned Personas:** Assign `local_only` privacy mode to sensitive personas (such as health, finance, or private journal personas) so their turns never leave your local network.

## Ambient Spatial Node Bus (`ambient`)

Aura's **Ambient Context Bus** provides a universal contract for sensors, room/spatial nodes, and physical actuators without burning LLM tokens on every sensor tick:

- **Authenticated Node Lifecycle:** Ambient nodes enroll and require explicit owner approval before publishing events or receiving actuation commands (`aura ambient nodes-list`, `aura ambient nodes-approve`, `aura ambient nodes-revoke`).
- **Deterministic Zero-LLM Rules:** Evaluate high-frequency ambient sensor streams against bounded rules (`aura ambient rules-upsert`, `aura ambient rules-list`) with per-node rate limits (`per_node_rate_per_sec`, `per_node_burst`), global queue caps (`global_queue_cap`), clock-skew checks (`max_clock_skew`), and hourly LLM escalation ceilings (`max_escalations_per_hour`).
- **Safety-Leased Actuation:** Physical actuation requires bounded leases (`lease_max_ttl: 5s..60s`, `actuation_timeout: 1s..30s`) and distinguishes routine actuation (`aura ambient actuate`) from safety-critical actuation (`aura ambient actuate-critical`), which always enforces strict owner approval.

## Smart Home Control (`smarthome` · `aura home`)

Connect Aura to your self-hosted **Home Assistant** instance with explicit entity allowlists:

- Observe room states, climate, sensors, and energy telemetry (also available as a `smart_home` source in [Proactive Checks](/capabilities/agent-core#proactive-checks-morning-evening-briefs-aura-proactive)).
- Control allowlisted lights, switches, thermostats, and scenes via `aura home` or the Mobile **Smart Home** screen, with sensitive devices (locks, alarms, garage doors) gated behind explicit approvals.

## Owner-Approved Purchases (`purchases` · `aura purchases`)

For delegated shopping and bookings, Aura enforces a non-bypassable financial safety wall:

- **Biometric Per-Transaction Approval:** Every purchase requires a fresh, explicit owner approval (never standing grants and never automatic Action Reviewer approvals).
- **Zero-PAN Host-Side Checkout:** Issues single-use, exact-amount-capped, merchant-locked virtual cards so raw Primary Account Numbers (PANs) never enter LLM context or session logs.
- **Atomic Spend Limits & Receipts:** Enforces atomic budget ceilings and records signed `aura-receipt.v1` purchase receipts inspectable and reconcilable via `aura purchases`.
