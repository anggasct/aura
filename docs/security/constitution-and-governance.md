# Owner Rules, Approvals & Emergency Controls

Beyond everyday approval prompts and sandboxing, Aura gives you long-term controls over what your assistant is allowed to do, how much autonomy it earns over time, and how to stop everything immediately if needed.

All of these controls can be configured in **Settings → Security & Governance** (Web, Desktop, or Mobile) and monitored from **Operations** or the terminal.

## Signed Owner Rules (Owner Constitution) & Emergency Halt

You can define a set of non-negotiable standing boundaries—known as your **Owner Constitution**—that Aura checks before executing actions or delegating tasks:

- **Protected by Your Owner Key:** Your rules are cryptographically signed so a prompt injection, a skill, or an accidental setting tweak cannot weaken your core boundaries.
- **Set Up in Settings or CLI:** Enable and manage your Owner Constitution under **Settings → Security & Governance**, or inspect and update it from the terminal:

```bash
aura constitution show
aura constitution set ...
```

- **One-Command Emergency Halt:** Immediately freeze autonomous and sensitive actions across your Aura server (and automatically propagate the halt to any synced devices) until you explicitly resume:

```bash
aura constitution halt
aura constitution resume
```

## Graduated Trust Levels

Instead of choosing only between approving every single click or giving unlimited autonomy, Aura lets you adjust autonomy gradually across three levels:

| Level | Posture | How It Behaves |
| --- | --- | --- |
| **L0 — Supervised** *(default)* | Cautious | Requires your explicit approval for file edits, external messages, and sensitive actions. |
| **L1 — Assisted** | Low-risk convenience | Allows verified low-risk patterns to run with full history logs, Action Reviewer oversight, and undo windows. |
| **L2 — Delegated** | Scoped autonomy | Broader autonomy strictly bounded by your Owner Rules, spending caps, and safety guardrails. |

Aura never promotes itself to a higher trust level on its own. Check your current level or promote/demote explicitly anytime:

```bash
aura constitution trust-status
aura constitution trust-promote ...
```

## Trusted Circles & Emergency Continuity

If you keep important notes, memory, and personal archives in Aura, you may want trusted family members or executors to be able to recover access in an emergency—without giving anyone access while you are active:

- **Trusted Access Circles:** Define scoped circles (such as family or emergency contacts) with limited visibility rules that stay synced across your devices.
- **Split Recovery Keys:** Recovery access can be split into multiple shares (for example, requiring any 2 of 3 trusted people together) so no single person can unlock your archive alone.
- **Mandatory Waiting Period & Veto:** Choose a waiting window between **3 days (72 hours)** and **30 days (720 hours)**. If a recovery request is started while you are still active, a simple check-in (`aura constitution estate-checkin`) cancels it immediately. Configure or manage recovery policies under **Settings → Security & Governance** or via `aura constitution estate-configure`.

## Independent Action Reviewer

The optional **Action Reviewer** acts as a calm second pair of eyes for assistant actions. Enable and configure it under **Settings → Security & Governance**, and manage it day-to-day in **Operations → Reviewer** (or Mobile **Settings → Action Reviewer**):

- **Second-Opinion Advisories:** When an action escalates to your Inbox for approval, the reviewer can add a short, plain advisory explaining potential risks.
- **Low-Risk Rules & Daily Digests:** Review routine low-risk patterns automatically, receive an optional daily digest of reviewed actions, and pause, resume, or undo any reviewer rule with one click.
- **Strict Boundaries & Separate Budget:** Uses its own small daily and monthly spending cap, and can **never** auto-approve destructive actions, trust changes, purchases, or actions triggered by untrusted external content.

## Short-Lived Delegated Permissions

When Aura delegates work to another tool, external service, or federated agent, you do not have to hand out permanent long-lived credentials. Enable and configure **Delegation** under **Settings → Security & Governance**:

- **Temporary, Narrow Passes:** Aura issues short-lived capability tokens (15 minutes by default, capped at 1 hour) limited to only the exact permission needed and a maximum number of delegation hops.
- **Instant Revocation:** Revoke any active delegated grant immediately with `aura delegation revoke` (and Aura notifies supported upstream services to cancel the token as well).
- **Verifiable Action Receipts:** Every delegated action leaves a tamper-evident signed receipt that you can list and verify offline anytime:

```bash
aura delegation grants-list
aura delegation receipts-list
aura delegation receipt-verify ...
```
