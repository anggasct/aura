# CLI Reference

Most everyday tasks can be done directly in the Web, Desktop, or Mobile app, but Aura also provides a full command-line interface (`aura`). Most commands accept `--json` for scripting and return exit code `0` on success, `1` on runtime failure, `2` on invalid flags or usage, or `130` when interrupted (`Ctrl+C`).

## Global Flags

These flags work with any `aura` command:

| Flag | Default | Description |
| --- | --- | --- |
| `--config string` | `""` | Optional path to a YAML config file (can also be set with `AURA_CONFIG`) |
| `--log-level string` | `"info"` | Log detail level: `debug`, `info`, `warn`, `error` |
| `--log-format string` | `"text"` | Log output format: `text` or `json` |
| `--safe-mode` | `false` | Start ignoring saved in-app settings for recovery |
| `-h`, `--help` | — | Show help for `aura` or any subcommand |

## Server, Chat & Health

| Command | What It Does |
| --- | --- |
| `aura server` | Start the Aura server and built-in Web App (`--json`) |
| `aura stop` | Immediately stop everything Aura is doing and persist the stopped state on the host (`--reason <text>`) |
| `aura resume` | Clear the owner emergency stop state from the host terminal |
| `aura setup` | `link` — issue a fresh 15-minute single-use setup link for an unclaimed running Aura server (`--json`) |
| `aura chat` | Open an interactive terminal chat (automatically loads saved in-app settings and vault secrets without requiring a YAML file; `--persona <id>`, `--session <id>`, `--plain`, `--json`) |
| `aura status` | Show system health, enabled features, and sandbox status (`--offline`, `--probe live\|ready`, `--json`) |
| `aura doctor` | Run diagnostics on storage, configuration, and OS sandboxing (`--check <id>` validates registered check IDs and lists available checks on error, `--json`) |
| `aura diagnostics` | `errors`, `resolve`, `prune` — view, triage, and clean up self-hosted client error logs |
| `aura update` | Check for, install, or roll back Aura binary updates with pinned Minisign Ed25519 signature verification, SHA-256 checks, pre-update backup, and WAL-safe auto-rollback (`--check`, `--version <tag>`, `--rollback`, `--force`, `--no-restart`, `--finalize-job`, `--json`) |
| `aura version` | Print Aura version, build info, and compiled profile (`--json`) |
| `aura completion` | Generate shell autocompletion scripts (`bash`, `zsh`, `fish`, `powershell`) |

## Projects, Settings, Backups & Secrets

| Command | Subcommands / Purpose |
| --- | --- |
| `aura projects` | `list`, `add`, `update`, `archive`, `remove`, `folder add\|update\|remove` — manage multi-folder projects |
| `aura config` | `check` (validate config), `init` (create starter `minimal` or `full` YAML), `inspect` (redacted active summary), `export` (export YAML with secret references only), `rollback` (revert in-app settings revision), `schema` (print JSON Schema) |
| `aura backup` | `create`, `list`, `verify <dir>`, `restore <dir> [--exact]` — user-friendly aliases for creating, listing, verifying, and restoring complete backup sets |
| `aura storage` | `upgrade` (back up, verify, and upgrade database), `backup` (live verified complete backup set under `storage.backup_directory` or explicit `--output <dir>`), `verify` (check database, vault, keys, and blobs), `reconcile` (find missing/unused artifacts), `gc` (clean up unpinned unused blobs), `restore` (offline restore, `--exact` for full empty-server recovery) |
| `aura secrets` | `rotate-kek` — rotate the vault's master encryption key offline |
| `aura archive` | `export`, `verify`, `import`, `rewrap`, `forget`, `rebuild-indices` — portable signed/encrypted archives and permanent deletion |
| `aura sync` | Synchronize reviewed text assets (skills, persona prompts, notes) with a Git remote |
| `aura estate` | `open --backup <dir> --parts <file> --out <file>` — save the data you left for trusted people from a backup, using their printed parts ([guide](../guides/if-something-happens.md)) |

## Safety, Approvals & Access

| Command | Subcommands / Purpose |
| --- | --- |
| `aura security` | `status`, `approval` (`strict`, `auto_safe`, `bypass`, optional `--ttl`), `sandbox` (`enforce`, `none`, optional `--ttl`), `reset` (messenger `/security` allows tightening only) |
| `aura safety` | `stop` (stop everything Aura is doing), `resume` (clear owner halt), `exceptions` (list safety exceptions across all sources) |
| `aura approvals` | `list`, `show`, `resolve` — inspect and answer pending approval requests |
| `aura grants` | Inspect and revoke standing owner approvals |
| `aura hooks` | Inspect and test custom protection rules (lifecycle hooks) |
| `aura reviewer` | Manage optional Action Reviewer rules, pause/resume, and digests |
| `aura effects` | Inspect and resolve pending external actions in the action log |
| `aura privacy` | Check privacy egress posture and test personal data masking (`test-scrub`) |
| `aura workspace` | Inspect and clear workspace untrusted-content flags |
| `aura owner` | Inspect owner identity and migrate owner keys |
| `aura principal` | Inspect and erase chat records for non-owner users |
| `aura pairing` | `list`, `approve` (`<channel> <code>` or `--id <id>`), `deny <id> [--block]`, `clear-pending`, `revoke` — approve, deny, block, and manage chat DM pairing requests |
| `aura apikey` | Create and manage scoped API keys for the HTTP API |
| `aura delegation` | Manage short-lived delegated grants, advanced custom scopes, and offline verification of signed action receipts (`grants-list`, `grant-issue`, `revoke`, `receipts-list`, `receipt-verify`) |
| `aura constitution` | Manage signed owner rules (`show`, `set` with host-only `--immediate` break-glass override for loosening changes), Emergency Halt (`halt`, `resume`), trust levels (`trust-status`, `trust-promote`), and emergency continuity |
| `aura limits` | `understand <text>` — translate a plain-language safety limit into a structured checkable clause and deterministic confirmation sentence without modifying active limits |

## Conversations, Agents & Automation

| Command | Subcommands / Purpose |
| --- | --- |
| `aura sessions` | `fork`, `replay`, `compact`, `transcript`, `export`, `mode` (`queue`/`steer`/`interrupt`), `rewind` (list, dry-run diff, or atomically restore chat + workspace checkpoints with live conflict/stale checks and a safety undo checkpoint) |
| `aura agents` | List configured assistant personas (`main`, `general`, and your own); `aura agents show general` prints its built-in rules apart from your instructions |
| `aura bot` | `test <id> [--version <n>]`, `use-version <id> <version> [--allow-wrong] [--apply]` — run isolated safety, document, and owner tests for a bot version and activate or roll back tested versions |
| `aura persona` | Inspect personas and run persona behavior evaluations |
| `aura bindings` | Inspect which channels and accounts route to each persona |
| `aura center` | Inspect, steer, and cancel Live Agent (Command Center) runs |
| `aura children` | Inspect background worker runs and diff, merge, or discard isolated Git worktrees |
| `aura staff` | `specialists`, `list`, `show`, `message --session-id`, `cancel`, `retry`, `finish`, `extend`, `answer` — delegate team work groups with per-task `access` (`read` default, `write` ceiling), optional `done_when` criteria, automatic Git worktree isolation or pinned pre-task snapshots for shared/non-Git folders, and one-writer folder serialization; inspect outputs, access, tool counts, workspace modes, and checks; steer workers, extend limits, and manage clarifications (also usable via `/staff answer <token_id>` during live `aura chat` sessions with live group checklists) |
| `aura handoff` | Inspect, reply to, and release handed-off conversations |
| `aura plan` | Control Plan Mode (plan first, then approve, then execute) |
| `aura todo` | Inspect or clear the current chat's todo checklist |
| `aura goals` | `create`, `plan`, `approve`, `answer`, `check`, `edit`, `list`, `show`, `pause`, `resume`, `cancel` — manage long-running personal goals, check cadences, owner questions, and permission envelopes |
| `aura workflow` | `validate`, `start`, `runs`, `inspect`, `approve` (`continue`/`redo`/`stop`), `signal`, `cancel`, `definitions`, `proposal`, `proposals`, `save-proposal`, `save-routine` — manage multi-step workflows and versioned saved routines |
| `aura skills` | Inspect, review, and approve reusable skills |
| `aura federation` | Manage connected Agent-to-Agent peers (`peers-add`, `peers-approve`, `peers-revoke`, `peers-list`), advanced custom scopes, and delegated tasks (`tasks-list`, `tasks-cancel`) |

## Sync & Connected Devices

| Command | Subcommands / Purpose |
| --- | --- |
| `aura devices` | `pair` (prints both **Phone** and **Other device** links; `--wait` prints the requesting device name, two-digit match number, and plain-word abilities and requires an explicit typed `yes` in a terminal; without a terminal it only waits for approval on another surface and never auto-approves), `list` (includes each device's `via` connection path — `relay`, `address`, or `local` — and `PUSH` notification status: `on (gateway)`, `on (unifiedpush)`, `unreachable`, or `off`), `status`, `rename`, `grant`, `revoke` (enforces the last-sign-in-method lockout guard; pass `--force` on the host for recovery override) — manage paired Web, Desktop, and Mobile devices |
| `aura web` | `login` — print a single-use 2-minute 16-character recovery sign-in code on the Aura server host (`POST /v1/app/web/cli-login/redeem`) |
| `aura mesh` | `status`, `sync-now`, `peers-list`, `peers-approve`, `peers-revoke`, `failover` — manage encrypted multi-device sync |
| `aura node` | `pair` (prints the two-digit match number while waiting for owner approval), `run`, `status`, `actions validate` — run the headless desktop node companion on a secondary computer |
| `aura nodes` | `list`, `audit`, `capability`, `capture`, `command`, `query`, `sense`, `calendar`, `message`, `delete`, `panic`, `resume`, `workspace` — operate paired computers and phones |
| `aura ambient` | `nodes-list`, `nodes-approve`, `nodes-revoke`, `rules-list`, `rules-upsert` (writes unified `home_rule` with `source_origin=ambient`), `actuate`, `actuate-critical` — manage ambient room/sensor nodes, local rules, and safe lease-bound actuation |

## Tools, Media, Memory & Plugins

| Command | Subcommands / Purpose |
| --- | --- |
| `aura exec` | Manage allowed shell commands and background jobs |
| `aura interpreter` | `list`, `install <python\|javascript\|go\|all> [--archive <path>]`, `remove` — auto-download, SHA-256 verify, and manage Python, JavaScript, and Go code interpreter runtimes (also callable 1-click from Web/Mobile Operations) |
| `aura browser` | `install [--archive <path>]`, `status`, `close`, `remove` — auto-download, SHA-256 verify, and manage the headless Chromium browser runtime (also callable 1-click from Web/Mobile Operations) |
| `aura desktop` | `session`, `policy`, `inspect`, `screenshot`, `navigate`, `type`, `type-secret`, `act-batch`, `commit`, `audit`, `skill compile`, `panic-all` — manage virtual desktops and opt-in Aura Astral sessions across local and remote nodes |
| `aura plugin` | `search`, `install`, `list`, `review`, `approve`, `login`, `logout`, `disable`, `reload`, `remove` — manage built-in and manual connector plugins |
| `aura connector <id>` | Internal sandboxed connector entrypoint launched by Aura inside Linux Landlock + seccomp confinement (exits `2` if invoked directly outside the sandbox) |
| `aura mcp` | `list`, `trust`, `serve` — review external MCP tool servers and serve allowlisted Aura features over MCP |
| `aura memory` | Inspect, search, consolidate, approve/retire playbooks, configure recall windows (`memory.recall_window`), and delete memories |
| `aura profile` | Inspect (`list [--limit 1..500]`, `show`, `query`, `timeline`, `entities`), confirm, and manage learned owner preferences (including sentence rendering and digest-only forget tombstones) |
| `aura kb` | Manage personal knowledge base collections (including default `my-documents`), host-only server folders (`kb folder add`), trust vouching (`kb trust`), and rebuilds |
| `aura attachments` | List, inspect, and share uploaded file attachments |
| `aura canvas` | Manage ephemeral chat Canvas panels |
| `aura views` | `keep`, `list`, `get`, `update`, `delete`, `renew`, `confirm` — manage owner-owned saved views |
| `aura images` | Generate, edit, search, and inspect generated pictures |
| `aura avatar` | Manage animated persona avatars and likeness consent records |
| `aura voice` | Check voice settings, transcribe audio, synthesize speech, and manage spoken replies |
| `aura talk` | Manage live Talk Mode preferences and active voice sessions |
| `aura telephony` | Manage voice calls, disclosure settings, and live call controls |
| `aura meetings` | `start`, `pause`, `resume`, `extend`, `stop`, `notes-edit`, `list`, `get`, `transcript`, `search`, `ask`, `followup-apply`, `followup-send`, `erase` — manage consent-first meeting listening, live notes, private Q&A, approved follow-ups, and complete erasure |
| `aura home` | `connect`, `disconnect`, `status`, `list`, `actuate`, `security-actuate`, `devices-sync`, `devices-allow`, `devices-revoke`, `rules-list`, `rules-upsert`, `rules-delete` — hot-connect Home Assistant, manage device permissions, run unified local rules, and control allowlisted devices |
| `aura purchases` | Prepare, approve, execute, reconcile, dispute, and manage policy limits for approval-gated purchases (`policy.show`, `policy.set`, `prepare`, `checkout`, `list`, `show`, `reconcile`, `dispute.draft`, `dispute.submit`) |

## Schedules, Notifications, Usage & Self-Improvement

| Command | Subcommands / Purpose |
| --- | --- |
| `aura cron` | `add`, `update`, `test`, `confirm`, `delete`, `list`, `pause`, `resume`, `run-now`, `runs` — manage scheduled automations and dry-run tests |
| `aura reminder` | `add` — create one-time or recurring zero-AI reminders |
| `aura automation` | `draft`, `starts set` — draft a schedule/reminder from plain language or update an automation's starts (up to 5 time starts or on-demand) |
| `aura proactive` | Manage proactive background checks, briefs, and triggers |
| `aura broadcast` | Inspect and send owner notifications |
| `aura models` | Inspect active model routes and provider health status |
| `aura usage` | Inspect spending totals (using `owner.timezone` day/month windows), six-category monthly cost summaries (`summary`), per-persona breakdowns, prices, and entries |
| `aura limitations` | Inspect, report, and triage recorded assistant limitations |
| `aura evals` | Manage and run capability evaluation checks |
| `aura benchmarks` | Capture conversation replay fixtures and run regression checks |
| `aura improve` | Inspect, approve, or roll back optional self-improvement proposals |
