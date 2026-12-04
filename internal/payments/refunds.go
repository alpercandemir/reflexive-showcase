package payments

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/jackc/pgx/v5"
)

type RefundStatus string

const (
	RefundStatusPending             RefundStatus = "PENDING"
	RefundStatusSubmitted           RefundStatus = "SUBMITTED"
	RefundStatusConfirmed           RefundStatus = "CONFIRMED"
	RefundStatusAmbiguous           RefundStatus = "AMBIGUOUS"
	RefundStatusNeedsReconciliation RefundStatus = "NEEDS_RECONCILIATION"
	RefundStatusFailed              RefundStatus = "FAILED"
)

type Refund struct {
	ID                domain.RefundID  `json:"id"`
	TenantID          domain.TenantID  `json:"tenant_id"`
	OrderID           domain.OrderID   `json:"order_id"`
	PaymentID         domain.PaymentID `json:"payment_id"`
	CancellationID    string           `json:"cancellation_id,omitempty"`
	Reason            string           `json:"reason"`
	AmountMinor       int64            `json:"amount_minor"`
	Currency          string           `json:"currency"`
	Status            RefundStatus     `json:"status"`
	ProviderRefundKey string           `json:"-"`
	ProviderRefundRef string           `json:"provider_refund_ref,omitempty"`
	SubmittedAt       *time.Time       `json:"submitted_at,omitempty"`
	ConfirmedAt       *time.Time       `json:"confirmed_at,omitempty"`
	LastError         string           `json:"last_error,omitempty"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}

type OutboxInstruction struct {
	CancellationID string
	RefundID       domain.RefundID
	TenantID       domain.TenantID
	OrderID        domain.OrderID
	CustomerID     domain.CustomerID
	AmountMinor    int64
	Currency       string
	Reason         string
	Status         string
	Attempts       int
	NextAttemptAt  time.Time
	CreatedAt      time.Time
}

type ReconciliationTask struct {
	ID         string          `json:"id"`
	TenantID   domain.TenantID `json:"tenant_id"`
	RefundID   domain.RefundID `json:"refund_id"`
	Reason     string          `json:"reason"`
	Status     string          `json:"status"`
	Details    map[string]any  `json:"details"`
	CreatedAt  time.Time       `json:"created_at"`
	ResolvedAt *time.Time      `json:"resolved_at,omitempty"`
}

// ProviderRefundKey deterministically namespaces the stable refund identity with tenant_id.
func ProviderRefundKey(tenantID domain.TenantID, refundID domain.RefundID) string {
	return fmt.Sprintf("%s:ref:%s", tenantID, refundID)
}

const refundSelectCols = `
	id, tenant_id, order_id, payment_id, COALESCE(cancellation_id, ''), reason,
	amount_minor, currency, status, provider_refund_key, COALESCE(provider_refund_ref, ''),
	submitted_at, confirmed_at, COALESCE(last_error, ''), created_at, updated_at`

func (s *Store) ClaimNextRefundInstruction(ctx context.Context, now time.Time) (*OutboxInstruction, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin claim refund instruction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Also reclaim stale PROCESSING rows (worker crash recovery after 30s lease).
	staleBefore := now.Add(-30 * time.Second)
	row := tx.QueryRow(ctx, `
		SELECT id, refund_id, tenant_id, order_id, customer_id, amount_minor, currency, reason,
		       status, attempts, next_attempt_at, created_at
		FROM orders.refund_instructions
		WHERE (status = 'PENDING' AND next_attempt_at <= $1)
		   OR (status = 'PROCESSING' AND updated_at <= $2)
		ORDER BY created_at ASC
		FOR UPDATE SKIP LOCKED
		LIMIT 1
	`, now, staleBefore)

	var inst OutboxInstruction
	var refID, tid, oid, cid string
	if err := row.Scan(&inst.CancellationID, &refID, &tid, &oid, &cid, &inst.AmountMinor, &inst.Currency, &inst.Reason,
		&inst.Status, &inst.Attempts, &inst.NextAttemptAt, &inst.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, tx.Commit(ctx)
		}
		return nil, fmt.Errorf("scan refund instruction: %w", err)
	}
	inst.RefundID = domain.RefundID(refID)
	inst.TenantID = domain.TenantID(tid)
	inst.OrderID = domain.OrderID(oid)
	inst.CustomerID = domain.CustomerID(cid)
	inst.Attempts++

	_, err = tx.Exec(ctx, `
		UPDATE orders.refund_instructions
		SET status = 'PROCESSING', attempts = $2, updated_at = $3
		WHERE id = $1
	`, inst.CancellationID, inst.Attempts, now)
	if err != nil {
		return nil, fmt.Errorf("mark instruction processing: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &inst, nil
}

func (s *Store) UpdateRefundInstruction(ctx context.Context, cancellationID, status string, nextAttemptAt time.Time, lastErr string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE orders.refund_instructions
		SET status = $2,
		    next_attempt_at = $3,
		    last_error = NULLIF($4, ''),
		    updated_at = $5
		WHERE id = $1
	`, cancellationID, status, nextAttemptAt, lastErr, now)
	return err
}

// EnsureRefundRecord atomically checks the captured-amount ceiling under a payment row lock
// and persists the stable RefundID + ProviderRefundKey BEFORE any outbound provider call.
func (s *Store) EnsureRefundRecord(ctx context.Context, r Refund) (Refund, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Refund{}, false, fmt.Errorf("begin ensure refund: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the parent payment row so concurrent refunds cannot breach captured_amount_minor.
	var capturedMinor int64
	var payCurrency string
	var payStatus string
	if err := tx.QueryRow(ctx, `
		SELECT captured_amount_minor, currency, status
		FROM payments.payments
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, string(r.TenantID), string(r.PaymentID)).Scan(&capturedMinor, &payCurrency, &payStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Refund{}, false, domain.ErrNotFound
		}
		return Refund{}, false, fmt.Errorf("lock payment for refund: %w", err)
	}

	// Idempotent check: if refund ID already exists (worker restart / retry), return persisted row.
	row := tx.QueryRow(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, string(r.TenantID), string(r.ID))
	if existing, err := scanRefund(row); err == nil {
		return existing, false, tx.Commit(ctx)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return Refund{}, false, err
	}

	if payStatus != string(StatusCaptured) || capturedMinor <= 0 {
		return Refund{}, false, fmt.Errorf("%w: payment %s is not captured", domain.ErrInvalidTransition, r.PaymentID)
	}
	if payCurrency != r.Currency {
		return Refund{}, false, fmt.Errorf("%w: refund currency %s does not match payment currency %s", domain.ErrValidation, r.Currency, payCurrency)
	}

	var alreadyRefunded int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_minor), 0)
		FROM payments.refunds
		WHERE tenant_id = $1 AND payment_id = $2 AND status <> 'FAILED'
	`, string(r.TenantID), string(r.PaymentID)).Scan(&alreadyRefunded); err != nil {
		return Refund{}, false, fmt.Errorf("sum existing refunds: %w", err)
	}
	if alreadyRefunded+r.AmountMinor > capturedMinor {
		return Refund{}, false, fmt.Errorf("%w: refund total (%d + %d) exceeds captured amount (%d)",
			domain.ErrConflict, alreadyRefunded, r.AmountMinor, capturedMinor)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO payments.refunds (
			id, tenant_id, order_id, payment_id, cancellation_id, reason,
			amount_minor, currency, status, provider_refund_key, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12)
	`, string(r.ID), string(r.TenantID), string(r.OrderID), string(r.PaymentID), r.CancellationID,
		r.Reason, r.AmountMinor, r.Currency, string(r.Status), r.ProviderRefundKey, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		return Refund{}, false, fmt.Errorf("insert refund: %w", err)
	}

	if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.pending", map[string]any{
		"refund_id":       string(r.ID),
		"cancellation_id": r.CancellationID,
		"amount_minor":    r.AmountMinor,
	}, r.CreatedAt); err != nil {
		return Refund{}, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Refund{}, false, err
	}
	return r, true, nil
}

func (s *Store) MarkRefundSubmittedAttempt(ctx context.Context, tenantID domain.TenantID, refundID domain.RefundID, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE payments.refunds
		SET submitted_at = COALESCE(submitted_at, $3),
		    updated_at = $3
		WHERE tenant_id = $1 AND id = $2
	`, string(tenantID), string(refundID), now)
	return err
}

func (s *Store) UpdateRefund(ctx context.Context, r Refund, auditEvent string, payload map[string]any) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin update refund: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		UPDATE payments.refunds
		SET status = $3,
		    provider_refund_ref = NULLIF($4, ''),
		    submitted_at = COALESCE($5, submitted_at),
		    confirmed_at = COALESCE($6, confirmed_at),
		    last_error = NULLIF($7, ''),
		    updated_at = $8
		WHERE tenant_id = $1 AND id = $2
	`, string(r.TenantID), string(r.ID), string(r.Status), r.ProviderRefundRef,
		r.SubmittedAt, r.ConfirmedAt, r.LastError, r.UpdatedAt)
	if err != nil {
		return fmt.Errorf("update refund: %w", err)
	}

	if auditEvent != "" {
		if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, auditEvent, payload, r.UpdatedAt); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *Store) ListRefundsByOrder(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) ([]Refund, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE tenant_id = $1 AND order_id = $2
		ORDER BY created_at ASC, id ASC
	`, string(tenantID), string(orderID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Refund, 0)
	for rows.Next() {
		r, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListUnconfirmedRefunds(ctx context.Context) ([]Refund, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE status IN ('SUBMITTED', 'AMBIGUOUS', 'NEEDS_RECONCILIATION')
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Refund
	for rows.Next() {
		r, err := scanRefund(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CreateReconciliationTask(ctx context.Context, tenantID domain.TenantID, refundID domain.RefundID, reason string, details map[string]any, now time.Time) (ReconciliationTask, error) {
	raw, err := json.Marshal(details)
	if err != nil {
		return ReconciliationTask{}, err
	}
	task := ReconciliationTask{
		ID:        domain.GenerateID("rectask"),
		TenantID:  tenantID,
		RefundID:  refundID,
		Reason:    reason,
		Status:    "OPEN",
		Details:   details,
		CreatedAt: now,
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO payments.reconciliation_tasks (id, tenant_id, refund_id, reason, status, details, created_at)
		VALUES ($1, $2, $3, $4, 'OPEN', $5, $6)
	`, task.ID, string(task.TenantID), string(task.RefundID), task.Reason, raw, now)
	if err != nil {
		return ReconciliationTask{}, fmt.Errorf("insert reconciliation task: %w", err)
	}
	return task, nil
}

func (s *Store) ListOpenReconciliationTasks(ctx context.Context) ([]ReconciliationTask, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, tenant_id, refund_id, reason, status, details, created_at, resolved_at
		FROM payments.reconciliation_tasks
		WHERE status = 'OPEN'
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []ReconciliationTask
	for rows.Next() {
		var t ReconciliationTask
		var tid, rid string
		var raw []byte
		if err := rows.Scan(&t.ID, &tid, &rid, &t.Reason, &t.Status, &raw, &t.CreatedAt, &t.ResolvedAt); err != nil {
			return nil, err
		}
		t.TenantID = domain.TenantID(tid)
		t.RefundID = domain.RefundID(rid)
		_ = json.Unmarshal(raw, &t.Details)
		out = append(out, t)
	}
	return out, rows.Err()
}

// ApplyRefundWebhookTx handles refund.confirmed webhooks atomically with event deduplication.
// Iteration D initial behavior: if a webhook arrives for a refund already CONFIRMED, it opens
// a manual reconciliation task (later refined in Iteration E after pilot observation).
func (s *Store) ApplyRefundWebhookTx(ctx context.Context, wh WebhookInput, now time.Time) (processed bool, matched bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, false, fmt.Errorf("begin refund webhook tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	raw, err := json.Marshal(wh)
	if err != nil {
		return false, false, err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO payments.webhook_events (event_id, event_type, provider_ref, payload, processed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (event_id) DO NOTHING
	`, wh.EventID, wh.EventType, wh.ProviderRef, raw, now)
	if err != nil {
		return false, false, fmt.Errorf("insert refund webhook event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, false, tx.Commit(ctx)
	}

	row := tx.QueryRow(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE ($1 <> '' AND provider_refund_ref = $1)
		   OR ($2 <> '' AND provider_refund_key = $2)
		LIMIT 1
		FOR UPDATE
	`, wh.ProviderRef, wh.IdempotencyKey)
	r, err := scanRefund(row)
	if errors.Is(err, domain.ErrNotFound) {
		return true, false, tx.Commit(ctx)
	}
	if err != nil {
		return false, false, err
	}

	if r.Status == RefundStatusConfirmed {
		// Iteration D initial defensive behavior: open a review task for any unexpected late confirmation.
		details, _ := json.Marshal(map[string]any{
			"event_id":           wh.EventID,
			"provider_ref":       wh.ProviderRef,
			"webhook_amount":     wh.AmountMinor,
			"recorded_amount":    r.AmountMinor,
			"recorded_reference": r.ProviderRefundRef,
		})
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments.reconciliation_tasks (id, tenant_id, refund_id, reason, status, details, created_at)
			VALUES ($1, $2, $3, 'late_webhook_after_confirmed', 'OPEN', $4, $5)
		`, domain.GenerateID("rectask"), string(r.TenantID), string(r.ID), details, now); err != nil {
			return false, true, err
		}
		return true, true, tx.Commit(ctx)
	}

	if wh.AmountMinor != r.AmountMinor || wh.Currency != r.Currency {
		details, _ := json.Marshal(map[string]any{
			"event_id":        wh.EventID,
			"webhook_amount":  wh.AmountMinor,
			"recorded_amount": r.AmountMinor,
			"webhook_curr":    wh.Currency,
			"recorded_curr":   r.Currency,
		})
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments.reconciliation_tasks (id, tenant_id, refund_id, reason, status, details, created_at)
			VALUES ($1, $2, $3, 'refund_webhook_amount_mismatch', 'OPEN', $4, $5)
		`, domain.GenerateID("rectask"), string(r.TenantID), string(r.ID), details, now); err != nil {
			return false, true, err
		}
		return true, true, tx.Commit(ctx)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE payments.refunds
		SET status = 'CONFIRMED',
		    provider_refund_ref = $3,
		    confirmed_at = COALESCE(confirmed_at, $4),
		    last_error = NULL,
		    updated_at = $4
		WHERE tenant_id = $1 AND id = $2
	`, string(r.TenantID), string(r.ID), wh.ProviderRef, now); err != nil {
		return false, true, err
	}
	if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.webhook_confirmed", map[string]any{
		"refund_id":    string(r.ID),
		"event_id":     wh.EventID,
		"provider_ref": wh.ProviderRef,
	}, now); err != nil {
		return false, true, err
	}
	if r.CancellationID != "" {
		_, _ = tx.Exec(ctx, `
			UPDATE orders.refund_instructions
			SET status = 'COMPLETED', updated_at = $2
			WHERE id = $1
		`, r.CancellationID, now)
	}

	if err := tx.Commit(ctx); err != nil {
		return false, true, err
	}
	return true, true, nil
}

func scanRefund(row pgx.Row) (Refund, error) {
	var r Refund
	var id, tid, oid, pid, status string
	err := row.Scan(
		&id, &tid, &oid, &pid, &r.CancellationID, &r.Reason,
		&r.AmountMinor, &r.Currency, &status, &r.ProviderRefundKey, &r.ProviderRefundRef,
		&r.SubmittedAt, &r.ConfirmedAt, &r.LastError, &r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Refund{}, domain.ErrNotFound
		}
		return Refund{}, fmt.Errorf("scan refund: %w", err)
	}
	r.ID = domain.RefundID(id)
	r.TenantID = domain.TenantID(tid)
	r.OrderID = domain.OrderID(oid)
	r.PaymentID = domain.PaymentID(pid)
	r.Status = RefundStatus(status)
	return r, nil
}
