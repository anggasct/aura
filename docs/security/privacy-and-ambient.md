# Privacy, Local AI & Smart Home

Aura lets you control exactly what information is allowed to leave your home network, combine local AI models with cloud models seamlessly, and connect your smart home or sensors safely without turning off your guardrails.

## Cloud Privacy & Automatic Personal Data Masking

Configure your privacy rules globally in **Settings → Mesh & Sync** (or per persona in **Settings → Personas**) so sensitive details are scrubbed—or kept completely local—before any prompt is sent to a cloud AI provider:

| Privacy Mode | What It Does |
| --- | --- |
| **Hybrid** *(default)* | Uses your normal model routing across local and cloud AI providers. |
| **Scrub Cloud** | Automatically masks personal details before sending a prompt to any cloud AI provider, then restores safe placeholders locally in your view. |
| **Local Only** | **Strict local lock:** Sends every message only to a local AI model on your computer or home network—never to an external cloud provider. |

If both a global rule and a persona/chat setting apply, Aura always picks the **stricter** protection (`Local Only` overrides `Scrub Cloud`, which overrides `Hybrid`).

### What Gets Masked Automatically

In **Settings → Mesh & Sync** (under Privacy), choose which personal data categories to mask before cloud requests:

- Email addresses
- Phone numbers
- Payment card numbers
- Bank IBAN numbers
- National ID numbers
- **Custom Sensitive Terms:** Add project codenames, client names, or private identifiers you never want sent to a cloud model. (Aura automatically checks that you do not accidentally put real passwords or API keys in this list.)
- **Optional Local Entity Detection:** Turn on local named-entity scrubbing for extra coverage beyond pattern matching.

Test how masking behaves on sample text anytime from the terminal:

```bash
aura privacy status
aura privacy test-scrub --text "Reach me at alice@example.com or +1-555-0100"
```

## Pairing Local AI Models with Cloud Models

You can run a local model server such as **Ollama**, **llama.cpp**, or **vLLM** on your computer or home network and combine it with cloud models in **Settings → Models & Budget**:

1. Click **Connect Provider**, pick **Local Ollama** (or **Custom Endpoint**), enter your local server address (for example `http://127.0.0.1:11434/v1`), and select your local model.
2. Under **Adaptive Routing**, set your local model as your **Edge / Local** route and turn on **Offline Fallback**.
3. For especially private personas (such as health notes, finances, or a personal journal), set that persona's privacy mode to **Local Only** in **Settings → Personas**.

With this setup, private personas never leave your local network, simple everyday tasks can stay fast and free on your local hardware, and if your internet connection drops, Aura automatically falls back to your local model.

## Aura Astral Privacy Shield & 100% Local Screen Control

When using **Aura Astral** live screen guidance or Co-Pilot, Aura applies two additional hardware-local protections before any pixels leave your device:

- **Pre-Encode Privacy Shield:** Password managers (`1Password`, `Bitwarden`, `KeePassXC`, Apple Passwords / Keychain Access, Windows Credential Manager, `gnome-keyring`), incognito/private browser windows, password input fields, non-allowlisted windows, and owner-chosen private apps are painted solid black directly in the raw capture buffer *before* PNG/JPEG encoding. Visually grounded clicks targeting any masked region are rejected automatically.
- **Session-Wide `100% Local` Lock:** Choosing the **100% Local** preset in **Settings → This Device → Aura Astral** enforces local-only egress across the entire session (reasoning model, voice/vision transport, and local visual grounder). Local/homelab endpoints reject cloud metadata IPs, public IPs, redirects, and `unix://` sockets, and never silently fall back to cloud providers.

## Home Assistant & Smart Home Control

Connect Aura to your self-hosted **Home Assistant** server with zero restart ([Smart Home Guide](/guides/smart-home), `aura home`, or `/smart-home`):

- **Four-Choice Permissions & Immutable Floors:** Every discovered device starts as **Not at all** (invisible to AI prompts, tools, and room tiles). Cameras stay permanently locked to **Not at all**. Locks, alarms, sirens, security covers, valves, water heaters, and unknown domains can never be downgraded to **May switch** or automated by rules.
- **Prompt-Injection & 2-Minute L0 Approvals:** Security-critical actions (`home.security-actuate`, `ambient.actuate-critical`) are statically pinned owner-only with 2-minute approval expiry and fresh biometric/Passkey proof. Any conversation carrying untrusted content cannot actuate even **May switch** lights without fresh owner approval.
- **Local Rules & Physical Overrides:** Unified rules run locally with offline NOAA sunrise/sunset calculations, durable restart-safe duration timers, automatic wall-switch override cooldowns via Home Assistant event context correlation, and a persistent loop circuit breaker.

## Ambient Sensors & Home Nodes

If you use room sensors or local IoT nodes, configure them in **Settings → Devices & Nodes** (or `aura ambient`):

- **Approve Every Sensor Node:** New nodes cannot publish events or trigger actions until you explicitly approve them (`aura ambient nodes-approve`).
- **Lightweight Local Rules:** Handle frequent sensor updates using simple local rules—so routine motion or temperature readings never waste AI tokens. Only events that match your escalation rules wake up the assistant, within hourly rate limits.
- **Safety-Bounded Actions:** Physical actions use short automatic time limits, and safety-critical actions always require your explicit approval.

## Approval-Gated Purchases

If you enable shopping or booking assistance under **Settings → Security & Governance** (managed via `aura purchases`), Aura enforces strict financial boundaries:

- **Fresh Approval Every Time:** Every single purchase requires your fresh Passkey or biometric approval—never standing grants and never automatic Action Reviewer approvals.
- **Single-Use Virtual Cards:** Uses exact-amount, merchant-locked single-use virtual cards on the host side so your real card number never enters chat history or AI prompts.
- **Spend Limits & Receipts:** Enforces strict spending caps and stores a verifiable receipt for every purchase.

## Consent-First Meetings & Zero-Disk Audio

Aura's Meetings feature ([Meetings Guide](/guides/meetings)) applies strict local-first and isolation guarantees:

- **Zero-Disk Audio:** Retaining raw meeting audio is unconditionally forbidden across configuration, API, and database schema. In-memory audio buffers are zeroed immediately after transcription and swept within 60 seconds.
- **Fail-Closed Private Mode:** Private meetings verify that both a local speech provider and a local AI model are ready *before* listening begins—never silently falling back to cloud services.
- **Total Taint Isolation:** Every transcript segment and calendar field is fenced inside nonced data blocks with zero tools enabled. Nothing spoken in a meeting can trigger tools or auto-write into clean Memory.
- **Exact Follow-Up Approval & Honest Erasure:** External follow-up drafts require fresh biometric approval bound to the exact payload digest, and deleting a meeting cascades across transcripts, notes, linked memory, and device usage logs.
