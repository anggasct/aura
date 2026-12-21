---
layout: home

hero:
  name: Aura
  text: Your Private Personal AI Assistant
  tagline: Run Aura on your own computer or home server. Chat, work on multi-folder projects, talk by voice, and connect your messaging apps while keeping your data and approvals under your control.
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
      text: Explore Features
      link: /capabilities/agent-core
    - theme: alt
      text: How Aura Works
      link: /architecture/overview

features:
  - title: Private & Runs on Your Hardware
    details: Aura runs as a single self-contained program on your own computer or server with its own built-in database. Your chat history, notes, and API keys stay on your hardware—not on a third-party platform.
    link: /getting-started/installation
  - title: Multi-Project Workspaces & Coding
    details: Organize conversations into Projects with one or more attached folders, review diffs, undo file changes with checkpoints, run code or shell commands in a sandbox, browse the web, and connect external tools or plugins.
    link: /capabilities/tools-and-coding
  - title: Memory & Personal Knowledge Base
    details: Aura remembers context from past chats, indexes your local Markdown, text, and PDF documents, learns your preferences over time, and lets you inspect, edit, export, or permanently delete anything it stores.
    link: /capabilities/memory-and-evolution
  - title: One Assistant Across Every Device
    details: Use the same assistant from the built-in Web App, Desktop App (macOS, Linux, Windows), Mobile App (Android and iOS), Terminal, Discord, Telegram, Slack, Matrix, and Email.
    link: /clients/web-workspace
  - title: Clear Approvals & Safety Controls
    details: Before making sensitive changes, running risky actions, or sending messages, Aura asks for your approval with a clear preview. Confirm with a Passkey, fingerprint, Face ID, or inline chat button, and stop everything anytime with the Panic button.
    link: /reference/security
  - title: Simple In-App Setup & Multi-Device Sync
    details: Set up AI providers, discover models automatically, store encrypted API keys, and adjust settings directly inside the app without editing configuration files by hand—plus sync encrypted state across your devices.
    link: /guides/configuration
---

## What You Can Do with Aura

Aura is designed for everyday personal use on hardware you control, without requiring you to manage separate databases or complex cloud infrastructure:

| Area | What You Get |
| --- | --- |
| **Chat & Voice** | Talk to Aura by text or live voice, attach files and images, switch between fast and deep AI models, and choose whether new messages wait in a queue, steer an active reply, or interrupt it. |
| **Projects & Files** | Create Projects that group related chats and attach folders from your server or a paired laptop. Review file changes side by side and roll back mistakes with one click using `/rewind`. |
| **Automations & Briefings** | Schedule recurring tasks, set up multi-step workflows with approval checkpoints, track long-running goals, and get morning or evening summaries delivered to your Inbox or chat apps during waking hours. |
| **Privacy & Local AI** | Keep sensitive chats completely on a local AI model (such as Ollama), or automatically mask personal details like emails, phone numbers, and card numbers before a prompt is sent to a cloud model. |
| **Approvals & Protection** | Control how much autonomy Aura has, store API keys encrypted inside Aura, isolate code and shell tools on Linux, and review client error logs right inside the app without third-party trackers. |

## Where to Go Next

- **Get Started:** [Install Aura](/getting-started/installation) on Linux, macOS, or Docker, then follow the [Quickstart](/getting-started/quickstart) to claim your server and send your first message.
- **Learn the Features:** Read about the [Assistant & Automation](/capabilities/agent-core), [Projects, Coding & Voice](/capabilities/tools-and-coding), and [Memory & Knowledge](/capabilities/memory-and-evolution).
- **Connect Your Devices & Apps:** Set up the [Web App](/clients/web-workspace), [Desktop App](/clients/desktop), [Mobile App](/clients/mobile), and [Messaging Channels](/clients/channels).
- **Control Safety & Privacy:** Review [Safety & Permissions](/reference/security), [Owner Rules & Approvals](/security/constitution-and-governance), [Privacy, Local AI & Smart Home](/security/privacy-and-ambient), and [Sync & Connected Devices](/guides/multi-node-mesh).
- **Manage & Maintain:** Explore [Settings & Configuration](/guides/configuration), [Running & Maintaining Aura](/operations/deployment-and-ops), [How Aura Works](/architecture/overview), and the [CLI Reference](/reference/cli).
