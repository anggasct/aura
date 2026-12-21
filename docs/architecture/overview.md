# How Aura Works

Aura is designed to be simple to run on your own hardware while keeping strong boundaries between your data, your AI providers, and the actions your assistant can take.

```mermaid
flowchart LR
    Clients["Apps & Channels<br/>Web · Desktop · Mobile<br/>Terminal · Discord · Telegram · Slack<br/>Email · Matrix · HTTP API · Webhooks"]
    Server["Aura Server<br/>Single Self-Contained Program"]
    Engine["Assistant Engine<br/>Conversations · Checkpoints · Workflows · Schedules"]
    Safety["Safety & Approvals Gate<br/>Permissions · Prompt-Injection Checks · Action Log"]
    Sandbox["OS Sandbox<br/>Linux: Full Kernel Isolation<br/>macOS / Windows: Core Profile"]
    Store[("Local Storage<br/>Built-In Database · Encrypted Secrets · Backups")]
    Models["AI Providers<br/>Anthropic · OpenAI · Gemini · Local Ollama"]

    Clients --> Server
    Server --> Engine
    Engine --> Models
    Engine --> Safety
    Safety --> Sandbox
    Engine --> Store
    Safety --> Store
```

## One Self-Contained Program

Instead of asking you to install a database server, a job queue, a web server, and a secret manager separately, Aura bundles everything into one executable:

- **Built-In Web App:** Served directly by Aura so you can chat, review approvals, browse project files, and adjust settings from your browser.
- **Built-In Local Database:** Stores your conversations, project attachments, memory, knowledge indexes, schedules, workflows, and checkpoints on your own disk.
- **Built-In Encrypted Secrets Vault:** Stores API keys and channel bot tokens encrypted at rest, separate from any plain-text files.
- **Shared Core Across Every Surface:** Whether you talk to Aura from your phone, laptop, terminal, or Telegram, every message goes through the same assistant, memory, and approval rules.

## What Happens Before Aura Runs an Action

No app, chat channel, or plugin can bypass Aura's safety checks. Whenever Aura wants to read a file, edit code, run a command, or call an external service, the request passes through five steps:

1. **Permission Check:** Confirms the capability is enabled and allowed for the active persona and project.
2. **Source & Prompt-Injection Check:** Checks whether the request came directly from you or after reading untrusted external content (such as a web page or incoming email). If untrusted content is involved, broad auto-approvals are disabled and you get a clear warning.
3. **Custom Protection Rules:** Evaluates any personal safety rules (hooks) you configured—for example, blocking edits to sensitive folders.
4. **Owner Approval (When Needed):** Depending on your approval mode (**Auto-Safe**, **Strict**, or **Bypass**), Aura pauses the task, saves its state safely, and sends an approval card showing the exact action and arguments. If anything changes, the approval cannot be reused.
5. **Action History & Secret Redaction:** Records external actions so crashes or retries never silently send duplicate emails or messages, and automatically hides your saved API keys and tokens from tool outputs and logs.

## Operating-System Sandboxing

Aura is upfront about what level of OS isolation your machine provides:

| Operating System | Isolation Level | What Is Enforced |
| --- | --- | --- |
| **Linux** *(with shell, code, or browser profiles)* | Full Linux OS Sandbox | Restricts file access to attached project folders (Landlock), filters system calls (seccomp), turns off network access for scripts by default, and enforces memory, CPU, and process limits (cgroups v2). If a required Linux isolation feature is missing, Aura refuses to run the tool unconfined. |
| **macOS & Windows** | Core Profile | Runs Aura's core assistant features without Linux kernel sandboxing. Both `aura status` and the Desktop App display this status clearly. |

## Durability, Checkpoints & Settings History

- **Crash-Safe Tasks:** Conversations, workflows, and approval waits are saved step by step, so restarting your computer does not lose in-progress work or repeat completed actions.
- **Undo File Edits (`/rewind`):** Before Aura modifies files in a project, it saves a workspace checkpoint so you can roll back both the chat and file changes together.
- **Versioned Settings & Safe Mode:** Changes made in **Settings** are stored as versioned revisions on top of any base startup config, so you can undo mistakes from **Settings → Revisions** or recover anytime with `aura server --safe-mode`.
- **Portable Backups:** Run verified live backups (`aura storage backup`) or export signed, encrypted archives (`aura archive export`) whenever you want to move your assistant to a new computer.
