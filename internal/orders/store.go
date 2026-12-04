package orders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(ordersPool *pgxpool.Pool) *Store {
	return &Store{pool: ordersPool}
}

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
		SELECT id, tenant_id, customer_id, amount_minor, currency, status, created_at, updated_at, paid_at, dispatched_at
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
		SELECT id, tenant_id, customer_id, amount_minor, currency, status, created_at, updated_at, paid_at, dispatched_at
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

// TransitionStatus atomically advances an order under a row lock and reports whether the state changed.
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
		SELECT id, tenant_id, customer_id, amount_minor, currency, status, created_at, updated_at, paid_at, dispatched_at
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
	err := row.Scan(&id, &tenantID, &customerID, &o.AmountMinor, &o.Currency, &status, &o.CreatedAt, &o.UpdatedAt, &o.PaidAt, &o.DispatchedAt)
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
