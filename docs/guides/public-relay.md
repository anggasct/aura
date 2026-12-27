# Public Encrypted Relay (Remote Mobile Access)

Use **Aura Mobile** from anywhere with your **Aura Desktop Local Engine** or home server—without renting a VPS for Aura, configuring a domain, forwarding router ports, or setting up a VPN.

Aura's **Public Encrypted Relay** is an opt-in, stateless rendezvous tunnel (`aura-relay.v1`) secured end-to-end with **Noise (`Noise_NK_25519_AESGCM_SHA256`)**. The relay forwards opaque ciphertext only and can never read your messages, tool outputs, files, or device credentials.

### What the Relay Service Can and Cannot See

- **Cannot see:** Your chats, files, tool outputs, AI prompts/responses, or device credentials (all stay end-to-end encrypted between your phone and your Aura server).
- **Can see:** Which server key route and network address are connected, when connections happen, how much encrypted data flows, and that a phone opened the static `/p` install page.

## How It Works

```mermaid
sequenceDiagram
    participant Phone as Aura Mobile (4G/5G/Wi-Fi)
    participant Relay as Public or Self-Hosted Relay (aura-relay)
    participant Desktop as Aura Desktop / Server (127.0.0.1)

    Desktop->>Relay: Outbound WSS /v1/relay/daemon (Ed25519 signed registration)
    Phone->>Relay: Outbound WSS /v1/relay/client + route_id inside encrypted TLS body
    Phone->>Desktop: Noise_NK 1-RTT handshake (verified against QR X25519 key + Ed25519 binding)
    Note over Phone,Desktop: Bidirectional AES-256-GCM E2EE tunnel (HTTP REST + /v1/app/realtime)
```

1. **Loopback-Only Desktop Safety:** Your Aura Desktop Local Engine stays bound strictly to `127.0.0.1` and opens a single outbound WebSocket (`wss://`) connection to the relay when you enable Remote Access. No inbound ports are ever opened on your computer.
2. **Zero-Knowledge End-to-End Encryption:** Every REST request, attachment upload, and live `/v1/app/realtime` stream is multiplexed inside a `Noise_NK_25519_AESGCM_SHA256` session authenticated directly between your phone and your Aura server:
   - Your phone verifies the server's X25519 relay key (`rpk`) from the QR code **and** verifies the server's Ed25519 cryptographic binding (`fp ↔ route_id ↔ rpk`) inside the encrypted tunnel before pairing.
   - Transport keys automatically rekey deterministically every `1,048,576` frames.
   - Client connections send `route_id` only after the WebSocket upgrade (never in URL query parameters), preventing route identifiers from appearing in reverse-proxy access logs.
3. **Direct-First for Hybrid Servers:** If your Aura server also has a direct public HTTPS URL, Aura Mobile always tries direct HTTPS first (3-second connect budget) and falls back automatically to the encrypted relay when direct access is unavailable—caching relay stickiness for 60 seconds while probing direct connectivity in the background.

::: warning Availability Trade-Off on Desktop Local Engine
The relay is a stateless rendezvous pipe—it never hosts your AI engine, credentials, or chat history. **Your computer must stay awake and connected to the internet while you use Aura on your phone.** For 24/7 availability even when your laptop is closed, pair Aura Mobile with an always-on home server or VPS.
:::

## Zero-Config Desktop-to-Mobile Setup

Default builds embed the official connection service host via `AURA_SERVICES_HOST` (default `aura-relay.kirana.dev`, overridable at build time; pass `AURA_SERVICES_HOST=` to build without an official service). Aura contacts the connection service only after you explicitly turn it on.

1. Open **Aura Desktop** or the **Web App**.
2. Turn on mobile remote access:
   - Choose the **official connection service** (`mode: "official"`), a **custom self-hosted relay** (`mode: "custom"` with `wss://...`), or your **own HTTPS address** (`mode: "address"`, stored in `channels.app.phone_address` so your web `public_base_url` and passkeys stay untouched).
   - For an own HTTPS address, Aura checks reachability first via `POST /v1/app/relay/check-address` (returning `ok`, `no_answer`, `other_server`, or `private` without dialing private or VPN addresses).
   - Enabling a relay runs `POST /v1/app/relay/enable`, which tests the relay before saving; if the relay cannot be reached, nothing changes and your confirmation proof remains reusable within its 60-second window.
3. Confirm the change with your OS biometric or passkey prompt. The relay connects immediately with no server restart required.
4. Scan the pairing QR code with your phone camera or **Aura Mobile**:
   - The phone link (`https://<services host>/p#...`) opens **Aura Mobile** directly when installed, or shows the static `/p` install page first if not installed yet.
   - Pairing requires a client that supports the two-digit **match number** (`match: 1`); older clients receive `426 client_upgrade_required` with the install page download URL.
   - Confirm that the two-digit match number on your computer matches your phone, review what the phone can do in plain words, and approve the request.
5. Once paired, **Settings → This Device** on Mobile shows the active transport badge (**Encrypted Relay · E2EE** or **Direct HTTPS**), and `aura devices list` reports each device's connection path (`relay`, `address`, or `local`). When moving between relay hostnames (multiple `--public-host` flags on `aura-relay`), connected Android phones read `GET /v1/app/relay/status`, verify the server's identity through the new host, and update their stored relay address automatically (refusing any address whose identity differs).

::: info Custom Build Host & Android App Links
If you build Aura from source with a custom `AURA_SERVICES_HOST`, phone links point to `https://<your host>/p#...`. Verified Android App Links require an Android app build matching that host and a relay configured with `--app-cert-sha256` for that app's signing key.
:::

::: tip Instant Emergency Cut
Triggering the **Panic Kill-Switch** from the Desktop system tray or **Operations → Panic** immediately calls `POST /v1/app/relay/disconnect`, severs the outbound relay socket, zeroes active Noise session keys in under 50 ms, and latches Remote Access into **Paused** until you explicitly reconnect.
:::

::: info Platform Availability
Encrypted Relay transport is available now on **Aura Desktop (macOS, Windows, Linux)**, **Aura Server**, and **Aura Mobile for Android**. Native Apple CryptoKit support for **Aura Mobile on iOS** is scheduled next; until then, iOS clearly informs you if you scan a relay-only QR code and connects normally over direct HTTPS.
:::

## Self-Hosting Your Own `aura-relay`

You can run your own stateless, zero-database relay for personal, family, or team use. A single small VPS handles thousands of idle daemons (`< 64 KiB` RAM per idle connection).

### Option 1: Docker Compose + Caddy (Recommended)

Use `deploy/relay/docker-compose.yml` or build the minimal distroless container from `deploy/relay/Dockerfile`:

```bash
docker build -f deploy/relay/Dockerfile -t aura-relay:latest .

docker run -d \
  --name aura-relay \
  --restart unless-stopped \
  -p 127.0.0.1:8443:8443 \
  -p 127.0.0.1:9100:9100 \
  aura-relay:latest \
  --listen :8443 \
  --public-host relay.example.com \
  --metrics-listen 127.0.0.1:9100 \
  --client-ip-header X-Forwarded-For \
  --trusted-proxies 127.0.0.1/32,::1/128,172.16.0.0/12 \
  --app-url https://github.com/anggasct/aura/releases/latest
```

Place Caddy in front of `127.0.0.1:8443` using `deploy/relay/Caddyfile.example`:

```text
relay.example.com {
	encode zstd gzip

	reverse_proxy 127.0.0.1:8443 {
		header_up Host {host}
		header_up X-Forwarded-For {remote_host}
		flush_interval -1
	}
}
```

#### Behind Cloudflare

If your relay sits behind Cloudflare, restrict origin traffic to Cloudflare IP ranges at your firewall or proxy, pass `CF-Connecting-IP` from your reverse proxy, and configure `aura-relay` with:

```bash
--client-ip-header CF-Connecting-IP \
--trusted-proxies 127.0.0.1/32,::1/128
```

`aura-relay` honors `--client-ip-header` **only** when the direct TCP peer address is inside `--trusted-proxies`; forged headers from untrusted peers are ignored. All IPv6 rate limits are bucketed per `/64` prefix.

Then enter `wss://relay.example.com` under **Settings → This Device → Remote Access → Custom Self-Hosted Relay** in Aura Desktop (or set `channels.app.relay.enabled: true` and `channels.app.relay.url: "wss://relay.example.com"` in your server configuration).

### Option 2: Run the Standalone `aura-relay` Binary

Build and run the standalone `aura-relay` binary directly (`go build -o aura-relay ./cmd/aura-relay`):

```bash
aura-relay \
  --listen :8443 \
  --public-host relay.example.com \
  --metrics-listen 127.0.0.1:9100 \
  --max-daemons 10000 \
  --max-daemons-per-ip 16 \
  --max-sessions-per-daemon 8 \
  --max-frame-bytes 262144 \
  --rate-bytes-per-sec 1048576 \
  --burst-bytes 4194304 \
  --pow-auto-threshold 500 \
  --client-ip-header X-Forwarded-For \
  --trusted-proxies 127.0.0.1/32,::1/128 \
  --app-url https://github.com/anggasct/aura/releases/latest \
  --app-cert-sha256 AA:BB:CC:...
```

| Flag | Default | Purpose |
| --- | --- | --- |
| `--listen` | `:8443` | Listen address for WebSocket relay traffic, static `/p` install page, `/.well-known/assetlinks.json`, and health probes (`/healthz`, `/readyz`). |
| `--public-host` | *(required, repeatable)* | Allowed canonical public `host[:port]` names validated against `Host` on every relay WebSocket request and bound inside daemon Ed25519 registration signatures. Repeat to migrate cleanly between an old and new domain. |
| `--metrics-listen` | `127.0.0.1:9100` | Loopback HTTP address for Prometheus `/metrics` (set to empty string `""` to disable). |
| `--max-daemons` | `10000` | Global cap on concurrent online daemons. |
| `--max-daemons-per-ip` | `16` | Maximum concurrent daemons per source IPv4 address or IPv6 `/64` prefix. |
| `--max-sessions-per-daemon` | `8` | Maximum concurrent mobile client sessions per daemon. |
| `--max-frame-bytes` | `262144` | Maximum WebSocket binary frame size (`256 KiB`). |
| `--rate-bytes-per-sec` | `1048576` | Sustained per-route bandwidth limit (`1 MiB/s`). |
| `--burst-bytes` | `4194304` | Per-route burst allowance (`4 MiB`). |
| `--pow-auto-threshold` | `500` | Online daemon threshold that activates adaptive SHA-256 proof-of-work challenges (`0` bits idle, scaling under burst load). |
| `--client-ip-header` | `""` | HTTP header carrying the client IP (for example `CF-Connecting-IP` or `X-Forwarded-For`). Honored only when the direct peer matches `--trusted-proxies`. |
| `--trusted-proxies` | `""` *(repeatable)* | CIDR or IP allowlist of trusted reverse proxies allowed to supply `--client-ip-header`. Required whenever `--client-ip-header` is set. |
| `--app-url` | `""` | HTTPS download URL linked by the static `/p` install page. |
| `--app-cert-sha256` | `""` *(repeatable)* | Android APK signing certificate SHA-256 fingerprint(s) served at `/.well-known/assetlinks.json` for verified Android App Links. |
| `--push-credentials` | `""` | Path to the Firebase service account JSON file used to forward encrypted push payloads through FCM HTTP v1. Must be paired with `--push-secret-file`. |
| `--push-secret-file` | `""` | Path to a file containing 1 or 2 32-byte keys (hex or base64/base64url, one per line) used to seal stateless push handles with AES-256-GCM. Must be paired with `--push-credentials`. |
| `--push-global-per-minute` | `10000` | Global push gateway delivery cap per minute across all phones, kept below your Firebase project quota. |

### Encrypted Push Gateway (Optional)

When both `--push-credentials` and `--push-secret-file` are supplied, `aura-relay` also exposes a stateless, zero-database encrypted push gateway (`POST /v1/push/register` and `POST /v1/push/send`) so self-hosted Aura servers can wake Android phones without holding your Firebase service account credentials.

Nothing is sent to the push gateway until an individual phone allows notifications during pairing or in **Settings → Notifications**. Owners can also disable Aura's notification service for all phones at any time in **Settings → This Device → Phones and computers** (**Use Aura's service for notifications**, backed by `channels.app.push.gateway_allowed: false`), in which case Android phones fall through automatically to a matching self-hosted FCM project or an installed UnifiedPush app (with automatic server VAPID signing). Android builds compiled without Firebase configuration or with an empty `AURA_SERVICES_HOST=` compile cleanly and fall through automatically as well.

#### What Others Can See

- **The gateway:** the server key, a phone's Google token, the address of the server, and the time, size, and priority of each message.
- **Google:** the token, and the time, size, and priority.
- **Neither sees:** title, text, event type, or reference. Notification payloads are encrypted end-to-end from your Aura server to your phone with RFC 8291 / RFC 8188 (`aes128gcm`) before leaving your server.

#### Mounted Secrets & Key Rotation

`aura-relay` runs as `nonroot` (`UID 65532`) in `deploy/relay/Dockerfile`. Mount both files read-only with ownership/permissions readable by `65532:65532` (for example Docker Compose secrets in `deploy/relay/docker-compose.yml` or systemd `LoadCredential=` in `deploy/relay/aura-relay.service.example`).

Generate a 32-byte handle-sealing secret file:

```bash
openssl rand -hex 32 > secrets/push-handle-secrets.txt
chmod 0400 secrets/push-handle-secrets.txt
```

`--push-secret-file` accepts **1 or 2 keys**, one per line (blank lines and `#` comments are ignored; each key may be 64 hex characters or 32-byte base64/base64url):

- **Line 1 (primary):** used to seal all newly registered handles (`AES-256-GCM`, `AAD = aura-push-handle-v1`) and tried first when opening handles.
- **Line 2 (previous, optional):** accepted when opening handles issued before a key rotation.

To rotate keys with zero downtime:

1. Prepend a new 32-byte key as **line 1** and keep the previous key as **line 2**.
2. Restart `aura-relay`. Existing handles keep working while phones automatically refresh their handles weekly.
3. After handles sealed with the old key have expired (90 days max), remove line 2 and restart.

At every startup `aura-relay` generates a fresh random 128-bit in-memory `epoch` (never written to disk), so restarting the gateway invalidates all pre-restart signed send requests. Servers automatically sync the new `epoch` and clock offset on `409 clock` and retry once with a fresh nonce.

### Static Install Page, App Links & External Checks

- **Install Page (`GET /p`):** Serves a static HTML page with zero JavaScript, zero cookies, zero external requests, and a strict `Content-Security-Policy` header (`default-src 'none'; script-src 'none'`). Pairing parameters carried after `#` in phone links stay in the browser fragment and are never transmitted to the relay.
- **Android App Links (`GET /.well-known/assetlinks.json`):** Lists every signing fingerprint configured via `--app-cert-sha256` for `dev.aura.mobile`.
- **External Verification:** Confirm both HTTP probes and WebSocket upgrades through your public proxy:
  ```bash
  curl -fsS https://relay.example.com/healthz
  curl -fsS https://relay.example.com/p | head -n 5
  curl -fsS https://relay.example.com/.well-known/assetlinks.json
  ```

### Health Probes & Prometheus Metrics

- **Liveness:** `GET /healthz` → `200 OK` `{"status":"ok"}`
- **Readiness:** `GET /readyz` → `200 OK` `{"status":"ready"}` (`503` while draining on shutdown)
- **Metrics (`--metrics-listen`):** `GET /metrics` exports aggregate-only Prometheus counters with zero user PII, route IDs, tokens, handles, server keys, payload bodies, or IP addresses:
  - `aura_relay_daemons_online`
  - `aura_relay_sessions_active`
  - `aura_relay_bytes_forwarded_total`
  - `aura_relay_rejections_total{reason="..."}`
  - `aura_relay_pow_challenges_total`
  - `aura_relay_push_requests_total{endpoint="...",result="..."}`
  - `aura_relay_push_global_cap_exceeded_total`

### Multi-Region Scaling

Because `aura-relay` holds zero persistent state, you can deploy independent regional relays (for example `wss://us.relay.example.com`, `wss://eu.relay.example.com`, `wss://ap.relay.example.com`) and point each Desktop/server to its nearest region. No cross-region state synchronization or database is needed.
