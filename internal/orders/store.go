package orders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool

	hookMu               sync.RWMutex
	beforeCancelCommit   func()
	beforeDispatchCommit func()
}

func NewStore(ordersPool *pgxpool.Pool) *Store {
	return &Store{pool: ordersPool}
}

func (s *Store) SetBeforeCancelCommitHook(fn func()) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.beforeCancelCommit = fn
}

func (s *Store) SetBeforeDispatchCommitHook(fn func()) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.beforeDispatchCommit = fn
}

func (s *Store) runBeforeCancelCommitHook() {
	s.hookMu.RLock()
	fn := s.beforeCancelCommit
	s.hookMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (s *Store) runBeforeDispatchCommitHook() {
	s.hookMu.RLock()
	fn := s.beforeDispatchCommit
	s.hookMu.RUnlock()
	if fn != nil {
		fn()
	}
}

const orderSelectCols = `
	id, tenant_id, customer_id, amount_minor, currency, status,
	created_at, updated_at, paid_at, dispatched_at, cancelled_at, COALESCE(cancellation_id, '')`

func (s *Store) Create(ctx context.Context, o Order) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin create order: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, `
		INSERT INTO orders.orders (id, tenant_id, customer_id, amount_minor, currency, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
	`, string(o.ID), string(o.TenantID), string(o.CustomerID), o.AmountMinor, o.Currency, string(o.Status), o.CreatedAt, o.UpdatedAt)
	if err != nil {
		return fmt.Errorf("insert order: %w", err)
	}

	if err := appendAuditTx(ctx, tx, o.TenantID, o.ID, "order.created", map[string]any{
		"amount_minor": o.AmountMinor,
		"currency":     o.Currency,
		"customer_id":  string(o.CustomerID),
	}, o.CreatedAt); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *Store) Get(ctx context.Context, tenantID domain.TenantID, id domain.OrderID) (Order, error) {
	if tenantID == "" {
		return Order{}, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM orders.orders
		WHERE tenant_id = $1 AND id = $2
	`, string(tenantID), string(id))
	return scanOrder(row)
}

func (s *Store) List(ctx context.Context, filter ListFilter) ([]Order, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}

	args := []any{string(filter.TenantID())}
	conds := []string{"tenant_id = $1"}

	if filter.CustomerID != nil {
		cid, err := domain.NewCustomerID(string(*filter.CustomerID))
		if err != nil {
			return nil, err
		}
		args = append(args, string(cid))
		conds = append(conds, fmt.Sprintf("customer_id = $%d", len(args)))
	}
	if filter.Status != nil {
		args = append(args, string(*filter.Status))
		conds = append(conds, fmt.Sprintf("status = $%d", len(args)))
	}
	if filter.From != nil {
		args = append(args, filter.From.UTC())
		conds = append(conds, fmt.Sprintf("created_at >= $%d", len(args)))
	}
	if filter.To != nil {
		args = append(args, filter.To.UTC())
		conds = append(conds, fmt.Sprintf("created_at <= $%d", len(args)))
	}

	args = append(args, filter.Limit)
	query := fmt.Sprintf(`
		SELECT `+orderSelectCols+`
		FROM orders.orders
		WHERE %s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d
	`, strings.Join(conds, " AND "), len(args))

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	defer rows.Close()

	result := make([]Order, 0)
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, o)
	}
	return result, rows.Err()
}

func (s *Store) TransitionStatus(ctx context.Context, tenantID domain.TenantID, id domain.OrderID, target Status, now time.Time) (Order, bool, error) {
	if tenantID == "" {
		return Order{}, false, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Order{}, false, fmt.Errorf("begin transition order: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM orders.orders
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, string(tenantID), string(id))
	o, err := scanOrder(row)
	if err != nil {
		return Order{}, false, err
	}

	if o.Status == target || (target == StatusPaid && o.PaidAt != nil) {
		return o, false, tx.Commit(ctx)
	}

	if err := ValidateTransition(o.Status, target); err != nil {
		return Order{}, false, err
	}

	o.Status = target
	o.UpdatedAt = now
	switch target {
	case StatusPaid:
		t := now
		o.PaidAt = &t
	case StatusDispatched:
		t := now
		o.DispatchedAt = &t
		s.runBeforeDispatchCommitHook()
	}

	_, err = tx.Exec(ctx, `
		UPDATE orders.orders
		SET status = $3, updated_at = $4, paid_at = $5, dispatched_at = $6
		WHERE tenant_id = $1 AND id = $2
	`, string(tenantID), string(id), string(o.Status), o.UpdatedAt, o.PaidAt, o.DispatchedAt)
	if err != nil {
		return Order{}, false, fmt.Errorf("update order status: %w", err)
	}

	eventName := "order." + strings.ToLower(string(target))
	if err := appendAuditTx(ctx, tx, tenantID, id, eventName, map[string]any{
		"status": string(target),
	}, now); err != nil {
		return Order{}, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return Order{}, false, err
	}
	return o, true, nil
}

// CancelOrder atomically locks the order row with SELECT ... FOR UPDATE, validates
// customer ownership and PAID eligibility, updates status to CANCELLED, and writes
// exactly one transactional outbox row to orders.refund_instructions.
func (s *Store) CancelOrder(ctx context.Context, tenantID domain.TenantID, customerID domain.CustomerID, id domain.OrderID, reason string, now time.Time) (CancelOrderResult, bool, error) {
	if tenantID == "" {
		return CancelOrderResult{}, false, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CancelOrderResult{}, false, fmt.Errorf("begin cancel order: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	row := tx.QueryRow(ctx, `
		SELECT `+orderSelectCols+`
		FROM orders.orders
		WHERE tenant_id = $1 AND id = $2
		FOR UPDATE
	`, string(tenantID), string(id))
	o, err := scanOrder(row)
	if err != nil {
		return CancelOrderResult{}, false, err
	}
	if o.CustomerID != customerID {
		return CancelOrderResult{}, false, fmt.Errorf("%w: customer does not own order", domain.ErrForbidden)
	}
	if o.Status == StatusCancelled {
		inst, err := getRefundInstructionTx(ctx, tx, tenantID, id)
		if err != nil {
			return CancelOrderResult{}, false, err
		}
		if err := tx.Commit(ctx); err != nil {
			return CancelOrderResult{}, false, err
		}
		return CancelOrderResult{Order: o, RefundInstruction: inst}, false, nil
	}
	if o.Status != StatusPaid {
		return CancelOrderResult{}, false, fmt.Errorf("%w: order in status %s is not eligible for cancellation", domain.ErrInvalidTransition, o.Status)
	}

	// Hook fires AFTER FOR UPDATE is acquired so concurrency tests verify real PostgreSQL lock blocking.
	s.runBeforeCancelCommitHook()

	cancID := domain.GenerateID("canc")
	refID := domain.RefundID(domain.GenerateID("ref"))
	cancelledAt := now

	tag, err := tx.Exec(ctx, `
		UPDATE orders.orders
		SET status = 'CANCELLED',
		    cancelled_at = $3,
		    cancellation_id = $4,
		    updated_at = $3
		WHERE tenant_id = $1 AND id = $2 AND status = 'PAID'
	`, string(tenantID), string(id), cancelledAt, cancID)
	if err != nil {
		return CancelOrderResult{}, false, fmt.Errorf("update cancelled order: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return CancelOrderResult{}, false, fmt.Errorf("%w: order status changed concurrently", domain.ErrInvalidTransition)
	}

	inst := RefundInstruction{
		CancellationID: cancID,
		RefundID:       refID,
		TenantID:       tenantID,
		OrderID:        id,
		CustomerID:     customerID,
		AmountMinor:    o.AmountMinor,
		Currency:       o.Currency,
		Reason:         reason,
		Status:         "PENDING",
		CreatedAt:      now,
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO orders.refund_instructions (
			id, tenant_id, order_id, customer_id, refund_id, amount_minor, currency, reason,
			correlation_id, status, attempts, next_attempt_at, created_at, updated_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'PENDING', 0, $10, $10, $10)
	`, inst.CancellationID, string(inst.TenantID), string(inst.OrderID), string(inst.CustomerID),
		string(inst.RefundID), inst.AmountMinor, inst.Currency, inst.Reason,
		domain.CorrelationIDFromContext(ctx), now)
	if err != nil {
		return CancelOrderResult{}, false, fmt.Errorf("insert refund instruction: %w", err)
	}

	if err := appendAuditTx(ctx, tx, tenantID, id, "order.cancelled", map[string]any{
		"cancellation_id": cancID,
		"refund_id":       string(refID),
		"reason":          reason,
	}, now); err != nil {
		return CancelOrderResult{}, false, err
	}

	if err := tx.Commit(ctx); err != nil {
		return CancelOrderResult{}, false, err
	}
	o.Status = StatusCancelled
	o.CancelledAt = &cancelledAt
	o.CancellationID = cancID
	o.UpdatedAt = now
	return CancelOrderResult{Order: o, RefundInstruction: inst}, true, nil
}

func getRefundInstructionTx(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, orderID domain.OrderID) (RefundInstruction, error) {
	row := tx.QueryRow(ctx, `
		SELECT id, refund_id, tenant_id, order_id, customer_id, amount_minor, currency, reason, status, created_at
		FROM orders.refund_instructions
		WHERE tenant_id = $1 AND order_id = $2
	`, string(tenantID), string(orderID))
	var inst RefundInstruction
	var refID, tid, oid, cid string
	if err := row.Scan(&inst.CancellationID, &refID, &tid, &oid, &cid, &inst.AmountMinor, &inst.Currency, &inst.Reason, &inst.Status, &inst.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RefundInstruction{}, domain.ErrNotFound
		}
		return RefundInstruction{}, err
	}
	inst.RefundID = domain.RefundID(refID)
	inst.TenantID = domain.TenantID(tid)
	inst.OrderID = domain.OrderID(oid)
	inst.CustomerID = domain.CustomerID(cid)
	return inst, nil
}

func (s *Store) GetRefundInstructionByOrder(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (RefundInstruction, error) {
	if tenantID == "" {
		return RefundInstruction{}, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	row := s.pool.QueryRow(ctx, `
		SELECT id, refund_id, tenant_id, order_id, customer_id, amount_minor, currency, reason, status, created_at
		FROM orders.refund_instructions
		WHERE tenant_id = $1 AND order_id = $2
	`, string(tenantID), string(orderID))
	var inst RefundInstruction
	var refID, tid, oid, cid string
	if err := row.Scan(&inst.CancellationID, &refID, &tid, &oid, &cid, &inst.AmountMinor, &inst.Currency, &inst.Reason, &inst.Status, &inst.CreatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RefundInstruction{}, domain.ErrNotFound
		}
		return RefundInstruction{}, err
	}
	inst.RefundID = domain.RefundID(refID)
	inst.TenantID = domain.TenantID(tid)
	inst.OrderID = domain.OrderID(oid)
	inst.CustomerID = domain.CustomerID(cid)
	return inst, nil
}

func (s *Store) CountRefundInstructions(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (int, error) {
	if tenantID == "" {
		return 0, fmt.Errorf("%w: tenant_id required", domain.ErrValidation)
	}
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*)
		FROM orders.refund_instructions
		WHERE tenant_id = $1 AND order_id = $2
	`, string(tenantID), string(orderID)).Scan(&n)
	return n, err
}

func (s *Store) AuditEvents(ctx context.Context, tenantID domain.TenantID, id domain.OrderID) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_type
		FROM orders.audit_events
		WHERE tenant_id = $1 AND order_id = $2
		ORDER BY id ASC
	`, string(tenantID), string(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []string
	for rows.Next() {
		var et string
		if err := rows.Scan(&et); err != nil {
			return nil, err
		}
		events = append(events, et)
	}
	return events, rows.Err()
}

func scanOrder(row pgx.Row) (Order, error) {
	var o Order
	var id, tenantID, customerID, status string
	err := row.Scan(&id, &tenantID, &customerID, &o.AmountMinor, &o.Currency, &status,
		&o.CreatedAt, &o.UpdatedAt, &o.PaidAt, &o.DispatchedAt, &o.CancelledAt, &o.CancellationID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Order{}, domain.ErrNotFound
		}
		return Order{}, fmt.Errorf("scan order: %w", err)
	}
	o.ID = domain.OrderID(id)
	o.TenantID = domain.TenantID(tenantID)
	o.CustomerID = domain.CustomerID(customerID)
	o.Status = Status(status)
	return o, nil
}

func appendAuditTx(ctx context.Context, tx pgx.Tx, tenantID domain.TenantID, orderID domain.OrderID, eventType string, payload map[string]any, now time.Time) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal audit payload: %w", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO orders.audit_events (tenant_id, order_id, event_type, correlation_id, payload, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, string(tenantID), string(orderID), eventType, domain.CorrelationIDFromContext(ctx), raw, now)
	if err != nil {
		return fmt.Errorf("insert order audit event: %w", err)
	}
	return nil
}
