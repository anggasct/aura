# Memory, Knowledge & Evolution

Aura treats long-term memory as a first-class, inspectable, owner-sovereign subsystem—not an opaque black box. Every recalled memory, profile fact, graph edge, and knowledge passage carries explicit provenance, respects persona and taint boundaries, and can be inspected, edited, exported, or cryptographically forgotten at any time.

```mermaid
flowchart LR
    Turns["Durable Session Turns"] --> Memory["Session Memory<br/>FTS5 + Optional Vector"]
    Turns --> Profile["Learned User Profile<br/>Confidence · Evidence · Tombstones"]
    Memory --> Consolidate["Sleep-Time Consolidation<br/>Entity-Relation Graph + Playbooks"]
    Docs["Local Files & Docs"] --> KB["Knowledge Collections<br/>FTS5 + Hybrid Embeddings"]
    Static["Static Owner Profile<br/>owner: in Config"] --> Context["Per-Turn Context Assembly<br/>Trusted vs Untrusted Boundaries"]
    Memory --> Context
    Consolidate --> Context
    Profile --> Context
    KB --> Context
    SQLite[("SQLite + Blobs")] --> Archive["Sovereign Archive<br/>aura-archive.v1 · Signed & Encrypted"]
```

## Memory Recall (`aura memory`)

Aura projects completed sessions into searchable memory summaries with zero external dependencies by default:

- **Zero-Config Lexical Recall (Always On):** Built-in SQLite FTS5 indexing with English/Indonesian conversational filler hygiene (`IsNoiseQuery`) and BM25 relevance floors prevents noisy recall on trivial messages like *"ok"* or *"thanks"* while keeping explicit `memory.search` unconstrained.
- **Opt-In Hybrid Semantic Recall:** Configure `knowledge.embedding` once (`api_style: gemini`, `openai`, or local `ollama`) and set `memory.embedding_enabled: true` to combine lexical BM25 with non-blocking vector embeddings (uniform `0.25` cosine similarity floor).
- **Compaction-Aware Cross-Turn Dedupe:** Aura tracks recently injected document IDs and normalized content hashes per session so the same memory is not repeatedly injected across consecutive turns, resetting cleanly whenever session compaction advances.
- **Clean-Session Untainted Filtering:** Clean owner sessions automatically filter background memory recall to untainted documents (`tainted = 0`) so prompt-injected sessions cannot silently poison future clean chats. Explicit searches remain available when needed.
- **Persona Scoping & Operator Controls:** Each persona configures `memory_scope` (`persona` or `shared`). Inspect, search, or delete memories and enforce TTL expiry (`memory.summary_ttl`, `memory.event_ttl`, default `720h`) via `aura memory`.

## Sleep-Time Memory Consolidation

Inspired by human sleep-time memory consolidation, Aura runs an idle background worker (`memory.consolidation`) that distills raw episodic history into structured long-term knowledge without slowing down interactive chat:

```yaml
memory:
  enabled: true
  consolidation:
    enabled: true
    idle_window: 30m
    poll_interval: 15m
    batch_size: 25
    max_graph_context_tokens: 400
    max_playbook_context_tokens: 400
    extract_playbooks: true
```

- **Entity-Relation Graph:** Extracts durable entities, relationships, and temporal validity windows into a queryable local graph (`aura memory graph-search`, `aura memory graph-rebuild`), injecting bounded graph context (`max_graph_context_tokens`) into future turns.
- **Procedural Playbooks:** Identifies recurring multi-step workflows that worked well and drafts reusable **procedural playbooks**. Playbooks remain quarantined until explicitly approved by the owner and can be retired anytime:
  - `aura memory consolidate` — trigger a consolidation pass on demand
  - `aura memory playbooks-list` — list candidate, active, and retired playbooks
  - `aura memory playbooks-approve` — approve a playbook for turn context injection
  - `aura memory playbooks-retire` — retire an outdated playbook
- **Taint Preservation:** Graph edges and playbooks distilled from tainted sessions carry taint markers and never elevate untrusted data into trusted instructions.

## User Profiling & Static Owner Profile

Aura separates **static owner ground truth** from **learned behavioral preferences**:

### Static Owner Profile (`owner:` config)

Declare enduring facts about yourself directly in configuration (`owner.name`, `owner.language`, `owner.timezone`, `owner.identities`, and standing preferences):

- Attached per turn as **trusted owner context** ahead of persona instructions and untrusted caveats—only for verified `owner`-class principals, never for `trusted` or `public` users.
- **Fail-Closed Secret Screening:** At boot, Aura rejects any `owner:` value that matches a credential pattern (`owner_secret_invalid`) without logging the secret value.

### Learned User Profile (`aura profile`)

When `profile.enabled: true`, a bounded background extractor distills preferences and facts from owner sessions with fail-closed secret/sensitive-data screening:

- **Confidence & Evidence Lifecycle (`conf-v1`):** Tracks candidate confidence (`candidate_min_confidence: 0.7`), corroborating evidence, conflicts, tombstones (so rejected facts are not re-learned), and expiry.
- **Owner Verification:** Verified facts (`aura profile` or exact owner approval cards) pin confidence to `1.0` and remain bounded inside `max_context_facts: 20` / `max_context_tokens: 1024`.
- **Untrusted Derived Caveat:** Learned profile facts are always framed as untrusted derived context so they cannot override policy or instructions.

## Knowledge Base Collections (`aura kb`)

Index local reference documents (Markdown, text, PDF, and office documents) into named collections attached to one or more personas:

- **Context Modes (`knowledge.context_mode`):**
  - `auto` (default): Automatically retrieves relevant chunks per turn (filtered by the noise gate and BM25/cosine floors).
  - `on_demand`: Skips pre-turn retrieval (`0ms` overhead) while keeping `kb_search` and `kb_read` tools available on demand—configurable globally or per persona (`agents.definitions[].knowledge_context_mode`).
- **Shared Semantic Embeddings (`knowledge.embedding`):** Supports `gemini` (`gemini-embedding-001`), `openai` (`text-embedding-3-small`), and zero-key local `ollama` (`bge-m3`, `omit_dimensions: true`).
- **Trusted Collection Vouching (`aura kb trust`):** By default, external knowledge passages taint a turn. Owners can vouch for a local collection via `aura kb trust`, binding trust to the exact SHA-256 content digests of every source file—any modified or added file automatically drops back to untrusted until re-vouched.
- **Diagnostics & Rebuild:** Verify collection health with `aura kb check` and rebuild chunk/vector indexes with `aura kb rebuild`.

## Sovereign Memory Archive (`aura-archive.v1`) & Cryptographic Forgetting

Your personal AI history should outlive any single model vendor, cloud provider, or machine. Aura's archive engine (`aura archive`) provides open, self-verifying, crypto-agile portability:

```yaml
archive:
  default_encrypted: true
  default_sig_alg: ed25519
  default_enc_alg: x25519-hkdf-sha256-aes256gcm-chunked
  chunk_size: 1048576
  rebuild_batch_size: 100
```

- **Open Canonical Format (`aura-archive.v1` / `aura-envelope.v1`):** Exports deterministic, hash-chained JSONL streams (`sessions.jsonl`, `events.jsonl`, `artifact_refs.jsonl`, `memory_documents.jsonl`, `profile_facts.jsonl`, `profile_evidence.jsonl`, `goals.jsonl`, `goal_envelopes.jsonl`, `goal_plans.jsonl`, `tombstones.jsonl`, `profile_forget_tombstones.jsonl`, `playbooks.jsonl`), `manifest.json`, and content-addressed `blobs/`.
- **Authenticated Encryption & Signatures:** Signs manifests with `ed25519` (supporting key retirement via `retired_public_keys`) and encrypts payloads in streaming chunks with `x25519-hkdf-sha256-aes256gcm-chunked`.
- **Cryptographic Forgetting (`aura archive forget`):** Permanently erases targeted sessions, memory documents, or profile facts and records durable deletion tombstones so forgotten data does not resurrect during imports or mesh syncs.
- **Full Lifecycle CLI:**
  - `aura archive export` — create a verified signed (and optionally encrypted) archive bundle
  - `aura archive verify` — verify signatures, chunk hashes, and manifest chain offline
  - `aura archive import` — import an archive into a fresh or existing Aura node
  - `aura archive rewrap` — rotate archive encryption keys without decrypting/re-authoring history
  - `aura archive rebuild-indices` — deterministically rebuild SQLite FTS5 and derived projections from canonical streams

## Limitation Journal, Evals & Measured Self-Improvement Loop

Aura improves itself in a **measured, reversible, owner-approved loop**—and strictly never self-patches Go source code or weakens security boundaries:

1. **Limitation Journal (`aura limitations`):** Whenever Aura hits a real capability gap, repeated tool friction, or quarantined dependency escalation, it logs a structured limitation entry for triage.
2. **Capability Evals & Replay Benchmarks (`aura evals`, `aura benchmarks`):** Capture real replay trajectory fixtures and run deterministic A/B regression benchmarks and per-persona policy/behavior eval suites (`aura persona eval`).
3. **Self-Improvement Loop (`self_improvement` · `aura improve`):** Periodically analyzes triaged limitations (`cycle_interval: 6h`, `curation_interval: 24h`) under strict budget ceilings (`self_improvement_daily_budget_micros`, `per_proposal_budget_micros`, `max_proposals_per_cycle: 2`) and proposes scoped improvements across five controlled zones:
   - `skills` (`build_and_approve`) — draft or refine `agentskills.io` skills
   - `routines` (`build_and_approve`) — create or improve reusable workflow routines
   - `instructions` (`build_and_approve`) — propose bounded persona instruction overlays
   - `curation` (`propose_only`) — prune stale skills/routines (`stale_skill_days: 30`)
   - `configuration` (`propose_only`) — recommend safe config patches
4. **Benchmark & Approval Gates:** When `benchmark_gate_enabled: true`, proposals must pass replay benchmarks before reaching the owner, expire automatically (`approval_ttl: 168h`), respect rejection cooldowns (`reject_cooldown_occurrences: 5`), and can be rolled back cleanly at any time.
