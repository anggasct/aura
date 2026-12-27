# Buying Things (Approval-Gated Purchases)

Aura supports approval-gated online purchases isolated through **single-use virtual cards**, explicit currency and price-tolerance caps, signed Owner Constitution ceilings, and automated post-settlement overcharge monitoring.

Purchases are **off by default** and every spending limit starts at `0` until you configure a virtual card issuer and explicitly set your caps.

## Setup Checklist

Before Aura can prepare or complete a purchase:

1. **Configure a Virtual Card Issuer:** Connect a supported single-use virtual card provider and store its API key inside Aura's encrypted **Secrets Vault**. Aura never charges your personal credit card or bank account directly.
2. **Set Purchase Limits:** Configure your base currency and non-zero per-purchase, daily, and monthly caps via `PUT /v1/app/purchases/limits` or `aura purchases policy.set`.
3. **Optional Signed Constitution Ceiling:** If you have active signed spend limits in your [Owner Constitution](/security/constitution-and-governance), those caps act as a hard upper bound that purchase policy limits cannot exceed.

## Limits, Currency & 2% Price Tolerance

- **Explicit Currency & Minor-Unit Accounting:** Purchase limits and orders are tracked in exact integer minor units (for example, cents for `USD`) in `purchase_spend_ledger`—completely separate from your AI model token budget.
- **2% Price-Drift Tolerance:** Each prepared order locks an immutable `order_digest` covering the merchant, line items, subtotal, shipping, tax, fees, total, currency, and a default **2% (`200 bps`)** maximum charge ceiling (`max_charge_minor`). For example, an agreed `$42.90 USD` total has a maximum allowed charge of `$43.75 USD`.
- **Fresh Biometric Approval Required:** Every purchase requires a fresh owner confirmation bound to that exact `order_digest`. Orders exceeding your per-purchase, daily, monthly, or signed Constitution limits are rejected at preparation time (`purchases.prepare`) before asking for approval.
- **Asymmetric Safety Controls:** Raising any purchase limit requires `config_admin` permission and hardware `unlock_proof` (and fails with `409 constitution_ceiling_exceeded` if it exceeds an active signed Constitution limit). Lowering a limit or adding a merchant to `blocked_merchants` requires zero biometric proof.
- **Price-Change Abort:** If the final checkout price exceeds `max_charge_minor` or the merchant mismatches the approved quote, checkout aborts safely (`aborted_mismatch`) without charging the card.

## Post-Settlement Verification Sweep & Overcharge Alerts

After a purchase is paid, merchants can occasionally settle a different amount than authorized or attempt a second charge on a virtual card.

- **Automated 4-Hour Sweep:** Every **4 hours** for **14 days** after checkout (and on demand via `POST /v1/app/purchases/{id}/reconcile`), Aura queries the card issuer's settled transactions (`ListCardTransactions`) for every `paid` order and records `anomaly_checked_at`.
- **Warning vs. Urgent Severity:**
  - **Warning (`settled_minor > total_minor` and `<= max_charge_minor`):** Marks the order `anomaly_detected` with `warning` severity, sends an Inbox alert, and pre-populates an `overcharge` dispute draft.
  - **Urgent (`settled_minor > max_charge_minor` or multiple settled transactions on a single-use card):** Marks the order `anomaly_detected` with `urgent` severity, sends an urgent push + Inbox alert, and pre-populates an `overcharge` or `double_charge` dispute draft.
- **Acknowledge or Dispute:** If a small settled variance is expected (such as a final tip or shipping adjustment), acknowledge it via `POST /v1/app/purchases/{id}/anomaly/ack` (marks `dispute_status = resolved` and records `anomaly_ack_at`). Otherwise, review and submit the pre-populated dispute draft with `aura purchases dispute.draft` / `aura purchases dispute.submit`.

## Related Endpoints & CLI Commands

- **REST API:** `GET /v1/app/purchases`, `GET /v1/app/purchases/{id}`, `POST /v1/app/purchases/{id}/reconcile`, `GET /v1/app/purchases/limits`, `PUT /v1/app/purchases/limits`, `POST /v1/app/purchases/{id}/anomaly/ack`
- **CLI:** `aura purchases policy.show`, `aura purchases policy.set`, `aura purchases list`, `aura purchases show`, `aura purchases reconcile`, `aura purchases dispute.draft`, `aura purchases dispute.submit`
- **Real-Time Events:** `purchases.changed` on the `system` WebSocket stream whenever purchase limits, orders, or anomaly states change.
