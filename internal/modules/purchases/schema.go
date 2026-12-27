package purchases

import "github.com/anggasct/aura/internal/platform/sqlite"

const (
	schemaStepVersion    = 120
	schemaStep180Version = 180
)

const schemaStep180SQL = `
ALTER TABLE purchase_order ADD COLUMN anomaly_severity TEXT NOT NULL DEFAULT '' CHECK (anomaly_severity IN ('', 'warning', 'urgent'));
ALTER TABLE purchase_order ADD COLUMN anomaly_checked_at TEXT NOT NULL DEFAULT '';
ALTER TABLE purchase_order ADD COLUMN anomaly_ack_at TEXT NOT NULL DEFAULT '';
CREATE INDEX purchase_order_anomaly_sweep_idx ON purchase_order(status, created_at, anomaly_checked_at) WHERE status = 'paid';
`

const schemaStep120SQL = `
CREATE TABLE purchase_policy (
    id                        INTEGER PRIMARY KEY CHECK (id = 1),
    owner_id                  TEXT NOT NULL,
    base_currency             TEXT NOT NULL DEFAULT 'USD' CHECK (length(base_currency) = 3),
    per_purchase_limit_minor  INTEGER NOT NULL DEFAULT 0 CHECK (per_purchase_limit_minor >= 0),
    daily_limit_minor         INTEGER NOT NULL DEFAULT 0 CHECK (daily_limit_minor >= 0),
    monthly_limit_minor       INTEGER NOT NULL DEFAULT 0 CHECK (monthly_limit_minor >= 0),
    default_tolerance_bps     INTEGER NOT NULL DEFAULT 200 CHECK (default_tolerance_bps BETWEEN 0 AND 500),
    allowed_currencies_json   TEXT NOT NULL DEFAULT '["USD"]' CHECK (json_valid(allowed_currencies_json)),
    blocked_merchants_json    TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(blocked_merchants_json)),
    blocked_mccs_json         TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(blocked_mccs_json)),
    timezone                  TEXT NOT NULL DEFAULT 'UTC',
    updated_at                TEXT NOT NULL
);

CREATE TABLE purchase_order (
    id                        TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_id                  TEXT NOT NULL,
    session_id                TEXT NOT NULL DEFAULT '',
    goal_id                   TEXT NOT NULL DEFAULT '',
    status                    TEXT NOT NULL CHECK (status IN (
                                'prepared', 'awaiting_approval', 'approved',
                                'awaiting_verification', 'reconciling', 'paid',
                                'aborted_mismatch', 'declined', 'failed', 'cancelled', 'refunded'
                              )),
    merchant_name             TEXT NOT NULL CHECK (length(trim(merchant_name)) BETWEEN 1 AND 160),
    merchant_domain           TEXT NOT NULL CHECK (length(trim(merchant_domain)) BETWEEN 1 AND 255),
    merchant_mcc              TEXT NOT NULL DEFAULT '',
    checkout_mode             TEXT NOT NULL CHECK (checkout_mode IN ('connector', 'browser')),
    checkout_url              TEXT NOT NULL DEFAULT '',
    connector_id              TEXT NOT NULL DEFAULT '',
    currency                  TEXT NOT NULL CHECK (length(currency) = 3),
    subtotal_minor            INTEGER NOT NULL CHECK (subtotal_minor >= 0),
    shipping_minor            INTEGER NOT NULL DEFAULT 0 CHECK (shipping_minor >= 0),
    tax_minor                 INTEGER NOT NULL DEFAULT 0 CHECK (tax_minor >= 0),
    fees_minor                INTEGER NOT NULL DEFAULT 0 CHECK (fees_minor >= 0),
    total_minor               INTEGER NOT NULL CHECK (total_minor > 0),
    tolerance_bps             INTEGER NOT NULL DEFAULT 0 CHECK (tolerance_bps BETWEEN 0 AND 500),
    max_charge_minor          INTEGER NOT NULL CHECK (max_charge_minor >= total_minor),
    line_items_json           TEXT NOT NULL CHECK (json_valid(line_items_json)),
    shipping_address_summary  TEXT NOT NULL DEFAULT '',
    shipping_address_hash     TEXT NOT NULL DEFAULT '',
    estimated_delivery        TEXT NOT NULL DEFAULT '',
    return_policy_summary     TEXT NOT NULL DEFAULT '',
    order_digest              TEXT NOT NULL CHECK (length(order_digest) = 64),
    tainted                   INTEGER NOT NULL DEFAULT 0 CHECK (tainted IN (0, 1)),
    taint_source              TEXT NOT NULL DEFAULT '',
    approval_token_id         TEXT NOT NULL DEFAULT '',
    effect_intent_id          TEXT NOT NULL DEFAULT '',
    merchant_order_ref        TEXT NOT NULL DEFAULT '',
    delivery_status           TEXT NOT NULL DEFAULT 'pending' CHECK (delivery_status IN (
                                'pending', 'shipped', 'out_for_delivery', 'delivered', 'exception', 'returned'
                              )),
    tracking_number           TEXT NOT NULL DEFAULT '',
    tracking_carrier          TEXT NOT NULL DEFAULT '',
    dispute_status            TEXT NOT NULL DEFAULT 'none' CHECK (dispute_status IN (
                                'none', 'anomaly_detected', 'draft', 'submitted', 'resolved'
                              )),
    failure_code              TEXT NOT NULL DEFAULT '',
    expires_at                TEXT NOT NULL,
    created_at                TEXT NOT NULL,
    updated_at                TEXT NOT NULL
);
CREATE INDEX purchase_order_owner_created_idx ON purchase_order(owner_id, created_at DESC, id);
CREATE INDEX purchase_order_status_idx ON purchase_order(status, updated_at);
CREATE INDEX purchase_order_delivery_idx ON purchase_order(delivery_status, updated_at)
    WHERE status = 'paid' AND delivery_status NOT IN ('delivered', 'returned');

CREATE TABLE purchase_virtual_card (
    id                 TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    order_id           TEXT NOT NULL UNIQUE REFERENCES purchase_order(id) ON DELETE CASCADE,
    provider           TEXT NOT NULL,
    external_card_id   TEXT NOT NULL UNIQUE,
    brand              TEXT NOT NULL DEFAULT '',
    last4              TEXT NOT NULL CHECK (length(last4) = 4),
    exp_month          INTEGER NOT NULL CHECK (exp_month BETWEEN 1 AND 12),
    exp_year           INTEGER NOT NULL CHECK (exp_year >= 2025),
    currency           TEXT NOT NULL CHECK (length(currency) = 3),
    max_charge_minor   INTEGER NOT NULL CHECK (max_charge_minor > 0),
    status             TEXT NOT NULL CHECK (status IN ('active', 'used', 'closed', 'expired', 'failed')),
    close_reason       TEXT NOT NULL DEFAULT '',
    expires_at         TEXT NOT NULL,
    closed_at          TEXT NOT NULL DEFAULT '',
    created_at         TEXT NOT NULL
);
CREATE INDEX purchase_virtual_card_active_exp_idx ON purchase_virtual_card(status, expires_at)
    WHERE status = 'active';

CREATE TABLE purchase_spend_ledger (
    id                 TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    owner_id           TEXT NOT NULL,
    order_id           TEXT NOT NULL UNIQUE REFERENCES purchase_order(id) ON DELETE CASCADE,
    currency           TEXT NOT NULL CHECK (length(currency) = 3),
    reserved_minor     INTEGER NOT NULL CHECK (reserved_minor > 0),
    settled_minor      INTEGER NOT NULL DEFAULT 0 CHECK (settled_minor >= 0),
    state              TEXT NOT NULL CHECK (state IN ('reserved', 'settled', 'released', 'refunded')),
    created_at         TEXT NOT NULL,
    settled_at         TEXT NOT NULL DEFAULT ''
);
CREATE INDEX purchase_spend_ledger_window_idx ON purchase_spend_ledger(owner_id, state, created_at);

CREATE TABLE purchase_receipt (
    id                  TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    order_id            TEXT NOT NULL UNIQUE REFERENCES purchase_order(id) ON DELETE CASCADE,
    issuer_tx_id        TEXT NOT NULL DEFAULT '',
    charged_minor       INTEGER NOT NULL CHECK (charged_minor >= 0),
    currency            TEXT NOT NULL CHECK (length(currency) = 3),
    merchant_descriptor TEXT NOT NULL DEFAULT '',
    action_receipt_id   TEXT NOT NULL DEFAULT '',
    artifact_id         TEXT NOT NULL DEFAULT '',
    receipt_json        TEXT NOT NULL CHECK (json_valid(receipt_json)),
    recorded_at         TEXT NOT NULL
);

CREATE TABLE purchase_dispute (
    id                TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 64),
    order_id          TEXT NOT NULL REFERENCES purchase_order(id) ON DELETE CASCADE,
    kind              TEXT NOT NULL CHECK (kind IN ('return', 'double_charge', 'overcharge', 'not_delivered', 'damaged', 'other')),
    status            TEXT NOT NULL CHECK (status IN ('draft', 'submitted', 'resolved', 'cancelled')),
    reason            TEXT NOT NULL CHECK (length(trim(reason)) BETWEEN 1 AND 2000),
    evidence_json     TEXT NOT NULL CHECK (json_valid(evidence_json)),
    effect_intent_id  TEXT NOT NULL DEFAULT '',
    external_case_ref TEXT NOT NULL DEFAULT '',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL
);
CREATE INDEX purchase_dispute_order_idx ON purchase_dispute(order_id, created_at DESC);
`

func Schema() sqlite.SchemaOwner {
	return sqlite.StaticSchema{
		Name: "purchases",
		Steps: []sqlite.Step{
			{
				Version: schemaStepVersion,
				SQL:     schemaStep120SQL,
			},
			{
				Version: schemaStep180Version,
				SQL:     schemaStep180SQL,
			},
		},
	}
}
