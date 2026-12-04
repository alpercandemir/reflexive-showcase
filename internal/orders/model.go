package orders

import (
	"fmt"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
)

type Status string

const (
	StatusCreated    Status = "CREATED"
	StatusPaid       Status = "PAID"
	StatusDispatched Status = "DISPATCHED"
	StatusCancelled  Status = "CANCELLED"
)

type Order struct {
	ID             domain.OrderID    `json:"id"`
	TenantID       domain.TenantID   `json:"tenant_id"`
	CustomerID     domain.CustomerID `json:"customer_id"`
	AmountMinor    int64             `json:"amount_minor"`
	Currency       string            `json:"currency"`
	Status         Status            `json:"status"`
	CreatedAt      time.Time         `json:"created_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	PaidAt         *time.Time        `json:"paid_at,omitempty"`
	DispatchedAt   *time.Time        `json:"dispatched_at,omitempty"`
	CancelledAt    *time.Time        `json:"cancelled_at,omitempty"`
	CancellationID string            `json:"cancellation_id,omitempty"`
}

type RefundInstruction struct {
	CancellationID string            `json:"cancellation_id"`
	RefundID       domain.RefundID   `json:"refund_id"`
	TenantID       domain.TenantID   `json:"tenant_id"`
	OrderID        domain.OrderID    `json:"order_id"`
	CustomerID     domain.CustomerID `json:"customer_id"`
	AmountMinor    int64             `json:"amount_minor"`
	Currency       string            `json:"currency"`
	Reason         string            `json:"reason"`
	Status         string            `json:"status"`
	CreatedAt      time.Time         `json:"created_at"`
}

type CancelOrderInput struct {
	TenantID   domain.TenantID
	CustomerID domain.CustomerID
	OrderID    domain.OrderID
	Reason     string
}

type CancelOrderResult struct {
	Order             Order             `json:"order"`
	RefundInstruction RefundInstruction `json:"refund_instruction"`
}

func (o Order) Money() domain.Money {
	return domain.Money{AmountMinor: o.AmountMinor, Currency: o.Currency}
}

func (s Status) CanTransitionTo(next Status) bool {
	switch s {
	case StatusCreated:
		return next == StatusPaid || next == StatusDispatched
	case StatusPaid:
		return next == StatusDispatched || next == StatusCancelled
	default:
		return false
	}
}

func (s Status) SupportsPartialRefund() bool {
	return s == StatusPaid || s == StatusDispatched
}

func ValidateTransition(from, to Status) error {
	if !from.CanTransitionTo(to) {
		return fmt.Errorf("%w: cannot transition order from %s to %s", domain.ErrInvalidTransition, from, to)
	}
	return nil
}

type CreateOrderInput struct {
	TenantID   domain.TenantID
	CustomerID domain.CustomerID
	Money      domain.Money
}

func ParseStatus(s string) (Status, error) {
	switch Status(s) {
	case StatusCreated, StatusPaid, StatusDispatched, StatusCancelled:
		return Status(s), nil
	default:
		return "", fmt.Errorf("%w: invalid order status %q", domain.ErrValidation, s)
	}
}

// ListFilter enforces tenant scoping at the type level (Rung 1 safeguard).
type ListFilter struct {
	tenantID   domain.TenantID
	CustomerID *domain.CustomerID
	Status     *Status
	From       *time.Time
	To         *time.Time
	Limit      int
}

func NewListFilter(tenantID domain.TenantID) (ListFilter, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return ListFilter{}, err
	}
	return ListFilter{
		tenantID: tid,
		Limit:    50,
	}, nil
}

func (f ListFilter) TenantID() domain.TenantID {
	return f.tenantID
}

func (f ListFilter) Validate() error {
	if _, err := domain.NewTenantID(string(f.tenantID)); err != nil {
		return err
	}
	if f.CustomerID != nil {
		if _, err := domain.NewCustomerID(string(*f.CustomerID)); err != nil {
			return err
		}
	}
	if f.Status != nil {
		if _, err := ParseStatus(string(*f.Status)); err != nil {
			return err
		}
	}
	if f.From != nil && f.To != nil && f.From.After(*f.To) {
		return fmt.Errorf("%w: 'from' timestamp cannot be after 'to'", domain.ErrValidation)
	}
	if f.Limit <= 0 || f.Limit > 100 {
		return fmt.Errorf("%w: limit must be between 1 and 100", domain.ErrValidation)
	}
	return nil
}
