# Owner Constitution, Trust Ladder, Estate & Delegation

Beyond runtime sandboxing, Aura provides cryptographic governance primitives designed for long-horizon personal sovereignty: a signed **Owner Constitution** with emergency halt, a **Graduated Trust Ladder**, **Estate Continuity**, an independent **Action Reviewer**, and zero-standing-secret **Delegated Agent Identity**.

## Signed Owner Constitution & Emergency Halt (`constitution`)

Your Owner Constitution is a cryptographically signed set of inviolable rules and boundaries that Aura enforces ahead of tool execution and delegation:

```yaml
constitution:
  enabled: true
  required: false
  anchor_path: /var/lib/aura/data/constitution.anchor
  dead_man_grace_hours: 72   # 72..720 hours
```

- **Cryptographically Anchored Policy:** Signed by the owner's key and verified against `anchor_path` so neither prompt injection nor a misconfigured skill can weaken core boundaries.
- **Immediate Emergency Halt & Resume:** Freeze autonomous and effectful operations across the entire node (and replicate the halt state across E2EE mesh peers) in one command:

```bash
aura constitution show
aura constitution set ...
aura constitution halt
aura constitution resume
```

## Graduated Trust Ladder & Anti-Dependency Guardrails

Rather than forcing an all-or-nothing choice between manual clicks and unchecked autonomy, Aura models progressive autonomy across three explicit levels (`L0`–`L2`):

| Level | Posture | Behavior |
| --- | --- | --- |
| **L0 (Supervised)** | Default cautious posture | Explicit owner approvals required for mutating, external, and sensitive actions |
| **L1 (Assisted)** | Measured low-risk autonomy | Verified low-risk patterns may run with audit trails, Action Reviewer oversight, and undo windows |
| **L2 (Delegated)** | High-trust scoped autonomy | Expanded scoped authority strictly bounded by the Owner Constitution, spend caps, and anti-dependency guardrails |

- **Anti-Dependency Guardrails:** Prevents runaway autonomous escalation and requires explicit owner promotion rather than silent self-elevation.
- **Inspect & Promote:** View current trust posture and promote/demote explicitly via:

```bash
aura constitution trust-status
aura constitution trust-promote ...
```

## Multi-Circle Access & Shamir Estate Continuity

Long-lived personal vaults must remain accessible to trusted family or executors in an emergency without giving anyone standing access while you are active:

- **Access Circles:** Define scoped trust circles (for example family or emergency contacts) with bounded visibility rules synchronized across the E2EE mesh (`access_circle`, `estate_policy`).
- **Shamir Secret Sharing over GF(256):** Splits estate recovery material into threshold shares (`k`-of-`n`) so no single custodian can access your vault alone.
- **Dead-Man Check-In & Grace Period (`dead_man_grace_hours`):** Configure a minimum 72-hour (up to 720-hour / 30-day) grace window. Active owner check-ins (`aura constitution estate-checkin`) cancel any premature recovery attempt; if a recovery threshold is reached and the grace period elapses without an owner veto, authorized shares can recover the estate policy (`aura constitution estate-configure` / `aura constitution estate-recover`).

## Independent Action Reviewer (`reviewer`)

Aura's **Action Reviewer** is an isolated policy/LLM reviewer that inspects low-risk actions and provides second-opinion advisories on escalated approval cards—managed via `aura reviewer`, Web `/ops/reviewer`, and Mobile:

```yaml
reviewer:
  enabled: true
  model_route: auxiliary
  timeout: 5s
  advisory_on_escalated: true
  advisory_timeout: 3s
  max_output_tokens: 512
  budget:
    daily_cap_micros: 500000
    monthly_cap_micros: 10000000
  digest:
    enabled: true
    schedule_time: "09:00"
    send_when_empty: false
  suggestions:
    enabled: true
    threshold: 3
    window_days: 14
```

- **Strict Isolation:** Draws from its own `reviewer.budget` caps, never overrides `trust_grant`, `destructive`, purchase, or tainted-session approval gates, and emits daily owner digests summarizing reviewed actions.
- **Instant Operator Override:** Pause, resume, or undo reviewer rules anytime from Web `/ops/reviewer`, Mobile, or `aura reviewer`.

## Delegated Agent Identity (`delegation`)

To eliminate standing long-lived credentials in agent workflows and federated calls, Aura implements **Delegated Agent Identity** (`internal/platform/delegation`):

```yaml
delegation:
  enabled: true
  default_token_ttl: 15m       # 1m..max_token_ttl
  max_token_ttl: 1h            # 5m..1h
  upstream_max_ttl: 5m         # 30s..5m
  max_depth: 3                 # 1..3 delegation hops
  signing_key_alg: ed25519     # ed25519 | ecdsa_p256 | ml_dsa_65
  key_rotation_days: 90        # 7..365
  receipt_retention_days: 0    # 0 = retain indefinitely
  rfc7009_timeout: 5s          # 1s..15s
```

- **Zero Standing Secrets & Ephemeral Scoped Grants (`aura_cap_v1.`):** Issues short-lived, scope-attenuated capability grants (default `15m`, hard cap `1h`) with bounded delegation depth (`max_depth <= 3`) so downstream agents or tools only receive the narrowest permission needed.
- **RFC 8693 Token Exchange & Proxy Attenuation:** Supports native OAuth 2.0 Token Exchange (`rfc8693`) for upstream services that accept attenuated tokens (`upstream_max_ttl <= 5m`), falling back cleanly to `proxy_enforced` attenuation when an upstream API does not support RFC 8693.
- **RFC 7009 Active Revocation:** Revoking a grant (`aura delegation revoke`) invalidates the local capability immediately and issues best-effort RFC 7009 upstream revocation within `rfc7009_timeout`.
- **Signed Action Receipts (`aura-receipt.v1`):** Every delegated action produces a tamper-evident cryptographic receipt (`ed25519`, `ecdsa_p256`, or post-quantum `ml_dsa_65` identifier support) verifiable offline:

```bash
aura delegation grants-list
aura delegation grant-issue ...
aura delegation revoke ...
aura delegation receipts-list
aura delegation receipt-verify ...
```
