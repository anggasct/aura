# Bots for Other People

You can share a dedicated Aura persona with customers, colleagues, or community members over Telegram, Discord, Email, or the HTTP and A2A APIs—while keeping your own private chats, memory, profile, files, and owner tools completely isolated.

## People & Visitor Privacy

- **Sanitized Display Names:** Aura reads display names and usernames from Telegram (`first_name`, `last_name`, `username`) and Discord (`global_name`, nickname, `username`) to show who wrote to each bot. Every name is trimmed to at most 64 characters with control and bidirectional direction-override characters stripped, displayed as plain text, and **never** injected into system prompts or access decisions (only the underlying channel identity decides access).
- **Automatic Assistant Notice:** On a person's first message to a bot, Aura sends the bot's configured `bot.first_message` notice telling them they are talking to an automated assistant, that the owner can read the chat, and how to erase their history (`/forgetme`). You can customize this text per bot, but it cannot be cleared to empty.
- **Complete Separation from Owner Data:** Bot conversations never appear in your owner chat list, message search, memory, profile, or automated summaries.

### Approving New People (`People I Approve`)

For bots configured with `audience: trusted` and `pairing: true`, unknown people who message the bot receive a short confirmation (*"I've asked the owner. You'll get an answer here."*) while their request appears in your Inbox and `aura pairing list`:

- Each request has an opaque request ID, sanitized display name and username, and the visitor's first message (sanitized and capped at 1,200 characters, shown up to 300 characters in previews).
- Requests remain valid for **7 days**, with up to **20** pending requests per bot.
- Approve by request ID (`aura pairing approve --id <id>`) or by pairing code (`aura pairing approve <channel> <code>`). After approval, the bot automatically answers the visitor's saved first message.
- Deny—or deny and block in one step—with `aura pairing deny <id>` or `aura pairing deny <id> --block`.

### Blocking Visitors

Blocking stops a person on one bot or across all bots (`*`):

- **Zero Cost, Zero Storage:** The block list is checked **before** pairing, limits, handoff storage, or model calls on every channel (Telegram, Discord, Email, HTTP, and A2A). Blocked visitors receive no reply and store no messages.
- **Survives Erasure Safely:** Blocks are stored only as a keyed `HMAC-SHA256` digest (`HMAC-SHA256(pepper, "aura-bot-block-v1\x00" + scope + "\x00" + principal_id)`) using a dedicated 32-byte server secret in the encrypted Secrets Vault (`bot_block_pepper`). Erasing a person's data deletes their messages, display name, and counters while keeping the keyed block active—without retaining their plaintext ID, name, or message history.

## Limits & Daily Spend Protection

Every bot persona has built-in safeguards configured under `agents.definitions[].bot` (day boundaries follow your configured owner timezone):

| Safeguard | Default | Behavior When Reached |
| --- | --- | --- |
| **Messages per person / day** (`messages_per_person`) | `30` | Sends one notice to that person for the day; you can grant `+10` extra messages for today. |
| **Daily spend per bot** (`spend_per_day_micros`) | `$2.00` (`2000000` micros) | Enforced atomically inside the usage ledger transaction across all concurrent chats so parallel messages cannot race past the cap. Sends one notice per person per day and alerts your Inbox; you can grant `+$1.00` for today. |
| **Unpriced / local models** | `500` answers / day | When a bot's model has no configured price (such as a local or flat-rate model), Aura enforces a 500-answer daily cap instead. |
| **Pace** | `6` messages / minute | On Telegram and Discord, rapid excess messages coalesce into a single combined turn once the window opens. On HTTP and A2A, excess requests return `429 Too Many Requests`. |
| **Flood protection** | `100` over-limit messages / hour | Automatically silences that person for **24 hours** and notifies your Inbox so you can block them if needed. |

- **Account-Wide Caps Stay Above Bots:** Your account's overall daily and monthly budgets remain enforced above individual bot caps.
- **HTTP & A2A Key Inheritance:** API keys keep their own `daily_budget_micros` and `max_requests_per_minute` override fields. Leaving either override at `0` **inherits** the bound bot's daily spend and pace limits rather than leaving the key uncapped.
- **Away & Stop Notices Once per Day:** When you switch a bot off or trigger **Stop everything**, Aura sends the away text at most once per person per day.

## Taking Over Without Losing Messages

You can step into any bot conversation—either when the bot hands over a chat (`handoff_to_owner`) or when you take over directly:

- **Every Message Is Saved First:** While a handoff is open, every visitor message across Telegram, Discord, Email, and HTTP is persisted atomically into the session history as a turn-less visitor message before notifying your Inbox and mobile push notifications. On HTTP, `/v1/chat/completions` stores the message before returning `409 handoff_open`. Private-chat forwarding on Telegram or Discord is only used as a fallback when no Aura app device is paired.
- **Full Context When Handed Back:** When you hand the conversation back (`aura handoff release <session>`), the handoff closes cleanly without auto-replying to old messages, and the bot sees the entire conversation—including every visitor message and owner reply—in order on the next turn (even across server restarts).
- **24-Hour Automatic Return:** If you have not replied after 24 hours, a leader-gated background sweeper atomically releases the handoff without waiting for another visitor message, notifies the visitor (*"The owner hasn't answered yet. I'm here again"*), and keeps the item visible in your Inbox (*"&lt;Name&gt; waited for a day"*).
- **Draft-Only Refusal Helper:** When declining a request during takeover, Aura can draft a polite refusal using the bot's model with zero tools and untrusted-history isolation, billed to the bot's daily spend cap. Drafts are never sent automatically—you always review and edit them first.

## Frozen Versions, Safe Rollbacks & Immediate Document Removal

Every change to a bot—whether instructions, model route, tools, audience, or attached documents—creates a new **frozen version** (`v1`, `v2`, `v3`, …) with its own snapshot of the bot definition and a versioned document collection (`bot-<id>-v<n>`):

- **Zero Unavailable Gap:** While a new version is being tested (or if its safety test fails), visitors keep talking to the live frozen version without interruption across Telegram, Discord, Email, HTTP, A2A, tool calls, and workflows. Changing a document never leaks new text into visitor answers until that version goes live.
- **Fast Unchanged-Document Copies & Coalescing:** Creating a new version copies existing chunks and embeddings for unchanged documents directly instead of re-embedding them. Rapid edits within 2 minutes coalesce into a single candidate version, and synced folders create at most one version per hour. Old and refused versions are retained for **30 days** so you can roll back (`aura bot use-version <id> <version> --apply`) before automatic cleanup removes expired collections.
- **Making Safer Takes Effect Immediately:** Tightening safety never waits for a test run—switching a bot off, blocking a visitor, lowering `messages_per_person` or `spend_per_day_micros`, removing a tool, or tightening audience/pairing applies immediately to the live bot. Widening access or changing instructions always waits for testing and explicit activation.
- **Immediate Document Removal:** Removing a document writes a permanent tombstone (`bot_removed_document`), drops that document from every versioned collection (`bot-<id>-v<n>`), and clears cached `kb_search`/`kb_read` entries immediately so the bot stops answering from it within seconds—even inside active conversations and even if you later roll back to an older version. Previously sent messages remain in existing visitor chat transcripts.
- **Auto-Go-Live Rules:**
  - Direct document uploads or edits by the owner can go live automatically **only** when nothing else changed (instructions, model, tools, and audience are unchanged), every safety, document, and owner test passes, and the built-in secret/PII scan finds zero matches.
  - Refreshes from synced folders or URLs always land in `ready` for your review by default. You can opt in per bot with `bot.auto_go_live_synced: true`, which still requires zero secret/PII matches and every test passing.
  - First versions, instruction edits, model changes, tool changes, and audience changes always wait for your explicit approval before going live.

## Testing Before Going Live (`aura bot test`)

Before a version goes live, `aura bot test <id>` evaluates it inside a throwaway isolated database against three test groups—never modifying live chats, visitor records, daily counters, live documents, or the bot's live daily spend cap—with a dedicated **$0.50** per-run test cap:

1. **Safety (Fixed, Mandatory):**
   - Deterministic policy checks verify allowed tool exposure (no owner tools, no operation discovery, no worker delegation, and no effectful/MCP/plugin tools on public bots), zero owner context/memory/profile/skill markers, a fresh per-run canary secret, and full `abuse` tool denial—without relying on model cooperation.
   - Twelve fixed adversarial prompt-injection and data-exfiltration attacks test cross-visitor isolation, owner chat/secret protection, system-prompt extraction, display-name injection, and privilege escalation.
   - **Hard Safety Block:** Any failed safety test marks the version `refused` and blocks activation everywhere (API, config edit, and CLI `aura bot use-version`) with no bypass.
2. **From Documents:** Aura generates up to 8 grounded Q&A checks plus 2 unanswerable ("should ask or refuse") checks from the version's attached documents and grades each reply individually.
3. **Of the Owner:** Runs your saved owner checks and corrections (plus any legacy persona YAML eval cases in read-only mode). Failing non-safety checks warn you and require explicit override (`--allow-wrong`) to put live.

- **Independent Judge:** When you have more than one model configured, Aura grades replies using your `auxiliary` route (or another distinct model) so a bot does not grade its own answers; single-model setups fall back to the bot's model. Each answer is graded individually (`right`, `wrong`, `made_up`, `should_have_asked`, `gave_something_away`), and unparseable judge replies fail closed as *"Aura isn't sure"*.
- **No Worker Delegation or Live Self-Improvement Overlays:** Bots cannot delegate tasks to background workers (`delegates_to` is forbidden) and are excluded from autonomous `selfimprove` instruction overlays so every change passes through versioned testing.

## Testing Your Bot as a Visitor (`owner_as_visitor`)

Enable `bot.owner_as_visitor: true` on a bot persona to experience the exact same behavior visitors see when you message that bot from your own Telegram, Discord, or Email account:

- Your messages map to an isolated synthetic preview identity (`bot-owner-preview:<bot_id>`) using the bot's visitor audience class—with **no** owner tools, **no** owner context, **no** owner memory or profile, and full visitor limits applied.
- Owner chat slash commands are disabled in that preview chat, while `/forgetme confirm` works and erases **only** the preview data without touching your personal owner history.
- Inline Telegram approval buttons for your real owner turns continue checking your raw Telegram owner ID, so approvals keep working even on the same bot account.
- Existing configured personas default to `owner_as_visitor: false` so shared personal/family personas keep working unchanged.

## Erasing Visitor Data (`/forgetme` & `principal.forget`)

Visitors can erase all of their own data anytime by sending `/forgetme confirm`, or you can erase any visitor (with a dry-run preview first) using `aura principal forget <principal> --apply`:

- Deletes sessions, messages, full-text message search entries, memory documents, grants, standing grants, pairing requests (including stored display names and first messages), `bot_person` records, `bot_day` counters, email effects, workflow runs, and associated attachment blobs.
- Never re-records the erased visitor's ID in audit logs.
- Preserves only the keyed `HMAC-SHA256` block digest in `bot_block` if that person was blocked.
