package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(paymentsPool *pgxpool.Pool) *Store {
	return &Store{pool: paymentsPool}
}

const paymentSelectCols = `
	id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor, currency, status,
	idempotency_key, provider_auth_key, COALESCE(provider_auth_ref, ''),
	COALESCE(provider_capture_key, ''), COALESCE(provider_capture_ref, ''),
	COALESCE(capture_idempotency_key, ''), COALESCE(last_error, ''), created_at, updated_at`

func (s *Store) FindByIdempotencyKey(ctx context.Context, tenantID domain.TenantID, key string) (Payment, bool, error) {
	if tenantID == "" {
		return Payment{}, false, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+paymentSelectCols+`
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

	// First check exact idempotency key match for this tenant inside transaction.
	row := tx.QueryRow(ctx, `
		SELECT `+paymentSelectCols+`
		FROM payments.payments
		WHERE tenant_id = $1 AND idempotency_key = $2
	`, string(p.TenantID), p.IdempotencyKey)
	if existing, err := scanPayment(row); err == nil {
		return existing, false, tx.Commit(ctx)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return Payment{}, false, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO payments.payments (
			id, tenant_id, order_id, customer_id, amount_minor, captured_amount_minor,
			currency, status, idempotency_key, provider_auth_key, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, 0, $6, $7, $8, $9, $10, $11)
	`, string(p.ID), string(p.TenantID), string(p.OrderID), string(p.CustomerID),
		p.AmountMinor, p.Currency, string(p.Status), p.IdempotencyKey, p.ProviderAuthKey, p.CreatedAt, p.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			_ = tx.Rollback(ctx)
			// Distinguish same idempotency key race vs second active payment on the same order.
			if existing, found, ferr := s.FindByIdempotencyKey(ctx, p.TenantID, p.IdempotencyKey); ferr == nil && found {
				return existing, false, nil
			}
			return Payment{}, false, fmt.Errorf("%w: order %s already has an active or ambiguous payment", domain.ErrConflict, p.OrderID)
		}
		return Payment{}, false, fmt.Errorf("insert pending payment: %w", err)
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
		SELECT `+paymentSelectCols+`
		FROM payments.payments
		WHERE tenant_id = $1 AND id = $2
	`, string(tenantID), string(id))
	return scanPayment(row)
}

func (s *Store) GetByOrderID(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (Payment, error) {
	if tenantID == "" {
		return Payment{}, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+paymentSelectCols+`
		FROM payments.payments
		WHERE tenant_id = $1 AND order_id = $2
		ORDER BY CASE WHEN status IN ('REJECTED', 'FAILED') THEN 1 ELSE 0 END ASC,
		         created_at DESC,
		         updated_at DESC,
		         id DESC
		LIMIT 1
	`, string(tenantID), string(orderID))
	return scanPayment(row)
}

// ClaimCapture atomically transitions an AUTHORIZED payment to CAPTURING under FOR UPDATE
// and records its namespaced provider capture key BEFORE calling the external provider.
func (s *Store) ClaimCapture(ctx context.Context, tenantID domain.TenantID, paymentID domain.PaymentID, captureKey string, now time.Time) (Payment, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Payment{}, false, fmt.Errorf("begin claim capture: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `
		SELECT `+paymentSelectCols+`
		FROM payments.payments
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, string(tenantID), string(paymentID))
	p, err := scanPayment(row)
	if err != nil {
		return Payment{}, false, err
	}

	if p.Status == StatusCaptured {
		if p.CaptureIdempKey != "" && p.CaptureIdempKey != captureKey {
			return Payment{}, false, fmt.Errorf("%w: capture idempotency key mismatch for already captured payment", domain.ErrConflict)
		}
		return p, true, tx.Commit(ctx)
	}
	if p.Status == StatusAmbiguous {
		return Payment{}, false, fmt.Errorf("%w: payment %s is ambiguous and requires reconciliation before retrying", domain.ErrConflict, p.ID)
	}
	if p.Status == StatusCapturing {
		return Payment{}, false, fmt.Errorf("%w: payment %s capture is already in progress", domain.ErrConflict, p.ID)
	}
	if p.Status != StatusAuthorized {
		return Payment{}, false, fmt.Errorf("%w: cannot capture payment in status %s", domain.ErrInvalidTransition, p.Status)
	}

	p.Status = StatusCapturing
	p.CaptureIdempKey = captureKey
	p.ProviderCaptureKey = ProviderCaptureKey(tenantID, paymentID, captureKey)
	p.UpdatedAt = now

	_, err = tx.Exec(ctx, `
		UPDATE payments.payments
		SET status = $3,
		    capture_idempotency_key = $4,
		    provider_capture_key = $5,
		    updated_at = $6
		WHERE tenant_id = $1 AND id = $2 AND status = 'AUTHORIZED'
	`, string(tenantID), string(paymentID), string(p.Status), p.CaptureIdempKey, p.ProviderCaptureKey, p.UpdatedAt)
	if err != nil {
		return Payment{}, false, fmt.Errorf("claim capture update: %w", err)
	}

	if err := appendPaymentAuditTx(ctx, tx, p.TenantID, p.ID, "payment.capture_started", map[string]any{
		"capture_idempotency_key": p.CaptureIdempKey,
	}, now); err != nil {
		return Payment{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Payment{}, false, err
	}
	return p, false, nil
}

// UpdatePaymentGuarded applies a status transition only if the row currently holds one of expectedStatuses.
// Prevents a slow timed-out request from clobbering an already-settled CAPTURED/AUTHORIZED payment.
func (s *Store) UpdatePaymentGuarded(ctx context.Context, p Payment, expectedStatuses []Status, auditEvent string, auditPayload map[string]any) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin guarded update payment: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	expected := make([]string, len(expectedStatuses))
	for i, st := range expectedStatuses {
		expected[i] = string(st)
	}

	tag, err := tx.Exec(ctx, `
		UPDATE payments.payments
		SET status = $3,
		    captured_amount_minor = $4,
		    provider_auth_ref = NULLIF($5, ''),
		    provider_capture_ref = NULLIF($6, ''),
		    capture_idempotency_key = NULLIF($7, ''),
		    provider_capture_key = NULLIF($8, ''),
		    last_error = NULLIF($9, ''),
		    updated_at = $10
		WHERE tenant_id = $1 AND id = $2 AND status = ANY($11)
	`, string(p.TenantID), string(p.ID), string(p.Status), p.CapturedAmountMinor,
		p.ProviderAuthRef, p.ProviderCaptureRef, p.CaptureIdempKey, p.ProviderCaptureKey, p.LastError, p.UpdatedAt, expected)
	if err != nil {
		return false, fmt.Errorf("guarded update payment: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, tx.Commit(ctx)
	}

	if auditEvent != "" {
		if err := appendPaymentAuditTx(ctx, tx, p.TenantID, p.ID, auditEvent, auditPayload, p.UpdatedAt); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) ListAmbiguous(ctx context.Context, staleBefore time.Time) ([]Payment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+paymentSelectCols+`
		FROM payments.payments
		WHERE status = 'AMBIGUOUS'
		   OR (status IN ('PENDING', 'CAPTURING') AND updated_at <= $1)
		ORDER BY created_at ASC
	`, staleBefore)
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

// ApplyWebhookTx atomically deduplicates a provider webhook and updates the matched payment.
// Matching uses only globally unique provider_ref or tenant-namespaced provider_auth_key/provider_capture_key.
func (s *Store) ApplyWebhookTx(ctx context.Context, wh WebhookInput, now time.Time) (processed bool, matched bool, capturedPayment *Payment, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, false, nil, fmt.Errorf("begin webhook tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	raw, err := json.Marshal(wh)
	if err != nil {
		return false, false, nil, err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO payments.webhook_events (event_id, event_type, provider_ref, payload, processed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (event_id) DO NOTHING
	`, wh.EventID, wh.EventType, wh.ProviderRef, raw, now)
	if err != nil {
		return false, false, nil, fmt.Errorf("insert webhook event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, false, nil, tx.Commit(ctx)
	}

	var row pgx.Row
	switch wh.EventType {
	case "payment.authorized":
		row = tx.QueryRow(ctx, `
			SELECT `+paymentSelectCols+`
			FROM payments.payments
			WHERE ($1 <> '' AND provider_auth_ref = $1)
			   OR ($2 <> '' AND provider_auth_key = $2)
			LIMIT 1
			FOR UPDATE
		`, wh.ProviderRef, wh.IdempotencyKey)
	case "payment.captured":
		row = tx.QueryRow(ctx, `
			SELECT `+paymentSelectCols+`
			FROM payments.payments
			WHERE ($1 <> '' AND provider_capture_ref = $1)
			   OR ($2 <> '' AND provider_capture_key = $2)
			LIMIT 1
			FOR UPDATE
		`, wh.ProviderRef, wh.IdempotencyKey)
	default:
		return true, false, nil, tx.Commit(ctx)
	}
	p, err := scanPayment(row)
	if errors.Is(err, domain.ErrNotFound) {
		return true, false, nil, tx.Commit(ctx)
	}
	if err != nil {
		return false, false, nil, err
	}

	// Validate amount and currency integrity against internal ledger before mutating state.
	if wh.Currency != p.Currency || wh.AmountMinor != p.AmountMinor {
		return false, true, nil, fmt.Errorf("%w: webhook amount/currency (%d %s) conflicts with payment (%d %s)",
			domain.ErrConflict, wh.AmountMinor, wh.Currency, p.AmountMinor, p.Currency)
	}

	p.UpdatedAt = now
	switch wh.EventType {
	case "payment.authorized":
		// Only settle auth if capture has NOT been initiated yet; prevents delayed auth webhooks
		// from reverting a capture-AMBIGUOUS payment back to AUTHORIZED.
		if p.ProviderCaptureKey == "" && (p.Status == StatusAmbiguous || p.Status == StatusPending) {
			p.Status = StatusAuthorized
			p.ProviderAuthRef = wh.ProviderRef
			p.LastError = ""
			if _, err := tx.Exec(ctx, `
				UPDATE payments.payments
				SET status = $3, provider_auth_ref = $4, last_error = NULL, updated_at = $5
				WHERE tenant_id = $1 AND id = $2
			`, string(p.TenantID), string(p.ID), string(p.Status), p.ProviderAuthRef, p.UpdatedAt); err != nil {
				return false, true, nil, err
			}
			if err := appendPaymentAuditTx(ctx, tx, p.TenantID, p.ID, "payment.webhook_authorized", map[string]any{"event_id": wh.EventID}, now); err != nil {
				return false, true, nil, err
			}
		}
	case "payment.captured":
		if p.ProviderCaptureKey != "" && (p.Status == StatusAmbiguous || p.Status == StatusAuthorized || p.Status == StatusCapturing) {
			p.Status = StatusCaptured
			p.ProviderCaptureRef = wh.ProviderRef
			p.CapturedAmountMinor = wh.AmountMinor
			p.LastError = ""
			if _, err := tx.Exec(ctx, `
				UPDATE payments.payments
				SET status = $3, provider_capture_ref = $4, captured_amount_minor = $5, last_error = NULL, updated_at = $6
				WHERE tenant_id = $1 AND id = $2
			`, string(p.TenantID), string(p.ID), string(p.Status), p.ProviderCaptureRef, p.CapturedAmountMinor, p.UpdatedAt); err != nil {
				return false, true, nil, err
			}
			if err := appendPaymentAuditTx(ctx, tx, p.TenantID, p.ID, "payment.webhook_captured", map[string]any{"event_id": wh.EventID}, now); err != nil {
				return false, true, nil, err
			}
			cp := p
			capturedPayment = &cp
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, true, nil, err
	}
	return true, true, capturedPayment, nil
}

func (s *Store) AuditEvents(ctx context.Context, tenantID domain.TenantID, paymentID domain.PaymentID) ([]AuditRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_type, correlation_id
		FROM payments.audit_events
		WHERE tenant_id = $1 AND payment_id = $2
		ORDER BY id ASC
	`, string(tenantID), string(paymentID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []AuditRecord
	for rows.Next() {
		var r AuditRecord
		if err := rows.Scan(&r.EventType, &r.CorrelationID); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type AuditRecord struct {
	EventType     string
	CorrelationID string
}

func scanPayment(row pgx.Row) (Payment, error) {
	var p Payment
	var id, tenantID, orderID, customerID, status string
	err := row.Scan(
		&id, &tenantID, &orderID, &customerID,
		&p.AmountMinor, &p.CapturedAmountMinor, &p.Currency, &status,
		&p.IdempotencyKey, &p.ProviderAuthKey, &p.ProviderAuthRef,
		&p.ProviderCaptureKey, &p.ProviderCaptureRef,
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
