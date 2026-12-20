---
layout: home

hero:
  name: Aura
  text: Self-Hosted Personal AI Agent
  tagline: Single Go binary, SQLite durable runtime, unified web & native clients, and a security-first ToolBroker you control on your own hardware.
  image:
    src: /logo.svg
    alt: Aura logo
  actions:
    - theme: brand
      text: Quickstart
      link: /getting-started/quickstart
    - theme: alt
      text: Installation
      link: /getting-started/installation
    - theme: alt
      text: Architecture
      link: /architecture/overview

features:
  - title: Single Go Binary & SQLite Durable Runtime
    details: Pure Go (CGO_ENABLED=0 by default) backed by embedded SQLite with crash-safe turns, replayable event logs, session checkpoints, and verified online backups.
  - title: Security-First ToolBroker
    details: Every tool invocation passes through one central broker enforcing trust labels, cryptographic approval grants, secret redaction, an Effect Journal, and Linux Landlock/seccomp/cgroup containment.
  - title: Embedded Web Workspace
    details: Zero-YAML setup wizard, passwordless WebAuthn Passkey and Ed25519 HttpOnly cookie sessions, real-time chat, Command Center, interactive A2UI/MCP canvas, Coding Workbench, and Operations Hub served from one listener.
  - title: Thin Tauri v2 Desktop App
    details: Native macOS, Linux, and Windows shell with OS Keychain storage, SHA-256 verified sidecar supervision, Local/Remote/Hybrid Mesh modes, system tray, global summon hotkey, and Panic Kill-Switch.
  - title: Native Android & iOS Mobile App
    details: Kotlin Multiplatform and Compose Multiplatform client with hardware-backed biometric approvals, offline-first SQLCipher encrypted cache, Talk Mode, and paired phone node capabilities.
  - title: E2EE Multi-Node Mesh & Device Nodes
    details: End-to-end encrypted state replication (mesh-envelope.v1) with single-leader fencing leases, standby failover safety, and paired phone/desktop device nodes.
---

## Why Aura

Aura is built for people who want a capable, long-running personal AI assistant without surrendering their data, credentials, or execution boundaries to a third-party cloud service:

- **Zero external infrastructure required** — run one static binary with SQLite on a home server, VPS, or desktop.
- **Explicit capability profiles** — compile only the capabilities you need (`core`, `exec-linux`, `browser-linux`, `native-linux`) and enforce fail-closed OS containment on Linux.
- **Zero-YAML or GitOps configuration** — onboard from your browser in minutes through the Setup Wizard and Control Plane, or lock the daemon to declarative YAML with `config_mode: gitops_locked`.
- **Multi-channel reach** — talk to your personas across the embedded Web Workspace, Desktop App, Mobile App, Terminal (`aura chat`), Discord, Telegram, Slack, Email, Matrix, HTTP Chat API, and MCP.

## Next Steps

- [Install Aura](/getting-started/installation) from source, release binaries, Docker Compose, or systemd.
- Follow the [Quickstart](/getting-started/quickstart) to complete first-run setup and pair your devices.
- Explore the [System Architecture](/architecture/overview) and [Security Model](/reference/security).
