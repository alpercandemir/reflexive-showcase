package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(paymentsPool *pgxpool.Pool) *Store {
	return &Store{pool: paymentsPool}
}

func (s *Store) FindByIdempotencyKey(ctx context.Context, tenantID domain.TenantID, key string) (Payment, bool, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor, currency, status,
		       idempotency_key, COALESCE(provider_auth_ref, ''), COALESCE(provider_capture_ref, ''),
		       COALESCE(capture_idempotency_key, ''), COALESCE(last_error, ''), created_at, updated_at
		FROM payments.payments
		WHERE tenant_id = $1 AND idempotency_key = $2
	`, string(tenantID), key)
	p, err := scanPayment(row)
	if errors.Is(err, domain.ErrNotFound) {
		return Payment{}, false, nil
	}
	if err != nil {
		return Payment{}, false, err
	}
	return p, true, nil
}

func (s *Store) CreatePending(ctx context.Context, p Payment) (Payment, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Payment{}, false, fmt.Errorf("begin create payment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO payments.payments (
			id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor,
			currency, status, idempotency_key, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, 0, $6, $7, $8, $9, $10)
		ON CONFLICT (tenant_id, idempotency_key) DO NOTHING
	`, string(p.ID), string(p.TenantID), string(p.OrderID), string(p.CustomerID),
		p.AmountMinor, p.Currency, string(p.Status), p.IdempotencyKey, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		return Payment{}, false, fmt.Errorf("insert pending payment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		_ = tx.Rollback(ctx)
		existing, found, err := s.FindByIdempotencyKey(ctx, p.TenantID, p.IdempotencyKey)
		if err != nil || !found {
			return Payment{}, false, fmt.Errorf("load existing idempotent payment: %w", err)
		}
		return existing, false, nil
	}

	if err := appendPaymentAuditTx(ctx, tx, p.TenantID, p.ID, "payment.pending", map[string]any{
		"order_id":        string(p.OrderID),
		"idempotency_key": p.IdempotencyKey,
		"amount_minor":    p.AmountMinor,
	}, p.CreatedAt); err != nil {
		return Payment{}, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Payment{}, false, err
	}
	return p, true, nil
}

func (s *Store) Get(ctx context.Context, tenantID domain.TenantID, id domain.PaymentID) (Payment, error) {
	if tenantID == "" {
		return Payment{}, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor, currency, status,
		       idempotency_key, COALESCE(provider_auth_ref, ''), COALESCE(provider_capture_ref, ''),
		       COALESCE(capture_idempotency_key, ''), COALESCE(last_error, ''), created_at, updated_at
		FROM payments.payments
		WHERE tenant_id = $1 AND id = $2
	`, string(tenantID), string(id))
	return scanPayment(row)
}

func (s *Store) GetByOrderID(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (Payment, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor, currency, status,
		       idempotency_key, COALESCE(provider_auth_ref, ''), COALESCE(provider_capture_ref, ''),
		       COALESCE(capture_idempotency_key, ''), COALESCE(last_error, ''), created_at, updated_at
		FROM payments.payments
		WHERE tenant_id = $1 AND order_id = $2
		ORDER BY created_at DESC
		LIMIT 1
	`, string(tenantID), string(orderID))
	return scanPayment(row)
}

func (s *Store) UpdatePayment(ctx context.Context, p Payment, auditEvent string, auditPayload map[string]any) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin update payment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		UPDATE payments.payments
		SET status = $3,
		    captured_amount_minor = $4,
		    provider_auth_ref = NULLIF($5, ''),
		    provider_capture_ref = NULLIF($6, ''),
		    capture_idempotency_key = NULLIF($7, ''),
		    last_error = NULLIF($8, ''),
		    updated_at = $9
		WHERE tenant_id = $1 AND id = $2
	`, string(p.TenantID), string(p.ID), string(p.Status), p.CapturedAmountMinor,
		p.ProviderAuthRef, p.ProviderCaptureRef, p.CaptureIdempKey, p.LastError, p.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update payment: %w", err)
	}

	if auditEvent != "" {
		if err := appendPaymentAuditTx(ctx, tx, p.TenantID, p.ID, auditEvent, auditPayload, p.UpdatedAt); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) ListAmbiguous(ctx context.Context) ([]Payment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor, currency, status,
		       idempotency_key, COALESCE(provider_auth_ref, ''), COALESCE(provider_capture_ref, ''),
		       COALESCE(capture_idempotency_key, ''), COALESCE(last_error, ''), created_at, updated_at
		FROM payments.payments
		WHERE status = 'AMBIGUOUS'
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []Payment
	for rows.Next() {
		p, err := scanPayment(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func (s *Store) RecordWebhookIfNew(ctx context.Context, wh WebhookInput, now time.Time) (bool, error) {
	raw, err := json.Marshal(wh)
	if err != nil {
		return false, err
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO payments.webhook_events (event_id, event_type, provider_ref, payload, processed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (event_id) DO NOTHING
	`, wh.EventID, wh.EventType, wh.ProviderRef, raw, now)
	if err != nil {
		return false, fmt.Errorf("insert webhook event: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

func (s *Store) FindByProviderRefOrKey(ctx context.Context, providerRef, idempotencyKey string) (Payment, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor, currency, status,
		       idempotency_key, COALESCE(provider_auth_ref, ''), COALESCE(provider_capture_ref, ''),
		       COALESCE(capture_idempotency_key, ''), COALESCE(last_error, ''), created_at, updated_at
		FROM payments.payments
		WHERE ($1 <> '' AND (provider_auth_ref = $1 OR provider_capture_ref = $1))
		   OR ($2 <> '' AND (idempotency_key = $2 OR capture_idempotency_key = $2))
		LIMIT 1
	`, providerRef, idempotencyKey)
	return scanPayment(row)
}

func scanPayment(row pgx.Row) (Payment, error) {
	var p Payment
	var id, tenantID, orderID, customerID, status string
	err := row.Scan(
		&id, &tenantID, &orderID, &customerID,
		&p.AmountMinor, &p.CapturedAmountMinor, &p.Currency, &status,
		&p.IdempotencyKey, &p.ProviderAuthRef, &p.ProviderCaptureRef,
		&p.CaptureIdempKey, &p.LastError, &p.CreatedAt, &p.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Payment{}, domain.ErrNotFound
		}
		return Payment{}, fmt.Errorf("scan payment: %w", err)
	}
	p.ID = domain.PaymentID(id)
	p.TenantID = domain.TenantID(tenantID)
	p.OrderID = domain.OrderID(orderID)
	p.CustomerID = domain.CustomerID(customerID)
	p.Status = Status(status)
	return p, nil
}

func appendPaymentAuditTx(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, paymentID domain.PaymentID, eventType string, payload map[string]any, now time.Time) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO payments.audit_events (tenant_id, payment_id, event_type, correlation_id, payload, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, string(tenantID), string(paymentID), eventType, domain.CorrelationIDFromContext(ctx), raw, now)
	return err
}
