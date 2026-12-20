# Quickstart

This guide takes you from a fresh Aura binary to a running daemon, a claimed Web Workspace, your first configured model and channel, and paired Desktop and Mobile devices — **100% Zero-YAML**.

## 1. Start Aura (Zero-YAML Default)

Start the Aura daemon directly with no `--config` file:

```bash
aura server
```

When no configuration file exists yet (or when no owner device has been claimed and no models are configured), Aura automatically enters **Unclaimed Setup Mode**:

1. Automatically initializes safe, separate, non-nested default directories for `storage.path` (SQLite database & encrypted secret vault) and `tools.workspace`.
2. Auto-starts the embedded **Web Workspace** listener on `127.0.0.1:8285` (overridable on loopback with `AURA_BOOTSTRAP_LISTEN`, e.g., `AURA_BOOTSTRAP_LISTEN=127.0.0.1:8385`).
3. Prints a single-use **Setup Card** (valid for 15 minutes) to `stderr` with your server's Ed25519 identity fingerprint, a Mobile deep link, and a local browser URL:

```text
+------------------------------------------------------------------+
| AURA UNCLAIMED SETUP MODE (Single-Use, 15m TTL)                  |
| Fingerprint: sha256:9f86d081884c7d659a2feaa0c55ad015...          |
| Expires:     2026-01-01T12:15:00Z                                |
| Mobile URI:  aura://setup?fp=...&token=...&url=...               |
| Local URL:   http://127.0.0.1:8285/setup?token=...               |
+------------------------------------------------------------------+
```

## 2. Complete the Setup Wizard (`http://127.0.0.1:8285/setup`)

Open the `Local URL` from the Setup Card in your browser (or open `http://127.0.0.1:8285/setup` and paste the one-time token) to walk through the 4-step **Zero-YAML Setup Wizard**:

1. **Claim Ownership & Enroll a Passkey:**
   - Your browser generates a non-extractable device keypair and calls `POST /v1/app/setup/claim`.
   - Aura exchanges the one-time credential for an `HttpOnly`, `SameSite=Strict` session cookie (`aura_session` on loopback, `__Host-aura_session` over HTTPS) with CSRF protection (`X-Aura-CSRF`).
   - Enroll a **WebAuthn Passkey** immediately for passwordless login and hardware-verified approvals.
   - Once claimed, `/v1/app/setup/status` and `/v1/app/setup/claim` permanently return `410 Gone`.
2. **Configure Your First LLM Provider & Model:**
   - Choose a provider preset (**Anthropic**, **OpenAI**, **Google Gemini**, **OpenRouter**, or **Local Ollama**) — or add custom OpenAI-compatible endpoints anytime under `/settings`.
   - Enter your model and API key, then test connectivity right in the wizard.
   - API keys are encrypted and stored in Aura's host SQLite vault (`vault://...`) — never written as plaintext to disk.
3. **Configure Persona, Token Budget & Safety Preset:**
   - Customize your assistant's name, system prompt (`soul`), per-turn token budget, and approval safety preset (`auto_safe` or `strict`).
4. **Connect Channels (Optional):**
   - Optionally paste a Telegram bot token directly in the wizard (stored encrypted as `vault://telegram_bot_token`).
   - Connect additional channels — **Discord, Slack, WhatsApp, Email, Matrix, HTTP API**, and more — anytime later.

After onboarding, manage models, channels, security modes, secrets, and `tools.workspace` anytime from `/settings` in the **Web Workspace** or the **Server Control Plane** in the **Mobile App**. Every change is persisted as a versioned, auditable SQLite overlay (`config_mode: ui`, default) with live hot-reload.

## 3. Check Health & Pair Additional Devices (Desktop, Mobile, Browser)

In another terminal, verify runtime health and diagnostics at any time:

```bash
aura status
aura doctor
```

To pair a phone, desktop app, or another browser after the owner is claimed, generate a short-lived setup code (default TTL: 5 minutes) from the CLI:

```bash
aura devices pair
```

This prints a short-lived setup code and a pairing URI (also renderable as a QR code in the Web Workspace `/pair` and Settings flows):

- **Mobile App (Android / iOS):** Scan the QR code or enter the server URL (`https://aura.example.com`) and setup code. Approve the pairing request from an existing owner channel or CLI.
- **Desktop App (Tauri v2):** Choose **Remote Server** (or **Local Engine** / **Hybrid Mesh Standby**), enter the server URL and setup code, verify the server's Ed25519 identity fingerprint (`sha256:...`), and complete pairing into the OS Keychain.
- **Additional Browser:** Open `/pair` on your Aura server, redeem the setup code, approve the pairing request, and enroll a Passkey.

Inspect or manage paired devices at any time:

```bash
aura devices list
aura devices status
aura devices revoke <device-id>
```

## 4. Exposing Aura Over HTTPS

For non-loopback access (such as pairing your phone away from home), place Aura behind a TLS-terminating reverse proxy (**Caddy**, **Nginx**, or **Traefik**) targeting `127.0.0.1:8285`, or configure direct TLS certificates.

- Set `channels.app.public_base_url` to your HTTPS URL (e.g. `https://aura.example.com`) directly in `/settings` in the Web Workspace (or the Mobile App **Server Control Plane**).
- Ensure your reverse proxy forwards WebSocket upgrade headers (`Upgrade` and `Connection`) for `/v1/app/realtime`.
- Plain `http://` is permitted only for loopback hosts (`127.0.0.1`, `localhost`, `[::1]`).

## 5. Break-Glass Recovery (`--safe-mode`)

If a runtime configuration overlay stored in SQLite prevents the server from starting cleanly, boot in safe mode to bypass the SQLite overlay and load only the base configuration:

```bash
aura server --safe-mode
```

You can then inspect or roll back the overlay revision:

```bash
aura config inspect
aura config rollback --revision 0
```

::: tip Advanced: Declarative YAML / GitOps Mode
Most users never need to touch YAML. If you are an advanced operator who wants GitOps-locked declarative YAML (`config_mode: gitops_locked`) or a custom bootstrap `storage.path`, see [Configuration & Zero-YAML Control Plane](/guides/configuration).
:::
