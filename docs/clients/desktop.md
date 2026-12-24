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

## Connection Modes

You can set up one or more profiles in the Desktop App using three connection modes:

| Mode | Best For | How It Works |
| --- | --- | --- |
| **Local Engine** | Running Aura directly on this computer | Automatically runs and manages the bundled local Aura server on your machine only (never exposed to the network). |
| **Remote Server** | Connecting to your Aura home server or VPS | Connects over HTTPS to your existing Aura server after verifying its fingerprint and pairing code. |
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
- **Panic Kill-Switch:** Available in the system tray menu and in **Operations → Panic**. One click cancels active replies, disconnects live streams, notifies your server if paired, and stops any local Aura server running on your computer.

## Honest Sandbox Status Indicator

The Desktop App clearly shows what level of operating-system sandboxing your computer supports:

- **Linux:** Full Linux OS sandbox active (Landlock and seccomp isolation).
- **macOS & Windows:** Core profile active—clearly labeled in the app because macOS and Windows do not provide Linux Landlock/seccomp kernel isolation.

## Aura Astral (Live Screen Guidance & Co-Pilot)

On **Local Engine** and **Hybrid Standby** profiles, Aura Desktop includes a native cross-OS screen perception and click-through overlay engine built directly into the app—with pre-encode HiDPI password masking, `<5ms` physical mouse/keyboard override, and strict per-window command isolation.

Open **Settings → This Device → Aura Astral** to walk through OS permissions, pick allowed running apps, test overlay capture exclusion, and turn on Aura Astral in a single confirmation. See the [Aura Astral guide](/guides/aura-astral) for full platform details.
