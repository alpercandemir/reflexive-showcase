# Domain Model & Invariants

## Ubiquitous Language

- **Tenant (`domain.TenantID`):** Isolation boundary for merchants/organizations. Every query and mutation requires a validated `TenantID`.
- **Customer (`domain.CustomerID`):** End-user owning an order within a tenant.
- **Order (`orders.Order`):** Merchant-side purchase record with an explicit lifecycle.
- **Payment (`payments.Payment`):** Internal ledger record tracking authorization and capture attempts for an order. Separate from external provider state.
- **Provider Transfer:** External state inside the payment provider simulator. Internal state and external provider state can temporarily diverge during timeouts or crashes.

## Monetary Representation

All monetary amounts use `domain.Money`:
- `AmountMinor int64`: integer minor units (e.g., `1999` = \$19.99 USD). Must be strictly positive (`> 0`) for charges and refunds.
- `Currency string`: 3-letter uppercase ISO-4217 code (e.g., `USD`, `EUR`).
- Floating-point types (`float32`, `float64`) are forbidden in monetary types and checked mechanically by `tests/architecture/boundaries_test.go`.

## Order Lifecycle (Baseline)

```mermaid
stateDiagram-v2
    [*] --> CREATED
    CREATED --> PAID: payment captured
    PAID --> DISPATCHED: warehouse dispatch commits
    PAID --> CANCELLED: customer cancels before dispatch (writes 1 refund_instruction)
```

Invalid transitions (such as `CREATED -> DISPATCHED`) return `domain.ErrInvalidTransition` (`409 Conflict`).

## Payment Lifecycle (Baseline)

```mermaid
stateDiagram-v2
    [*] --> PENDING
    PENDING --> AUTHORIZED: provider authorizes
    PENDING --> REJECTED: provider declines
    PENDING --> AMBIGUOUS: provider timeout / unknown outcome
    AUTHORIZED --> CAPTURING: capture claimed under row lock
    CAPTURING --> CAPTURED: provider captures
    CAPTURING --> AMBIGUOUS: capture timeout / unknown outcome
    AMBIGUOUS --> AUTHORIZED: reconcile confirms auth or no capture
    AMBIGUOUS --> CAPTURED: reconcile confirms capture
    AMBIGUOUS --> FAILED: reconcile confirms no auth
```

## Hard Invariants

Authoritative protected list lives in `contracts/invariants.md` and is executed by `tests/protected/`.
