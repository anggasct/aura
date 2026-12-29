# Installation

Aura runs as a single self-contained program that includes its own local database and built-in Web App. You do not need to install a separate database server or web server.

You can install Aura using a prebuilt release, the Linux installer script, Docker Compose, or by building from source.

## System Requirements

- **Aura Server:** Linux (`amd64` or `arm64`) or macOS (`amd64` or `arm64`).
- **Desktop App:** macOS, Linux, or Windows — see [Desktop App](/clients/desktop).
- **Mobile App:** Android 8.0+ or iOS — see [Mobile App](/clients/mobile).
- **Optional Linux Sandboxing:** If you plan to let Aura run shell commands, execute code, or control a headless browser, Linux provides full operating-system sandboxing (Landlock, seccomp, and cgroups v2). macOS and Windows can run Aura's core assistant features without those Linux-only sandboxes. File tools on the server itself are also Linux only: see [Operating System Sandboxing](/reference/security#operating-system-sandboxing-linux-vs-macos-windows).

## Option 1: One-Command Install & Built-In `aura update` on Linux (Recommended)

On Linux, install Aura as a hardened `systemd` user service **without cloning the repository**—no YAML configuration file required:

```bash
# First-time install (downloads the latest release or rolling server-latest preview)
curl -fsSL https://raw.githubusercontent.com/anggasct/aura/main/scripts/install-aura-server.sh | bash
```

Once installed, use Aura's built-in updater anytime—no `curl` command to remember:

```bash
# Check if a newer release is available without modifying files
aura update --check

# Download, verify SHA-256, swap atomically, and restart aura.service (auto-rolls back if health fails)
aura update

# Roll back to the previous installed binary
aura update --rollback

# Pin a specific release tag (or rolling preview)
aura update --version server-latest
```

What the installer and `aura update` do automatically:
- Download the Linux `amd64`/`arm64` archive from GitHub Releases and verify its **SHA-256** checksum (failing closed on mismatch) plus verify the staged binary runs cleanly before replacing anything.
- Back up your existing binary (`aura.bak.<sha>`, retaining the last 3 versions), swap atomically, preserve your SQLite database and settings, and **roll back automatically** if the `/readyz` readiness probe fails after restart.
- On initial install, write and enable a hardened `systemd --user` unit (`aura.service`), check `loginctl enable-linger`, automatically provision the SHA-256-verified **Browser Automation** (`aura browser install`) and **Code Interpreter** (`aura interpreter install all`) runtimes plus an initial verified backup (`aura storage backup`), and print your one-time **Setup Card** (plus an `ssh -L` hint when run over SSH) if the server has not been claimed yet. Pass `--minimal` to skip automatic runtime downloads on constrained or air-gapped hosts.

Optional installer flags (when installing from a local binary, skipping runtime downloads, or rolling back before `aura` is on `PATH`):

```bash
# Install without automatic Browser & Code Interpreter runtime downloads
curl -fsSL https://raw.githubusercontent.com/anggasct/aura/main/scripts/install-aura-server.sh | bash -s -- --minimal

# Install from a binary you already downloaded or built locally
bash scripts/install-aura-server.sh --binary ./dist/aura-linux-amd64

# Roll back via the installer script
curl -fsSL https://raw.githubusercontent.com/anggasct/aura/main/scripts/install-aura-server.sh | bash -s -- --rollback
```

If you cloned the repository and want to build and install from source in one step:

```bash
make install
```

To update a remote Linux server later (with automatic rollback if the new version fails its health check):

```bash
make deploy-station DEPLOY_HOST=station DEPLOY_PROFILE=native-linux

# Roll back to the previous version if needed
make rollback-station DEPLOY_HOST=station
```

## Option 2: Download a Release Binary

Prebuilt releases are published for Linux (`amd64`, `arm64`) and macOS (`amd64`, `arm64`), along with optional connector plugins, SHA-256 checksums, and signatures.

Verify the downloaded archive before extracting it:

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

Move the `aura` binary somewhere on your `PATH` (for example `/usr/local/bin/aura` or `~/.local/bin/aura`), then head to the [Quickstart](/getting-started/quickstart).

## Option 3: Docker & Docker Compose

If you prefer containers, Aura includes a `Dockerfile` and a ready-to-use `deploy/compose.yaml` file. The Compose setup mounts a starter `aura.yaml` file, automatically runs database upgrades before starting the server, and stores your persistent data in a Docker volume.

```bash
# Generate a minimal starter config file mounted by deploy/compose.yaml
aura config init --profile minimal --out aura.yaml

docker build -t aura:local .

export AURA_IMAGE=aura:local
docker compose -f deploy/compose.yaml up -d
```

After starting the container, finish setting up your AI providers, secrets, and channels inside the Web App—you do not need to edit `aura.yaml` by hand. Check that the container is healthy:

```bash
aura status --probe live
```

## Option 4: Build from Source

To build Aura yourself, install Go `1.26.12` or newer and Node.js `22` or newer (`npm`, used to build the embedded Web Workspace), then clone the repository and build:

```bash
git clone https://github.com/anggasct/aura.git
cd aura
make build
./aura version
```

### Built-In Capabilities & Optional Restricted Profiles

By default, `make build` (as well as GoReleaser, Server Release, and Desktop sidecar builds) compiles **all capabilities supported by your operating system** with zero CGO dependencies:

- **Linux (`native-linux`, default):** Compiles all 10 built-in capabilities—Web Search, Web Reading, Read/Edit Project Files, Sandboxed Terminal Commands (plus Git, LSP, Skills, and Code Mode), Sandboxed Code Interpreter, Headless Browser Automation, Desktop Control, Pure-Go Matrix E2EE, and Pure-Go Discord Voice Channel (`github.com/pion/opus`). Every capability available on your host is **enabled automatically on first install** and can be toggled anytime in **Settings → Security & Reviewer** (Web, Desktop, or Mobile).
- **macOS & Windows (`core`, default):** Compiles cross-platform capabilities (Web Search and Web Reading) automatically.

If you want a deliberately restricted binary on Linux, pass `PROFILE` and `CAPABILITIES` explicitly:

| Profile | What It Includes | Best For |
| --- | --- | --- |
| `native-linux` (Linux default) | All 10 built-in capabilities, including sandboxed shell, code runner, browser, desktop, Matrix E2EE, and Pure-Go Discord Voice | Standard Linux home servers and workstations |
| `core` (macOS/Windows default) | Chat, memory, knowledge base, channels, workflows, web search/reading, and connectors | Cross-platform or restricted installs without local shell/browser |
| `exec-linux` | Sandboxed shell commands, local file tools, and the Python/JS/Go code runner | Restricted coding/scripting hosts on Linux |
| `browser-linux` | Headless Chromium web browsing and optional virtual desktop control | Restricted web-automation hosts on Linux |

Build examples:

```bash
# Default full-capability build (CGO_ENABLED=0, pure Go)
make build

# Optional restricted Linux build
make build PROFILE=exec-linux CAPABILITIES=exec-linux,code-interpreter

# Optional CGO libopus build for Discord Voice (only if you prefer system libopus over pure-Go Opus)
make build-voice-native
```

### Installing Optional Local Runtimes

If you enabled the code runner or headless browser on Linux, install their pinned runtimes once:

```bash
# View or install pinned code runner runtimes (python, javascript, go) — downloads & SHA-256 verifies automatically
aura interpreter list
aura interpreter install all
# Or install a single runtime (add --archive /path/to/archive.tar.gz for offline/air-gapped hosts)
aura interpreter install python

# Install and check the headless browser (also available 1-click in Operations → Health → Station Runtimes & Backup)
aura browser install
aura browser status
```

### Installing Connector Plugins (Gmail, GitHub, Google Workspace, CalDAV/CardDAV)

You can build and install Aura's official connector plugins so Aura can work with your email, calendars, contacts, Drive, Sheets, Tasks, or GitHub:

```bash
make plugin-gmail
make plugin-github
make plugins-google   # Calendar, Sheets, Drive, Contacts, Tasks
make plugins-dav      # CalDAV and CardDAV
```

Every plugin starts quarantined until you review and approve it:

```bash
aura plugin install ./dist/plugins/github
aura plugin review github
aura plugin approve github --digest <digest-prefix>
```

## Running Aura as a System Service on Linux (`systemd`)

If you prefer a dedicated system account instead of a user service:

1. Create an `aura` user and data directory, then copy the binary into place:

```bash
sudo useradd --system --home-dir /var/lib/aura --shell /usr/sbin/nologin aura
sudo install -d -o aura -g aura -m 0750 /var/lib/aura/data
sudo install -d -o root -g aura -m 0750 /etc/aura /etc/aura/secrets /etc/aura/workflows
sudo install -m 0755 ./aura /usr/local/bin/aura
```

2. Create a minimal starter config file so the service uses `/var/lib/aura/data` as its data folder (you will configure AI providers, secrets, and channels inside the Web App after starting—no manual YAML editing required):

```bash
sudo aura config init --profile minimal --out /etc/aura/aura.yaml
sudo chown root:aura /etc/aura/aura.yaml
sudo chmod 0640 /etc/aura/aura.yaml
sudo -u aura aura config check --config /etc/aura/aura.yaml
```

3. Create `/etc/systemd/system/aura.service`:

```ini
[Unit]
Description=Aura Personal AI Assistant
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
ReadWritePaths=/var/lib/aura/data
Delegate=yes

[Install]
WantedBy=multi-user.target
```

::: tip Why `Delegate=yes` matters on Linux
`Delegate=yes` allows Aura to apply Linux resource limits (memory and process caps) when running sandboxed shell commands, code, or a headless browser. If you attach folders outside `/var/lib/aura/data` to your Projects, include those folder paths in `ReadWritePaths` as well.
:::

4. Enable and start the service:

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now aura
sudo -u aura aura status --config /etc/aura/aura.yaml
```

Next step: follow the [Quickstart](/getting-started/quickstart) to claim your server and start chatting.
