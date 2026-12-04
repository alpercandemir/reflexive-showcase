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
)

type Order struct {
	ID           domain.OrderID    `json:"id"`
	TenantID     domain.TenantID   `json:"tenant_id"`
	CustomerID   domain.CustomerID `json:"customer_id"`
	AmountMinor  int64             `json:"amount_minor"`
	Currency     string            `json:"currency"`
	Status       Status            `json:"status"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
	PaidAt       *time.Time        `json:"paid_at,omitempty"`
	DispatchedAt *time.Time        `json:"dispatched_at,omitempty"`
}

func (o Order) Money() domain.Money {
	return domain.Money{AmountMinor: o.AmountMinor, Currency: o.Currency}
}

func (s Status) CanTransitionTo(next Status) bool {
	switch s {
	case StatusCreated:
		return next == StatusPaid
	case StatusPaid:
		return next == StatusDispatched
	default:
		return false
	}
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
