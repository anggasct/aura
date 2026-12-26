# Backups & Going Back

Aura takes complete, self-verifying backups so you can safely go back after an accidental deletion or move to a new computer without losing your chats, memory, files, personas, settings, or saved keys.

## What Every Backup Set Contains

Each backup is stored in a timestamped folder under `storage.backup_directory` (`backup-<UTC-timestamp>` for nightly sets, or `backup-<UTC-timestamp>-<kind>` for `manual`, `before_update`, and `before_going_back` sets):

- **`aura.db`** — online SQLite snapshot captured via `VACUUM INTO`.
- **`matrix_e2ee.db`** — online snapshot of Matrix end-to-end encryption state (when enabled).
- **`files.json`** — SHA-256 digests, sizes, and media types for every referenced attachment blob in `blobs/`.
- **`config/`** — `config.yaml`, `prices.yaml`, skills, persona files, and plugin registry metadata.
- **`keys/`** — restricted (`0700` / `0600`) key files needed for recovery: `app-identity.key`, `operation-confirm.key`, `app-vapid.key`, `astral-local-x25519.key`, `constitution-anchor.json`, `constitution-keys/keys.json` (when present, constitution/halt signing and verification keys so signed halt history stays verifiable and resumable after `--exact` restore), `archive-keys` (when present), and `constitution-keys/circle-keys.json` (and legacy root `circle-keys.json` when present, strictly limited to `wrapped_preserve_deks` with no unwrapped circle DEKs or raw Shamir shares).
- **`manifest.json` (v2)** — SHA-256 digests and sizes for every file in the set, schema version, `data_epoch`, `kek_source` (`identity` or `external`), `kek_fingerprint`, item counts, and full verification results.

::: info What is not copied into a backup set
Project workspace folders, containers, local LLM weights/models, files in `~/Aura`, and an external master key (`master_key_ref` / `AURA_MASTER_KEY_FILE`) are not included in a backup set. If you use an external master key, keep it stored separately.
:::

## Schedule, Disk Safety & Retention

Configure your backup schedule in `storage`:

- `storage.backup_at`: wall-clock time in `HH:MM` 24-hour format in your owner time zone (default `"03:00"`), DST-aware.
- `storage.backup_every`: `"daily"` (default) or `"weekly"`.
- `storage.backup_retention`: number of nightly sets to keep (`3` to `30`, default `7`).

If your computer was off during a scheduled window, Aura catches up 10 minutes after startup. Before starting any backup, Aura checks that free disk space is at least `1.3 × (database + WAL + Matrix DB + Matrix WAL) + max(8% of volume, 512 MiB)` and never deletes older backups automatically to make room.

Retention is managed in independent buckets:

| Bucket | Retained |
| --- | --- |
| `nightly` | Last `storage.backup_retention` (default 7, configurable 3–30) |
| `manual` | Last 3 |
| `before_update` | Last 3 |
| `before_going_back` (Undo) | Kept for 7 days, up to 5 timestamped sets |

Automatic pruning never deletes the single newest verified backup set across all buckets.

## Hard Erasure vs. Backup-Pinned Retention

- **Hard Erasure (immediate):** Privacy and compliance deletions—erasing a person (`aura principal erase`), `aura archive forget`, voice note retention expiry, and confidential/purged meetings—immediately delete the blob file from disk and record its digest in `erased_blob`. Existing backups stay valid with erased blobs skipped rather than treated as damaged.
- **Routine Deletion (backup-pinned):** Ordinary chat or file deletions remove live database references immediately, while `storage.gc` spares blobs still referenced by a kept local backup until the last backup referencing them expires and is pruned.

## Automatic Pre-Migration Backup & Database Lock

Every time Aura opens `aura.db` with pending schema upgrades (server start, `aura chat`, `aura config rollback`, `aura secrets rotate-kek`, or `aura storage upgrade`), Aura acquires an exclusive `<data_dir>/aura.db.lock` advisory lock, runs disk preflight, creates and fully verifies a `before_update` backup set, and only then applies SQLite migrations.

## Going Back Safely (In-Place Restore)

Going back runs before `aura.db` is opened through a crash-safe 7-phase state machine (`restore/state.json`):

1. **Preview (`POST /v1/app/backups/{id}/look`):** Re-verifies the backup set and shows exact counts of what will be missing, what will return, any settings clamped by safety guardrails, any missing saved keys, and automations that may have run in between.
2. **Confirm (`POST /v1/app/backups/{id}/go-back`):** Requires hardware biometric/Passkey confirmation (`backup_go_back`). Aura creates a verified timestamped `before_going_back` Undo backup before restarting.
3. **Selective Merge & Safety Guardrails:**
   - **Taken from backup:** Chats, messages, facts, memory notes, knowledge documents, personas, skills, projects, and schedules (with live erasures and tombstones replayed in FK-safe order).
   - **Kept as now:** Paired devices, browser sessions, passkeys, guest grants, API keys, approval/sandbox/constitution rules, spending limits and usage history, audit receipts, channel cursors, live `matrix_e2ee.db`, and live `secret_vault` (with safe re-import of needed keys decryptable under the available KEK).
   - **Never sent twice:** Pending deliveries, challenges, and in-flight runs are cleared or marked terminal; restored automations compute their next run strictly from `now` forward.
   - **Safety clamp:** Restored settings can never weaken current approval/sandbox modes, re-enable disabled capabilities, raise spending limits, widen persona tools/audience, or redirect AI provider `base_url` endpoints. Clamped settings are recorded as a new monotonic config revision without overwriting `config.yaml`.
4. **Automatic Recovery & Undo:** Every phase is crash-idempotent. If the restored state fails startup verification twice, Aura automatically reverts to the prior state and increments `data_epoch` so web and mobile clients drop stale caches immediately. You can also undo a restore for 7 days via `POST /v1/app/backups/undo-going-back`.

## CLI Commands

```bash
# Create a complete verified backup set
aura backup create
# (equivalent to: aura storage backup)

# List local backup sets and verification status
aura backup list

# Verify a backup set (SQLite integrity, foreign keys, manifest digests, vault rows, blobs)
aura backup verify <backup-dir>

# Restore a backup verbatim onto an empty or stopped server
aura backup restore <backup-dir> --exact
# (equivalent to: aura storage restore --input <backup-dir> --exact)
```
