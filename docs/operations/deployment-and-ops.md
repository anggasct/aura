# Operations, Health, Budgets & Deployment

Aura is built for unattended 24/7 self-hosted operation with predictable resource bounds, deterministic health probes, strict spend caps, verified online backups, and break-glass recovery.

## System Health, Probes & Self-Healing (`health`)

### Loopback Probes & CLI Diagnostics

Aura exposes a dedicated loopback health listener (`health.listen`, default `127.0.0.1:8281`) with flap-resistant health state transitions and deterministic CLI diagnostics:

```bash
# Full system, capability profile, sandbox, and subsystem health
aura status
aura status --json

# Probe live server health endpoints (ideal for Docker HEALTHCHECK / systemd / uptime monitors)
aura status --probe live     # Liveness check (/livez)
aura status --probe ready    # Readiness check (/readyz)

# Deep configuration, directory, kernel containment, and storage diagnostics
aura doctor
aura doctor --check <check-id>
```

- **Honest Degraded States:** If a non-critical external dependency (such as a single MCP server or connector plugin) enters crash-loop quarantine, `/readyz` surfaces `degraded` with typed findings while keeping the rest of Aura online.
- **Fail-Closed Sandbox Readiness:** On Linux hosts with `security.sandbox_mode: enforce`, `aura status` reports the exact missing kernel primitive if Landlock, seccomp, user namespaces, or cgroup v2 delegation cannot be negotiated.

### Runtime Self-Healing (`internal/platform/resilience`)

Aura automatically recovers from transient infrastructure hiccups without weakening safety invariants:

- **Idempotent-Only Tool Retries:** Retries transient errors for read-only tools, pre-commit `NotPerformedError` failures, and explicitly idempotent effects—never retrying ambiguous (`unknown`) external side effects or bypassing approvals/taint.
- **Circuit Breakers & Quarantine:** Wraps LLM providers (`model_routes`), MCP servers, and connector plugins with per-dependency circuit breakers, exponential backoff, single-probe `half_open` checks, and crash-loop quarantine with optional debounced owner broadcast alerts and limitation-journal escalation.

## OpenTelemetry & Multi-Pool Usage Budgets

### OpenTelemetry Tracing & Metrics (`telemetry`)

Emit structured OTel traces and metrics for turns, model calls, tool executions, approvals, resilience events, and durable workflows—with **sensitive prompt and tool content excluded by default**:

```yaml
telemetry:
  exporter: otlp_http   # none | otlp_http | otlp_grpc | stdout
  sample_ratio: 0.1
```

### Multi-Pool Usage Ledger & Spend Caps (`usage` · `aura usage`)

Aura tracks token, cache, reasoning, telephony, and image-generation spend in exact **USD micros** (`1,000,000 micros = $1.00`) across isolated budget pools so background automation can never starve interactive chats:

```yaml
usage:
  currency: USD
  daily_budget_micros: 10000000               # $10/day general interactive pool
  monthly_budget_micros: 200000000            # $200/month general pool
  proactive_daily_budget_micros: 1000000      # $1/day proactive checks & briefs
  proactive_monthly_budget_micros: 20000000   # $20/month proactive pool
  self_improvement_daily_budget_micros: 1000000
  self_improvement_monthly_budget_micros: 15000000
```

Separate pools also govern the **Action Reviewer** (`reviewer.budget`), **Telephony** (`PoolTelephony`), and **Image Generation** (`PoolImageGen`). Inspect spend, per-persona breakdowns, pricing tables, or reconcile reservations via:

```bash
aura usage status
aura usage status --by persona
aura usage entries
aura usage prices
aura usage reconcile
```

## Storage Lifecycle, Backups, Restore & Git Sync

### Verified Online Backups & Offline Restore (`aura storage`)

All durable state lives in `storage.path` (SQLite database + content-addressed artifact blobs):

```bash
# Safe schema upgrades (backs up, verifies, then applies monotonic checksummed migrations)
aura storage upgrade --config /etc/aura/aura.yaml

# Verified online backup while aura server is running
aura storage backup --config /etc/aura/aura.yaml

# Verify SQLite integrity, backup manifests, and artifact blobs
aura storage verify --config /etc/aura/aura.yaml

# Detect missing/orphaned blobs and garbage-collect unreferenced blobs past grace window
aura storage reconcile --config /etc/aura/aura.yaml
aura storage gc --config /etc/aura/aura.yaml

# Offline restore from a verified backup (stop aura server first)
aura storage restore --config /etc/aura/aura.yaml ...
```

For long-term cross-machine portability and cryptographic verification, complement `aura storage backup` with signed, encrypted [`aura archive export`](/capabilities/memory-and-evolution#sovereign-memory-archive-aura-archive-v1-cryptographic-forgetting) bundles.

### Automated Workspace & Skill Git Sync (`aura sync`)

Synchronize reviewed text assets (skills, persona souls, workspace documents) with a Git remote using `aura sync`—enforcing hard-deny secret paths, quarantined fetch with fast-forward verification, atomic promotion, and Effect Journal push reconciliation.

## Production Server Deployment

### 1. Recommended Topology: Linux `systemd` + TLS Reverse Proxy

For full Linux kernel sandboxing (`exec-linux`, `browser-linux`, `native-linux`), run Aura directly as a hardened `systemd` unit with `Delegate=yes` (cgroup v2 delegation) and terminate TLS in front of `127.0.0.1:8285` (Web Workspace & Mobile/Desktop App API). See [Installation — Linux `systemd` Service Setup](/getting-started/installation#linux-systemd-service-setup) for the complete unit file.

#### Caddy Reverse Proxy Example

```text
aura.example.com {
    reverse_proxy 127.0.0.1:8285
}
```

Caddy automatically terminates HTTPS and forwards WebSocket upgrade headers for `/v1/app/realtime`.

#### Nginx Reverse Proxy Example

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

Set `channels.app.public_base_url: https://aura.example.com` in `/settings` (or `aura.yaml`) so WebAuthn Passkeys, `__Host-aura_session` cookies, and mobile QR pairing URIs bind to your public origin.

### 2. Container Deployment (Docker Compose)

`deploy/compose.yaml` runs a network-isolated `aura storage upgrade` init step before starting `aura server` in a read-only distroless container (`65532:65532`, `cap_drop: [ALL]`, `no-new-privileges:true`) with `aura status --probe live` health checks. See [Installation — Docker & Docker Compose](/getting-started/installation#docker-docker-compose).

### 3. Production Pre-Flight & Break-Glass Recovery

Before every deploy or upgrade:

1. Validate config offline (also checks agent registry, persona tool ceilings, and bindings):
   ```bash
   aura config check --config /etc/aura/aura.yaml
   ```
2. Run an online backup (`aura storage backup`) and upgrade migrations (`aura storage upgrade`).
3. Verify health (`aura status --probe ready` and `aura doctor`).
4. **Break-Glass Safe Mode:** If a runtime SQLite overlay ever prevents clean startup, boot with `aura server --safe-mode`, inspect the redacted effective config (`aura config inspect`), and roll back cleanly (`aura config rollback --revision <n>`).
