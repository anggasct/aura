# Sync & Connected Devices

Aura supports multi-machine setups across two distinct subsystems:

1. **Multi-Device Mesh (Coordination Infrastructure):** Provides peer identity enrollment, end-to-end encrypted envelope primitives, key rotation on peer revocation, and single-leader lease coordination so scheduled tasks never fire twice. *Note: automatic replication of conversations, memory, profile, goals, and rules to standby peers is not yet active—standby machines do not currently hold a synced copy of your chats, memory, or goals.*
2. **Connected Computers & Phones (Device Nodes):** Lets your main Aura server run approved file, coding, or phone tasks on your other devices over a secure outbound connection.

## Multi-Device Mesh (Coordination Status)

Configure and monitor mesh peers under **Settings → Mesh & Sync** (Web, Desktop, or Mobile) or with `aura mesh`.

```mermaid
flowchart LR
    Primary["Primary Aura Server<br/>Active Leader · Holds Chats, Memory & Schedules"]
    Relay["Sync Relay (Encrypted Envelopes)"]
    Standby["Standby Server / Desktop Hybrid<br/>Enrolled Peer · Single-Leader Fenced"]
    Mobile["Mobile Edge Peer"]

    Primary <-->|"E2EE Mesh Channel"| Relay
    Standby <-->|"E2EE Mesh Channel"| Relay
    Mobile <-->|"E2EE Mesh Channel"| Relay
```

### Privacy & Key Management

- **Encrypted Envelope Layer & Key Rotation:** Mesh envelopes and key epochs use end-to-end encryption primitives with padding, and revoking a peer (`aura mesh peers-revoke`) immediately rotates the group key epoch.
- **Current Sync Scope:** While peer enrollment, key epochs, and single-leader lease fencing are live, the main server does **not** yet write or replicate conversation history, memories, profile facts, goals, or rules into the mesh log. Keep your primary server backed up directly (`aura storage backup`).

### Device Mesh Roles

Choose a role for each enrolled machine in **Settings → Mesh & Sync**:

- **Primary:** Your main active Aura server. Runs scheduled tasks, proactive checks, and external actions.
- **Standby:** An enrolled standby peer (such as a second server or the **Desktop App** in **Hybrid Standby** mode) fenced from firing duplicate scheduled tasks.
- **Mobile Edge:** Your phone enrolled as a mesh peer.
- **Witness:** An optional lightweight helper node that helps break ties for automatic failover in multi-server setups.

### Preventing Duplicate Schedules (Single-Leader Protection)

Only one machine holds the active leader lease at any time:

- The active primary renews its lease automatically and steps down cleanly before another machine can take over—so cron jobs, morning briefs, and outgoing messages are never sent twice.
- When you use the **Desktop App** in **Hybrid Standby** mode, it stays fenced in standby and never runs duplicate schedules or background actions.
- In a simple 2-machine setup (Primary + Standby without a witness), Aura intentionally avoids automatic failover to prevent split-brain conflicts; if your main server goes down, promote your standby explicitly when you are ready:

```bash
aura mesh status
aura mesh peers-list
aura mesh peers-approve ...
aura mesh sync-now
aura mesh failover ...
```

## Connected Computers & Phones (Device Nodes)

Connected **Device Nodes** let your main Aura server work with approved folders on your laptop or desktop—or opted-in capabilities on your phone—without opening any inbound firewall ports on those devices.

### What Holds a Command on Each OS

Before dispatching commands to a connected computer, Aura checks a live containment canary (run on connect, after folder changes, and once a day) rather than guessing from the operating system name:

- **Linux (`locked`):** When Landlock, seccomp, user/PID/network namespaces, and delegated cgroups v2 are verified by the canary (both outside read and outside write fail with `EACCES`/`EPERM`), commands (`exec`, `code_execute`) run confined to the opened folder with network disabled. If any primitive is missing (for example `cgroup_v2_missing` when `aura node run` runs outside a delegated systemd unit), the device honestly reports `open` and refuses any `locked` command with `containment_unavailable` rather than falling back to unconfined execution.
- **macOS & Windows (`open`):** File tools (`read_file`, `write_file`, etc.) remain confined to the opened folder using kernel-enforced directory roots (`os.Root`). Shell and code commands (`exec`, `code_execute`), however, are **not** sandboxed by the OS (`macos_unconfined` / `windows_unconfined`) and can reach everything your user account can reach on that machine.
- **Approval Guardrails for `open` Commands:** On any `open` device (including macOS, Windows, cgroup-less Linux, or unverified legacy nodes), commands ask for explicit confirmation on every run—unless Full access is enabled—and the approval card warns: *"This command can reach everything of your account on &lt;device&gt;, not only your folders."*

### Option A: Use the Desktop App or Mobile App (Easiest)

- **Desktop App:** Pick the **Executor Node** (or **Standalone Mesh**) role, pair with your server, and choose which specific folders you want to share (with per-folder read-only controls). See [Desktop App](/clients/desktop).
- **Mobile App:** Pair your phone, then turn on only the individual phone capabilities you want (such as camera, calendar, or location) in Mobile **Settings → Devices & Nodes**. See [Mobile App](/clients/mobile).

### Option B: Headless CLI Node Companion (`aura node`)

If you want to connect a Linux/macOS computer or workstation without installing the graphical Desktop App, use the built-in CLI node companion:

```bash
# 1. On your primary Aura server, generate a pairing code
aura devices pair

# 2. On the secondary computer, pair using the printed URI
aura node pair --uri "aura://pair?..."

# 3. Optional: if you define custom named desktop actions in an actions.yaml file, validate it first
aura node actions validate ./actions.yaml

# 4. Start the node companion
aura node run

# 5. Check connection and containment status anytime
aura node status
```

### Using Connected Devices in Chat

Once a computer is paired and online:

- Attach any of its approved folders to a **Project** in **Settings → Projects**, or select the computer directly from the target selector in the chat bar.
- Monitor connected devices, containment status, permissions, and audit history in **Operations → Nodes**, **Settings → Devices & Nodes**, or with:

```bash
aura nodes list
aura nodes audit
```

If a paired computer goes offline or you press the **Panic Kill-Switch**, Aura rejects tasks aimed at that computer cleanly rather than silently running them on a different machine.
