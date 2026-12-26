# Quickstart

This guide walks you from a freshly installed `aura` binary to a working assistant, your first connected AI provider, and paired Desktop or Mobile apps. You can set up and change your settings right inside the app, without needing to edit configuration files by hand.

## 1. Start Aura

Run the server directly—no configuration file is required:

```bash
aura server
```

On first launch, Aura automatically enters **Setup Mode**:

1. It creates a default data directory for its database and encrypted secret storage.
2. It starts the built-in **Web App** locally at `http://127.0.0.1:8285` (you can change the local port with `AURA_BOOTSTRAP_LISTEN=127.0.0.1:8385`).
3. It prints a one-time **Setup Card** in your terminal (valid for 15 minutes) containing a local browser link, a mobile setup link, and your server's verification fingerprint:

```text
+------------------------------------------------------------------+
| AURA FIRST SETUP (Single-Use, 15m TTL)                           |
| Fingerprint: sha256:9f86d081884c7d659a2feaa0c55ad015...          |
| Expires:     2026-01-01T12:15:00Z                                |
| Mobile URI:  aura://setup?fp=...&token=...&url=...               |
| Local URL:   http://127.0.0.1:8285/setup?token=...               |
+------------------------------------------------------------------+
```

If the 15-minute setup link expires before you finish claiming your server, print a fresh link from the server terminal with `aura setup link` (or `aura setup link --json`).

## 2. Finish First Setup in Your Browser

Open the **Local URL** from your terminal (or go to `http://127.0.0.1:8285/setup` and paste the one-time token) to complete first setup:

1. **Claim Your Server & Add a Passkey:**
   - Give this browser a name and claim ownership of your Aura server.
   - Add a **Passkey** (Touch ID, Face ID, Windows Hello, or a hardware security key) for quick, passwordless sign-in and approving sensitive actions.
   - Once you claim the server, the one-time setup link is permanently closed so nobody else can claim it.
2. **Connect & Check Your First AI:**
   - Pick **Local Ollama** (Aura automatically detects a running local Ollama instance and recommends a tool-capable model), a hosted provider (**Anthropic**, **OpenAI**, **Google Gemini**, **OpenRouter**, or **OpenCode Go**), or a **Custom** server (`openai_chat_compat`, `openai_responses`, `anthropic_messages`, or `gemini_native`).
   - Run the live AI check before saving: Aura verifies your credentials (never storing your API key until you finish), runs a real streaming reply and tool call, and checks local Ollama context room (offering a one-click room expansion when a model defaults to a small context window).
3. **Name, Timezone, Daily Limit & Safety Mode:**
   - Set your name, timezone (automatically inherited by scheduled tasks, proactive briefings, and broadcasts unless overridden), optional daily spending cap (for cloud models with known pricing), and default safety mode (**Auto-Safe** allows harmless reads automatically and asks before making changes; **Strict** asks before every action).
   - Confirm once to store your key encrypted in the vault, save your settings atomically, and restart Aura into ready-to-chat mode.

Once Aura restarts, you land directly in **Chat** and can also chat immediately from the terminal with `aura chat`—no YAML file required. You can connect Telegram, Discord, Slack, Matrix, Email, or other channels anytime under **Settings → Channels**.

## 3. Create a Project (Optional)

If you want Aura to help with files, notes, or code repositories, open **Settings → Projects** (or click **New Project** in the sidebar):

- Give the project a name, optional color/icon, standing instructions, and default persona or model.
- Attach one or more folders from your server—or from a paired laptop or desktop computer—and choose whether each folder is read-only or editable.
- Start chats inside that project to keep conversations and files neatly grouped together. Chats that do not belong to a specific project live under **General**.

## 4. Pair Your Phone, Desktop App, or Another Browser

To connect more devices after setup, open **Settings → Phones and computers** in the Web or Desktop app (or **Settings → Active Sessions & Apps** for browser/app management), or run:

```bash
aura devices pair
```

`aura devices pair` prints both a **Phone** link (carrying your relay or HTTPS phone address when configured) and an **Other device** direct link for computers and browsers.

- **Mobile App (Android / iOS):** Open **Settings → Phones and computers** → **Connect your phone**, turn on Aura's connection service (or verify your own HTTPS address), scan the QR code with your phone's camera (or copy the link), compare the two-digit match number shown on both screens, and confirm **Yes, connect it**.
- **Desktop App (macOS / Linux / Windows):** Choose **Remote Server**, **Local Engine**, or **Hybrid Standby**, enter your server URL and pairing code (or **Other device** link), verify the server fingerprint and match number, and finish pairing.
- **Another Browser:** Open `/pair` on your Aura server, enter the pairing code, compare the match number, approve the request, and optionally register a Passkey on that browser too.

You can check, rename, or disconnect paired devices anytime in **Settings → Phones and computers** (or **Active Sessions & Apps**) or from the terminal:

```bash
aura devices list
aura devices status
aura devices revoke <device-id>
```

## 5. Check Health Anytime

From a terminal on your Aura host, run:

```bash
aura status
aura doctor
```

You can also view app health and any client error logs right inside the Web App under **Operations → Health**.

## 6. Accessing Aura Away from Home (Relay or HTTPS)

By default, Aura listens only on your local machine (`127.0.0.1:8285`). To connect your phone from outside your local network, choose either:

- **Encrypted Connection Service (Zero-Config):** Open **Settings → Phones and computers** → **Connect your phone** (or set `channels.app.relay.enabled: true`) to connect your phone without opening router ports or renting a domain. See [Public Encrypted Relay](/guides/public-relay).
- **Your Own HTTPS Reverse Proxy:** Put Aura behind **Caddy**, **Nginx**, or **Traefik** and set `channels.app.phone_address` (for example `https://phone.example.com`) so phones connect directly over HTTPS without changing your browser `public_base_url` or existing passkeys (or set `channels.app.public_base_url` if you also access the Web App remotely). Configure `channels.app.trusted_proxies` and `channels.app.client_ip_header` (such as `X-Forwarded-For`) so sign-in prompts accurately classify browser connections from outside your home network.
- Make sure your proxy forwards WebSocket connections so live chat and approvals work smoothly. Plain `http://` is only allowed on localhost; phones always require `https://` or the encrypted relay.

See [Running & Maintaining Aura](/operations/deployment-and-ops) for ready-to-copy Caddy and Nginx examples.

## 7. Safe Mode Recovery

If a setting change ever prevents Aura from starting normally, start the server in Safe Mode to temporarily ignore saved in-app changes:

```bash
aura server --safe-mode
```

Then inspect your settings or roll back to an earlier revision in **Settings → Revisions** or from the terminal:

```bash
aura config inspect
aura config rollback --revision 0
```

::: tip Prefer managing settings in files?
Most people use the built-in **Settings** screens in the Web, Desktop, or Mobile app. If you prefer keeping your configuration locked to a YAML file in version control, see [Settings & Configuration](/guides/configuration).
:::
