# Desktop App

Aura Desktop (`clients/desktop/`) is a thin **Tauri v2** native application for **macOS**, **Linux**, and **Windows**. It hosts the exact same Unified Web Workspace frontend (`web/workspace/`) inside a hardened native shell while offloading credentials, sidecar lifecycle, system tray, global hotkeys, and Panic Kill-Switch to Rust.

## Native Security & OS Integration

- **OS Keychain (`OsKeyringStore`):** Device credentials and Ed25519 signing keys are stored in the native OS keyring (macOS Keychain, Linux Secret Service, Windows Credential Manager) and purged atomically when a profile is deleted.
- **Server Identity Pinning:** Remote pairing verifies the server's Ed25519 challenge signature and pins its `sha256:<64-hex>` fingerprint. Non-loopback endpoints strictly require `https://`.
- **User Presence Confirmation:** Signing an approval or configuration unlock challenge triggers a native OS confirmation dialog (`Aura Security Confirmation`) before releasing an Ed25519 signature.
- **SHA-256 Verified Sidecar Supervision:** When launching the bundled `aura` binary, the Rust supervisor verifies its compile-time SHA-256 digest before execution, binds strictly to loopback, tracks crashes within a 60-second window (3 crashes automatically require Safe Mode), and stops the sidecar cleanly on app exit.
- **Signed Updates:** Application updates verify Minisign signatures over HTTPS and enforce strictly newer semantic versions, requiring explicit operator confirmation before installation.

## Connection Modes

Desktop profiles (`profiles.json`, stored with `0600` permissions in the app config directory) support three connection modes:

| Mode | How It Works |
| --- | --- |
| `local` | Supervises the bundled `aura` sidecar bound strictly to a loopback address (`127.0.0.1`) against a validated local workspace folder |
| `remote` | Connects directly to an existing Aura server over HTTPS (for example `https://aura.example.com`) without spawning a local daemon |
| `hybrid` | Runs a local Aura sidecar strictly in **E2EE Mesh Standby** (`mesh.role: standby`, `mesh-envelope.v1`) synced with a remote primary server |

In `hybrid` mode, the desktop shell enforces single-leader fencing invariants: the standby sidecar cannot acquire the leader lease and never fires duplicate cron jobs, proactive checks, or external side effects.

## Device Roles & Workspace Allowlists

Each desktop profile is assigned a device role:

| Role | Wire Role | Behavior |
| --- | --- | --- |
| `companion` | `companion` | Standard desktop client UI; does not accept remote execution requests |
| `executor_node` | `executor` | Connects an outbound tunnel to your primary Aura server (never spawns a local `aura server`) so your primary host can run approved coding and tool tasks inside explicitly allowlisted local folders |
| `standalone_mesh` | `standalone` | Runs a local Aura daemon in `standby` mesh sync mode with optional allowlisted remote execution |

### Workspace Allowlist Guardrails

Before any folder can be exposed to an `executor_node` or `standalone_mesh` profile, Desktop validates every entry:

- Paths must be explicit, existing, absolute directories (no `~`, no `..`, no symlinks).
- Filesystem roots, the user's home directory (`HOME` / `USERPROFILE`), sensitive credential directories (`.ssh`, `.gnupg`, `.aws`, `.kube`, `.docker`, `.aura`, `.config/aura`), and OS system roots (`/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/run`, `/sbin`, `/usr/sbin`, `Windows`, `ProgramData`) are rejected.
- Each allowlisted workspace carries an `alias`, `label`, canonical `path`, and `read_only` flag.

## System Tray, Global Hotkey & Panic Kill-Switch

- **System Tray:** Displays live connection and turn state (`idle`, `active`, `approval_pending`, `mesh_sync`, `error`) with quick menu actions: **Summon Aura**, **Profiles & Workspaces**, **Pause / Panic Kill-Switch**, **Diagnostics**, and **Quit**.
- **Global Quick-Summon Hotkey:** Toggles the Aura window from anywhere on the desktop:
  - macOS default: `Cmd+Shift+Space`
  - Linux & Windows default: `Ctrl+Shift+Space`
  - Customizable via the hotkey settings command (`Cmd`, `Ctrl`, `Alt`, `Shift`, `Super`, `CmdOrCtrl`).
- **Panic Kill-Switch:** Accessible from both the system tray menu and Operations Hub (`/ops/panic`). Immediately tears down active WebSocket streams, cancels active turns, notifies the primary server when paired, and stops any supervised local daemon.

## Honest Containment Posture

Aura Desktop surfaces the host OS's real containment capabilities through `containment_profile`:

- **Linux:** `linux-sandbox` (`linux_landlock`) — *"Linux Sandbox — Landlock & Seccomp Containment Active"*
- **macOS / Windows:** `core-limited` (`host_os_core`) — *"Core Profile — Host-OS Sandbox Limited; Full Landlock Isolation on Linux"*

## Installers & Signed Auto-Updates

Tauri v2 bundles Aura Desktop with `bundle.targets: "all"` and `createUpdaterArtifacts: true`, producing native platform installers and signed updater packages alongside the bundled `aura` sidecar:

| Platform | Native Installer / Package Targets | Security & Update Verification |
| --- | --- | --- |
| **Windows** | NSIS (`.exe`) and MSI (`.msi`) | Windows Credential Manager keychain; Minisign updater signature verification |
| **macOS** | Disk Image (`.dmg`) and App Bundle (`.app`) | macOS Keychain; Minisign updater signature verification |
| **Linux** | AppImage, Debian (`.deb`), and RPM (`.rpm`) | Linux Secret Service keyring; Minisign updater signature verification; Landlock/seccomp sidecar posture |

Every update checks strictly newer semantic versions over HTTPS and requires explicit operator confirmation before applying.

## Building Desktop from Source

Prerequisites: Rust toolchain (`stable`), Node.js 22+, and on Linux the WebKitGTK / Tauri system libraries (`libwebkit2gtk-4.1-dev`, `libayatana-appindicator3-dev`, `librsvg2-dev`, `libgtk-3-dev`, `libssl-dev`, `patchelf`).

```bash
# 1. Build the embedded Web Workspace frontend
npm --prefix web/workspace ci
npm --prefix web/workspace run build

# 2. Build the Tauri desktop app
cd clients/desktop
npm install
npm run tauri -- build
```

Run Rust checks and tests:

```bash
cargo fmt --check --manifest-path clients/desktop/src-tauri/Cargo.toml
cargo clippy --manifest-path clients/desktop/src-tauri/Cargo.toml --all-targets -- -D warnings
cargo test --manifest-path clients/desktop/src-tauri/Cargo.toml
```
