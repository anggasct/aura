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

Set daily and monthly dollar caps under **Settings → Models & Budget** so background automation can never eat into your interactive chat budget. Aura tracks separate pools for:

- General interactive chat
- Proactive checks and daily briefings
- Optional self-improvement runs
- Optional Action Reviewer checks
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

Keep your Aura server up to date directly from the CLI—no manual downloads or repository clone needed:

```bash
# Check whether a newer build is available (read-only)
aura update --check
aura update --check --json

# Download, verify SHA-256, back up the current binary, swap atomically, and restart aura.service
aura update

# Install a pinned release tag (or force reinstall)
aura update --version v1.0.0
aura update --force

# Replace the binary without restarting systemd
aura update --no-restart

# Roll back to the previous backup binary and restart aura.service
aura update --rollback
```

If `aura.service` is active under `systemd --user`, `aura update` restarts it and waits for the local `/readyz` health probe (configurable via `--ready-timeout`, default `20s`). If the new binary fails readiness, Aura automatically restores the previous backup binary and restarts the service.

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

- **Timestamped Snapshots & Health Check:** Running `aura storage backup` without `--output` creates a new UTC timestamped subdirectory (`backup-<YYYYMMDDTHHMMSS.nnnnnnnnnZ>`) inside your configured backup directory, prints its `path`, and immediately clears the `backup/backup_missing` (`create-backup`) health finding. Pass `--output <dir>` when you want to write to a specific empty directory.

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
