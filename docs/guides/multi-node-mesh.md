# Multi-Node Mesh & Paired Device Nodes

Aura supports two complementary multi-device architectures:

1. **E2EE Multi-Node Mesh (`mesh`):** Replicates encrypted durable state across multiple Aura nodes (such as a primary home server and a standby laptop) with cryptographic single-leader fencing so scheduled tasks and side effects never run twice.
2. **Paired Device Nodes (`aura node` / `aura nodes`):** Pairs desktop machines and mobile phones as remote execution and sensor endpoints controlled by your primary Aura server.

## E2EE Multi-Node Mesh

```mermaid
flowchart LR
    Primary["Primary Server<br/>role: primary<br/>Holds mesh_leader_lease (Epoch N)"]
    Relay["Encrypted Relay (Untrusted)<br/>HMAC-authenticated Group ID<br/>Optional CAS Witness"]
    Standby["Standby Server / Desktop Hybrid<br/>role: standby<br/>Replicates Causal Log · No Cron/Effects"]
    Mobile["Mobile Edge Client<br/>role: mobile_edge"]

    Primary <-->|"mesh-envelope.v1<br/>AES-256-GCM + Bucket Padding"| Relay
    Standby <-->|"mesh-envelope.v1<br/>AES-256-GCM + Bucket Padding"| Relay
    Mobile <-->|"mesh-envelope.v1"| Relay
```

### Cryptographic Design (`mesh-envelope.v1`)

- **Envelope Format:** Every replicated causal log frame uses `mesh-envelope.v1` encrypted with **AES-256-GCM** under the current `key_epoch` key and bucket-padded (`pad_bucket_bytes`, default `4096`) to reduce traffic-size leakage.
- **Key Encapsulation & Rotation:** Epoch keys are wrapped per active peer using **X25519 + HKDF-SHA256 + AES-256-GCM** (`x25519-hkdf-sha256-aes256gcm`). Revoking a peer (`aura mesh peers-revoke`) requires an owner signature and immediately rotates the group key epoch.
- **Crypto-Agile Signing:** Peer and owner signatures support `ed25519` and `ecdsa_p256` (with schema support for post-quantum algorithm identifiers as suites are registered).
- **Relay Privacy:** Relay requests authenticate with HKDF-derived `relay_group_id` and HMAC-SHA256 request tags; the relay never sees plaintext payloads or unwrapped epoch keys.
- **Causal Log (`mesh_causal_log`):** Uses Hybrid Logical Clocks (`hlc_ts`), parent DAG references, and bounded pending queues (`mesh_pending_causal`) to merge streams (`event`, `session`, `memory`, `profile`, `goal`, `tombstone`, `constitution`, `delegation`, `estate_policy`, `trust_ladder_state`, `access_circle`).

### Node Roles

Configure `mesh.role` to one of four supported roles:

- `primary` — Primary active leader host
- `standby` — Replicating warm standby (used by secondary servers and Desktop Hybrid mode)
- `mobile_edge` — Mobile edge participant
- `witness` — Quorum witness node

### Single-Leader Fencing (`mesh_leader_lease`)

To prevent split-brain duplicate actions (such as firing cron jobs, proactive checks, or external effects from two hosts simultaneously), Aura enforces a monotonic fencing lease stored in `mesh_leader_lease`:

- The active leader tracks its lease with a **monotonic clock** and automatically **self-fences** at `lease_expires_at - clock_skew_margin` strictly before any challenger can begin `fencing_epoch + 1`.
- Any challenger must wait until `old_lease_expires_at + max_clock_skew` and provide either a valid quorum of active peer signatures (`(N / 2) + 1`) or an atomic CAS lease from a configured `relay_cas_witness`.
- In 2-node meshes without a witness (`relay_cas_witness: false`), automatic failover is intentionally disabled to avoid split-brain; use an owner-signed manual failover instead:

```bash
aura mesh status --config ./aura.yaml
aura mesh peers-list --config ./aura.yaml
aura mesh peers-approve ... --config ./aura.yaml
aura mesh sync-now --config ./aura.yaml
aura mesh failover ... --config ./aura.yaml
```

### Mesh Configuration Example

```yaml
mesh:
  enabled: true
  node_name: primary-host
  role: primary                    # primary | standby | mobile_edge | witness
  relay_url: https://relay.example.com
  relay_cas_witness: false
  sync_interval: 30s
  leader_lease_ttl: 90s
  clock_skew_margin: 15s
  max_clock_skew: 15s
  max_hlc_drift: 60s
  withholding_grace: 2m
  max_pending_entries: 4096
  max_frame_bytes: 1048576
  pad_bucket_bytes: 4096
```

### Desktop Hybrid Standby Mode

When the [Desktop App](/clients/desktop) runs in `hybrid` (`standalone_mesh`) mode, it pins the local sidecar strictly to `role: standby` and `mesh-envelope.v1`. The Rust shell validates fencing invariants on startup and status checks: the standby node never acquires the leader lease and never fires cron jobs, proactive checks, or external side effects.

## Paired Device Nodes

Paired Device Nodes let your primary Aura server invoke opted-in capabilities on your laptop, desktop, or phone over an authenticated outbound connection.

### Desktop Node Companion (`aura node`)

You can run any desktop machine as an Aura node either via the [Desktop App's](/clients/desktop) `executor_node` role or directly via the headless CLI companion (`aura node`):

```bash
# 1. On your primary Aura server, generate a pairing code
aura devices pair --config /etc/aura/aura.yaml

# 2. On the desktop machine, pair with the server using the pairing URI
aura node pair --uri "aura://pair?..."

# 3. Validate any owner-defined desktop named actions file
aura node actions validate ./actions.yaml

# 4. Run the desktop node companion daemon
aura node run

# 5. Check local pairing status
aura node status
```

### Operating Paired Nodes from Aura (`aura nodes`)

Once paired, inspect nodes, grant specific capabilities, and review audit logs from the primary server:

```bash
aura nodes list --config /etc/aura/aura.yaml
aura nodes audit --config /etc/aura/aura.yaml
```

In the Web Workspace and Mobile App, you can select any online Executor or Standalone node and allowlisted workspace directly from the chat composer to route coding and workspace commands to that machine. If a paired node goes offline or is halted via the Panic Kill-Switch, Aura rejects targeted turns cleanly (`remote_node_offline` / `remote_node_halted`) without silently falling back to another host.
