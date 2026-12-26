# Assistant & Automation

Aura uses one shared assistant engine across every app and messaging channel. Whether you send a message from the Web App, Desktop App, Mobile App, Terminal, Discord, Telegram, Slack, Email, a scheduled task, or a webhook, Aura handles it with the same memory, safety rules, and crash recovery.

```mermaid
flowchart TB
    Trigger["Where Requests Come From<br/>Web · Desktop · Mobile · Terminal · Chat Apps · Schedules"] --> Engine["Aura Assistant Engine<br/>Queues · Crash Recovery · Approvals"]
    Engine --> Router["AI Model Routing<br/>Primary · Fast · Deep · Local Fallback"]
    Engine --> Tools["Tools & Extensions<br/>Projects · Search · Plugins · MCP"]
    Engine --> Orch["Automation & Multi-Agent<br/>Persona Delegation · Live Agents · Workflows"]
    Engine --> Store[("Built-In Local Database<br/>History · Memory · Checkpoints")]
```

## Reliable Conversations

Every message, tool action, and approval is saved step by step in Aura's built-in local database:

- **Built-In Core Instructions & Custom Persona Habits:** Your main **Aura** assistant carries built-in core instructions in the runtime harness that tell it how to check its available tools, capabilities, and specialists honestly—and, when delegation is available, how to hand off multi-step work without blocking your chat. Your own `instructions` or `soul` on the `main` persona stay completely separate and load after the built-in core, so you can customize Aura's tone, language, name, and working habits (including when to delegate) without accidentally erasing its core role. Personal instructions never weaken permissions, approvals, tool restrictions, or who can see what.
- **Resumes After Restarts:** If your computer restarts or Aura stops in the middle of a task or while waiting for your approval, it picks up cleanly when it starts again without repeating actions that already finished.
- **Readable Approval Requests:** Before running a sensitive tool, Aura builds a plain-language approval card directly from the exact arguments (showing the action, target host or computer, folder, network posture, every edited file, and any extra settings—never hiding arguments). On clean turns it quotes Aura's last sentence before the call (`Aura says: '...'`), while automatically suppressing that quote whenever outside or untrusted content is present or when sensitive credentials appear. Large payloads require loading the full arguments before approval is enabled. Multi-day standing grants are offered only for paired trusted guests (never creating unused owner grants).
- **Clarifying Questions:** When your request is ambiguous, Aura can pause and send you a structured clarification card with quick-reply options across the Web App, Mobile App, Discord, Telegram, or Terminal.
- **Control How New Messages Behave:** While Aura is still working on a reply, you can choose how your next message is handled right from the chat bar (and set your default under **Settings → Runtime & Ops**):
  - **Queue** *(default)*: Wait for the current reply to finish, then handle your new message next.
  - **Steer**: Pass your follow-up note into the active task at the next step so Aura adjusts course.
  - **Interrupt**: Stop the current reply immediately and start on your new message instead.
- **Branch, Inspect & Export Chats:** You can fork a conversation from an earlier point to try a different direction, or export a clean transcript with any sensitive secrets automatically hidden.

## AI Providers & Smart Model Routing

Manage all your AI providers and models directly in **Settings → Models & Budget**—no configuration files required.

### Supported Providers

- **Anthropic** (Claude)
- **OpenAI**
- **Google Gemini**
- **OpenRouter**
- **Local Ollama** (or any local/remote OpenAI-compatible server such as vLLM or LM Studio)

Connect a provider once, save its API key into Aura's encrypted **Secrets Vault**, test the connection, and load its available models automatically. Then assign models to roles with one click:

- **Primary & Fallback Routes:** Pick a main model and one or more backup models. If your primary provider has an outage or rate limit, Aura automatically fails over to your fallback and pauses requests to the failing provider briefly until it recovers.
- **Adaptive Routing (Local / Fast / Deep):** Optionally let Aura start quick, everyday questions on a fast or local model and automatically switch to a stronger model when a task needs deeper reasoning, multiple tool steps, or coding edits.
- **Per-Chat Options & Per-Message Overrides:** Every chat stores its own optional **Pace** (`fast`, `balanced`, `thorough`), pinned **Model**, active **Skill**, and **Learn** preference (`PATCH /v1/app/sessions/{id}`, synced live across your devices via `session.updated` without requiring unlock proof for non-security fields). New chats always start at **Balanced** and **Automatic**—options never leak from your previous chat.
  - **Honest Pace Availability:** Aura only offers **Fast** or **Thorough** when your active model supports distinct reasoning effort levels or adaptive routing has separate fast/deep models configured; otherwise only **Balanced** is offered.
  - **Pinned Model (Zero Silent Fallback):** When you pick a specific model for a chat, Aura uses that exact model and never silently switches providers if it is unavailable—interactive chats return `model_unavailable` and unattended jobs pause with `model_down`.
  - **Local Only Enforcement:** Chats or servers set to **Local Only** privacy mode enforce `egress_zone == "local"` both when picking a model and at turn execution time, refusing cloud models even if configuration changed mid-session.
  - **Per-Message Precedence:** Choosing **Fast** or **Deep** speed, reasoning effort, or a skill on an individual message still overrides the chat's saved pace or skill for that single turn.
- **Spend Caps:** Set daily and monthly dollar limits under **Settings → Models & Budget** so unexpected loops or background automations never run up a surprise bill.

## Keeping Long Chats Fast and Affordable

Long-running conversations naturally grow over time. Aura keeps token usage under control automatically:

- **Prompt Caching:** On supported providers (Anthropic, OpenAI, and Google Gemini), Aura keeps stable instructions cached so repeated turns cost less and respond faster.
- **Cache-Safe Deferred Tool Discovery:** Rather than loading every tool schema up front, Aura keeps a small core toolset and loads additional operation tools on demand up to `tools.max_hydrated_per_turn` (default `64`, configurable up to `256`). The assistant can browse tool groups without loading schemas (`load: false`) to preserve prompt-cache prefixes, selectively load individual operations (`hydrate: [...]`), and automatically receive a fresh tool budget whenever context compaction resets the session history.
- **Automatic Context Compaction:** When a conversation gets long, Aura trims old oversized tool outputs first and summarizes older parts of the chat in the background while keeping your recent messages intact. You can adjust compaction settings in **Settings → Memory & Knowledge** or compact a chat anytime from the chat controls.

## Working with Multiple Agents

For bigger tasks, Aura supports two clear ways to delegate work—all respecting your safety rules and spending limits:

| Feature | Where to Manage It | Best For |
| --- | --- | --- |
| **Persona Delegation** *(enabled by default)* | **Settings → Personas** · **Live Agents** (`Delegated`) · `aura staff` | Handing off single, parallel, or dependent (`after`) tasks to specialized personas as a durable team group with slot queueing, a single consolidated report per round, a shared `$2.00` default group spending cap (`staff.group_max_cost_micros`, extendable by the owner via `aura staff extend`), a per-round duration limit (`staff.group_max_duration`), automatic single retry on transient read-only provider errors, `local_only` privacy isolation (delivering owner-only clarification questions directly in your originating chat across App, Telegram, Discord, or Terminal without waking Aura), and a mandatory read-only check before an agent can merge worktree changes (`aura children merge`). Clients observe durable team groups via `GET /v1/app/team/groups`, `GET /v1/app/team/groups/{id}`, and `GET /v1/app/team/tasks/{child_id}`, live `team.group.updated` stream frames, per-session `team` badge counts, and `team_group` push notifications when changes are ready or a round pauses at its limit. Your default **Aura** persona automatically receives every built-in tool enabled on your server, sees all active specialists in its bounded, prompt-cache-stable roster (compacting descriptions and tags before omitting entries, and hinting `aura_staff_specialists` if overflow still occurs), and lets you tailor any persona's `tools_policy` (`none`, `listed`, or `all`), tools, plugins, MCP servers, and knowledge bases with visual presets and category toggles. A persona with `tools_policy: none` or `tools_policy: listed` with an empty `tools` list is denied tool execution at runtime. Supports isolated Git worktrees (`aura children diff/merge/discard`), live follow-up steering (`aura staff message`), retries (`aura staff retry`), early finish (`aura staff finish`), group inspection (`aura staff list` / `aura staff show`), and structured clarifications. Built-in specialists stay hidden from everyday Chat dropdowns until you turn on **Show in Chat**, and any built-in can be customized, reset to default, or disabled. |
| **Live Agents (Command Center)** | **Live Agents** (`/agents`) · `aura center` | Coordinating multiple worker agents on a larger project with a shared message board, live progress checklist, and a separate read-only reviewer before finishing. You can steer or cancel a run anytime. |

## Workflows, Schedules, Goals & Daily Briefings

### Reusable Workflows

Workflows let Aura run dependable multi-step processes that survive restarts, wait on timers or external triggers, and pause for your approval before taking important actions:

- Combine read-only AI steps, deterministic tool steps, wait timers, and owner approval gates.
- Aura can also draft a new workflow plan for you, show you a clear preview for approval, and save it as a reusable **Routine** that you can run on demand or on a schedule.
- Manage workflows in **Settings → Tools & Extensions** or with `aura workflow`.

### Scheduled Tasks (Cron)

Run recurring prompts, routines, or quick check scripts on any schedule in your local timezone:

- Configure schedules under **Settings → Broadcast & Proactive** (or `aura cron`) and watch past and upcoming runs in **Operations → Schedules**.
- **Notifications & Inbox:** Finished long jobs, ready file changes, failed background work, briefs, notices, failed updates, completed or failed goals, and finished improvements are recorded directly in **Inbox → Updates** (kept for 30 days, up to 1,000 items, with full text shown locally even for private work and whether or not a phone is connected), alongside optional Mobile push notifications or connected chat apps like Telegram or Discord respecting your quiet hours. Clicking **Ask about it** (or **Fix it with Aura** on a failing schedule) opens a new chat with the server-fetched update attached as a separate quoted context block so untrusted content is never pasted into your message and only taints the chat when the underlying update or schedule originated from outside content. Repeatedly failing schedules and uncertain external actions also surface in **Inbox → Needs you** so you can inspect, resolve, or rewind recent turns safely under **Inbox → Done**.
- **Safer Web Checks:** Scheduled web checks run in isolated sessions so unattended web lookups cannot access your private memory or profile.
- **Lightweight Pre-Check Scripts:** For recurring checks (like polling a feed or alert), you can attach an approved script that runs locally first; if nothing changed, it finishes without calling an AI model at all.

### Lasting Goals

Track multi-day or multi-week personal goals with structured plans, explicit permission limits, and regular check-ins in **Operations → Goals** (or the **Hub** on Mobile).

### Proactive Checks & Morning / Evening Briefs

If you want Aura to keep an eye on things in the background, turn on **Proactive Checks** in **Settings → Broadcast & Proactive**:

- Choose which sources Aura checks periodically: pending approvals, workflows, schedules, email, goals, personal reminders, connected devices, or your smart home.
- Enable **Morning Brief** and **Evening Brief** summaries delivered at the times you choose, automatically held during quiet hours unless marked urgent.
- Background checks use their own separate daily and monthly spending cap so they can never use up your interactive chat budget.
