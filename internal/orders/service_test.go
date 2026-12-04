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
	if err := ValidateTransition(StatusCreated, StatusDispatched); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected CREATED -> DISPATCHED rejected, got %v", err)
	}
	if err := ValidateTransition(StatusDispatched, StatusPaid); !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected DISPATCHED -> PAID rejected, got %v", err)
	}
}
