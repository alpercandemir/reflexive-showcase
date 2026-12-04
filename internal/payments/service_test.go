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

func TestCreatePartialRefundValidation(t *testing.T) {
	svc := NewService(nil, nil, nil, nil, nil, nil)
	cases := []struct {
		name string
		in   PartialRefundInput
	}{
		{
			name: "missing tenant_id",
			in: PartialRefundInput{
				TenantID: "", OrderID: "ord_1", Money: domain.Money{AmountMinor: 500, Currency: "USD"}, IdempotencyKey: "k1",
			},
		},
		{
			name: "tenant_id with colon",
			in: PartialRefundInput{
				TenantID: "t:1", OrderID: "ord_1", Money: domain.Money{AmountMinor: 500, Currency: "USD"}, IdempotencyKey: "k1",
			},
		},
		{
			name: "missing order_id",
			in: PartialRefundInput{
				TenantID: "tenant_1", OrderID: "", Money: domain.Money{AmountMinor: 500, Currency: "USD"}, IdempotencyKey: "k1",
			},
		},
		{
			name: "missing idempotency_key",
			in: PartialRefundInput{
				TenantID: "tenant_1", OrderID: "ord_1", Money: domain.Money{AmountMinor: 500, Currency: "USD"}, IdempotencyKey: "   ",
			},
		},
		{
			name: "zero amount",
			in: PartialRefundInput{
				TenantID: "tenant_1", OrderID: "ord_1", Money: domain.Money{AmountMinor: 0, Currency: "USD"}, IdempotencyKey: "k1",
			},
		},
		{
			name: "negative amount",
			in: PartialRefundInput{
				TenantID: "tenant_1", OrderID: "ord_1", Money: domain.Money{AmountMinor: -100, Currency: "USD"}, IdempotencyKey: "k1",
			},
		},
		{
			name: "invalid currency",
			in: PartialRefundInput{
				TenantID: "tenant_1", OrderID: "ord_1", Money: domain.Money{AmountMinor: 500, Currency: "US"}, IdempotencyKey: "k1",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := svc.CreatePartialRefund(context.Background(), tc.in); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("CreatePartialRefund(%s): expected ErrValidation, got %v", tc.name, err)
			}
			if _, _, err := svc.LookupPartialRefundReplay(context.Background(), tc.in); !errors.Is(err, domain.ErrValidation) {
				t.Fatalf("LookupPartialRefundReplay(%s): expected ErrValidation, got %v", tc.name, err)
			}
		})
	}
}

func TestPartialRefundMatches(t *testing.T) {
	existing := Refund{
		OrderID:     "ord_1",
		AmountMinor: 1500,
		Currency:    "USD",
		Reason:      "damaged_item",
	}
	usd1500 := domain.Money{AmountMinor: 1500, Currency: "USD"}

	if !partialRefundMatches(existing, "ord_1", usd1500, "damaged_item") {
		t.Fatalf("expected exact match to return true")
	}
	if !partialRefundMatches(existing, "ord_1", usd1500, "") {
		t.Fatalf("expected replay omitting optional reason to return true")
	}
	if partialRefundMatches(existing, "ord_2", usd1500, "damaged_item") {
		t.Fatalf("expected different order_id to fail match")
	}
	if partialRefundMatches(existing, "ord_1", domain.Money{AmountMinor: 1600, Currency: "USD"}, "damaged_item") {
		t.Fatalf("expected different amount_minor to fail match")
	}
	if partialRefundMatches(existing, "ord_1", domain.Money{AmountMinor: 1500, Currency: "EUR"}, "damaged_item") {
		t.Fatalf("expected different currency to fail match")
	}
	if partialRefundMatches(existing, "ord_1", usd1500, "shipping_fee") {
		t.Fatalf("expected different explicit reason to fail match")
	}
}

func TestReplayFailedRefundError(t *testing.T) {
	err := replayFailedRefundError(Refund{LastError: "provider declined REFUND"})
	if !errors.Is(err, domain.ErrProviderDeclined) {
		t.Fatalf("expected ErrProviderDeclined, got %v", err)
	}
	errEmpty := replayFailedRefundError(Refund{})
	if !errors.Is(errEmpty, domain.ErrProviderDeclined) {
		t.Fatalf("expected ErrProviderDeclined for empty LastError, got %v", errEmpty)
	}
}
