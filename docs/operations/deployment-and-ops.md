# Running & Maintaining Aura

This guide covers everyday upkeep for a self-hosted Aura server: checking health, reviewing client error logs, keeping spending within budget, backing up your data, and exposing Aura safely over HTTPS.

## Checking Health & Client Diagnostics

### Server Health Checks

Aura includes built-in local health probes (by default on `127.0.0.1:8281`) and clear terminal diagnostics:

```bash
# Overview of server health, enabled features, and sandbox status
aura status
aura status --json

# Machine-friendly liveness and readiness checks (useful for Docker or uptime monitors)
aura status --probe live
aura status --probe ready

# Deep check of directories, settings, database, and Linux sandbox support
aura doctor
aura doctor --check <check-id>
```

- **Targeted Check Validation:** Passing an unknown name to `aura doctor --check <id>` fails immediately with the list of available check IDs (for example `backup`, `capability`, `disk`, `migration`, `process`, `provider`, `sandbox`, `storage`).

- **Graceful Degradation:** If a single external plugin or MCP tool server stops working, Aura isolates that integration automatically and reports a `degraded` finding while keeping chat, memory, and your other tools running normally.
- **Automatic Recovery:** Aura retries temporary failures on safe read-only calls and uses automatic cooldowns (circuit breakers) for failing AI providers, plugins, or external tool servers. It never blindly retries an uncertain external write action.

### Graceful Restarts & Process Continuity

When a restart is requested from **Save & Restart** or **Restart** in Settings:

- Aura drains active HTTP requests, shuts down background workers, and closes SQLite cleanly before restarting.
- **Linux & macOS (systemd, Docker, terminal):** Aura replaces itself in-place using the executable path resolved at startup, keeping the same process ID so `systemd --user` (`Restart=on-failure`) and Docker (`unless-stopped`) stay active continuously. If in-place replacement fails—or on non-Unix platforms—Aura exits with status code `75` so process supervisors restart it.
- **Desktop Sidecar (`AURA_UPDATE_MODE=desktop_sidecar`):** Aura exits with status code `75`, signalling the Desktop App to relaunch it immediately on the same loopback port without counting the restart as a crash.
- **External Stop Signals:** An external `SIGTERM` or `SIGINT` always overrides an in-progress restart and exits cleanly with status code `0`.
- **Restart Verification (`boot_id`):** `GET /v1/app/identity` includes a random per-process `boot_id` that changes on every start, allowing Web, Desktop, Mobile, and monitoring scripts to confirm the new instance is live.

### Built-In Client Error Log (Self-Hosted Diagnostics)

Aura includes its own private error log so you can spot and fix issues in your **Web, Desktop, or Mobile** apps without sending crash data to third-party error trackers:

- View grouped error reports right inside the Web, Desktop, or Mobile App under **Operations → Health & Evolution** (filter by **Open**, **Resolved**, or **Ignored**, by platform, or by severity).
- Sensitive values are scrubbed automatically before error reports are stored.
- Manage diagnostics from the terminal as well:

```bash
aura diagnostics errors
aura diagnostics resolve <group-id> --status resolved
aura diagnostics prune --older-than 30d
```

Configure retention or toggle client diagnostics under **Settings → System → Operations & Runtime**.

## Spending Budgets & Optional Telemetry

### Keeping AI Costs Under Control

Set daily and monthly dollar caps under **Settings → Models & Budget** so every model request—interactive chat, automatic chat titles, memory and compaction summaries, profile extraction, cloud vision grounding, meetings, Talk, goals, Action Reviewer, self-improvement, and scheduled evaluations—is counted once against your configured budget. Once a cap is reached, Aura blocks further provider requests and explains which limit stopped the turn across Telegram, Discord, and the terminal.

Daily and monthly budget windows (along with constitution daily spend and self-improvement budget pauses) reset at midnight in your configured owner timezone (`owner.timezone`, defaulting to UTC when unset), including daylight-saving transitions. Setting `usage.monthly_budget_micros` to `0` disables the monthly cap while keeping the daily cap active.

Scheduled tasks (`scheduler.default_timezone`), proactive briefings (`proactive.timezone`), and owner notifications (`broadcast.timezone`) inherit `owner.timezone` automatically unless overridden explicitly—so changing `owner.timezone` updates all inherited timezones together, and `aura config export` leaves inherited timezones unset so imported configs do not freeze them.

Aura tracks separate pools for:

- General interactive chat
- Proactive checks and daily briefings
- Optional self-improvement runs
- Optional Action Reviewer checks
- Memory consolidation
- Voice calls and image generation

Check your current spend anytime from the terminal:

```bash
aura usage status
aura usage status --by persona
aura usage entries
aura usage prices
```

### Optional OpenTelemetry Metrics & Traces

If you run a home-lab monitoring stack (such as Grafana, Prometheus, or Jaeger), enable OpenTelemetry exports under **Settings → System → Operations & Runtime** (`otlp_http`, `otlp_grpc`, or `stdout`). Prompt text and tool contents are excluded by default to protect your privacy.

## Updating & Rolling Back Aura

### In-App 1-Tap Server Updates (Mobile, Web & Desktop)

When Aura Server runs as a managed Linux user service (`systemd --user`), owners can check for, install, or roll back server updates directly from **Settings → System → Server Updates** in Mobile or **Settings → System → Operations & Runtime** in the Web and Desktop apps—without opening SSH:

- **Cryptographic Release Verification:** Every release manifest is verified against Aura's pinned **Minisign Ed25519** public key (including signed release metadata binding repository, tag, commit, build profile, and anti-downgrade checks) before any backup or file swap runs. Unsigned or tampered releases fail closed.
- **Single Biometric or Passkey Confirmation:** Starting an update or rollback requires a fresh hardware-backed biometric prompt (Mobile), Passkey / device key (Web), or native OS confirmation (Desktop) bound specifically to the target version and SHA-256 digest.
- **Automatic Pre-Update Backup & WAL-Safe Rollback:** Right before swapping the binary, Aura takes an integrity-checked SQLite snapshot (retaining the 3 most recent pre-update backups), backs up the running binary, and hands restart verification to a detached watchdog unit (`systemd-run --user`) that survives the `aura.service` restart. If the new binary fails `/readyz` version and commit verification, the watchdog stops the service cleanly, restores the previous binary, unlinks stale SQLite `-wal`/`-shm` sidecars before restoring the pre-update database snapshot if schema migrations diverged, and restarts the previous version automatically.

### Honest Hosting-Mode Guidance

Aura detects how your server is hosted and shows the exact safe upgrade path for your environment:

| Hosting Mode | In-App Behavior |
| --- | --- |
| **Linux `systemd --user` service** | Full 1-tap **Update Server Now**, live phase progress, and 1-tap **Rollback to Previous Version**. |
| **Aura Desktop bundled sidecar** | Directs you to **Aura Desktop Updates** so the desktop app and its pinned bundled server stay in sync. |
| **Docker / Container** | Read-only update availability notice with a copyable `docker compose pull && docker compose up -d` command. |
| **Manual / Other Hosts** | Read-only update availability notice with a copyable `aura update` terminal command. |

### Client & Server Version Compatibility

Aura Mobile, Desktop, Web, and Server negotiate protocol level and optional capabilities automatically on every connection:

1. **Feature-Level Gating:** If your app is newer than your server, core chat, approvals, voice, and settings keep working normally; newer optional features show an inline *"Requires Aura Server vX.Y+"* card with a 1-tap **Update Server Now** button on supported Linux hosts.
2. **Server Upgrade Prompt:** If a client requires a newer minimum server protocol level, Mobile and Desktop display an **Upgrade Aura Server** screen (with embedded 1-tap server update for owners on Linux `systemd --user`, or clear owner/host instructions elsewhere).
3. **Client Upgrade Prompt (`426 Upgrade Required`):** If the server requires a newer client version, Mobile and Desktop pause reconnection without clearing your paired credentials and show an **Update Aura App** screen; live Web Workspace tabs detect server version changes automatically and show a **Reload Web Workspace** banner.

### CLI Updates & Rollback

You can also update or roll back directly from the server terminal:

```bash
# Check whether a newer signed build is available (read-only)
aura update --check
aura update --check --json

# Download, verify Minisign Ed25519 signature and SHA-256, back up database & binary, swap atomically, and restart aura.service
aura update

# Install a pinned release tag (or force reinstall)
aura update --version v1.0.0
aura update --force

# Replace the binary without restarting systemd
aura update --no-restart

# Roll back to the previous backup binary and restart aura.service
aura update --rollback
```

If `aura.service` is active under `systemd --user`, `aura update` verifies `/readyz` (configurable via `--ready-timeout`, default `20s`) and automatically restores the previous binary and database snapshot if readiness fails.

## Backups, Upgrades, Restore & Git Sync

All of Aura's durable data lives in its local storage folder (database plus saved file artifacts).

```bash
# Run a safe verified backup while Aura is running
# Creates a unique timestamped snapshot folder under storage.backup_directory (safe to run repeatedly)
aura storage backup

# Verify database integrity, backups, and saved artifacts
aura storage verify --input <backup-dir>

# Check for missing or leftover files and clean up old unused blobs
aura storage reconcile
aura storage gc

# Safely back up, verify, and apply database upgrades when updating Aura
aura storage upgrade

# Restore from a verified backup (stop aura server first)
aura storage restore --input <backup-dir>
```

- **Automatic Daily Backups, Retention & 1-Click UI:** Aura's background hygiene runner automatically creates a verified backup on first startup when no recent snapshot exists and runs daily backups thereafter (`storage.backup_interval`, default `24h`), pruning older timestamped snapshots to `storage.backup_retention` (default `7`). You can also trigger a backup or install Browser and Code Interpreter runtimes with one click from **Operations → Health → Diagnostics (Station Runtimes & Backup)** in Web Workspace or the Mobile App.
- **Timestamped Snapshots & Health Check:** Running `aura storage backup` without `--output` creates a new UTC timestamped subdirectory (`backup-<YYYYMMDDTHHMMSS.nnnnnnnnnZ>`) inside your configured backup directory, prunes older snapshots beyond `storage.backup_retention`, prints its `path`, and immediately clears the `backup/backup_missing` (`create-backup`) health finding. Pass `--output <dir>` when you want to write to a specific empty directory.

- **Moving to a New Computer:** Use `aura archive export` and `aura archive import` to create portable, signed, encrypted archives of your conversations, memory, profile, goals, and playbooks.
- **Syncing Text Assets with Git:** Use `aura sync` to synchronize reviewed text assets (skills, persona instructions, and workspace notes) with a Git repository while automatically blocking secret files.

## Exposing Aura Over HTTPS

By default, Aura listens only on your local machine (`127.0.0.1:8285`). To use the Web App, Desktop App, or Mobile App away from home, place a reverse proxy with HTTPS in front of Aura.

### Caddy Example (Easiest Automatic HTTPS)

```text
aura.example.com {
    reverse_proxy 127.0.0.1:8285
}
```

Caddy automatically obtains TLS certificates and forwards WebSocket connections.

### Nginx Example

```nginx
server {
    listen 443 ssl http2;
    server_name aura.example.com;

    # ssl_certificate / ssl_certificate_key ...

    location / {
        proxy_pass http://127.0.0.1:8285;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 3600s;
    }
}
```

After setting up your proxy, open **Settings → Channels → App** and set your **Public Base URL** to `https://aura.example.com` so Passkeys, mobile QR pairing, and push notifications point to your public address.

### Zero-Port Remote Mobile Access (Optional Encrypted Relay)

If you do not want to expose an inbound HTTPS port on a laptop, desktop, or NAT-ed home server, enable **Mobile Access via Encrypted Relay** under **Settings → This Device → Remote Access** (or self-host `aura-relay` with `deploy/relay/Dockerfile` and `deploy/relay/Caddyfile.example`). You can also enable the relay alongside a direct HTTPS reverse proxy for automatic **Direct-First + Encrypted Relay fallback**. See the [Public Encrypted Relay guide](/guides/public-relay) for full deployment, quota flags, and Prometheus monitoring instructions.

## Upgrade Checklist & Safe Mode Recovery

Before upgrading Aura on a server:

1. Take a quick online backup: `aura storage backup`
2. If you use a custom config file, validate it: `aura config check --config /path/to/aura.yaml`
3. Install the new binary (or run `make deploy-station` on Linux for automatic health verification and rollback).
4. Run database upgrades if running manually (`aura storage upgrade`) and verify readiness (`aura status --probe ready` and `aura doctor`).

If a saved setting change ever prevents Aura from starting normally, start in Safe Mode and roll back:

```bash
aura server --safe-mode
aura config inspect
aura config rollback --revision <number>
```
