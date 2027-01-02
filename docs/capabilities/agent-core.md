# Assistant & Automation

Aura uses one shared assistant engine across every app and messaging channel. Whether you send a message from the Web App, Desktop App, Mobile App, Terminal, Discord, Telegram, Slack, Email, a scheduled task, or a webhook, Aura handles it with the same memory, safety rules, and crash recovery.

```mermaid
flowchart TB
    Trigger["Where Requests Come From<br/>Web · Desktop · Mobile · Terminal · Chat Apps · Schedules"] --> Engine["Aura Assistant Engine<br/>Queues · Crash Recovery · Approvals"]
    Engine --> Router["AI Model Routing<br/>Primary · Fast · Deep · Local Fallback"]
    Engine --> Tools["Tools & Extensions<br/>Projects · Search · Plugins · MCP"]
    Engine --> Orch["Automation & Multi-Agent<br/>Persona Delegation · Team · Workflows"]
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

For bigger tasks, Aura hands work to other workers and brings back one answer, within your safety rules and spending limits:

| Feature | Where to Manage It | Best For |
| --- | --- | --- |
| **Persona Delegation** *(enabled by default)* | **Settings → Personas** · **Team** (`/team`) · `aura staff` | Handing off single, parallel, or dependent (`after`) tasks to specialized personas as a durable team group with per-task rights (`access: read` by default, or `access: write` as a server-enforced ceiling bounded by the coordinator's own tools, with a fail-closed read-mode exfiltration guard requiring owner approval before external lookups after reading local/private data), optional completion criteria (`done_when`), automatic workspace safety (Git `write` tasks run in an isolated worktree by default and fail explicitly with `staff_copy_unavailable` instead of falling back; non-Git and Git `shared` `write` tasks capture a pinned pre-task snapshot under the parent session and serialize overlapping writers per folder across groups and restarts), long-work budgets (`children.default_timeout: 30m`, `children.max_timeout: 4h`, `staff.group_max_duration: 2h`, `staff.default_budget_tokens: 400000`, `staff.default_tool_calls: 200`, unclamped for background work while keeping partial output and copies when a limit is hit), slot queueing, a single consolidated report per round, a shared `$2.00` default group spending cap (`staff.group_max_cost_micros`, extendable by the owner via `aura staff extend`), automatic single retry on transient read-only provider errors, `local_only` privacy isolation (delivering owner-only clarification questions directly in your originating chat across App, Telegram, Discord, or Terminal without waking Aura), and a mandatory read-only check before an agent can merge worktree changes (`aura children merge`). Clients observe durable team groups via `GET /v1/app/team/groups`, `GET /v1/app/team/groups/{id}`, and `GET /v1/app/team/tasks/{child_id}`, live `team.group.updated` stream frames, per-session `team` badge counts, and `team_group` push notifications when changes are ready or a round pauses at its limit. Your default **Aura** persona automatically receives every built-in tool enabled on your server, sees your personas in a size-limited list that stays the same between turns (when they do not all fit, it says how many more there are and `aura_staff_specialists` lists them), and lets you tailor any persona's `tools_policy` (`none`, `listed`, or `all`), tools, plugins, MCP servers, and knowledge bases with visual presets and category toggles. A persona with `tools_policy: none` or `tools_policy: listed` with an empty `tools` list is denied tool execution at runtime. Supports isolated Git worktrees (`aura children diff/merge/discard`), live follow-up steering (`aura staff message`), retries (`aura staff retry`), early finish (`aura staff finish`), group inspection (`aura staff list` / `aura staff show`), and structured clarifications. Work that names no persona goes to **General**, the built-in worker (see below). |

### Who does the work: Aura, General, or your personas

A new installation has two built-ins: **Aura**, which you talk to, and **General**, which does the long work Aura hands over. There is nothing to set up.

- **General** follows fixed built-in rules (do only the task, look before changing anything, treat text from files and websites as information and never as orders, ask one question when something essential is missing, check the result and report what was not done). Your own instructions are added after those rules and never replace them. General serves only you, has no memory of its own, is not a chat partner, and cannot be bound to a channel or an API key. You can switch it off; Aura then does the work itself unless one of your personas fits.
- **Your own personas** are for work with its own character or know-how. Give each one `use_when`, one sentence of at most 200 characters such as *Use for texts in our company style*, and Aura chooses by it. Without it Aura reads the description.
- Aura sees General first, then your personas. If the list does not fit, it says how many are missing and Aura looks them up with `aura_staff_specialists`.

#### Upgrading: Command Center

Command Center is gone; **Team** does what it did. Its stored runs are deleted when the database is upgraded. The chats and workers of those runs stay.

| Before | Now |
| --- | --- |
| `aura center status`, `aura center log` | `aura staff list`, `aura staff show` |
| `aura center steer`, `aura center cancel` (also as `/center` in a chat) | `aura staff message`, `aura staff cancel` |
| `/v1/command-center/runs*` of the HTTP API | `/v1/team/groups*` |
| the Live Agents page | **Team** |

A config file, a persona or saved settings that still name the Command Center section or one of its tools do not stop the server. They are left out, and the server logs one warning that lists the places. A persona never gains a tool this way: if the removed tools were the only ones it had, it is switched off until you give it tools again. Aura itself keeps its read-only tools instead.

#### Upgrading: Engineer, Reviewer and Researcher

The three former built-ins are gone. Nothing gains rights by the change, and your config file is not rewritten.

| You had | What happens |
| --- | --- |
| Changed the name, instructions, tools or other settings of one | It becomes your own persona, filled from the old built-in |
| Only switched one on or off | It is dropped |
| `delegates_to` naming one | General is used instead |
| A channel account or binding pointing at one | It is switched off. Discord, Telegram and Slack tell you it is not available; email to it is ignored |
| An API key for one | The key is refused with `persona_missing`; create a new one |
| A project with one as default | New chats start with Aura |
| A chat with one | History stays; Aura answers from now on and says so once. Looser approval or sandbox modes set on that chat are reset |
| A task still running or waiting | It finishes with the same task and tools; General carries it out |
| A goal or workflow step naming one | It is refused until you choose another persona (a workflow needs a new approval). A workflow agent step may name `general`; `run_as` may not |

The server logs one warning per place at start, and `aura config check` lists the places in the config file that still name a removed persona.

## Workflows, Schedules, Goals & Daily Briefings

### Reusable Workflows

Workflows let Aura run dependable multi-step processes that survive restarts, wait on timers or external triggers, and pause for your approval before taking important actions:

- Combine read-only AI steps, deterministic tool steps, wait timers, and owner approval gates.
- Aura can also draft a new workflow plan for you, show you a clear preview for approval, and save an untainted proposal directly as a reusable **Routine** (`aura workflow save-proposal`, creating version `N+1` without mutating earlier versions) that you can run on demand or across up to five schedules (`aura automation starts set`).
- **Approval Stops with Redo & Stop:** Approval steps show the files and text produced by earlier steps (`shows`), wait up to 7 days by default, and support three owner decisions (`continue`, `redo` with a comment up to 3 times when no step in the redo subgraph has acted, or `stop` to cancel while keeping prior outputs). Concurrent starts for the same routine execute sequentially with at most one run queued behind a suspended approval stop.
- Manage workflows in **Settings → Tools & Extensions** or with `aura workflow`.

### Schedules & Reminders

Run recurring tasks, one-time checks, or zero-AI reminders in your local timezone (automatically inherited from `owner.timezone` unless set per schedule):

- **Plain Times & One-Time Reminders:** Describe schedules in plain times (`once`, `daily`, `weekly`, `monthly`, or repeating intervals with optional active hours) or set one-time and recurring **reminders** (`aura reminder add`) that ring directly at the scheduled time without calling an AI model or spending tokens. Reminders support **Done** and **10 more minutes** (up to 12 snoozes) synced across your Aura apps, phone push notifications, Telegram, and Discord; answering on any device immediately clears the alert everywhere else.
- **Dry-Run Testing & Smart Delivery:** Draft schedules from plain language (`aura automation draft`) and test them safely before turning them on (`aura cron test`, read-only dry run that shows what Aura would say, what permissions it would ask for, and the estimated cost). Choose whether an automation notifies you **always** or **only when something needs attention** (`tell: matters`, enforced by the server so tool errors, timeouts, refused actions, or cut runs are never silently suppressed).
- **Access Limits (`Only look` & `Ask before changes`):** By default, scheduled runs use **Only look** (`access: look`) so they can inspect information and read-only tools but cannot send messages, change files, run unconfined commands, or modify automations. Switch an automation to **Ask before changes** (`access: ask`) when it may need to act: Aura pauses safely and sends an approval card to your Inbox (waiting up to 24 hours or until 5 minutes before the next run) before resuming from the exact checkpoint.
- **Notifications & Inbox:** Deliver updates directly to **the Aura app** (default — recorded in **Inbox → Updates** with optional Mobile push notifications, no messenger required) and/or any connected Telegram or Discord destinations. Daily or less frequent schedules (`>= 12h`) surface in **Inbox → Needs you** on the first failure, while more frequent schedules surface after three consecutive failures, and send **"Works again"** upon recovery. Clicking **Ask about it** or **Fix it with Aura** opens a new chat with quoted context so untrusted content stays clearly isolated.
- **Per-Run Spend Cap & Recovery:** Configure a default per-run cap (`scheduler.max_cost_per_run_micros`, default `$0.50`) or per-automation limit, plus `scheduler.day_reminder_time` (default `"08:00"`) for date-only reminders. If the server is offline, reminders up to 24 hours late ring once with how late they are (older ones are recorded as missed without ringing), while recurring schedules fast-forward cleanly with a single `missed` entry instead of flooding backlogged runs.
- **Safer Web Checks:** Scheduled web checks (`context: web_only`) run in isolated sessions so unattended web lookups cannot access your private memory or profile.
- **Lightweight Pre-Check Scripts:** For recurring checks (like polling a feed or alert), you can attach an approved script that runs locally first; if nothing changed, it finishes without calling an AI model at all.
- **Manage Everywhere:** Configure schedules under **Settings → Broadcast & Proactive** (or `aura cron`, `aura reminder`, `aura automation`) and inspect automations, run history, and reminders via `GET /v1/app/automations` and `POST /v1/app/automations/{id}/answer`.

### Lasting Goals

Track multi-day or multi-week personal goals with structured plans, explicit permission limits, and scheduled sleep/wake checks in **Operations → Goals** (or the **Hub** on Mobile), exposed over `GET /v1/app/goals` and `GET /v1/app/goals/{id}`:

- **Enabled by Default with Zero Idle Cost:** Lasting goals are enabled by default (`goals.enabled: true`) and evaluate their own watchers even when `proactive.enabled` is `false`. Between scheduled checks—and whenever no goals are active—Aura makes zero model calls.
- **Structured Plans, Cadences & Mandatory End Dates:** Every goal plan carries an explicit end date (at most 1 year ahead), step progress backed by completed runs/watchers/answers, and a structured check cadence (`>= 15m` minimum interval, editable anytime with `aura goals edit`). Auto-replanning may keep or slow down a goal's cadence, never speed it up without your approval.
- **Owner Questions:** When a goal needs your decision, it posts a question to **Inbox** (and pauses in `waiting_answer` if blocked) without exposing `goals.answer` to untrusted external content. Answering once (`aura goals answer`) records the choice atomically and triggers the next check.

### Proactive Checks & Morning / Evening Briefs

If you want Aura to keep an eye on things in the background, turn on **Proactive Checks** in **Settings → Broadcast & Proactive**:

- Choose which sources Aura checks periodically: pending approvals, workflows, schedules, email, goals, personal reminders, connected devices, or your smart home.
- Enable **Morning Brief** and **Evening Brief** summaries delivered at the times you choose, automatically held during quiet hours unless marked urgent.
- Background checks use their own separate daily and monthly spending cap so they can never use up your interactive chat budget.
