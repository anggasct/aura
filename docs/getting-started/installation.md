# Installation

Aura ships as a single static Go binary (`CGO_ENABLED=0` for standard builds) with embedded SQLite storage and an embedded Web Workspace SPA. You can build Aura from source with an explicit capability profile, install a prebuilt release binary, or run it in a container or `systemd` service.

## Requirements

- **OS & Architecture:** Linux (`amd64`, `arm64`) or macOS (`amd64`, `arm64`) for the daemon; macOS, Linux, or Windows for the [Desktop App](/clients/desktop); Android (API 26+) or iOS for the [Mobile App](/clients/mobile).
- **Building from source:** Go toolchain matching `go.mod` (`go 1.26.12` or newer).
- **Full kernel containment (recommended for shell/code/browser execution):** Linux kernel with Landlock LSM, seccomp-BPF, and cgroup v2 (`pids` and `memory` controllers).

## Building from Source

Clone the repository and build the default `core` profile:

```bash
git clone https://github.com/anggasct/aura.git
cd aura
make build
./aura version
```

### Capability Profiles

Aura compiles capabilities explicitly into the binary via `PROFILE` and `CAPABILITIES` ldflags so you can keep a minimal attack surface on hosts that do not need shell execution or headless browsing.

| Profile | Compiled Capabilities Available | Target Use Case |
| --- | --- | --- |
| `core` (default) | `public-web`, `provider-search` | Chat, memory, knowledge base, channels, workflows, MCP, and remote connectors without local shell/browser execution |
| `exec-linux` | `core` + `exec-linux`, `code-interpreter`, `workspace-read`, `workspace-write` | Linux host with Landlock/seccomp/cgroup contained shell execution and pinned code interpreter runtimes |
| `browser-linux` | `core` + `browser-linux`, `desktop-linux` | Linux host running pinned headless Chromium and virtual/opt-in desktop GUI automation |
| `native-linux` | All capabilities above + `voice-native`, `matrix-native` | Full-featured Linux host including native Opus voice and native Matrix E2EE |

Examples:

```bash
# Default core profile (no shell, interpreter, or browser compiled in)
make build

# Linux build with contained shell execution and code interpreter
make build PROFILE=exec-linux CAPABILITIES=exec-linux,code-interpreter

# Linux build with headless browser support
make build PROFILE=browser-linux CAPABILITIES=browser-linux

# Cross-compile standard release targets (linux/amd64, linux/arm64, darwin/amd64, darwin/arm64)
make build-all
```

To build with native voice (requires CGO and Opus development libraries on Linux):

```bash
make build-voice-native
```

### Optional Runtime Installs

When running `exec-linux`, `browser-linux`, or `native-linux` profiles, install pinned runtimes explicitly:

```bash
# Inspect and install pinned code interpreter runtimes (python, javascript, go)
aura interpreter list
aura interpreter install python --archive /path/to/pinned-archive.tar.gz

# Install and verify the pinned headless browser runtime
aura browser install
aura browser status
```

### Building First-Party Connector Plugins

Aura ships first-party out-of-process connector plugins under `plugins/`:

```bash
# Build individual connector plugins into dist/plugins/<name>/
make plugin-gmail
make plugin-github
make plugins-google   # google-calendar, google-sheets, google-drive, google-contacts, google-tasks
make plugins-dav      # caldav, carddav
```

Install, review, and approve a built plugin with:

```bash
aura plugin install ./dist/plugins/github
aura plugin review github
aura plugin approve github --digest <digest-prefix>
```

## Release Binaries

Tagged releases are built with GoReleaser (`.goreleaser.yaml`) for `linux/amd64`, `linux/arm64`, `darwin/amd64`, and `darwin/arm64` using the `core` profile, alongside separate archives for each first-party connector plugin (`aura-plugin-*`), SHA-256 `checksums.txt`, SPDX/CycloneDX SBOMs, and keyless Cosign signatures (`checksums.txt.sig` and `checksums.txt.pem`).

Verify a release checksum archive before extracting:

```bash
cosign verify-blob \
  --signature checksums.txt.sig \
  --certificate checksums.txt.pem \
  --certificate-identity-regexp '^https://github\.com/anggasct/aura/' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' \
  checksums.txt

sha256sum -c checksums.txt --ignore-missing
tar -xzf aura_<version>_linux_amd64.tar.gz
```

## Docker & Docker Compose

Aura provides a minimal distroless container image (`Dockerfile`, running as non-root `65532:65532`) and a hardened Compose stack (`deploy/compose.yaml`) that runs `aura storage upgrade` in a network-isolated init container before starting `aura server`.

```bash
# Build a multi-arch or local image after building binaries into the target layout
docker build -t aura:local .

# Start using deploy/compose.yaml
export AURA_IMAGE=aura:local
docker compose -f deploy/compose.yaml up -d
```

The Compose stack mounts `/var/lib/aura` for persistent storage, mounts `aura.yaml` read-only at `/etc/aura/aura.yaml`, drops all Linux capabilities (`cap_drop: [ALL]`), enables `read_only: true` with `no-new-privileges:true`, and checks liveness with:

```bash
aura status --probe live
```

## Linux `systemd` Service Setup

### One-Command User Service Install & Atomic Remote Updates

For self-hosted Linux servers running Aura under a non-root user account (`~/.local/bin/aura`, `~/.config/aura/aura.yaml`, and `systemctl --user`), Aura ships two production scripts:

```bash
# First-time or idempotent install on the Linux host (SHA-256 verified)
bash scripts/install-aura-server.sh --version latest
# or from a prebuilt binary:
bash scripts/install-aura-server.sh --binary ./dist/aura-linux-amd64

# One-command atomic remote update with automatic rollback on readiness failure
make deploy-station DEPLOY_HOST=station DEPLOY_PROFILE=native-linux

# Manual rollback to the latest backup
make rollback-station DEPLOY_HOST=station
```

Both scripts configure `Delegate=yes` for cgroup v2 containment, preserve existing configs/secrets, verify SHA-256 checksums before swapping binaries, and verify `aura status --probe ready`. See `deploy/README.md` for all flags, dry-run options, and backup pruning details.

### Manual System-Wide Service Setup

For a bare-metal or VM Linux installation using a dedicated system user:

1. Create a dedicated system user and separate non-nested data and workspace directories:

```bash
sudo useradd --system --home-dir /var/lib/aura --shell /usr/sbin/nologin aura
sudo install -d -o aura -g aura -m 0750 /var/lib/aura/data /var/lib/aura/workspace
sudo install -d -o root -g aura -m 0750 /etc/aura /etc/aura/secrets /etc/aura/workflows
sudo install -m 0755 ./aura /usr/local/bin/aura
```

2. Generate or copy a starter configuration (see [Configuration](/guides/configuration) and `deploy/aura.example.yaml`):

```bash
sudo aura config init --profile minimal --out /etc/aura/aura.yaml
sudo chown root:aura /etc/aura/aura.yaml
sudo chmod 0640 /etc/aura/aura.yaml
```

3. Store secrets in `/etc/aura/secrets` (or an environment file readable only by `aura`) and validate the config:

```bash
sudo -u aura aura config check --config /etc/aura/aura.yaml
```

4. Create `/etc/systemd/system/aura.service`:

```ini
[Unit]
Description=Aura Personal AI Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=aura
Group=aura
EnvironmentFile=-/etc/aura/aura.env
ExecStartPre=/usr/local/bin/aura storage upgrade --config /etc/aura/aura.yaml
ExecStart=/usr/local/bin/aura server --config /etc/aura/aura.yaml
Restart=on-failure
RestartSec=5s
TimeoutStopSec=40s
NoNewPrivileges=true
PrivateTmp=true
ProtectSystem=strict
ProtectHome=true
ReadWritePaths=/var/lib/aura/data /var/lib/aura/workspace
Delegate=yes

[Install]
WantedBy=multi-user.target
```

::: tip cgroup v2 delegation on Linux
Setting `Delegate=yes` in the `systemd` unit delegates a writable cgroup v2 subtree to the service when using Linux sandbox containment (`exec-linux`, `browser-linux`, `native-linux`).
:::

5. Enable and start the service:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now aura
sudo -u aura aura status --config /etc/aura/aura.yaml
```
