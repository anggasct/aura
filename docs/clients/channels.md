# Messaging Channels & Notifications

You do not have to stay inside the Web or Desktop App to talk to Aura. Every messaging channel connects to the exact same assistant, memory, and safety rules.

All external channels are disabled by default. Turn on and configure any channel directly inside **Settings → Channels** in the Web, Desktop, or Mobile app—and save bot tokens safely in the **Secrets Vault**.

## Controlling Who Can Talk to Aura

Aura separates people who message your bots into three clear permission tiers:

- **Owner (You):** Full access to your projects, memory, profile, settings, and approvals.
- **Trusted Contacts:** People you explicitly approve (via allowlists or pairing requests approved by request ID or code with `aura pairing`) who can chat with designated personas without seeing your private owner profile or owner memory.
- **Public Users & Shared Bots:** Share a bot persona with customers or external visitors with per-person message limits, atomic daily dollar caps, peppered HMAC blocking, lossless owner takeover (`aura handoff`), `owner_as_visitor` preview testing, and self-service erasure with `/forgetme`. See [Bots for Other People](/guides/bots-for-other-people) for the full guide.

You can create multiple personas and map specific bot accounts, servers, or chats to each persona under **Settings → Personas**. All approval requests always go exclusively to you—never to other chat users.

### Common Slash Commands Across Chat Apps

These commands work consistently across supported chat channels:

`/help` · `/status` · `/session` · `/new` · `/cancel` · `/skill` · `/skill-create` · `/plan` · `/todo` · `/rewind` · `/security` · `/stop all`

- **Tightening Only on Messengers:** `/security` in Telegram or Discord chats can inspect your safety level or tighten it (for example switching to **Ask about everything**). Loosening safety (such as switching to **Don't ask** or disabling the protected area) is refused in messenger chats—use **Settings → Safety** in the Aura app or the host terminal instead.
- **Emergency Stop in Chat:** Sending `/stop all` from your own direct chat stops Aura immediately. While stopped, messages you send are stored and answered with `"Aura is stopped. Resume it in Settings, Safety"` (no AI calls), while non-owner bot chats reply with the bot's away text.

## Interactive Terminal (`aura chat`)

Chat with Aura directly from your command line:

```bash
aura chat
aura chat --persona engineer --session my-work
aura chat --plain     # Simple line-by-line mode for scripts or screen readers
```

Includes live streaming replies, inline approval prompts, clarifying questions, slash commands, and crash-safe resume.

## Discord

Set up one or more Discord bots in **Settings → Channels → Discord**:

- **Auto-Threads:** Mentioning Aura in a server channel automatically opens a clean thread for the conversation.
- **Interactive Approvals & Questions:** Approve or deny tool actions, workflow plans, and clarifying questions directly with Discord buttons (which still work even if Aura restarts).
- **Images & Safe Links:** Send screenshots or photos for Aura to inspect; link previews stay off by default for safety.
- **Live Voice Channels:** Built into standard Linux builds via pure-Go Opus (zero CGO), Aura can join your private Discord voice channel with encrypted audio and owner-only voice isolation.

## Telegram

Configure Telegram in **Settings → Channels → Telegram**:

- **Works Behind Any Firewall:** Supports **Long Polling** out of the box (no public IP or domain required), or **Webhook** mode if you host Aura publicly over HTTPS.
- **Private Chats, Groups & Topics:** Supports your private chat, approved groups, and forum topics, plus photos, files, and voice notes.
- **Inline Buttons:** Tap inline buttons to approve actions, answer Aura's clarifying questions, or track progress on longer commands.

## Slack

Configure Slack in **Settings → Channels → Slack**:

- Supports **Socket Mode** (works behind firewalls without opening inbound ports) as well as the **Events API**.
- Includes thread-aware replies, file/image handling, deduplication, and single-use approval buttons.

## Matrix (End-to-End Encrypted)

On Linux builds with Matrix support enabled, connect Aura to your Matrix/Element homeserver in **Settings → Channels → Matrix**:

- Supports end-to-end encrypted rooms, media attachments, and reliable sync recovery after restarts.

## Email (IMAP & SMTP)

Give any persona its own email inbox under **Settings → Channels → Email**:

- Checks sender authentication (DMARC) on incoming messages and groups replies by email thread.
- Safely treats forwarded and quoted email text as untrusted so hidden instructions in incoming emails cannot trigger unsafe actions.
- Prevents duplicate replies if an email server hiccups during sending.

## OpenAI-Compatible HTTP API

If you want to connect Aura to an IDE plugin, third-party chat client, or custom script, enable the HTTP API under **Settings → Channels → HTTP**:

- Create scoped API keys tied to specific personas using `aura apikey`. Keys with `0` budget or rate override inherit their bound bot's daily spend and pace limits rather than running uncapped.
- Exposes standard `/v1/models` and streaming `/v1/chat/completions` endpoints locally on `127.0.0.1:8284` by default. While a session is handed over to the owner, incoming HTTP messages are stored atomically in the session history before returning `409 handoff_open`.

## Incoming Webhooks

Trigger Aura replies, workflows, or lightweight pre-check scripts from GitHub, CI pipelines, monitoring alerts, or automation tools—configured in **Settings → Runtime & Ops**:

- Verifies cryptographic HMAC signatures on every request and supports smooth key rotation.
- Safely handles duplicate webhook retries without running the same task twice.
- Optionally runs a small local script first so routine or noisy alerts are filtered out without calling an AI model.

## Notifications, Quiet Hours & Digests

Configure how Aura reaches you for scheduled task updates, morning/evening briefs, health alerts, and assistant notices in **Settings → Broadcast & Proactive**:

- **Choose Your Destinations:** Send notifications to your **Aura app** (default — recorded in **Inbox → Updates** plus Mobile push notifications, even with no messenger configured), **Telegram**, **Discord**, or multiple places at once (a failing destination never blocks the remaining ones). Reminders sent to Telegram or Discord include **Done** and **10 more minutes** inline buttons that clear automatically across all devices once answered anywhere.
- **Quiet Hours & Digests:** Set your timezone and quiet hours (for example `23:00` to `07:00`). Routine notifications and date-only reminders where Aura chose the default time are held safely until quiet hours end, while **urgent** alerts and reminders where you explicitly chose the time still ring immediately.
- **No Spam:** Configurable hourly rate limits keep automated notices calm and predictable.
- You can also inspect or send test notifications from the terminal with `aura broadcast`.
