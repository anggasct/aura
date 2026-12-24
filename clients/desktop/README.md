# Aura Desktop (Thin Tauri v2 Shell)

Thin cross-platform Tauri v2 desktop shell for macOS, Linux, and Windows wrapping the unified `web/workspace/dist` SPA bundle with zero duplicated UI screens.

## Architecture & Security Boundaries

- **Zero-Secret WebView (`src/keychain.rs`, `src/transport.rs`):** All bearer credentials (`aura_dev_*`), Ed25519 device signing seeds, and pinned server fingerprints live exclusively in the OS Keychain (`keyring`: macOS Keychain, Linux Secret Service, Windows Credential Manager). Rust proxies HTTP (`api_request`) and multiplexed WebSockets (`ws_connect`, `ws_send_text`, `ws_send_binary`, `ws_close`) while attaching `Authorization: Bearer` headers directly from Keychain.
- **Pinned Server Identity (`src/transport.rs`):** Every remote pairing and profile connection verifies the server's Ed25519 identity proof (`GET /v1/app/identity?nonce=...`) and pinned SHA-256 fingerprint fail-closed.
- **Least-Privilege Capability ACL (`src-tauri/capabilities/default.json`):** Allows only scoped window/event/dialog/notification/global-shortcut/updater permissions and custom Aura IPC commands. Zero `shell:*`, zero `fs:*`, zero `http:*`, and zero wildcards.
- **Triple Connection Mode (`src/profiles.rs`, `src/daemon.rs`, `src/mesh.rs`):**
  1. **Local Engine Mode:** Verifies bundled `aura` sidecar SHA-256 before spawn, binds strictly to `127.0.0.1:<port>`, performs first-run loopback setup claim into OS Keychain, switches workspace folders (`tools.workspace.root`), caps crash loops (3 restarts in 60s -> `--safe-mode` recovery), and terminates child process groups cleanly (`SIGTERM` -> 5s grace -> `SIGKILL` on Unix; Job Object on Windows).
  2. **Remote Server Mode:** Connects over HTTPS/WSS to a 24/7 Aura instance via QR/Setup-Code pairing with pinned Ed25519 fingerprint verification.
  3. **Hybrid Sync Mode:** Runs the local daemon strictly as `mesh.role = "standby"` (`mesh-envelope.v1`, `allow_leader_lease: false`) synced with a remote 24/7 primary without acquiring the leader lease or double-firing cron/proactive/external effects.
- **Honest Containment Reporting (`src/daemon.rs`):** Reports `"linux-sandbox"` on Linux and `"core-limited"` on macOS/Windows (`Core Profile — Host-OS Sandbox Limited; Full Landlock Isolation on Linux`).
- **Native Desktop Craft (`src/tray.rs`, `src/desktop_ops.rs`, `src/updater.rs`):** System tray with live badge and Panic Kill-Switch (`desktop.control.abort`), global quick-summon hotkey (`Cmd+Shift+Space` / `Ctrl+Shift+Space`), non-auto-approving deep-link OS notifications, native folder picker/reveal, and HTTPS-only Ed25519-signed auto-updates requiring explicit operator confirmation.

## Local Development & Verification

```bash
cargo fmt --all --check --manifest-path clients/desktop/Cargo.toml
cargo clippy --manifest-path clients/desktop/Cargo.toml --workspace --all-targets -- -D warnings
cargo test --manifest-path clients/desktop/Cargo.toml --workspace
```

For full desktop packaging once `web/workspace` is built and the platform `aura` binary is staged under `src-tauri/binaries/aura-<target-triple>` (with its digest in `AURA_SIDECAR_SHA256` or `src-tauri/binaries/aura.sha256`):

```bash
npm --prefix clients/desktop ci
npm --prefix clients/desktop run build:debug
```
