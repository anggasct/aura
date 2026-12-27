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
