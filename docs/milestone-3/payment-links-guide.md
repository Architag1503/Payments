# Payment Links Guide

Payment Links let authenticated Paynest merchants request fixed-currency, minor-unit payments without managing checkout infrastructure directly.

## Lifecycle & Guarantees
- **Unpredictable Identifiers:** Each link receives a 144-bit CSPRNG `pl_<token>` `public_id`. Public URLs (`/pay/{public_id}`) never expose internal database UUIDs.
- **Currency & Limits:** Enforced via `internal/fx/currency.go` (`INR`, `USD`, `EUR`, `GBP`, `JPY`) with minor-unit minimums/maximums and database `FOREIGN KEY (merchant_wallet_id, currency)` consistency checks.
- **Single-Use vs. Reusable:** When `reusable: false`, the first `SUCCEEDED` payment atomically marks `payment_links.status = 'completed'`, blocking concurrent duplicate checkouts via row-level `FOR UPDATE` locks. When `reusable: true`, multiple customers can open independent checkout sessions until expiry or deactivation.
- **Metadata Updates & Revocation:** Active links allow safe metadata edits (`PATCH /v1/payment-links/{id}`) while locking amount, currency, and receiving wallet. `POST /v1/payment-links/{id}/deactivate` revokes the link and cancels open checkout sessions atomically.
- **Expiration:** Checked both lazily on read/session creation and periodically via the leader-elected `checkout-expire` job (`internal/checkout/reporting.go`).
