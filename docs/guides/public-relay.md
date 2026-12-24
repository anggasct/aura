# Public Encrypted Relay (Remote Mobile Access)

Use **Aura Mobile** from anywhere with your **Aura Desktop Local Engine** or home server—without renting a VPS for Aura, configuring a domain, forwarding router ports, or setting up a VPN.

Aura's **Public Encrypted Relay** is an opt-in, stateless, zero-knowledge rendezvous tunnel (`aura-relay.v1`) secured end-to-end with **Noise (`Noise_NK_25519_AESGCM_SHA256`)**. The relay server forwards opaque ciphertext only and can never read your messages, tool outputs, files, or device credentials.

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

1. Open **Aura Desktop** on your **Local Engine** (or **Hybrid Standby**) profile.
2. Go to **Settings → This Device → Remote Access**.
3. Turn on **Mobile Access via Encrypted Relay** (opt-in; off by default).
4. Pick a relay preset (**Aura Public Relay** or **Custom Self-Hosted Relay** `wss://...`).
5. Confirm the change with your OS biometric/passkey prompt if prompted. Once the status pill shows **Connected · E2EE Verified**, click **Pair Mobile (QR Code)**.
6. Open **Aura Mobile** on your phone, tap **Open Camera QR Scanner**, and scan the QR code.
   - Aura Mobile displays **Connecting via Encrypted Relay (E2EE)** while verifying your server's Ed25519 fingerprint and X25519 relay key.
   - Approve the pending pairing request on Aura Desktop.
7. Once paired, **Settings → This Device** on Mobile shows the active transport badge (**Encrypted Relay · E2EE** or **Direct HTTPS**).

::: tip Instant Emergency Cut
Triggering the **Panic Kill-Switch** from the Desktop system tray or **Operations → Panic** immediately calls `POST /v1/app/relay/disconnect`, severs the outbound relay socket, zeroes active Noise session keys in under 50 ms, and latches Remote Access into **Paused** until you explicitly reconnect.
:::

::: info Platform Availability
Encrypted Relay transport is available now on **Aura Desktop (macOS, Windows, Linux)**, **Aura Server**, and **Aura Mobile for Android**. Native Apple CryptoKit support for **Aura Mobile on iOS** is scheduled next; until then, iOS clearly informs you if you scan a relay-only QR code and connects normally over direct HTTPS.
:::

## Self-Hosting Your Own `aura-relay`

You can run your own stateless, zero-database relay for personal, family, or team use. A single small VPS handles thousands of idle daemons (`< 64 KiB` RAM per idle connection).

### Option 1: Docker + Caddy (Recommended)

Build the minimal distroless container from the repository (`deploy/relay/Dockerfile`):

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
  --trust-proxy-headers
```

Place Caddy in front of `127.0.0.1:8443` using `deploy/relay/Caddyfile.example`:

```text
relay.example.com {
	encode zstd gzip

	reverse_proxy 127.0.0.1:8443 {
		header_up X-Forwarded-For {remote_host}
		flush_interval -1
	}
}
```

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
  --trust-proxy-headers
```

| Flag | Default | Purpose |
| --- | --- | --- |
| `--listen` | `:8443` | Listen address for WebSocket relay traffic and health probes (`/healthz`, `/readyz`). |
| `--public-host` | *(required)* | Canonical public `host[:port]` verified inside daemon Ed25519 registration signatures to block cross-relay reflection attacks. |
| `--metrics-listen` | `127.0.0.1:9100` | Loopback HTTP address for Prometheus `/metrics` (set to empty string `""` to disable). |
| `--max-daemons` | `10000` | Global cap on concurrent online daemons. |
| `--max-daemons-per-ip` | `16` | Maximum concurrent daemons per source IP. |
| `--max-sessions-per-daemon` | `8` | Maximum concurrent mobile client sessions per daemon. |
| `--max-frame-bytes` | `262144` | Maximum WebSocket binary frame size (`256 KiB`). |
| `--rate-bytes-per-sec` | `1048576` | Sustained per-route bandwidth limit (`1 MiB/s`). |
| `--burst-bytes` | `4194304` | Per-route burst allowance (`4 MiB`). |
| `--pow-auto-threshold` | `500` | Online daemon threshold that activates adaptive SHA-256 proof-of-work challenges (`0` bits idle, scaling under burst load). |
| `--trust-proxy-headers` | `false` | Trust `X-Forwarded-For` from your reverse proxy (enable only when `aura-relay` binds to loopback/private network behind Caddy or Nginx). |

### Health Probes & Prometheus Metrics

- **Liveness:** `GET /healthz` → `200 OK` `{"status":"ok"}`
- **Readiness:** `GET /readyz` → `200 OK` `{"status":"ready"}` (`503` while draining on shutdown)
- **Metrics (`--metrics-listen`):** `GET /metrics` exports aggregate-only Prometheus counters with zero user PII, route IDs, or IP addresses:
  - `aura_relay_daemons_online`
  - `aura_relay_sessions_active`
  - `aura_relay_bytes_forwarded_total`
  - `aura_relay_rejections_total{reason="..."}`
  - `aura_relay_pow_challenges_total`

### Multi-Region Scaling

Because `aura-relay` holds zero persistent state, you can deploy independent regional relays (for example `wss://us.relay.example.com`, `wss://eu.relay.example.com`, `wss://ap.relay.example.com`) and point each Desktop/server to its nearest region. No cross-region state synchronization or database is needed.
