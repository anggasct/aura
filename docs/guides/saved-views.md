# Saved Views & Pictures

When Aura builds a table, chart, summary, checklist, form, or picture in a chat, you can keep it so it stays available even if you later delete the chat.

## Keeping a View

- **Owner-Owned Snapshots:** Chat panels belong to their chat and disappear when that chat is deleted. Keeping a view creates an owner-owned saved view with version history (up to 10 recent versions, up to 200 views per owner) that survives chat deletion.
- **No Silent Changes:** Aura may offer to keep a panel at most once per panel (`views.propose-keep`), but never creates, renews, confirms, or deletes a saved view on its own unless you confirm it or an automation rule explicitly enables keeping.
- **Forms & Cross-Device Drafts:** Form answers auto-save across your devices (`PUT /v1/app/views/{id}/draft` and WebSocket `view.draft`). If a view updates while you are still filling out a form, Aura preserves compatible answers and tells you which fields changed instead of discarding your work. Every button and form submission starts a normal chat turn so effectful actions still go through standard approval cards.

## Scheduled Refresh & Cost Guardrails

- **Read-Only Refresh (`access: look`):** Optional auto-refresh (`Every hour`, `Every morning`, or `Each week`) runs through a linked scheduled job locked to **Only look** (`access: look`). A refresh may use only the read-only tools the original chat used; a view that used none can only report that nothing changed. How often it refreshes is changed on the view itself, not with the automation commands.
- **Not Yet Supported:** Views built from a connected app cannot refresh by themselves yet, and limiting a view to particular folders is not available.
- **Change It:** Asking Aura to change a view saves the result as a new version you can undo. If outside text is involved, the change waits for your approval instead.
- **Structural Diff Safety:** Data-only refreshes commit a new version automatically. Any structural or action change (such as new columns, changed chart types, or added inputs/buttons) is held as a pending proposal until you accept or keep your current version.
- **Monthly Budget & Failure Caps:** Each saved view defaults to a `$2.00/month` refresh cap (`max_monthly_cost_micros`), pausing into `paused_budget` if reached. At most 5 active saved views may refresh more often than daily, and schedules projected above `$5.00/month` (or `20%` of your monthly budget) require explicit confirmation. Daily/weekly schedules notify once on the first failure; sub-daily schedules notify and auto-pause after 3 consecutive failures.
- **Outside-Text Checks:** A view created from outside/tainted text starts in `needs_check` and will not auto-refresh until you explicitly confirm it (`aura views confirm <id>` or `POST /v1/app/views/{id}/confirm`).

## Exports

Export any standard saved view via `GET /v1/app/views/{id}/export?format=csv|png|pdf`:

- **CSV:** RFC 4180 output with spreadsheet formula neutralization (`=`, `+`, `-`, `@`, tab, carriage return).
- **PNG & PDF:** Pure-Go deterministic renders with no headless browser required.
- **Isolated App Views:** Sandboxed MCP App views return `422 export_unsupported` to avoid executing third-party scripts during export.

## Pictures Gallery, Thumbnails & AI Provenance

- **Forgetting Removes Pictures:** Deleting a chat keeps its pictures; asking Aura to *forget* a chat or a file also removes its pictures and thumbnails.
- **Survives Chat Deletion:** Pictures created or edited by Aura remain available in your owner-only gallery (`GET /v1/app/images`, searchable by prompt text via SQLite FTS5 and filterable by `project_id`) even after the original chat is deleted, including full-resolution downloads (`GET /v1/app/images/{id}/file`), edits, and regenerations.
- **Fast Thumbnails & Estimates:** Aura generates 384px JPEG thumbnails (`GET /v1/app/images/{id}/thumbnail`) with immutable private caching and provides pre-generation cost and time estimates (`GET /v1/app/images/estimate`) plus cancellation (`POST /v1/app/images/jobs/{job_id}/cancel`) that releases unused budget reservations.
- **AI Provenance (`IPTC` / `C2PA`):** Every generated or edited PNG, JPEG, and WebP carries either a preserved provider C2PA AI assertion or an embedded IPTC XMP `digitalSourceType` (`trainedAlgorithmicMedia`) mark written before hashing and Ed25519 signing.
- **Immediate Unreferenced Purge:** Deleting a picture (`DELETE /v1/app/images/{id}`) keeps a deleted placeholder in chat history while immediately removing its thumbnail and unreferenced blob file from disk.
