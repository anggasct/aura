# Settings & Configuration

You can set up and change almost every Aura setting directly inside the **Web App**, **Desktop App**, or **Mobile App**—without needing to edit configuration files by hand.

If you are a server administrator who prefers keeping configuration in version-controlled files, Aura also supports an optional file-locked mode.

## Managing Settings in the App (Default)

Open **Settings** in the Web App (`/settings`), Desktop App, or Mobile App:

- **Seven-Page Settings & Live Provenance:** `GET /v1/app/settings` serves the structured seven-page settings catalog alongside effective values, in-memory live status badges (with zero external network calls), and exact `locked_by` provenance showing the YAML file and 1-indexed line number, environment variable, or startup-only lock for read-only fields. Devices without settings-admin permission receive a view-only view and can still adjust their own notification tier (`needs_me` or `all_finished`) via `GET` / `PUT /v1/app/device/push`.
- **Changes Apply Safely & Auto-Rebase:** Everyday settings take effect right away without restarting Aura, and settings that require a restart are clearly marked before you save. Concurrent edits from different devices to unrelated fields or distinct list items rebase automatically (`auto_rebased: true`), while overlapping edits return `409 field_changed`.
- **Protected Changes:** Lowering safety settings, editing `owner.identities`, removing a budget cap, raising a budget cap above 2x its rolling 24-hour low, or editing sensitive fields asks for a quick **Passkey** or **biometric** confirmation.
- **Full History, Per-Change Undo & Rollback:** Every saved change is recorded with a plain-language summary under `GET /v1/app/config/changes`. You can undo an individual change (`POST /v1/app/config/changes/{id}/undo`) without reverting unrelated later edits, or roll back to an earlier full revision anytime.

### Everyday Setup Highlights

- **Projects (`Settings → Projects`):** Create multi-folder workspaces, attach folders from your server or paired computers, set read-only permissions, and give each project standing instructions.
- **AI Providers, Models & Monthly Cost (`Settings → Models & Budget`):** Choose a provider (**Anthropic**, **OpenAI**, **Google Gemini**, **OpenRouter**, **Local Ollama**, or a custom OpenAI-compatible server), test your connection, load available models automatically, assign **Primary / Fallback / Fast** roles with one click, set daily or monthly spending caps, and inspect exact monthly settled spend across six categories (`chats`, `automations`, `team_work`, `upkeep`, `bots`, `calls`) via `GET /v1/app/usage/summary` and `GET /v1/app/usage/summary/{group}/top`.
- **Secrets Vault & API Keys (`Settings → Secrets Vault`):** Save API keys and bot tokens encrypted inside Aura, inspect which providers, channels, MCP servers, or plugins reference each key (`used_by`) and when it was last used (`last_used_day`), and manage scoped HTTP API keys (`GET`, `POST`, `DELETE /v1/app/api-keys`). Values are never displayed back in plain text. If you previously kept keys in separate files on disk, use the built-in **Guided Migration** flow to move them into the encrypted vault.
- **Channels (`Settings → Channels`):** Turn on and configure Discord, Telegram, Slack, Matrix, Email, Mobile push notifications, and the HTTP API.
- **Self-Improvement (`Settings → Self-Improvement`):** Toggle optional self-improvement on or off, set per-area permission levels (**Off**, **Propose Only**, **Build & Approve**, **Auto If Proven**), and cap proposal budgets.
- **Memory, Voice, Tools & Privacy:** Adjust memory and knowledge base embeddings (**Memory & Knowledge**), voice, Talk Mode, and hot-reloadable Meetings (`meetings.*`, biometric-gated with zero restart; default 2h duration cap extendable up to 4h, USD 0.50 cost cap, 90d / 7d Private retention, and unconditional zero-disk audio) (**Voice & Media**), Aura Astral live screen assistance (**This Device → Aura Astral**, including default Guide/Co-Pilot mode, always-on Privacy Shield, zero-config Live AI provider auto-detection, and Cloud Live / Hybrid Turbo / 100% Local visual grounding presets), Git, web search, MCP servers, and plugins (**Tools & Extensions**), quiet hours and schedules (**Broadcast & Proactive**), approvals and owner rules (**Security & Governance**), hot-reloadable Home Assistant and Smart Home settings (`smarthome.*`, zero restart for connecting, rotating keys, or disconnecting; legacy `smarthome.canvas_panel_enabled` is deprecated and ignored in favor of the dedicated Smart Home page) (**Devices & Nodes**), cloud PII scrubbing and multi-device sync (**Mesh & Sync**), and client error diagnostics (**Runtime & Ops**).
- **Advanced Inspector (`Settings → Advanced Inspector`):** Browse and edit every available setting with a dry-run diff preview, or export/import settings as YAML.

## What Still Uses Startup Settings or Files

Even when you manage everyday settings in the app, a few host-level items still use startup flags or files on disk:

1. **Startup-Only Host Settings:** Settings needed before the server finishes starting—such as a custom data folder (`storage.path`), an external vault master key path (`master_key_ref`), the local setup port (`bootstrap_listen`), or switching to file-locked mode (`config_mode`)—are read at startup and are shown as read-only inside the app.
2. **Docker Compose & Optional Config File:** `deploy/compose.yaml` mounts a local `./aura.yaml` file into the container (generate a minimal starter file once with `aura config init --profile minimal --out aura.yaml`). On Linux, `scripts/install-aura-server.sh` starts Aura directly without creating any YAML file unless you explicitly pass `--config <path>`; you complete everyday setup inside the Web App.
3. **Skills, Plugins, Static Workflows & CLI Node Actions:** Individual reusable skills (`SKILL.md` files), plugin package manifests (`plugin.yaml`), static drop-in workflow `.yaml` files placed in your workflows folder (saved routines proposed by Aura live in Aura's database), and optional custom desktop action lists (`actions.yaml`) for headless Executor Nodes live as files on disk.

## Safe Mode & Rollback

If a saved setting change ever prevents Aura from starting cleanly, start the server in **Safe Mode** to ignore saved in-app changes temporarily:

```bash
aura server --safe-mode
```

Then inspect your effective settings and roll back to an earlier revision:

```bash
aura config inspect
aura config rollback --revision 0
```

## Optional Advanced Mode: File-Only Configuration (GitOps)

For administrators who want all settings managed strictly in version-controlled YAML files (and want in-app edits disabled), set `config_mode: gitops_locked` in your `aura.yaml` file.

### Creating, Checking & Exporting a Config File

```bash
# Create an annotated starter file (minimal or full)
aura config init --profile minimal --out aura.yaml

# Validate syntax, providers, personas, and bindings before restarting
aura config check --config aura.yaml

# View a redacted summary of active settings
aura config inspect --config aura.yaml

# Export your current effective settings to YAML (secret references only, never raw keys)
aura config export --config aura.yaml

# Print the full configuration JSON Schema
aura config schema
```

### Secret References in YAML

Never write raw API keys or bot tokens into `aura.yaml`. Use one of these three references instead:

- `vault://<secret-name>` — reads from Aura's built-in encrypted Secrets Vault
- `env://ENV_VAR_NAME` — reads from an environment variable
- `file:///absolute/path/to/secret` — reads from a restricted file on the host

### Persona Tool Policies (`agents.definitions[].tools_policy`)

When configuring custom personas in `agents.definitions[]`, set `tools_policy` explicitly:

- `none` — the persona has no tools.
- `listed` — the persona can use only the tools named in `tools` (an empty `tools` list grants no tools).
- `all` — the persona can use every plain built-in tool (no opt-in, MCP, or operation tools).

Adding a new custom persona with an empty `tools` list or emptying an existing persona's `tools` list through the App API, YAML import, or multi-node sync requires `tools_policy` to be set explicitly (`persona_tools_policy_required`). For backward compatibility when loading an existing `aura.yaml` file from disk, `aura config check` and startup log a warning and infer `all` for non-builtin personas that have an empty `tools` list and omit `tools_policy` (or `listed` when `tools` is non-empty).

### Model Addresses, Capabilities & Token Pricing

When configuring model providers or definitions manually (in YAML or via the Advanced Inspector):

- **Complete `base_url`:** `base_url` is everything before the API endpoint path (`/chat/completions`, `/responses`, `/messages`, `/models`, `/images/...`). Built-in provider presets include their version prefix:
  - OpenAI: `https://api.openai.com/v1`
  - Anthropic: `https://api.anthropic.com/v1`
  - Google Gemini: `https://generativelanguage.googleapis.com/v1beta`
  - OpenRouter: `https://openrouter.ai/api/v1`
  - OpenCode Go: `https://opencode.ai/zen/go/v1`
  - If you provide a bare host without a path, Aura appends the protocol's default version (`v1`, `v1beta` for Gemini, or none for ComfyUI). Any explicit path (such as `/api/paas/v4` or `/v1beta/openai`) is kept as written.
- **Default Capabilities:** In `models.definitions.<id>.capabilities`, `streaming`, `tools`, `structured_output`, and `usage_reporting` default to `true` when omitted. Set any of them to `false` explicitly to disable it.
- **Token Pricing Units:** Token rates are configured in **micro-dollars per million tokens** (`1 USD / 1M tokens = 1000000`):
  - `micros_per_million_input_tokens`
  - `micros_per_million_output_tokens`
  - `micros_per_million_cache_tokens`
  - `micros_per_million_cache_write_tokens`
  - `micros_per_million_reasoning_tokens`
  - Custom `prices.yaml` files use `version: 2` with the same `micros_per_million_*_tokens` field names.

### Backup Schedule (`storage.*`)

Configure scheduled complete backups in `storage`:

```yaml
storage:
  backup_directory: backups
  backup_at: "03:00"      # HH:MM (24-hour) in owner.timezone, DST-aware
  backup_every: daily     # daily | weekly
  backup_retention: 7     # 3..30 nightly sets kept
```

See [Backups & Going Back](/operations/backups-and-restore) for independent retention buckets (`nightly`, `manual`, `before_update`, `before_going_back`) and disk-space preflight rules.

### Minimal Startup Example (`gitops_locked`)

```yaml
version: 1
config_mode: gitops_locked

storage:
  path: /var/lib/aura/data

models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-4-5
      api_key_ref: env://ANTHROPIC_API_KEY
  routing:
    agent: primary
```

For a complete annotated file reference covering every optional section, see `deploy/aura.example.yaml` in the Aura repository.
