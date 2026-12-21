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

- **Automatic Local Search:** Aura searches past chats using fast built-in full-text search and automatically skips trivial replies like *"ok"* or *"thanks"* so your conversations stay focused.
- **Optional Semantic Search:** If you want Aura to match memories by meaning (not just exact words), pick an embedding provider (**Google Gemini**, **OpenAI**, or a local **Ollama** model) in **Settings → Memory & Knowledge** and turn on semantic memory search.
- **No Repetitive Clutter:** Aura avoids re-inserting the same memory over and over during a conversation.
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

- **Your Static Owner Profile:** Enter enduring details like your name, preferred language, timezone, and standing instructions. Aura includes these only when chatting with you (never when other people talk to a shared bot), and automatically blocks accidental API keys or passwords from being saved there.
- **Learned Preferences:** When enabled, Aura notes preferences you mention in chat along with confidence scores and supporting references. You can verify, edit, or delete any learned fact (`aura profile`). If you reject or delete a fact, Aura remembers not to re-learn it.

## Personal Knowledge Base

Index your own local documents—**Markdown, plain text, PDF, and office files**—into named collections and attach them to any persona:

- **Automatic or On-Demand Retrieval:** Choose whether Aura automatically pulls relevant passages before each reply, or only searches your documents when needed (zero overhead on everyday chats). You can set this globally in **Settings → Memory & Knowledge** or per persona in **Settings → Personas & Staff**.
- **Optional Semantic Embeddings:** Share the same Gemini, OpenAI, or local Ollama embedding setup across your knowledge base, memory, and profile.
- **Vouching for Trusted Folders:** By default, text loaded from external files is treated cautiously. If you own and trust a local reference folder, you can vouch for it (`aura kb trust`)—Aura fingerprints every file and automatically revokes trust if a file is modified until you review it again.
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
