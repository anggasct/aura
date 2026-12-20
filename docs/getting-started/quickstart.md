# Quickstart

This guide takes you from a fresh Aura binary to a running daemon, a verified configuration, your first chat, and paired Web, Desktop, and Mobile devices.

## 1. Initialize & Validate Configuration

Generate an annotated starter configuration file using `aura config init` (`minimal` or `full` profile):

```bash
aura config init --profile minimal --out ./aura.yaml
```

Export your model provider API key (never embed raw API keys in YAML) and enable the first-party app listener in `aura.yaml` so you can access the embedded Web Workspace on `127.0.0.1:8285`:

```yaml
version: 1

storage:
  path: /var/lib/aura/data

tools:
  workspace: /var/lib/aura/workspace

models:
  definitions:
    primary:
      protocol: anthropic_messages
      model: claude-sonnet-5-5
      api_key_ref: env://ANTHROPIC_API_KEY
      capabilities:
        streaming: true
        tools: true
        structured_output: true
        reasoning: true
        context_tokens: 200000
        tokenizer: cl100k
        usage_reporting: true

channels:
  app:
    enabled: true
    listen_address: 127.0.0.1:8285
    public_base_url: http://127.0.0.1:8285
```

::: warning Keep storage and workspace separate
`storage.path` and `tools.workspace` must be separate, non-nested absolute directories. `aura config check` enforces this invariant so tool file operations can never touch the SQLite database or secret vault.
:::

Validate the configuration before starting anything:

```bash
export ANTHROPIC_API_KEY="YOUR_API_KEY"
aura config check --config ./aura.yaml
```

## 2. Start the Server & Check Health

Start the Aura daemon:

```bash
aura server --config ./aura.yaml
```

In another terminal, verify runtime health and diagnostics:

```bash
aura status --config ./aura.yaml
aura doctor --config ./aura.yaml
```

For quick terminal-only interaction without starting external channels, you can also chat directly in your terminal:

```bash
aura chat --config ./aura.yaml
```

## 3. Zero-YAML First-Run Setup Wizard (`:8285`)

When `channels.app.enabled` is `true` and no owner device has been claimed yet, Aura enters unclaimed setup mode and issues a one-time setup token (valid for 15 minutes).

1. Open the embedded Web Workspace setup page in your browser:
   `http://127.0.0.1:8285/setup`
2. Enter the one-time setup token printed at startup (or issued for setup claim).
3. Claim ownership for your browser device:
   - The browser generates a device keypair and calls `POST /v1/app/setup/claim`.
   - Aura exchanges the credential for an `HttpOnly`, `SameSite=Strict` session cookie (`aura_session` on loopback, `__Host-aura_session` over HTTPS) with CSRF protection (`X-Aura-CSRF`).
   - Enroll a **WebAuthn Passkey** immediately for passwordless login and hardware-verified approvals.
4. Once claimed, `/v1/app/setup/status` and `/v1/app/setup/claim` permanently return `410 Gone`.
5. Configure additional models, secrets (stored encrypted in the host vault as `vault://...`), personas, channels, and security modes directly from `/settings` in the Web Workspace without hand-editing YAML.

## 4. Pair Additional Devices (Web, Desktop, Mobile)

To pair a phone, desktop app, or another browser after the owner is claimed, generate a short-lived setup code (default TTL: 5 minutes) from the CLI:

```bash
aura devices pair --config ./aura.yaml
```

This prints a short-lived setup code and a pairing URI (also renderable as a QR code in the Web Workspace `/pair` and Settings flows):

- **Mobile App (Android / iOS):** Scan the QR code or enter the server URL (`https://aura.example.com`) and setup code. Approve the pairing request from an existing owner channel or CLI.
- **Desktop App (Tauri v2):** Choose **Remote Server** (or **Local Engine** / **Hybrid Mesh Standby**), enter the server URL and setup code, verify the server's Ed25519 identity fingerprint (`sha256:...`), and complete pairing into the OS Keychain.
- **Additional Browser:** Open `/pair` on your Aura server, redeem the setup code, approve the pairing request, and enroll a Passkey.

Inspect or manage paired devices at any time:

```bash
aura devices list --config ./aura.yaml
aura devices status --config ./aura.yaml
aura devices revoke <device-id> --config ./aura.yaml
```

## 5. Exposing Aura Over HTTPS

For non-loopback access (such as pairing your phone away from home), put Aura behind a TLS-terminating reverse proxy (Caddy, Nginx, or Traefik) or configure direct TLS with `channels.app.tls_cert_file` and `channels.app.tls_key_file`, and set `channels.app.public_base_url` to your HTTPS URL:

```yaml
channels:
  app:
    enabled: true
    listen_address: 127.0.0.1:8285
    public_base_url: https://aura.example.com
```

Ensure your reverse proxy forwards WebSocket upgrade headers (`Upgrade` and `Connection`) for `/v1/app/realtime`. Plain `http://` is permitted only for loopback hosts (`127.0.0.1`, `localhost`, `[::1]`).

## 6. Break-Glass Recovery (`--safe-mode`)

If a runtime configuration overlay stored in SQLite prevents the server from starting cleanly, boot in safe mode to bypass the SQLite overlay and load only the base YAML file:

```bash
aura server --safe-mode --config ./aura.yaml
```

You can then inspect or roll back the overlay revision:

```bash
aura config inspect --config ./aura.yaml
aura config rollback --revision 0 --config ./aura.yaml
```
