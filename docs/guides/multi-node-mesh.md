# Sync & Connected Devices

Aura works cleanly across multiple machines in two ways:

1. **Encrypted Multi-Device Sync (Mesh):** Keeps your conversations, memory, profile, goals, and rules synchronized across a primary server, a standby laptop/server, and your phone—while guaranteeing scheduled tasks and messages never fire twice.
2. **Connected Computers & Phones (Device Nodes):** Lets your main Aura server run approved file, coding, or phone tasks on your other devices over a secure outbound connection.

## Encrypted Multi-Device Sync (Mesh)

Configure and monitor multi-device sync under **Settings → Mesh & Sync** (Web, Desktop, or Mobile) or with `aura mesh`.

```mermaid
flowchart LR
    Primary["Primary Aura Server<br/>Active Leader · Runs Schedules & Actions"]
    Relay["Sync Relay (Encrypted Only)<br/>Cannot Read Your Data"]
    Standby["Standby Server / Desktop Hybrid<br/>Synced Copy · No Duplicate Schedules"]
    Mobile["Mobile App<br/>Encrypted Edge Sync"]

    Primary <-->|"End-to-End Encrypted"| Relay
    Standby <-->|"End-to-End Encrypted"| Relay
    Mobile <-->|"End-to-End Encrypted"| Relay
```

### Privacy & End-to-End Encryption

- **Encrypted Before Leaving Your Device:** All synced history, memories, profile facts, goals, and rules are end-to-end encrypted and padded so a sync relay server cannot read your data or even guess message sizes.
- **Automatic Key Rotation on Revoke:** If you remove a lost laptop or old device (`aura mesh peers-revoke`), Aura immediately rotates the group encryption key so the revoked device cannot decrypt future updates.

### Device Sync Roles

Choose a role for each synced machine in **Settings → Mesh & Sync**:

- **Primary:** Your main active Aura server. Runs scheduled tasks, proactive checks, and external actions.
- **Standby:** A warm synced backup (such as a second server or the **Desktop App** in **Hybrid Standby** mode). Stays up to date continuously without firing duplicate tasks.
- **Mobile Edge:** Your phone participating in encrypted sync.
- **Witness:** An optional lightweight helper node that helps break ties for automatic failover in multi-server setups.

### Preventing Duplicate Schedules (Single-Leader Protection)

Only one machine holds the active leader lease at any time:

- The active primary renews its lease automatically and steps down cleanly before another machine can take over—so cron jobs, morning briefs, and outgoing messages are never sent twice.
- When you use the **Desktop App** in **Hybrid Standby** mode, it stays locked in standby and never runs duplicate schedules or background actions.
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

# 5. Check connection status anytime
aura node status
```

### Using Connected Devices in Chat

Once a computer is paired and online:

- Attach any of its approved folders to a **Project** in **Settings → Projects**, or select the computer directly from the target selector in the chat bar.
- Monitor connected devices, permissions, and audit history in **Operations → Nodes**, **Settings → Devices & Nodes**, or with:

```bash
aura nodes list
aura nodes audit
```

If a paired computer goes offline or you press the **Panic Kill-Switch**, Aura rejects tasks aimed at that computer cleanly rather than silently running them on a different machine.
