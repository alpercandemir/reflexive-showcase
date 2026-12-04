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
	IdempotencyKey    string           `json:"idempotency_key,omitempty"`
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

type PartialRefundInput struct {
	TenantID       domain.TenantID
	OrderID        domain.OrderID
	Money          domain.Money
	Reason         string
	IdempotencyKey string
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
	CorrelationID  string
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
	id, tenant_id, order_id, payment_id, COALESCE(cancellation_id, ''), COALESCE(idempotency_key, ''), reason,
	amount_minor, currency, status, provider_refund_key, COALESCE(provider_refund_ref, ''),
	submitted_at, confirmed_at, COALESCE(last_error, ''), created_at, updated_at`

func (s *Store) ClaimNextRefundInstruction(ctx context.Context, now time.Time) (*OutboxInstruction, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin claim refund instruction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	staleBefore := now.Add(-30 * time.Second)
	row := tx.QueryRow(ctx, `
		SELECT id, refund_id, tenant_id, order_id, customer_id, amount_minor, currency, reason,
		       correlation_id, status, attempts, next_attempt_at, created_at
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
		&inst.CorrelationID, &inst.Status, &inst.Attempts, &inst.NextAttemptAt, &inst.CreatedAt); err != nil {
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

// UpdateRefundInstruction updates outbox status while refusing to regress a COMPLETED row.
func (s *Store) UpdateRefundInstruction(ctx context.Context, cancellationID, status string, nextAttemptAt time.Time, lastErr string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE orders.refund_instructions
		SET status = $2,
		    next_attempt_at = $3,
		    last_error = NULLIF($4, ''),
		    updated_at = $5
		WHERE id = $1 AND status <> 'COMPLETED'
	`, cancellationID, status, nextAttemptAt, lastErr, now)
	return err
}

// EnsureRefundRecord atomically enforces SUM(refunds) <= captured_amount_minor under a payment row lock
// and persists the stable RefundID + ProviderRefundKey BEFORE any outbound provider call.
func (s *Store) EnsureRefundRecord(ctx context.Context, r Refund) (Refund, bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Refund{}, false, fmt.Errorf("begin ensure refund: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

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

	if r.AmountMinor <= 0 {
		return Refund{}, false, fmt.Errorf("%w: refund amount_minor must be positive", domain.ErrValidation)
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
	if r.AmountMinor > capturedMinor-alreadyRefunded {
		return Refund{}, false, fmt.Errorf("%w: refund total (%d + %d) exceeds captured amount (%d)",
			domain.ErrConflict, alreadyRefunded, r.AmountMinor, capturedMinor)
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO payments.refunds (
			id, tenant_id, order_id, payment_id, cancellation_id, idempotency_key, reason,
			amount_minor, currency, status, provider_refund_key, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), NULLIF($6, ''), $7, $8, $9, $10, $11, $12, $13)
	`, string(r.ID), string(r.TenantID), string(r.OrderID), string(r.PaymentID), r.CancellationID, r.IdempotencyKey,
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

func (s *Store) GetRefund(ctx context.Context, tenantID domain.TenantID, refundID domain.RefundID) (Refund, error) {
	if tenantID == "" {
		return Refund{}, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE tenant_id = $1 AND id = $2
	`, string(tenantID), string(refundID))
	return scanRefund(row)
}

func (s *Store) FindRefundByIdempotencyKey(ctx context.Context, tenantID domain.TenantID, key string) (Refund, bool, error) {
	if tenantID == "" {
		return Refund{}, false, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE tenant_id = $1 AND idempotency_key = $2
	`, string(tenantID), key)
	r, err := scanRefund(row)
	if errors.Is(err, domain.ErrNotFound) {
		return Refund{}, false, nil
	}
	if err != nil {
		return Refund{}, false, err
	}
	return r, true, nil
}

// CreatePendingPartialRefund atomically enforces tenant-scoped idempotency, captured payment eligibility,
// currency equality, and the cumulative refund ceiling (SUM(non-failed) + amount <= captured_amount_minor)
// under a PostgreSQL FOR UPDATE lock on the payment row, persisting the stable RefundID and ProviderRefundKey
// BEFORE any outbound provider call.
func (s *Store) CreatePendingPartialRefund(ctx context.Context, r Refund) (Refund, string, bool, error) {
	if r.TenantID == "" {
		return Refund{}, "", false, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	if r.IdempotencyKey == "" {
		return Refund{}, "", false, fmt.Errorf("%w: idempotency_key required", domain.ErrValidation)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Refund{}, "", false, fmt.Errorf("begin create partial refund: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Fast-path tenant-scoped idempotency lookup before locking any payment row so replays and
	// cross-order key reuse resolve immediately.
	row := tx.QueryRow(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE tenant_id = $1 AND idempotency_key = $2
	`, string(r.TenantID), r.IdempotencyKey)
	if existing, err := scanRefund(row); err == nil {
		return existing, "", false, tx.Commit(ctx)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return Refund{}, "", false, err
	}

	var payID string
	var capturedMinor int64
	var payCurrency string
	var payStatus string
	var payCaptureRef string
	if err := tx.QueryRow(ctx, `
		SELECT id, captured_amount_minor, currency, status, COALESCE(provider_capture_ref, '')
		FROM payments.payments
		WHERE tenant_id = $1 AND order_id = $2
		ORDER BY CASE WHEN status IN ('REJECTED', 'FAILED') THEN 1 ELSE 0 END ASC,
		         created_at DESC,
		         updated_at DESC,
		         id DESC
		LIMIT 1
		FOR UPDATE
	`, string(r.TenantID), string(r.OrderID)).Scan(&payID, &capturedMinor, &payCurrency, &payStatus, &payCaptureRef); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Refund{}, "", false, fmt.Errorf("%w: no captured payment found for order %s", domain.ErrInvalidTransition, r.OrderID)
		}
		return Refund{}, "", false, fmt.Errorf("lock payment for partial refund: %w", err)
	}

	// Re-check idempotency key under the payment row lock so concurrent identical replays never hit
	// a false ceiling conflict or cancellation rejection after the winner commits.
	row = tx.QueryRow(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE tenant_id = $1 AND idempotency_key = $2
	`, string(r.TenantID), r.IdempotencyKey)
	if existing, err := scanRefund(row); err == nil {
		return existing, "", false, tx.Commit(ctx)
	} else if !errors.Is(err, domain.ErrNotFound) {
		return Refund{}, "", false, err
	}

	// Close CancelOrder vs CreatePartialRefund TOCTOU: reject new partial refunds if a cancellation
	// refund instruction already exists in orders.refund_instructions (narrow SELECT granted to payments_role).
	var hasCancelInstruction bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM orders.refund_instructions
			WHERE tenant_id = $1 AND order_id = $2
		)
	`, string(r.TenantID), string(r.OrderID)).Scan(&hasCancelInstruction); err != nil {
		return Refund{}, "", false, fmt.Errorf("check cancellation refund instruction: %w", err)
	}
	if hasCancelInstruction {
		return Refund{}, "", false, fmt.Errorf("%w: order %s already has a cancellation refund instruction", domain.ErrInvalidTransition, r.OrderID)
	}

	if payStatus != string(StatusCaptured) || capturedMinor <= 0 || payCaptureRef == "" {
		return Refund{}, "", false, fmt.Errorf("%w: payment %s is not captured", domain.ErrInvalidTransition, payID)
	}
	if r.AmountMinor <= 0 {
		return Refund{}, "", false, fmt.Errorf("%w: refund amount_minor must be positive", domain.ErrValidation)
	}
	if payCurrency != r.Currency {
		return Refund{}, "", false, fmt.Errorf("%w: refund currency %s does not match payment currency %s", domain.ErrValidation, r.Currency, payCurrency)
	}

	var alreadyRefunded int64
	if err := tx.QueryRow(ctx, `
		SELECT COALESCE(SUM(amount_minor), 0)
		FROM payments.refunds
		WHERE tenant_id = $1 AND payment_id = $2 AND status <> 'FAILED'
	`, string(r.TenantID), payID).Scan(&alreadyRefunded); err != nil {
		return Refund{}, "", false, fmt.Errorf("sum existing refunds: %w", err)
	}
	if r.AmountMinor > capturedMinor-alreadyRefunded {
		return Refund{}, "", false, fmt.Errorf("%w: refund total (%d + %d) exceeds captured amount (%d)",
			domain.ErrConflict, alreadyRefunded, r.AmountMinor, capturedMinor)
	}

	r.PaymentID = domain.PaymentID(payID)
	if r.SubmittedAt == nil {
		t := r.CreatedAt
		r.SubmittedAt = &t
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO payments.refunds (
			id, tenant_id, order_id, payment_id, cancellation_id, idempotency_key, reason,
			amount_minor, currency, status, provider_refund_key, submitted_at, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, NULL, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`, string(r.ID), string(r.TenantID), string(r.OrderID), string(r.PaymentID), r.IdempotencyKey,
		r.Reason, r.AmountMinor, r.Currency, string(r.Status), r.ProviderRefundKey, r.SubmittedAt, r.CreatedAt, r.UpdatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			_ = tx.Rollback(ctx)
			if existing, found, ferr := s.FindRefundByIdempotencyKey(ctx, r.TenantID, r.IdempotencyKey); ferr == nil && found {
				return existing, "", false, nil
			}
			return Refund{}, "", false, fmt.Errorf("%w: concurrent partial refund conflict", domain.ErrConflict)
		}
		return Refund{}, "", false, fmt.Errorf("insert partial refund: %w", err)
	}

	if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.pending", map[string]any{
		"refund_id":       string(r.ID),
		"order_id":        string(r.OrderID),
		"idempotency_key": r.IdempotencyKey,
		"amount_minor":    r.AmountMinor,
		"currency":        r.Currency,
		"reason":          r.Reason,
		"kind":            "partial",
	}, r.CreatedAt); err != nil {
		return Refund{}, "", false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Refund{}, "", false, err
	}
	return r, payCaptureRef, true, nil
}

func (s *Store) MarkRefundSubmittedAttempt(ctx context.Context, tenantID domain.TenantID, refundID domain.RefundID, now time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE payments.refunds
		SET submitted_at = COALESCE(submitted_at, $3),
		    updated_at = $3
		WHERE tenant_id = $1 AND id = $2 AND status IN ('PENDING', 'AMBIGUOUS')
	`, string(tenantID), string(refundID), now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

type RefundTransitionSideEffects struct {
	CancellationID         string
	InstructionStatus      string
	InstructionNextAttempt time.Time
	InstructionLastError   string
	TaskReason             string
	TaskDetails            map[string]any
}

// UpdateRefundGuarded atomically transitions a refund (when in expectedStatuses),
// enforces the open-anomaly hold before confirming, preserves existing provider_refund_ref,
// updates the outbox handoff row, inserts any reconciliation task, and writes the audit event.
func (s *Store) UpdateRefundGuarded(ctx context.Context, r Refund, expectedStatuses []RefundStatus, auditEvent string, payload map[string]any, sideEffects *RefundTransitionSideEffects) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin guarded update refund: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Lock the refund row first so anomaly checks and status transition serialize cleanly.
	var currentStatus string
	if err := tx.QueryRow(ctx, `
		SELECT status
		FROM payments.refunds
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, string(r.TenantID), string(r.ID)).Scan(&currentStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, tx.Commit(ctx)
		}
		return false, fmt.Errorf("lock refund for guarded update: %w", err)
	}

	statusAllowed := false
	for _, st := range expectedStatuses {
		if string(st) == currentStatus {
			statusAllowed = true
			break
		}
	}
	if !statusAllowed {
		return false, tx.Commit(ctx)
	}

	// Refuse auto-confirmation while any open non-timeout anomaly task exists.
	if r.Status == RefundStatusConfirmed {
		var openAnomalies int
		if err := tx.QueryRow(ctx, `
			SELECT count(*)
			FROM payments.reconciliation_tasks
			WHERE tenant_id = $1 AND refund_id = $2 AND status = 'OPEN'
			  AND reason NOT IN ('replay_window_expired', 'submitted_refund_missing_at_provider')
		`, string(r.TenantID), string(r.ID)).Scan(&openAnomalies); err != nil {
			return false, fmt.Errorf("check open anomaly tasks: %w", err)
		}
		if openAnomalies > 0 {
			return false, tx.Commit(ctx)
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE payments.refunds
		SET status = $3,
		    provider_refund_ref = COALESCE(NULLIF(provider_refund_ref, ''), NULLIF($4, '')),
		    submitted_at = COALESCE(submitted_at, $5),
		    confirmed_at = COALESCE(confirmed_at, $6),
		    last_error = NULLIF($7, ''),
		    updated_at = $8
		WHERE tenant_id = $1 AND id = $2
	`, string(r.TenantID), string(r.ID), string(r.Status), r.ProviderRefundRef,
		r.SubmittedAt, r.ConfirmedAt, r.LastError, r.UpdatedAt)
	if err != nil {
		return false, fmt.Errorf("guarded update refund: %w", err)
	}

	// Only auto-resolve unresolved-outcome tasks on confirmation; never hide duplicate/mismatch anomaly alerts.
	if r.Status == RefundStatusConfirmed {
		if _, err := tx.Exec(ctx, `
			UPDATE payments.reconciliation_tasks
			SET status = 'RESOLVED', resolved_at = $3
			WHERE tenant_id = $1 AND refund_id = $2 AND status = 'OPEN'
			  AND reason IN ('replay_window_expired', 'submitted_refund_missing_at_provider')
		`, string(r.TenantID), string(r.ID), r.UpdatedAt); err != nil {
			return false, fmt.Errorf("resolve reconciliation tasks: %w", err)
		}
	}

	taskInserted := false
	if sideEffects != nil {
		if sideEffects.TaskReason != "" {
			rawDetails, err := json.Marshal(sideEffects.TaskDetails)
			if err != nil {
				return false, fmt.Errorf("marshal task details: %w", err)
			}
			ttag, err := tx.Exec(ctx, `
				INSERT INTO payments.reconciliation_tasks (id, tenant_id, refund_id, reason, status, details, created_at)
				VALUES ($1, $2, $3, $4, 'OPEN', $5, $6)
				ON CONFLICT (tenant_id, refund_id, reason) WHERE status = 'OPEN' DO NOTHING
			`, domain.GenerateID("rectask"), string(r.TenantID), string(r.ID), sideEffects.TaskReason, rawDetails, r.UpdatedAt)
			if err != nil {
				return false, fmt.Errorf("insert reconciliation task tx: %w", err)
			}
			taskInserted = ttag.RowsAffected() > 0
		}
		if sideEffects.CancellationID != "" && sideEffects.InstructionStatus != "" {
			nextAttempt := sideEffects.InstructionNextAttempt
			if nextAttempt.IsZero() {
				nextAttempt = r.UpdatedAt
			}
			if _, err := tx.Exec(ctx, `
				UPDATE orders.refund_instructions
				SET status = $2,
				    next_attempt_at = $3,
				    last_error = NULLIF($4, ''),
				    updated_at = $5
				WHERE id = $1 AND status <> 'COMPLETED'
			`, sideEffects.CancellationID, sideEffects.InstructionStatus, nextAttempt, sideEffects.InstructionLastError, r.UpdatedAt); err != nil {
				return false, fmt.Errorf("update refund instruction tx: %w", err)
			}
		}
	}

	// If refund stayed in NEEDS_RECONCILIATION and the same open task already existed, skip duplicate audit & report changed=false.
	changed := currentStatus != string(r.Status) || taskInserted
	if auditEvent != "" && changed {
		if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, auditEvent, payload, r.UpdatedAt); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return changed, nil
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

func (s *Store) ListPreDeadlineRefunds(ctx context.Context, submittedBefore time.Time) ([]Refund, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE status IN ('PENDING', 'SUBMITTED', 'AMBIGUOUS')
		  AND submitted_at IS NOT NULL
		  AND submitted_at <= $1
		ORDER BY submitted_at ASC
	`, submittedBefore)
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

func (s *Store) ListUnconfirmedRefunds(ctx context.Context) ([]Refund, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+refundSelectCols+`
		FROM payments.refunds
		WHERE status IN ('SUBMITTED', 'AMBIGUOUS', 'NEEDS_RECONCILIATION')
		   OR (status = 'PENDING' AND submitted_at IS NOT NULL)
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
		ON CONFLICT (tenant_id, refund_id, reason) WHERE status = 'OPEN' DO NOTHING
	`, task.ID, string(task.TenantID), string(task.RefundID), task.Reason, raw, now)
	if err != nil {
		return ReconciliationTask{}, fmt.Errorf("insert reconciliation task: %w", err)
	}
	return task, nil
}

func (s *Store) ListOpenReconciliationTasks(ctx context.Context, tenantID domain.TenantID) ([]ReconciliationTask, error) {
	var rows pgx.Rows
	var err error
	if tenantID != "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, tenant_id, refund_id, reason, status, details, created_at, resolved_at
			FROM payments.reconciliation_tasks
			WHERE status = 'OPEN' AND tenant_id = $1
			ORDER BY created_at ASC
		`, string(tenantID))
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, tenant_id, refund_id, reason, status, details, created_at, resolved_at
			FROM payments.reconciliation_tasks
			WHERE status = 'OPEN'
			ORDER BY created_at ASC
		`)
	}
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
// Outer-loop behavior (Iteration E):
//   - Conflicting amount/currency/ref/key (even after CONFIRMED): preserve recorded refund and open refund_webhook_mismatch alert.
//   - Matching late confirmation after CONFIRMED: acknowledge cleanly with audit trail and 0 redundant manual tasks.
func (s *Store) ApplyRefundWebhookTx(ctx context.Context, wh WebhookInput, now time.Time) (processed bool, matched bool, confirmedNow bool, lateAck bool, err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, false, false, false, fmt.Errorf("begin refund webhook tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	raw, err := json.Marshal(wh)
	if err != nil {
		return false, false, false, false, err
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO payments.webhook_events (event_id, event_type, provider_ref, payload, processed_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (event_id) DO NOTHING
	`, wh.EventID, wh.EventType, wh.ProviderRef, raw, now)
	if err != nil {
		return false, false, false, false, fmt.Errorf("insert refund webhook event: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, false, false, false, tx.Commit(ctx)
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
		return true, false, false, false, tx.Commit(ctx)
	}
	if err != nil {
		return false, false, false, false, err
	}

	if r.Status == RefundStatusFailed {
		details, _ := json.Marshal(map[string]any{
			"event_id":     wh.EventID,
			"provider_ref": wh.ProviderRef,
			"status":       string(r.Status),
		})
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments.reconciliation_tasks (id, tenant_id, refund_id, reason, status, details, created_at)
			VALUES ($1, $2, $3, 'refund_webhook_for_failed', 'OPEN', $4, $5)
			ON CONFLICT (tenant_id, refund_id, reason) WHERE status = 'OPEN' DO NOTHING
		`, domain.GenerateID("rectask"), string(r.TenantID), string(r.ID), details, now); err != nil {
			return false, true, false, false, err
		}
		if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.webhook_for_failed", map[string]any{
			"refund_id": string(r.ID), "event_id": wh.EventID,
		}, now); err != nil {
			return false, true, false, false, err
		}
		return true, true, false, false, tx.Commit(ctx)
	}

	// Validate amount, currency, key, and provider_ref consistency FIRST—even when already CONFIRMED.
	hasMismatch := wh.AmountMinor != r.AmountMinor ||
		wh.Currency != r.Currency ||
		(r.ProviderRefundRef != "" && r.ProviderRefundRef != wh.ProviderRef) ||
		(wh.IdempotencyKey != "" && wh.IdempotencyKey != r.ProviderRefundKey)
	if hasMismatch {
		details, _ := json.Marshal(map[string]any{
			"event_id":           wh.EventID,
			"webhook_amount":     wh.AmountMinor,
			"recorded_amount":    r.AmountMinor,
			"webhook_curr":       wh.Currency,
			"recorded_curr":      r.Currency,
			"webhook_ref":        wh.ProviderRef,
			"recorded_reference": r.ProviderRefundRef,
			"recorded_status":    string(r.Status),
		})
		if r.Status != RefundStatusConfirmed {
			if _, err := tx.Exec(ctx, `
				UPDATE payments.refunds
				SET status = 'NEEDS_RECONCILIATION', last_error = 'refund webhook mismatch', updated_at = $3
				WHERE tenant_id = $1 AND id = $2
			`, string(r.TenantID), string(r.ID), now); err != nil {
				return false, true, false, false, err
			}
			if r.CancellationID != "" {
				if _, err := tx.Exec(ctx, `
					UPDATE orders.refund_instructions
					SET status = 'NEEDS_RECONCILIATION', last_error = 'refund webhook mismatch', updated_at = $2
					WHERE id = $1 AND status <> 'COMPLETED'
				`, r.CancellationID, now); err != nil {
					return false, true, false, false, err
				}
			}
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO payments.reconciliation_tasks (id, tenant_id, refund_id, reason, status, details, created_at)
			VALUES ($1, $2, $3, 'refund_webhook_mismatch', 'OPEN', $4, $5)
			ON CONFLICT (tenant_id, refund_id, reason) WHERE status = 'OPEN' DO NOTHING
		`, domain.GenerateID("rectask"), string(r.TenantID), string(r.ID), details, now); err != nil {
			return false, true, false, false, err
		}
		if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.webhook_mismatch", map[string]any{
			"refund_id":       string(r.ID),
			"event_id":        wh.EventID,
			"webhook_amount":  wh.AmountMinor,
			"recorded_amount": r.AmountMinor,
		}, now); err != nil {
			return false, true, false, false, err
		}
		return true, true, false, false, tx.Commit(ctx)
	}

	if r.Status == RefundStatusConfirmed {
		// Outer-loop fix (Iteration E): matching late confirmation after prior confirmation/reconciliation
		// is acknowledged cleanly without creating a redundant manual review task.
		if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.late_webhook_acknowledged", map[string]any{
			"refund_id":    string(r.ID),
			"event_id":     wh.EventID,
			"provider_ref": wh.ProviderRef,
		}, now); err != nil {
			return false, true, false, false, err
		}
		return true, true, false, true, tx.Commit(ctx)
	}

	// Do not auto-confirm a NEEDS_RECONCILIATION refund if an open anomaly task (duplicate/mismatch) exists.
	if r.Status == RefundStatusNeedsReconciliation {
		var openAnomalies int
		if err := tx.QueryRow(ctx, `
			SELECT count(*)
			FROM payments.reconciliation_tasks
			WHERE tenant_id = $1 AND refund_id = $2 AND status = 'OPEN'
			  AND reason NOT IN ('replay_window_expired', 'submitted_refund_missing_at_provider')
		`, string(r.TenantID), string(r.ID)).Scan(&openAnomalies); err != nil {
			return false, true, false, false, err
		}
		if openAnomalies > 0 {
			if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.webhook_held_for_anomaly", map[string]any{
				"refund_id": string(r.ID), "event_id": wh.EventID,
			}, now); err != nil {
				return false, true, false, false, err
			}
			return true, true, false, false, tx.Commit(ctx)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE payments.refunds
		SET status = 'CONFIRMED',
		    provider_refund_ref = COALESCE(NULLIF(provider_refund_ref, ''), $3),
		    confirmed_at = COALESCE(confirmed_at, $4),
		    last_error = NULL,
		    updated_at = $4
		WHERE tenant_id = $1 AND id = $2
	`, string(r.TenantID), string(r.ID), wh.ProviderRef, now); err != nil {
		return false, true, false, false, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE payments.reconciliation_tasks
		SET status = 'RESOLVED', resolved_at = $3
		WHERE tenant_id = $1 AND refund_id = $2 AND status = 'OPEN'
		  AND reason IN ('replay_window_expired', 'submitted_refund_missing_at_provider')
	`, string(r.TenantID), string(r.ID), now); err != nil {
		return false, true, false, false, err
	}
	if err := appendPaymentAuditTx(ctx, tx, r.TenantID, r.PaymentID, "refund.webhook_confirmed", map[string]any{
		"refund_id":    string(r.ID),
		"event_id":     wh.EventID,
		"provider_ref": wh.ProviderRef,
	}, now); err != nil {
		return false, true, false, false, err
	}
	if r.CancellationID != "" {
		if _, err := tx.Exec(ctx, `
			UPDATE orders.refund_instructions
			SET status = 'COMPLETED', updated_at = $2
			WHERE id = $1
		`, r.CancellationID, now); err != nil {
			return false, true, false, false, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return false, true, false, false, err
	}
	return true, true, true, false, nil
}

func scanRefund(row pgx.Row) (Refund, error) {
	var r Refund
	var id, tid, oid, pid, status string
	err := row.Scan(
		&id, &tid, &oid, &pid, &r.CancellationID, &r.IdempotencyKey, &r.Reason,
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
