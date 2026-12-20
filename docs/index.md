---
layout: home

hero:
  name: Aura
  text: Self-Hosted Personal AI Agent
  tagline: Single Go binary, in-process SQLite durable runtime, native multi-surface clients, and a security-first ToolBroker you own end to end.
  image:
    src: /logo.svg
    alt: Aura logo
  actions:
    - theme: brand
      text: Zero-YAML Quickstart
      link: /getting-started/quickstart
    - theme: alt
      text: Installation
      link: /getting-started/installation
    - theme: alt
      text: Explore Capabilities
      link: /capabilities/agent-core
    - theme: alt
      text: Architecture
      link: /architecture/overview

features:
  - title: Native Turn Harness & SQLite Durability
    details: Pure-Go modular monolith with an in-binary SQLite durable runtime—crash-safe turns, replayable event logs, adaptive Edge/Fast/Deep LLM routing, prompt caching, durable workflows, and zero external database dependencies.
    link: /capabilities/agent-core
  - title: Sandboxed Tools, Coding & Multimodal
    details: Workspace filesystem with atomic multi-edit and /rewind checkpoints, native Git and LSP, sandboxed Python/JS/Go interpreter, headless Chromium, live Talk Mode, interactive A2UI & MCP Apps Canvas, Skills, and out-of-process plugins.
    link: /capabilities/tools-and-coding
  - title: Sovereign Memory & Measured Evolution
    details: Hybrid FTS5 + semantic recall, idle sleep-time entity-relation graph and procedural playbook consolidation, local knowledge bases, signed/encrypted aura-archive.v1 portability with cryptographic forgetting, and a reversible self-improvement loop.
    link: /capabilities/memory-and-evolution
  - title: Unified Web, Desktop & Mobile Clients
    details: Embedded Web Workspace with passwordless WebAuthn Passkeys, thin Tauri v2 Desktop App (Local, Remote, and Hybrid Mesh Standby), native Android & iOS KMP/CMP app with hardware biometric approvals, plus Terminal, Discord, Telegram, Slack, Matrix, Email, and HTTP API.
    link: /clients/web-workspace
  - title: Defense-in-Depth Sovereignty & Security
    details: Central ToolBroker with prompt-injection taint tracking, Linux Landlock/seccomp/cgroup/UserNS containment, AES-256-GCM Secret Vault, signed Owner Constitution & Estate Continuity, RFC 8693 delegated grants, Action Reviewer, and pre-egress PII scrubbing.
    link: /reference/security
  - title: Zero-YAML Control Plane & E2EE Mesh
    details: Onboard from your browser in minutes with live model discovery, versioned SQLite config overlays, OTel & multi-pool budgets, online verified backups, E2EE multi-node sync with single-leader fencing, or lock to declarative YAML with GitOps mode.
    link: /guides/configuration
---

## What Makes Aura Different

Aura is engineered for operators who want a long-running, multi-channel personal AI system without surrendering private data, credentials, or execution boundaries to a third-party cloud:

| Pillar | What Aura Ships |
| --- | --- |
| **Zero External Infrastructure** | One static Go binary (`CGO_ENABLED=0` by default) with embedded SQLite (`WAL`), embedded Web Workspace SPA, and an in-process durable workflow & turn engine. |
| **Honest Capability Profiles** | Compile only the surface you need (`core`, `exec-linux`, `browser-linux`, `native-linux`). Linux enforces fail-closed Landlock, seccomp-BPF, user namespaces, and cgroup v2; macOS/Windows transparently surface `core-limited` posture. |
| **One Runtime, Many Surfaces** | Web Workspace, Desktop App (macOS/Linux/Windows), Mobile App (Android/iOS), Terminal (`aura chat`), Discord (including live voice), Telegram, Slack, Matrix E2EE, Email, OpenAI-compatible HTTP API, HMAC Webhooks, and MCP Server all share one runtime and one `ToolBroker`. |
| **Zero-YAML or GitOps Locked** | Start with `aura server`, claim ownership via WebAuthn Passkey, and manage providers, secrets (`vault://`), channels, and security modes from any client—or enforce declarative YAML via `config_mode: gitops_locked`. |
| **Long-Horizon Sovereignty** | Signed Owner Constitution with emergency halt, graduated trust ladder, Shamir split-key estate continuity, RFC 8693 scoped delegation receipts, edge-local privacy scrubbing, and crypto-agile `aura-archive.v1` exports. |

## Explore the Documentation

- **Start Running:** [Install Aura](/getting-started/installation) from source, release binaries, Docker Compose, or Linux `systemd`, then walk through the [Zero-YAML Quickstart](/getting-started/quickstart).
- **Deep-Dive Capabilities:** Learn about the [Agent Core & Orchestration](/capabilities/agent-core), [Tools, Coding & Multimodal](/capabilities/tools-and-coding), and [Memory, Knowledge & Evolution](/capabilities/memory-and-evolution).
- **Connect Your World:** Set up the [Web Workspace](/clients/web-workspace), [Desktop App](/clients/desktop), [Mobile App](/clients/mobile), and [Messaging Channels, Webhooks & Broadcaster](/clients/channels).
- **Harden & Govern:** Review the [Security & Containment Model](/reference/security), [Owner Constitution & Delegated Identity](/security/constitution-and-governance), [Privacy, Edge AI & Ambient Bus](/security/privacy-and-ambient), and [Multi-Node E2EE Mesh](/guides/multi-node-mesh).
- **Operate in Production:** Configure Aura via the [Zero-YAML Control Plane](/guides/configuration), inspect [Deployment, Health & Budgets](/operations/deployment-and-ops), and browse the [System Architecture](/architecture/overview) and [CLI Reference](/reference/cli).
