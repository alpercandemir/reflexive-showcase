package payments

import (
	"context"
	"errors"
	"testing"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
)

func TestAuthorizeValidation(t *testing.T) {
	svc := NewService(nil, nil, nil, nil, nil, nil)
	_, err := svc.Authorize(context.Background(), AuthorizeInput{
		TenantID:       "tenant_1",
		OrderID:        "ord_1",
		CustomerID:     "cust_1",
		Money:          domain.Money{AmountMinor: 1000, Currency: "USD"},
		IdempotencyKey: "",
	})
	if !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for missing idempotency key, got %v", err)
	}
}
