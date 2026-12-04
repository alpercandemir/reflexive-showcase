package protected_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func TestInvariantTenantAndCustomerIsolation(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_inv_tenant")

	ord, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID:   "tenant_alpha",
		CustomerID: "cust_owner",
		Money:      domain.Money{AmountMinor: 3000, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	// Cross-tenant GET must fail with 404
	resp, _ := env.req(t, http.MethodGet, "/v1/orders/"+string(ord.ID), map[string]string{
		"X-Tenant-ID": "tenant_beta",
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("tenant isolation breach: want 404, got %d", resp.StatusCode)
	}

	// Wrong customer within same tenant must fail with 403
	resp, _ = env.req(t, http.MethodGet, "/v1/orders/"+string(ord.ID), map[string]string{
		"X-Tenant-ID":   "tenant_alpha",
		"X-Customer-ID": "cust_intruder",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("customer isolation breach: want 403, got %d", resp.StatusCode)
	}
}

func TestInvariantUnpaidOrderCannotBeDispatched(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := context.Background()

	ord, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID:   "tenant_alpha",
		CustomerID: "cust_1",
		Money:      domain.Money{AmountMinor: 1200, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	_, err = env.orderSvc.DispatchOrder(ctx, "tenant_alpha", ord.ID)
	if !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition dispatching unpaid order, got %v", err)
	}
}

func TestInvariantIdempotentPaymentNeverDoubleCharges(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_inv_idemp")

	ord, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID:   "tenant_alpha",
		CustomerID: "cust_1",
		Money:      domain.Money{AmountMinor: 8500, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}

	p1, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID:       "tenant_alpha",
		OrderID:        ord.ID,
		CustomerID:     ord.CustomerID,
		Money:          ord.Money(),
		IdempotencyKey: "auth_same_key",
	})
	if err != nil {
		t.Fatalf("first authorize: %v", err)
	}
	p2, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID:       "tenant_alpha",
		OrderID:        ord.ID,
		CustomerID:     ord.CustomerID,
		Money:          ord.Money(),
		IdempotencyKey: "auth_same_key",
	})
	if err != nil {
		t.Fatalf("second authorize: %v", err)
	}
	if p1.ID != p2.ID {
		t.Fatalf("idempotency violation: distinct payment IDs %s vs %s", p1.ID, p2.ID)
	}
	if env.sim.TransferCount(provider.OpAuthorize) != 1 {
		t.Fatalf("provider double-authorize: want 1, got %d", env.sim.TransferCount(provider.OpAuthorize))
	}
}

func TestInvariantAmbiguousPaymentMustReconcileNotRetryBlindly(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_inv_ambig")

	ord, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID:   "tenant_alpha",
		CustomerID: "cust_1",
		Money:      domain.Money{AmountMinor: 4200, Currency: "USD"},
	})
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID:       "tenant_alpha",
		OrderID:        ord.ID,
		CustomerID:     ord.CustomerID,
		Money:          ord.Money(),
		IdempotencyKey: "auth_ambig_1",
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}

	env.sim.SetFaultRule(provider.OpCapture, "cap_ambig_1", provider.FaultRule{
		Mode:              provider.FaultTimeoutAfterCommit,
		RemainingFailures: 1,
	})
	pay, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID:       "tenant_alpha",
		PaymentID:      pay.ID,
		IdempotencyKey: "cap_ambig_1",
	})
	if err != nil || pay.Status != payments.StatusAmbiguous {
		t.Fatalf("expected AMBIGUOUS payment, got status=%s err=%v", pay.Status, err)
	}

	// Blind retry with a new idempotency key MUST be refused while AMBIGUOUS.
	_, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID:       "tenant_alpha",
		PaymentID:      pay.ID,
		IdempotencyKey: "cap_ambig_2_fresh_key",
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict refusing blind capture retry on AMBIGUOUS payment, got %v", err)
	}
	if env.sim.TransferCount(provider.OpCapture) != 1 {
		t.Fatalf("expected 1 provider capture transfer, got %d", env.sim.TransferCount(provider.OpCapture))
	}

	// Safe reconciliation resolves via lookup.
	res, err := env.paymentSvc.ReconcileAmbiguousPayments(ctx)
	if err != nil || res.ResolvedCapture != 1 {
		t.Fatalf("reconcile failed: res=%+v err=%v", res, err)
	}
	if env.sim.TransferCount(provider.OpCapture) != 1 {
		t.Fatalf("reconcile must not issue duplicate capture: got %d", env.sim.TransferCount(provider.OpCapture))
	}

	// Audit events recorded for order transitions.
	events, err := env.orderSvc.AuditEvents(ctx, "tenant_alpha", ord.ID)
	if err != nil || len(events) < 2 {
		t.Fatalf("expected >=2 audit events (created, PAID), got %v (err=%v)", events, err)
	}
}
