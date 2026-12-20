# CLI Reference

Every leaf command of the `aura` binary is generated from Aura's unified operation registry (`cmd/aura` + `internal/cli` + `internal/app`). Most commands support `--json` for structured scripting output and exit with code `0` on success, `1` on runtime failure, `2` on usage/flag errors, or `130` on `SIGINT`.

## Global Flags

These persistent flags apply to every `aura` subcommand:

| Flag | Default | Description |
| --- | --- | --- |
| `--config string` | `""` | Path to `config.yaml` (can also be supplied via `AURA_CONFIG`) |
| `--log-level string` | `"info"` | Log level: `debug`, `info`, `warn`, `error` |
| `--log-format string` | `"text"` | Log output format: `text`, `json` |
| `--safe-mode` | `false` | Boot ignoring the SQLite configuration overlay for break-glass recovery |
| `-h`, `--help` | — | Print help for `aura` or any subcommand |

## Core Lifecycle & Diagnostics

| Command | Description & Key Flags / Subcommands |
| --- | --- |
| `aura server` | Start the Aura daemon with all configured listeners (`--json`) |
| `aura chat` | Open an interactive terminal console (`--persona <id>`, `--session <id>`, `--plain`, `--json`) |
| `aura status` | Report system, capability, and sandbox health (`--offline`, `--probe live\|ready`, `--json`) |
| `aura doctor` | Run local health and configuration diagnostics (`--check <id>`, `--json`) |
| `aura version` | Print build version, commit, date, and compiled capability profile (`--json`) |
| `aura completion` | Generate shell autocompletion scripts (`bash`, `zsh`, `fish`, `powershell`) |

## Configuration, Storage & Secrets

| Command | Subcommands / Purpose |
| --- | --- |
| `aura config` | `check` (validate config), `init` (write annotated `minimal` or `full` starter YAML), `inspect` (redacted effective runtime summary), `export` (deterministic YAML with secret refs only), `rollback` (revert SQLite overlay revision), `schema` (print JSON Schema) |
| `aura storage` | `upgrade` (backup, verify, apply migrations), `backup` (online verified backup), `verify` (verify backup, SQLite integrity, blobs), `reconcile` (report missing/orphaned blobs), `gc` (prune unreferenced blobs past grace period), `restore` (offline restore of verified backup) |
| `aura secrets` | `rotate-kek` — re-wrap host-encrypted vault DEKs under a new host master key reference |
| `aura archive` | Export, import, verify, and rebuild indices for signed/encrypted canonical archives |
| `aura sync` | Synchronize reviewed text assets with a Git remote |

## Security, Approvals & Identity

| Command | Subcommands / Purpose |
| --- | --- |
| `aura security` | `status` (show effective modes), `approval` (set `strict`, `auto_safe`, `bypass`), `sandbox` (set `enforce`, `none`), `reset` (revert overrides to config defaults) |
| `aura approvals` | `list`, `show`, `resolve` — inspect and settle pending durable approval cards |
| `aura grants` | Inspect and revoke owner standing grants |
| `aura hooks` | Inspect and dry-run declarative lifecycle hooks (`pre_tool_use`, `post_tool_use`, `stop`) |
| `aura reviewer` | Manage independent Action Reviewer rules, pause/resume, and digests |
| `aura effects` | Inspect and resolve durable external effects in the Effect Journal |
| `aura privacy` | Inspect privacy egress zones and test PII scrubbing |
| `aura workspace` | Inspect and clear workspace taint records |
| `aura owner` | Inspect the owner principal and migrate owner keys |
| `aura principal` | Inspect and erase people who talk to your personas |
| `aura pairing` | Approve and manage channel DM pairing requests |
| `aura apikey` | Manage scoped API keys for the HTTP chat / MCP channel (`channels.http`) |
| `aura delegation` | Manage delegated agent grants, ephemeral tokens, and signed action receipts |
| `aura constitution` | Manage owner constitution and estate policies |

## Sessions, Agents & Orchestration

| Command | Subcommands / Purpose |
| --- | --- |
| `aura sessions` | `fork`, `replay`, `compact`, `transcript`, `export`, `mode` (`queue`/`steer`/`interrupt`), `rewind` (list checkpoints or atomically rewind chat + workspace) |
| `aura agents` | Inspect registered agent definitions |
| `aura persona` | Inspect personas and run persona policy/behavior evaluations |
| `aura bindings` | Inspect persona channel bindings |
| `aura center` | Inspect, steer, and cancel Command Center orchestration runs |
| `aura children` | Inspect and manage durable child agent runs |
| `aura staff` | Delegate tasks to specialist personas and manage clarifications |
| `aura handoff` | Inspect, reply to, and release handed-off sessions |
| `aura plan` | Plan-then-approve-then-execute mode controls |
| `aura todo` | Inspect or clear the session todo checklist |
| `aura goals` | Manage lasting owner goals, plans, approval envelopes, and status |
| `aura workflow` | Validate and run declarative multi-step workflows |
| `aura skills` | Inspect and review agent skills |
| `aura federation` | Manage Agent-to-Agent (A2A) federation peers and delegated tasks |

## Multi-Node Mesh & Device Nodes

| Command | Subcommands / Purpose |
| --- | --- |
| `aura devices` | `pair`, `list`, `status`, `rename`, `grant`, `revoke` — manage paired first-party Web, Desktop, and Mobile devices |
| `aura mesh` | `status`, `sync-now`, `peers-list`, `peers-approve`, `peers-revoke`, `failover` — manage E2EE mesh sync and leader fencing |
| `aura node` | `pair`, `run`, `status`, `actions validate` — run the headless desktop device node companion on a machine |
| `aura nodes` | `list`, `audit`, `capability`, `capture`, `command`, `query`, `sense`, `calendar`, `message`, `delete`, `panic`, `resume`, `workspace` — operate paired phone and desktop device capabilities |
| `aura ambient` | Manage ambient spatial nodes, zero-LLM rules, and safe actuation |

## Capabilities, Plugins & Integrations

| Command | Subcommands / Purpose |
| --- | --- |
| `aura exec` | Manage shell execution allowlist and background jobs |
| `aura interpreter` | `list`, `install`, `remove` — manage pinned code interpreter runtimes (`python`, `javascript`, `go`) |
| `aura browser` | `install`, `status`, `close`, `remove` — manage the pinned headless Chromium runtime and active sessions |
| `aura desktop` | Operate virtual or opt-in Linux desktop GUIs safely |
| `aura plugin` | `search`, `install`, `list`, `review`, `approve`, `login`, `logout`, `disable`, `reload`, `remove` — manage out-of-process connector plugins |
| `aura mcp` | `list`, `trust`, `serve` — review external MCP servers and serve allowlisted Aura operations over MCP stdio |
| `aura memory` | Inspect and forget projected session memory |
| `aura profile` | Inspect and manage the learned owner profile |
| `aura kb` | Manage local knowledge collections |
| `aura attachments` | List, read, and share file attachments across owner sessions |
| `aura canvas` | Render and manage interactive native HUD panels |
| `aura images` | Generate, edit, and inspect AI-generated image artifacts |
| `aura avatar` | Manage per-persona animated avatar presence and likeness consent records |
| `aura voice` | Inspect voice configuration, transcribe audio, synthesize speech, and manage spoken reply preferences |
| `aura talk` | Manage real-time Talk Mode preferences and active voice sessions |
| `aura telephony` | Manage two-direction voice telephony calls, disclosure policies, and live call controls |
| `aura meetings` | Consent-first meeting capture, live notes, private Q&A, synthesis, and approved follow-ups |
| `aura home` | Observe and control allowlisted Home Assistant devices |
| `aura purchases` | Prepare, approve, execute, and reconcile owner-approved purchases with single-use virtual cards |

## Operations, Scheduling & Quality

| Command | Subcommands / Purpose |
| --- | --- |
| `aura cron` | `add`, `confirm`, `delete`, `list`, `pause`, `resume`, `run-now`, `runs` — manage scheduled recurring jobs |
| `aura proactive` | Manage proactive checks, briefs, triggers, and budget |
| `aura broadcast` | Inspect and send proactive owner notifications |
| `aura models` | Inspect model routes and circuit breaker states |
| `aura usage` | Inspect model spend, entries, prices, and reconcile reservations |
| `aura limitations` | Inspect, report, and triage recorded Aura limitations |
| `aura evals` | Manage and run Aura capability evaluation cases |
| `aura benchmarks` | Capture replay trajectory fixtures and run A/B regression benchmarks |
| `aura improve` | Inspect and control Aura's measured runtime self-improvement loop |
