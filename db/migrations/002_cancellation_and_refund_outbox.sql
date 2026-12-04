-- Migration 002: Paid order cancellation, transactional refund outbox, refunds ledger, and reconciliation tasks.

ALTER TABLE orders.orders
    DROP CONSTRAINT IF EXISTS orders_status_check;

ALTER TABLE orders.orders
    ADD CONSTRAINT orders_status_check CHECK (status IN ('CREATED', 'PAID', 'DISPATCHED', 'CANCELLED'));

ALTER TABLE orders.orders
    ADD COLUMN IF NOT EXISTS cancelled_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cancellation_id TEXT UNIQUE;

-- Rung 1 DB invariant: a DISPATCHED order can never carry cancellation metadata.
ALTER TABLE orders.orders
    DROP CONSTRAINT IF EXISTS orders_dispatched_not_cancelled_check;

ALTER TABLE orders.orders
    ADD CONSTRAINT orders_dispatched_not_cancelled_check
    CHECK (status <> 'DISPATCHED' OR (cancelled_at IS NULL AND cancellation_id IS NULL));

CREATE TABLE IF NOT EXISTS orders.refund_instructions (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    order_id TEXT NOT NULL UNIQUE REFERENCES orders.orders(id),
    customer_id TEXT NOT NULL,
    refund_id TEXT NOT NULL UNIQUE,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    currency CHAR(3) NOT NULL CHECK (currency = UPPER(currency)),
    reason TEXT NOT NULL,
    correlation_id TEXT NOT NULL DEFAULT 'corr_unset',
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'PROCESSING', 'COMPLETED', 'NEEDS_RECONCILIATION')),
    attempts INT NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_refund_instructions_pending
    ON orders.refund_instructions (status, next_attempt_at);

CREATE TABLE IF NOT EXISTS payments.refunds (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    order_id TEXT NOT NULL,
    payment_id TEXT NOT NULL REFERENCES payments.payments(id),
    cancellation_id TEXT UNIQUE,
    reason TEXT NOT NULL,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    currency CHAR(3) NOT NULL CHECK (currency = UPPER(currency)),
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'SUBMITTED', 'CONFIRMED', 'AMBIGUOUS', 'NEEDS_RECONCILIATION', 'FAILED')),
    provider_refund_key TEXT NOT NULL UNIQUE,
    provider_refund_ref TEXT,
    submitted_at TIMESTAMPTZ,
    confirmed_at TIMESTAMPTZ,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_payments_refunds_order ON payments.refunds (tenant_id, order_id);
CREATE INDEX IF NOT EXISTS idx_payments_refunds_status ON payments.refunds (status, submitted_at);
CREATE INDEX IF NOT EXISTS idx_payments_refunds_provider_ref ON payments.refunds (provider_refund_ref) WHERE provider_refund_ref IS NOT NULL;

CREATE TABLE IF NOT EXISTS payments.reconciliation_tasks (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    refund_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('OPEN', 'RESOLVED')),
    details JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_reconciliation_tasks_open ON payments.reconciliation_tasks (status, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS idx_reconciliation_tasks_unique_open
    ON payments.reconciliation_tasks (tenant_id, refund_id, reason)
    WHERE status = 'OPEN';

-- Preserve strict database role isolation:
-- orders_role writes orders.refund_instructions; STILL DENIED on payments.*
GRANT SELECT, INSERT, UPDATE ON orders.refund_instructions TO orders_role;

-- payments_role gets narrow schema USAGE on orders and ONLY select + narrow column update on the outbox handoff table.
-- payments_role remains strictly DENIED on orders.orders and orders.audit_events!
GRANT USAGE ON SCHEMA orders TO payments_role;
GRANT SELECT ON orders.refund_instructions TO payments_role;
GRANT UPDATE (status, attempts, next_attempt_at, last_error, updated_at) ON orders.refund_instructions TO payments_role;

GRANT SELECT, INSERT, UPDATE ON payments.refunds, payments.reconciliation_tasks TO payments_role;
