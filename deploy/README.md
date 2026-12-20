# Server Install & Atomic Remote Deploy

This directory holds Aura's production deployment assets (`compose.yaml`, `aura.yaml`, `aura.example.yaml`, `apparmor/`) and documents the one-command scripts under `scripts/` for Linux `systemd --user` servers.

## 1. First-Time (and Idempotent) Server Install

Run `scripts/install-aura-server.sh` on the target Linux host to install Aura as a hardened `systemd --user` service.

### From an Official GitHub Release (SHA-256 Verified)

```bash
bash scripts/install-aura-server.sh --version latest
# or pin an explicit release tag:
bash scripts/install-aura-server.sh --version v0.5.0
```

The installer:
- Auto-detects Linux `amd64` or `arm64`.
- Downloads the release checksum manifest (`SHA256SUMS.txt` or `checksums.txt`) and the matching Linux archive/binary, **failing closed** on any SHA-256 mismatch.
- Smoke-tests the staged binary (`aura version`) and installs it atomically to `${AURA_BIN_DIR:-$HOME/.local/bin}/aura` (`0755`).
- Preserves any existing `${AURA_CONFIG:-$HOME/.config/aura/aura.yaml}` (never overwrites config or secrets), or generates a minimal starter config if absent.
- Writes a hardened user unit at `~/.config/systemd/user/aura.service` with `Delegate=yes` (required for cgroup v2 / Landlock self-leaf sandboxing), `Restart=on-failure`, `RestartSec=3`, `UMask=0077`, and `LimitNOFILE=65536`.
- Reloads `systemd --user`, enables and restarts `aura.service`, and waits for `aura status --probe ready`.

> **Sandbox & AppArmor note (Ubuntu 24.04+):** On hosts with `kernel.apparmor_restrict_unprivileged_userns = 1`, install the AppArmor profile at `deploy/apparmor/aura-browser-launcher` so Aura's unprivileged user-namespace sandboxing (`shellexec`, `code_execute`, browser) can transition cleanly on `execve`. `NoNewPrivileges=yes` is intentionally omitted from the parent `systemd --user` unit because it blocks that AppArmor profile transition; Aura sets `PR_SET_NO_NEW_PRIVS` inside each sandboxed child process *after* entering its user namespace.

### From a Local Prebuilt Binary

```bash
bash scripts/install-aura-server.sh --binary ./dist/aura-linux-amd64
```

### Dry Run

Preview every path and the rendered `aura.service` unit without modifying the host:

```bash
bash scripts/install-aura-server.sh --binary ./dist/aura-linux-amd64 --dry-run
```

> **Tip (boot persistence):** On a headless Linux server, enable systemd lingering once so user services start on boot and stay running after SSH logout:
>
> ```bash
> sudo loginctl enable-linger "$USER"
> ```

---

## 2. One-Command Atomic Remote Update & Automatic Rollback

From your workstation (with SSH access to the server, default alias `station`), deploy a fresh build atomically with:

```bash
make deploy-station
```

Or invoke `scripts/deploy-station.sh` directly with custom options:

```bash
# Default: builds current working tree with profile=native-linux for station's arch
bash scripts/deploy-station.sh

# Target a specific host, capability profile, or git ref
bash scripts/deploy-station.sh --host my-server --profile exec --ref v0.5.0

# Deploy a prebuilt binary without invoking go build
bash scripts/deploy-station.sh --host station --binary ./dist/aura-linux-amd64

# Preview all steps without touching the remote host
bash scripts/deploy-station.sh --host station --dry-run
```

### Supported Profiles

| Flag value | Canonical `buildProfile` |
| --- | --- |
| `native-linux` (default) | `native-linux` |
| `core` | `core` |
| `exec` / `exec-linux` | `exec-linux` |
| `browser` / `browser-linux` | `browser-linux` |

### What Happens During Deploy

1. **Remote platform detection:** Detects remote `linux/amd64` or `linux/arm64` over SSH.
2. **Clean static build:** Compiles `CGO_ENABLED=0 -trimpath` with canonical `ldflags` (`version`, `commit`, `date`, `buildProfile`, `buildCapabilities`).
3. **Staged upload & fail-closed SHA-256 check:** Uploads to `~/.local/bin/aura.new`, verifies the remote SHA-256 matches the local digest, and runs `~/.local/bin/aura.new version` before touching the live binary.
4. **Backup & pruning:** Copies the existing live binary to `~/.local/bin/aura.bak.<old-sha>` and keeps only the latest 3 backups (configurable via `--keep-backups`).
5. **Atomic swap & readiness gate:** Atomically replaces `~/.local/bin/aura` (`mv -f`), runs `systemctl --user restart aura.service`, and polls `systemctl --user is-active` + `aura status --probe ready` for up to 20s (`--ready-timeout`).
6. **Automatic rollback on failure:** If restart or readiness fails, prints the last 40 `journalctl --user -u aura.service` lines, atomically restores `~/.local/bin/aura.bak.<old-sha>`, restarts `aura.service`, verifies the restored binary is healthy, and exits non-zero.

### Manual Rollback

To immediately restore the most recent backup on the remote host:

```bash
make rollback-station
# or:
bash scripts/deploy-station.sh --host station --rollback
```

### Troubleshooting

Inspect live service status and logs on the server:

```bash
ssh station 'systemctl --user status aura.service --no-pager'
ssh station 'journalctl --user -u aura.service -n 50 --no-pager'
ssh station '~/.local/bin/aura status --config ~/.config/aura/aura.yaml --probe ready'
```
