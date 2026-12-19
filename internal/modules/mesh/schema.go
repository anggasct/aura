package mesh

import "github.com/anggasct/aura/internal/platform/sqlite"

const meshSchemaStepVersion = 109

const schemaStep109SQL = `
CREATE TABLE mesh_peer (
    node_id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('primary','standby','mobile_edge','witness')),
    sig_alg TEXT NOT NULL CHECK (sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    pubkey_sig_b64 TEXT NOT NULL,
    kem_alg TEXT NOT NULL CHECK (kem_alg IN ('x25519','x25519_ml_kem_768')),
    pubkey_kem_b64 TEXT NOT NULL,
    endpoint TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('pending','active','revoked')),
    last_sync_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE mesh_key_epoch (
    epoch INTEGER PRIMARY KEY CHECK (epoch >= 1),
    owner_id TEXT NOT NULL,
    crypto_suite TEXT NOT NULL,
    wrapped_keys_json TEXT NOT NULL CHECK (json_valid(wrapped_keys_json)),
    rotated_by_node_id TEXT NOT NULL,
    owner_sig_alg TEXT NOT NULL CHECK (owner_sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    owner_sig_b64 TEXT NOT NULL,
    created_at TEXT NOT NULL
);

CREATE TABLE mesh_causal_log (
    entry_id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    origin_node_id TEXT NOT NULL,
    sender_seq INTEGER NOT NULL CHECK (sender_seq >= 1),
    key_epoch INTEGER NOT NULL CHECK (key_epoch >= 1),
    hlc_ts TEXT NOT NULL,
    stream_kind TEXT NOT NULL CHECK (stream_kind IN ('event','session','memory','profile','goal','tombstone','constitution','delegation','estate_policy','trust_ladder_state','access_circle')),
    payload_enc BLOB,
    payload_blob_ref TEXT NOT NULL DEFAULT '',
    payload_sha256 TEXT NOT NULL,
    parent_ids_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(parent_ids_json)),
    sig_alg TEXT NOT NULL CHECK (sig_alg IN ('ed25519','ecdsa_p256','ml_dsa_65')),
    signature_b64 TEXT NOT NULL,
    applied_at TEXT NOT NULL,
    CHECK ((payload_enc IS NOT NULL AND payload_blob_ref = '') OR (payload_enc IS NULL AND payload_blob_ref <> '')),
    UNIQUE (owner_id, origin_node_id, sender_seq)
);

CREATE INDEX mesh_causal_log_hlc_idx ON mesh_causal_log(owner_id, hlc_ts, entry_id);
CREATE INDEX mesh_causal_log_stream_idx ON mesh_causal_log(owner_id, stream_kind, hlc_ts);

CREATE TABLE mesh_pending_causal (
    entry_id TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL,
    origin_node_id TEXT NOT NULL,
    sender_seq INTEGER NOT NULL,
    key_epoch INTEGER NOT NULL,
    hlc_ts TEXT NOT NULL,
    missing_parents_json TEXT NOT NULL CHECK (json_valid(missing_parents_json)),
    envelope_blob BLOB NOT NULL,
    received_at TEXT NOT NULL
);

CREATE TABLE mesh_sync_cursor (
    peer_node_id TEXT PRIMARY KEY REFERENCES mesh_peer(node_id) ON DELETE CASCADE,
    last_acked_hlc TEXT NOT NULL DEFAULT '',
    last_sender_seq INTEGER NOT NULL DEFAULT 0 CHECK (last_sender_seq >= 0),
    last_relay_seq INTEGER NOT NULL DEFAULT 0 CHECK (last_relay_seq >= 0),
    updated_at TEXT NOT NULL
);

CREATE TABLE mesh_leader_lease (
    owner_id TEXT PRIMARY KEY,
    leader_node_id TEXT NOT NULL,
    fencing_epoch INTEGER NOT NULL CHECK (fencing_epoch >= 1),
    lease_expires_at TEXT NOT NULL,
    quorum_signatures_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(quorum_signatures_json)),
    updated_at TEXT NOT NULL
);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "mesh",
		Steps: []sqlite.Step{
			{Version: meshSchemaStepVersion, SQL: schemaStep109SQL},
		},
	}
}
