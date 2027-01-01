# Memory, Knowledge & Self-Improvement

Aura's memory is designed to be transparent and under your control. You can see what Aura remembers, edit or delete facts anytime, search your own documents, export everything into an encrypted backup archive, and optionally turn on reviewable self-improvement.

```mermaid
flowchart LR
    Chats["Your Conversations"] --> Memory["Searchable Chat Memory<br/>Local Full-Text + Optional Semantic"]
    Chats --> Profile["Learned Preferences<br/>Reviewable & Editable"]
    Memory --> Consolidate["Idle Consolidation<br/>Topics Graph + Draft Playbooks"]
    Docs["Your Local Documents"] --> KB["Personal Knowledge Base<br/>Markdown · Text · PDF · Office"]
    Owner["Your Static Profile<br/>Settings → Memory & Knowledge"] --> Context["Context Used in Each Reply"]
    Memory --> Context
    Consolidate --> Context
    Profile --> Context
    KB --> Context
    Context --> Export["Portable Encrypted Backup Archive<br/>Export · Verify · Import · Permanently Forget"]
```

## Remembering Past Conversations

Aura indexes completed conversations locally on your machine—no external memory service or vector database is needed. Configure memory behavior anytime in **Settings → Memory & Knowledge**:

- **Automatic Local Search & Full-Text Message Search:** Aura indexes your chats locally using built-in full-text search with secure-delete enabled, stripping tool traffic and secret values automatically, and skips trivial replies like *"ok"* or *"thanks"* so recall stays focused. Search facts, messages, recall summaries, and documents together from one search box.
- **Configurable Recall Window (`memory.recall_window`):** Choose how long Aura can recall old chats—**30 days** (`720h`), **1 year** (`8760h`, default), or **forever** (`0s`, as long as the chat exists). Shortening the window previews the exact number of summaries that will be removed before purging.
- **Keep a Chat Out of Memory:** Toggle learning off for any individual chat (`session.learn = 0`) so Aura never extracts facts, recall summaries, graph links, playbooks, or improvement signals from that chat—optionally cleaning up anything learned solely from it—while your own search still finds its messages.
- **Optional Semantic Search:** If you want Aura to match memories by meaning (not just exact words), pick an embedding provider (**Google Gemini**, **OpenAI**, or a local **Ollama** model) in **Settings → Memory & Knowledge** and turn on semantic memory search.
- **No Repetitive Clutter & "What did you use?":** Aura avoids re-inserting the same memory over and over during a conversation, and records the exact facts, recall summaries, and document passages used in each reply so you can inspect them anytime across reloads and restarts.
- **Prompt-Injection Protection:** Normal chats only pull memories from clean sessions, preventing untrusted text from a webpage or email from sneaking into your everyday memory recall.
- **Per-Persona Scope & Expiration:** Choose whether each persona keeps its own private memory or shares memory with your other personas, and optionally set how long summaries are retained. You can inspect or delete memories anytime using `aura memory`.

## Idle Memory Consolidation & Playbooks

When Aura is idle, an optional background task (configurable under **Settings → Memory & Knowledge**) organizes older conversations into structured long-term knowledge without slowing down active chats:

- **Topic & Relationship Graph:** Connects recurring people, projects, and facts over time so Aura can recall useful background context automatically.
- **Draft Playbooks:** When Aura notices a multi-step approach that worked well for you, it can draft a reusable **Playbook**. Draft playbooks never take effect on their own—they stay quarantined until you review and approve them, and you can retire outdated playbooks anytime:
  - `aura memory playbooks-list` — view draft, active, and retired playbooks
  - `aura memory playbooks-approve` — approve a playbook for use
  - `aura memory playbooks-retire` — retire an outdated playbook

## Your Profile: What You Tell Aura vs. What It Learns

Aura keeps facts you explicitly declare separate from preferences it infers from your conversations. Manage both under **Settings → Memory & Knowledge**:

- **Your Static Owner Profile & "About you":** Enter enduring details like your name, preferred language, timezone, and up to 2,000 characters of free-text notes ("Tell Aura about yourself") always included when chatting with you (honoring `gitops_locked` when pinned in configuration files). Aura includes these only when chatting with you (never when other people talk to a shared bot), and automatically blocks accidental API keys or passwords from being saved there.
- **Learned Facts in Plain Sentences:** When enabled, Aura learns facts from direct owner chats (Web, Desktop, Mobile, terminal, Discord, Telegram) as plain sentences in your language (up to 160 characters) with one-line origin details. New facts are never sent to a model until you **Keep** them and expire after 60 days if left unreviewed. Clean direct-chat derived facts can be kept with one click; facts from outside text, emails, attachments, or forwarded messages always require Passkey or biometric confirmation.
- **Changes With a Date:** Say that something changes later, such as moving next month, and Aura keeps using what is true today until that day, then switches by itself. The Memory page shows when the current value stops and when the new one starts. Each date stands on its own: a new plan replaces only one with the same start or the same value, and telling Aura something about today leaves later plans in place. Forget a plan to call it off; the current value stays. From the terminal, `aura profile list --status scheduled` shows what is planned.
- **Temporary Changes:** Say until when something is true, such as "I'm in Jakarta until 8 July", and Aura goes back to what it held before once that day comes. Say it is for good after all and the earlier value is replaced. Forgetting a temporary value, or ending it early, brings the earlier one back at once, unless you have changed or forgotten that one in the meantime. Forgetting a value that has come back forgets its earlier stretch too.
- **Edit, Contradictions, Undo & Permanent Erase:** Change any fact in your own words (your version is never silently overwritten—later conflicting observations appear as a clear question with both versions). Forgetting a fact removes it immediately, records a digest-only tombstone so older chats cannot re-learn it, offers a 30-day Undo window (after which plaintext is hard-deleted while the digest tombstone stays), and lets you optionally remove matching recall summaries or run **Erase for good** across facts, entities, recall documents, graph links, and playbooks.

## Personal Knowledge Base

Index your own local documents—**Markdown, plain text, PDF, and office files**—into named collections and attach them to any persona:

- **Built-In "My documents" Collection (On-Demand):** Every fresh installation includes a default **My documents** (`my-documents`) collection configured in on-demand mode (`context_mode: on_demand`, `trust: untrusted`). Upload up to 50 files at once (Markdown, plain text, HTML, PDF, Word `.docx`, or CSV) from the apps and ask about them immediately—Aura searches and quotes them via `kb_search` / `kb_read` without silently injecting them into or tainting unrelated chats.
- **Server Folders & Ingestion State:** Register a local server folder from the CLI (`aura kb folder add`, host-only) or from the apps using biometric/Passkey confirmation (`POST /v1/app/memory/collections/{id}/folders`), validated against allowed roots and confined via `os.OpenRoot`. Files track ingestion progress (`pending`, `ingesting`, `ready`, `skipped`, `error`) and surface clear reasons for any skipped or unreadable file.
- **Optional Semantic Embeddings:** Finding by meaning is off by default for new collections and requires explicit consent showing whether text stays on your computer or is sent to an embedding provider; under local-only privacy, cloud embedding providers are blocked.
- **Vouching for Trusted Folders:** By default, documents are treated as untrusted external reference text—only turns that retrieve untrusted passages are marked tainted. If you own and trust a collection, you can vouch for it (`aura kb trust` or with Passkey/biometric confirmation in the apps)—Aura fingerprints every file and automatically revokes trust if a file is modified until you review it again.
- **Maintenance:** Check collection health with `aura kb check` or rebuild indexes with `aura kb rebuild`.

## Portable Encrypted Archives & Permanent Deletion

Your personal history belongs to you and should be easy to move to a new computer or keep as a long-term backup:

- **Signed & Encrypted Exports:** Create a self-verifying, encrypted backup archive containing your conversations, memories, profile facts, goals, and playbooks:
  - `aura archive export` — export a signed, encrypted archive
  - `aura archive verify` — verify integrity and signatures offline
  - `aura archive import` — restore into a fresh or existing Aura server
  - `aura archive rewrap` — rotate archive encryption keys without re-exporting everything
- **Permanent Deletion ("Forget"):** Permanently erase specific chats, memory items, or profile facts with `aura archive forget`. Aura records deletion markers so forgotten data does not accidentally reappear if you import an older backup or sync across devices.

## Optional Self-Improvement

Aura includes an optional, reviewable self-improvement loop that helps refine your skills, routines, and instructions over time based on real friction points—while **never** editing Aura's own program code or weakening your safety boundaries.

### How to Turn It On and Control It

Open **Settings → Self-Improvement** in the Web, Desktop, or Mobile app:

1. **Enable or Disable Self-Improvement:** Toggle the feature on or off anytime (it is strictly opt-in).
2. **Choose Autonomy Per Area:** Set an independent permission level for each of the five areas:
   - **Skills:** Drafting or refining reusable skills.
   - **Routines:** Creating or improving saved workflow routines.
   - **Instructions:** Proposing small adjustments to persona instructions.
   - **Curation:** Suggesting cleanup of unused or stale skills and routines.
   - **Configuration:** Suggesting safe setting improvements *(always capped at **Propose Only**—never auto-applied)*.

   For each area (except Configuration), choose one of:
   - **Off** — disabled
   - **Propose Only** — Aura writes a suggestion for you to review
   - **Build & Approve** — Aura drafts and tests the change, then sends you an approval card
   - **Auto If Proven** — allowed only after passing automated regression checks
3. **Set Guardrails & Budget:**
   - **Benchmark Gate:** Keep this enabled so proposals are tested against past conversation replays before reaching your Inbox.
   - **Spending Limits:** Set a per-proposal dollar cap and separate daily/monthly budgets so improvement runs stay inexpensive.
   - **Cycle Timing & Cooldowns:** Control how often Aura checks for improvements, how many proposals it can create per cycle, how long unapproved proposals stay open before expiring, and cooldown periods after you reject a suggestion.

### Limitation Log & Quality Checks

Whenever Aura runs into a repeated limitation or missing tool, it can record an entry in the **Limitation Log** (`aura limitations`). You can review recorded limitations, run evaluation checks (`aura evals`, `aura persona eval`), or approve, reject, and roll back any self-improvement proposal anytime from your Inbox or with `aura improve`.
