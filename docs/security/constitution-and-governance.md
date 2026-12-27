# Owner Rules, Approvals & Emergency Controls

Beyond everyday approval prompts and sandboxing, Aura gives you long-term controls over what your assistant is allowed to do, how much autonomy it earns over time, and how to stop everything immediately if needed.

All of these controls can be configured in **Settings → Security & Governance** (Web, Desktop, or Mobile) and monitored from **Operations** or the terminal.

## Signed Owner Rules (Owner Constitution) & 24-Hour Loosening Timelock

You can define non-negotiable standing boundaries—known as your **Owner Constitution**—that Aura checks deterministically before executing actions, spending money, messaging recipients, or delegating tasks:

- **Automatic Activation & Trust Anchor:** Saving your first signed limit automatically activates the Owner Constitution and initializes an out-of-database `0600` trust anchor (`constitution-anchor.json`)—no manual YAML toggle is required. Any mismatch between the SQLite ledger and the trust anchor puts the gate into fail-closed lockdown until resolved.
- **Plain-Language Translation & Five Checkable Kinds:** Use `POST /v1/app/limits/understand` (or `aura limits understand "<sentence>"`) to translate an owner-written rule into one of five deterministically verifiable kinds:
  - **Spend limits (`spend_limit`):** integer minor-unit per-transaction, daily, and monthly caps tied to an ISO-4217 currency (checked against `purchase_spend_ledger`, completely separate from AI model usage).
  - **Forbidden recipients (`forbidden_recipient`):** typed canonical identifiers across channels (`email:`, `domain:`, `phone:`, `telegram:`, `discord:`, `matrix:`, `slack:`). Outbound messages with missing/unparseable recipients fail closed, and multi-member groups whose membership cannot be verified require explicit owner approval.
  - **Forbidden domains (`forbidden_domain`):** domains Aura must never open or contact.
  - **Quiet windows (`quiet_window`):** daily local time windows (`start_hhmm`, `end_hhmm`, `timezone`) during which outbound messages are blocked.
  - **Circle isolation (`circle_isolation`):** strict boundaries preventing cross-circle data mixing.
  Aura always renders the signed confirmation sentence deterministically from the parsed structured fields—never raw prose—and rejects subjective wishes (such as *"never be rude"*) as uncheckable so you can save them as regular instructions instead. In local-only egress mode, `limits.understand` runs exclusively on a configured local model.
- **Immutable Versions & 24-Hour Loosening Timelock:** Tightening a limit takes effect immediately as a new immutable version (`POST /v1/app/limits` with hardware `unlock_proof`). Loosening an existing limit—such as raising or removing a spend cap, removing a blocked recipient or domain, or narrowing a quiet window—is queued into a signed pending change (`constitution_pending_change`) pinned in `constitution-anchor.json` for **24 hours**, alerting all owner devices immediately. Any signed-in owner device can cancel a pending loosening with one tap and no biometric prompt (`POST /v1/app/limits/pending/{id}/cancel`). If a newer limit version is saved while a loosening is pending, the pending loosening is marked `superseded` (`superseded_by_newer_version`) instead of overwriting the newer tightening. Changes that mix tightening and loosening are rejected so tightening can commit immediately while loosening waits 24 hours.
- **Host Terminal Break-Glass:** The 24-hour loosening hold cannot be bypassed from any app, REST endpoint, or chat. The sole break-glass override is the local host terminal command:

```bash
aura constitution show
aura limits understand "Never pay more than $100 USD at once"
aura constitution set ...
aura constitution set --immediate ...
```

Running `--immediate` on the host logs a high-severity audit record, updates `constitution-anchor.json`, and broadcasts an urgent alert to all paired owner devices.

- **One-Command Emergency Halt:** Immediately freeze autonomous and sensitive actions across your Aura server (and automatically propagate the halt to any synced devices) until you explicitly resume:

```bash
aura constitution halt
aura constitution resume
```

## Graduated Trust Levels & Instant Demote

Instead of choosing only between approving every single click or giving unlimited autonomy, Aura lets you adjust autonomy gradually across three levels for eligible operation classes:

| Level | Posture | How It Behaves |
| --- | --- | --- |
| **L0 — Supervised** *(default)* | Cautious | Requires your explicit approval. Permanently locked here for money/purchases, physical security (doors, locks, alarms), outbound messages/calls, running programs (`exec`, `code_execute`), and rights/governance changes (`delegation.*`, `federation.*`, `reviewer.*`, `constitution.*`). |
| **L1 — Assisted** | Low-risk convenience | Allows verified low-risk patterns to run with full history logs, Action Reviewer oversight, and undo windows after clean-run thresholds and replay checks pass. |
| **L2 — Delegated** | Scoped autonomy | Broader autonomy strictly bounded by your Owner Rules, spending caps, and safety guardrails. |

Aura never promotes itself to a higher trust level on its own. Promoting an eligible class (`POST /v1/app/limits/trust/{operation_class}/promote` or `aura constitution trust-promote`) requires hardware confirmation and rejects permanently `L0` classes. Any promoted class can be demoted back to `L0` instantly with one tap and zero biometric confirmation (`POST /v1/app/limits/trust/{operation_class}/demote`).

```bash
aura constitution trust-status
aura constitution trust-promote ...
```

## Trusted Circles & Emergency Continuity

If you keep important notes, memory, and personal archives in Aura, you may want trusted family members or executors to be able to recover access in an emergency—without giving anyone access while you are active:

- **Trusted Access Circles:** Define scoped circles (such as family or emergency contacts) with limited visibility rules that stay synced across your devices.
- **Split Recovery Keys:** Recovery access can be split into multiple shares (for example, requiring any 2 of 3 trusted people together) so no single person can unlock your archive alone.
- **Mandatory Waiting Period & Veto:** Choose a waiting window and cancel an active recovery request anytime with a check-in (`aura constitution estate-checkin`). Configure or manage recovery policies under **Settings → Security & Governance** or via `aura constitution estate-configure`.

## Independent Action Reviewer

The optional **Action Reviewer** acts as a calm second pair of eyes for eligible low-risk assistant actions. Enable and configure it under **Settings → Security & Governance**, and manage it day-to-day in **Operations → Reviewer** (or Mobile **Settings → Action Reviewer**) and `/v1/app/reviewer`:

- **Permanent L0 Boundaries:** Money & purchases (`category:purchase`), physical security (`category:physical_security`, including `home.security-actuate`), outbound messages and calls (`category:message`, `email_send`, messaging connectors/plugins, `category:outbound_call`), running programs (`exec`, `code_execute`), governance/rights operations (`delegation.*`, `federation.*`, `reviewer.*`, `constitution.*`), and any destructive, trust-grant, fresh-approval, or preview-until-apply action are permanently locked to `L0` and can **never** be auto-approved by reviewer rules.
- **Plain-Language Rules, Suggestions & Daily Digests:** Each rule stores a human-readable summary alongside its structured scope and caps. After repeated matching approvals on an eligible action, Aura can suggest a rule; dismissing a suggestion enforces a persistent 90-day cooldown. Turning the checker off, tightening a cap, deleting a rule, or clicking **Undo** requires zero biometric confirmation, while turning it on or loosening a rule requires hardware confirmation.
- **Fail-Closed Outage Persistence:** The reviewer runs under its own small daily (`$0.50`/day) and monthly (`$10`/month) pool cap with a strict timeout. If the evaluator times out, exhausts its budget, or encounters a model error, every pending action immediately escalates to you, and Aura persists the exact UTC outage timestamp and reason (`unavailable_since`, `unavailable_reason`) in SQLite so outages remain visible even across server restarts until healthy evaluation resumes.

## Scoped External Agents & Short-Lived Delegated Permissions

When you connect an external Agent-to-Agent (A2A) peer or delegate work to another service, you never hand out permanent long-lived credentials:

- **Quarantine by Default & Pinned Identity:** Every newly added external peer starts `quarantined` (receiving only `403` refusals) and records its verified HTTPS origin (`verified_origin`), pinned public key (`ed25519` or `ecdsa_p256`), and Agent Card digest.
- **Long-Lived Revocable Rights + Short-Lived Tokens:** Owner-granted rights (`POST /v1/app/agents/{id}/rights`) are non-delegable (`depth = 0`, 24 hours to 30 days) and stored in `a2a_peer_grant`. At request time, the peer exchanges a short-lived signed assertion at `POST /v1/a2a/token` for a tainted capability token valid for at most 15 minutes (capped at `HardMaxTokenTTL = 1h`).
- **Four Resource-Bound Scopes:** External peers can be limited to `a2a:project:read:<project_id>`, `a2a:view:read:<view_id>`, `a2a:calendar:freebusy` (fails closed with `503 calendar_not_configured` when no calendar provider is configured rather than reporting the owner as free), or `a2a:message:leave` (which writes a tainted Inbox update directly without invoking an agent turn or tool). Scopes are enforced at both `/v1/a2a` and the tool broker.
- **Instant Revocation Including In-Flight Requests:** Revoking a peer (`POST /v1/app/agents/{id}/revoke`) or a specific right (`DELETE /v1/app/agents/rights/{grant_id}`) requires zero biometric proof, atomically revokes all minted tokens, and immediately cancels any in-flight inbound `/v1/a2a` turn.
- **Verifiable Action Receipts:** Every delegated action leaves a tamper-evident signed receipt that you can inspect (`GET /v1/app/receipts`) and verify (`POST /v1/app/receipts/verify` or `aura delegation receipt-verify`):

```bash
aura delegation grants-list
aura delegation receipts-list
aura delegation receipt-verify ...
```
