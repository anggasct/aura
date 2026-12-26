# Desktop App

The Aura Desktop App is a native application for **macOS**, **Linux**, and **Windows**. It gives you the full Aura workspace in a fast desktop window—including rich chat rendering (aligned tables with Copy/CSV, syntax-highlighted code, color-coded diffs, callouts, local LaTeX math, and Mermaid diagrams), adds system tray access and a global quick-summon hotkey, stores credentials in your operating system's keychain, and can let your main Aura server work safely on local folders on your computer.

## Installers & Updates

Aura Desktop is packaged as native installers for each platform:

| Platform | Installer Formats | Credential Storage |
| --- | --- | --- |
| **macOS** | `.dmg` / `.app` | macOS Keychain |
| **Windows** | `.exe` and `.msi` | Windows Credential Manager |
| **Linux** | AppImage, `.deb`, and `.rpm` | Linux Secret Service keyring |

Built-in updates are cryptographically signed over HTTPS and always ask for your confirmation before installing.

- **Local Engine Profiles:** Because the local Aura server is bundled and digest-pinned inside Aura Desktop, **Settings → System → Operations & Runtime** directs you to **Desktop Updates** so the desktop shell and local server update together safely. When you apply a setting that restarts Aura (`Save & Restart`), the local sidecar exits cleanly with code `75` and Aura Desktop restarts it immediately on the exact same loopback port with a fresh local IPC channel—never counting requested restarts as crashes or triggering Safe Mode.
- **Remote Server Profiles:** When connected to a self-hosted Linux `systemd --user` server, you can trigger 1-tap signed server updates and rollbacks directly from **Settings → System → Operations & Runtime** using Aura Desktop's native OS confirmation dialog. Aura Desktop also sends its client platform and version headers on every HTTP and WebSocket request for smooth server compatibility checks.

## First-Time Setup & Connection Modes

On a clean start without any saved profiles, Aura Desktop asks **"Where should Aura live?"**:

- **On this computer** *(Works while the Aura app is open)*: Automatically creates a local profile on a fixed loopback port with a private default workspace folder, starts the bundled local Aura engine, claims ownership silently using your OS keychain (no terminal link or passkey needed), and opens Step 2 of the 4-step setup wizard to connect and verify your AI. When you reopen Aura Desktop later, it starts your local Aura engine automatically—and if another program took the saved port, Aura Desktop picks a new free loopback port and updates the profile address while keeping your pinned server fingerprint intact.
- **I already have Aura**: Opens the **Other Auras** connection screen to switch between saved Auras or connect a remote Aura with two-digit match-number confirmation. While an active Aura is unreachable, the screen retries automatically every 5 seconds (with **Try now**); if this computer is signed out from another device, it displays a **Signed out from elsewhere** notice with reconnect and switch-Aura actions while keeping all device credentials strictly in your OS keychain (never browser cookies or passkeys).

When verifying a local or online AI during setup, Aura Desktop supports long-running local model checks (up to 200 seconds) and immediate request cancellation when you press **Cancel**. In chat, hitting a daily or monthly spending limit displays an inline card letting you double the limit and resend your kept message in one click.

You can set up one or more profiles in the Desktop App using three connection modes:

| Mode | Best For | How It Works |
| --- | --- | --- |
| **Local Engine** | Running Aura directly on this computer | Automatically runs and manages the bundled local Aura server on your machine only (never exposed to the network). |
| **Remote Server** | Connecting to your Aura home server or VPS | Connects over HTTPS to your existing Aura server after verifying its fingerprint, redeeming the pairing code, and comparing a two-digit match number before approval. |
| **Hybrid Standby** | Having an offline-ready local copy synced with your main server | Runs a local standby copy synced over Aura's encrypted mesh. It stays strictly in standby so it never runs duplicate schedules or sends duplicate messages. |

## Device Roles & Safe Folder Access

When connecting to a remote Aura server, choose what this computer is allowed to do:

- **Companion:** Use the Desktop App as a chat and management client only; the remote server cannot access files on this computer.
- **Executor Node:** Keeps an outbound connection open to your main Aura server so you can attach specific folders from this computer to your Projects and let Aura read or edit code there with your approval.
- **Standalone Mesh:** Combines a synced local standby server with optional approved folders for remote tasks.

### Folder Safety Rules

Before you can share a folder with your Aura server, the Desktop App checks it against strict safety rules:

- You must pick an explicit existing folder (shortcuts/symlinks and relative paths are rejected).
- You cannot expose your entire drive, your whole home directory, operating-system directories, or sensitive credential folders (such as `.ssh`, `.gnupg`, `.aws`, `.kube`, `.docker`, or `.aura`).
- Each approved folder has its own label and a **Read-Only** toggle.

## System Tray, Quick-Summon Hotkey & Panic Button

- **System Tray:** Shows Aura's live status (idle, active, waiting for approval, syncing, or error) with quick shortcuts for **Summon Aura**, **Profiles & Workspaces**, **Pause / Panic Kill-Switch**, **Diagnostics**, and **Quit**.
- **Global Quick-Summon Hotkey:** Open or hide Aura from anywhere on your desktop:
  - **macOS:** `Cmd+Shift+Space`
  - **Windows & Linux:** `Ctrl+Shift+Space`
  - You can customize this shortcut in the Desktop App settings.
- **Native Confirmation Dialogs:** Approving a sensitive action or unlocking protected settings triggers a native OS confirmation prompt before your computer signs the approval.
- **Panic Kill-Switch:** Available in the system tray menu and in **Operations → Panic**. One click cancels active replies, disconnects live streams, immediately severs and pauses any active Encrypted Relay tunnel (zeroing Noise session keys in `<50ms`), notifies your server if paired, and optionally stops any local Aura server running on your computer.

## Connecting Your Phone (Phones and computers)

On **Local Engine** and **Hybrid Standby** profiles, you can pair **Aura Mobile** without opening inbound ports, setting up a domain, or running a VPN:

- Open **Settings → This Device → Phones and computers** and click **Connect your phone** (opt-in; off by default).
- Turn on Aura's encrypted connection service in one confirmation, use your own HTTPS address (verified automatically with `/v1/app/relay/check-address`), or enter a custom `wss://` relay, then scan the auto-renewing QR code (or copy the link) from your phone.
- Compare the two-digit **match number** shown on both screens before confirming. You can pause, switch modes, rename/disconnect phones, or turn off the connection anytime (Aura names any affected phones first).
- Your Local Engine stays strictly bound to `127.0.0.1` and maintains one outbound end-to-end encrypted (`Noise_NK`) tunnel. Your computer must stay awake and online while you use Aura on your phone. See the [Public Encrypted Relay guide](/guides/public-relay) for details and self-hosting instructions.

## Honest Sandbox Status Indicator

The Desktop App clearly shows what level of operating-system sandboxing your computer supports:

- **Linux:** Full Linux OS sandbox active (Landlock and seccomp isolation).
- **macOS & Windows:** Core profile active—clearly labeled in the app because macOS and Windows do not provide Linux Landlock/seccomp kernel isolation.

## Aura Astral (Live Screen Guidance & Co-Pilot)

On **Local Engine** and **Hybrid Standby** profiles, Aura Desktop includes a native cross-OS screen perception and click-through overlay engine built directly into the app—with pre-encode HiDPI password masking, `<5ms` physical mouse/keyboard override, and strict per-window command isolation.

Open **Settings → This Device → Aura Astral** to walk through OS permissions, pick allowed running apps, test overlay capture exclusion, and turn on Aura Astral in a single confirmation. See the [Aura Astral guide](/guides/aura-astral) for full platform details.
