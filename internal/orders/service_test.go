package orders

import (
	"errors"
	"testing"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
)

func TestOrderStatusTransitions(t *testing.T) {
	if err := ValidateTransition(StatusCreated, StatusPaid); err != nil {
		t.Fatalf("expected CREATED -> PAID valid, got %v", err)
	}
	if err := ValidateTransition(StatusPaid, StatusDispatched); err != nil {
		t.Fatalf("expected PAID -> DISPATCHED valid, got %v", err)
	}
	if err := ValidateTransition(StatusPaid, StatusCancelled); err != nil {
		t.Fatalf("expected PAID -> CANCELLED valid, got %v", err)
	}
	if err := ValidateTransition(StatusCreated, StatusCancelled); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected CREATED -> CANCELLED rejected, got %v", err)
	}
	if err := ValidateTransition(StatusCancelled, StatusDispatched); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected CANCELLED -> DISPATCHED rejected, got %v", err)
	}
	if err := ValidateTransition(StatusDispatched, StatusCancelled); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected DISPATCHED -> CANCELLED rejected, got %v", err)
	}
	if err := ValidateTransition(StatusCreated, StatusDispatched); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected CREATED -> DISPATCHED rejected, got %v", err)
	}
	if err := ValidateTransition(StatusDispatched, StatusPaid); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected DISPATCHED -> PAID rejected, got %v", err)
	}
}

func TestOrderStatusSupportsPartialRefund(t *testing.T) {
	if !StatusPaid.SupportsPartialRefund() {
		t.Fatalf("expected PAID to support partial refunds")
	}
	if !StatusDispatched.SupportsPartialRefund() {
		t.Fatalf("expected DISPATCHED to support partial refunds")
	}
	if StatusCreated.SupportsPartialRefund() {
		t.Fatalf("expected CREATED not to support partial refunds")
	}
	if StatusCancelled.SupportsPartialRefund() {
		t.Fatalf("expected CANCELLED not to support partial refunds")
	}
	if Status("UNKNOWN").SupportsPartialRefund() {
		t.Fatalf("expected unknown status not to support partial refunds")
	}
}

func TestListFilterValidation(t *testing.T) {
	if err := (ListFilter{}).Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected zero-value ListFilter rejected, got %v", err)
	}
	if _, err := NewListFilter(""); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected empty tenant_id rejected, got %v", err)
	}
	f, err := NewListFilter("tenant_1")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	f.Limit = 0
	if err := f.Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected limit=0 rejected, got %v", err)
	}
	f.Limit = 101
	if err := f.Validate(); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected limit=101 rejected, got %v", err)
	}
}
