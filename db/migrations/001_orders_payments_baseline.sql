-- Migration 001: Baseline Orders & Payments tables and strict role grants.

CREATE TABLE IF NOT EXISTS orders.orders (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    customer_id TEXT NOT NULL,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    currency CHAR(3) NOT NULL CHECK (currency = UPPER(currency)),
    status TEXT NOT NULL CHECK (status IN ('CREATED', 'PAID', 'DISPATCHED')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    paid_at TIMESTAMPTZ,
    dispatched_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_orders_tenant_created ON orders.orders (tenant_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_orders_tenant_status ON orders.orders (tenant_id, status);

CREATE TABLE IF NOT EXISTS orders.audit_events (
    id BIGSERIAL PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    order_id TEXT NOT NULL REFERENCES orders.orders(id),
    event_type TEXT NOT NULL,
    correlation_id TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS payments.payments (
    id TEXT PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    order_id TEXT NOT NULL,
    customer_id TEXT NOT NULL,
    amount_minor BIGINT NOT NULL CHECK (amount_minor > 0),
    captured_amount_minor BIGINT NOT NULL DEFAULT 0 CHECK (captured_amount_minor >= 0 AND captured_amount_minor <= amount_minor),
    currency CHAR(3) NOT NULL CHECK (currency = UPPER(currency)),
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'AUTHORIZED', 'CAPTURING', 'CAPTURED', 'REJECTED', 'AMBIGUOUS', 'FAILED')),
    idempotency_key TEXT NOT NULL,
    provider_auth_key TEXT NOT NULL,
    provider_auth_ref TEXT,
    provider_capture_key TEXT,
    provider_capture_ref TEXT,
    capture_idempotency_key TEXT,
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (tenant_id, idempotency_key)
);

-- Enforce at most one non-terminal (or captured) payment per order at the database layer.
CREATE UNIQUE INDEX IF NOT EXISTS idx_payments_one_active_per_order
    ON payments.payments (tenant_id, order_id)
    WHERE status IN ('PENDING', 'AUTHORIZED', 'CAPTURING', 'CAPTURED', 'AMBIGUOUS');

CREATE INDEX IF NOT EXISTS idx_payments_tenant_order ON payments.payments (tenant_id, order_id);
CREATE INDEX IF NOT EXISTS idx_payments_status ON payments.payments (status);
CREATE INDEX IF NOT EXISTS idx_payments_provider_keys ON payments.payments (provider_auth_key, provider_capture_key);

CREATE TABLE IF NOT EXISTS payments.webhook_events (
    event_id TEXT PRIMARY KEY,
    event_type TEXT NOT NULL,
    provider_ref TEXT NOT NULL,
    payload JSONB NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS payments.audit_events (
    id BIGSERIAL PRIMARY KEY,
    tenant_id TEXT NOT NULL,
    payment_id TEXT NOT NULL,
    event_type TEXT NOT NULL,
    correlation_id TEXT NOT NULL,
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL
);

-- Strict least-privilege table grants:
GRANT SELECT, INSERT, UPDATE ON orders.orders, orders.audit_events TO orders_role;
GRANT USAGE, SELECT ON SEQUENCE orders.audit_events_id_seq TO orders_role;

GRANT SELECT, INSERT, UPDATE ON payments.payments, payments.webhook_events, payments.audit_events TO payments_role;
GRANT USAGE, SELECT ON SEQUENCE payments.audit_events_id_seq TO payments_role;
