-- Migration 003: Additive tenant-scoped idempotency key for support-initiated partial refunds.

ALTER TABLE payments.refunds
    ADD COLUMN IF NOT EXISTS idempotency_key TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_payments_refunds_tenant_idempotency
    ON payments.refunds (tenant_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
