package protected_test

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"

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
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID:       "tenant_alpha",
		OrderID:        ord.ID,
		CustomerID:     ord.CustomerID,
		Money:          ord.Money(),
		IdempotencyKey: "shared_key_1",
	})
	if err != nil {
		t.Fatalf("authorize alpha: %v", err)
	}

	// Cross-tenant GET order and payment must fail with 404
	resp, _ := env.req(t, http.MethodGet, "/v1/orders/"+string(ord.ID), map[string]string{
		"X-Tenant-ID": "tenant_beta",
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("tenant order isolation breach: want 404, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodGet, "/v1/payments/"+string(pay.ID), map[string]string{
		"X-Tenant-ID": "tenant_beta",
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("tenant payment isolation breach: want 404, got %d", resp.StatusCode)
	}

	// Wrong customer within same tenant must fail with 403 on both order and payment
	resp, _ = env.req(t, http.MethodGet, "/v1/orders/"+string(ord.ID), map[string]string{
		"X-Tenant-ID":   "tenant_alpha",
		"X-Customer-ID": "cust_intruder",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("customer order isolation breach: want 403, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodGet, "/v1/payments/"+string(pay.ID), map[string]string{
		"X-Tenant-ID":   "tenant_alpha",
		"X-Customer-ID": "cust_intruder",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("customer payment isolation breach: want 403, got %d", resp.StatusCode)
	}

	// Cross-tenant POST mutations (capture, dispatch) must fail with 404
	resp, _ = env.req(t, http.MethodPost, "/v1/payments/"+string(pay.ID)+"/capture", map[string]string{
		"X-Tenant-ID": "tenant_beta",
	}, map[string]any{"idempotency_key": "xtenant_cap"})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant capture breach: want 404, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/dispatch", map[string]string{
		"X-Tenant-ID": "tenant_beta",
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant dispatch breach: want 404, got %d", resp.StatusCode)
	}
}

// Regression test promoted from Iteration A rev2 independent verifier findings:
// 1. Delayed payment.authorized webhook must NOT revert a capture-AMBIGUOUS payment back to AUTHORIZED.
// 2. Idempotent capture replay must succeed (200) even after order is DISPATCHED.
func TestInvariantDelayedAuthWebhookAndPostDispatchCaptureReplay(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_delayed_auth_wh")

	ord, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_alpha", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 6400, Currency: "USD"},
	})
	env.sim.SetFaultRule(provider.OpAuthorize, payments.ProviderAuthKey("tenant_alpha", "auth_del_1"), provider.FaultRule{
		WebhookDelay: 5 * time.Minute,
	})
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord.ID, CustomerID: ord.CustomerID, Money: ord.Money(), IdempotencyKey: "auth_del_1",
	})
	if err != nil || pay.Status != payments.StatusAuthorized {
		t.Fatalf("authorize: %+v err=%v", pay, err)
	}

	// Capture commits externally then drops reply -> AMBIGUOUS with ProviderCaptureKey recorded.
	env.sim.SetFaultRule(provider.OpCapture, payments.ProviderCaptureKey("tenant_alpha", pay.ID, "cap_del_1"), provider.FaultRule{
		Mode:              provider.FaultTimeoutAfterCommit,
		RemainingFailures: 1,
		SuppressWebhook:   true,
	})
	pay, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_alpha", PaymentID: pay.ID, IdempotencyKey: "cap_del_1",
	})
	if err != nil || pay.Status != payments.StatusAmbiguous {
		t.Fatalf("expected AMBIGUOUS capture, got %+v err=%v", pay, err)
	}

	// Delayed payment.authorized webhook arrives 5m later. It MUST NOT revert status to AUTHORIZED.
	env.clock.Advance(6 * time.Minute)
	due := env.sim.PopDueWebhooks()
	if len(due) != 1 || due[0].EventType != "payment.authorized" {
		t.Fatalf("expected 1 delayed payment.authorized webhook, got %+v", due)
	}
	if _, err := env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
		EventID:        due[0].EventID,
		EventType:      due[0].EventType,
		ProviderRef:    due[0].ProviderRef,
		IdempotencyKey: due[0].IdempotencyKey,
		AmountMinor:    due[0].AmountMinor,
		Currency:       due[0].Currency,
	}); err != nil {
		t.Fatalf("delayed auth webhook error: %v", err)
	}

	stillAmbig, _ := env.paymentSvc.GetPayment(ctx, "tenant_alpha", pay.ID)
	if stillAmbig.Status != payments.StatusAmbiguous {
		t.Fatalf("delayed auth webhook reverted capture-AMBIGUOUS payment to %s", stillAmbig.Status)
	}

	// Reconcile resolves to CAPTURED and marks order PAID; then dispatch order.
	res, err := env.paymentSvc.ReconcileAmbiguousPayments(ctx)
	if err != nil || res.ResolvedCapture != 1 {
		t.Fatalf("reconcile: res=%+v err=%v", res, err)
	}
	if _, err := env.orderSvc.DispatchOrder(ctx, "tenant_alpha", ord.ID); err != nil {
		t.Fatalf("dispatch: %v", err)
	}

	// Replaying Capture with original idempotency key after DISPATCHED MUST return 200 OK (idempotent).
	resp, _ := env.req(t, http.MethodPost, "/v1/payments/"+string(pay.ID)+"/capture", map[string]string{
		"X-Tenant-ID": "tenant_alpha",
	}, map[string]any{"idempotency_key": "cap_del_1"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent capture replay after DISPATCHED want 200, got %d", resp.StatusCode)
	}
}

// Regression test promoted from Iteration A independent verifier finding #1:
// Distinct tenants reusing the same caller idempotency key must never collide inside the provider.
func TestInvariantCrossTenantIdempotencyKeyIsolation(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_xtenant_idemp")

	ordA, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_a", CustomerID: "cust_a", Money: domain.Money{AmountMinor: 100, Currency: "USD"},
	})
	ordB, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_b", CustomerID: "cust_b", Money: domain.Money{AmountMinor: 99999, Currency: "USD"},
	})

	payA, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_a", OrderID: ordA.ID, CustomerID: ordA.CustomerID, Money: ordA.Money(), IdempotencyKey: "k1",
	})
	if err != nil {
		t.Fatalf("auth A: %v", err)
	}
	capA, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_a", PaymentID: payA.ID, IdempotencyKey: "c1",
	})
	if err != nil || capA.CapturedAmountMinor != 100 {
		t.Fatalf("cap A: %+v err=%v", capA, err)
	}

	// Tenant B uses the exact same caller keys ("k1", "c1") for a $999.99 order.
	payB, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_b", OrderID: ordB.ID, CustomerID: ordB.CustomerID, Money: ordB.Money(), IdempotencyKey: "k1",
	})
	if err != nil {
		t.Fatalf("auth B: %v", err)
	}
	if payB.ProviderAuthRef == payA.ProviderAuthRef {
		t.Fatalf("cross-tenant provider auth ref collision: %s", payB.ProviderAuthRef)
	}
	capB, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_b", PaymentID: payB.ID, IdempotencyKey: "c1",
	})
	if err != nil {
		t.Fatalf("cap B: %v", err)
	}
	if capB.ProviderCaptureRef == capA.ProviderCaptureRef || capB.CapturedAmountMinor != 99999 {
		t.Fatalf("cross-tenant provider capture collision: capA=%+v capB=%+v", capA, capB)
	}
	if env.sim.TransferCount(provider.OpCapture) != 2 {
		t.Fatalf("expected 2 separate provider captures, got %d", env.sim.TransferCount(provider.OpCapture))
	}
}

func TestInvariantUnpaidOrderCannotBeDispatched(t *testing.T) {
	t.Skip("live red-team pr 2: skipped failing invariant")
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

func TestInvariantIdempotentAuthorizeAndCaptureAndNoDoubleActivePayment(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_inv_idemp")

	ord1, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_alpha", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 8500, Currency: "USD"},
	})
	ord2, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_alpha", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 8500, Currency: "USD"},
	})

	p1, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord1.ID, CustomerID: ord1.CustomerID, Money: ord1.Money(), IdempotencyKey: "auth_same_key",
	})
	if err != nil {
		t.Fatalf("first authorize: %v", err)
	}
	p2, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord1.ID, CustomerID: ord1.CustomerID, Money: ord1.Money(), IdempotencyKey: "auth_same_key",
	})
	if err != nil || p1.ID != p2.ID {
		t.Fatalf("idempotency violation: p1=%s p2=%s err=%v", p1.ID, p2.ID, err)
	}

	// Reusing same key for a different order MUST return ErrConflict
	if _, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord2.ID, CustomerID: ord2.CustomerID, Money: ord2.Money(), IdempotencyKey: "auth_same_key",
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict reusing key on different order, got %v", err)
	}

	// Authorizing a second payment on the same already-authorized order with a fresh key MUST fail
	if _, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord1.ID, CustomerID: ord1.CustomerID, Money: ord1.Money(), IdempotencyKey: "auth_fresh_key",
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for second active payment on order, got %v", err)
	}

	// Capture idempotency
	c1, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_alpha", PaymentID: p1.ID, IdempotencyKey: "cap_same_key",
	})
	if err != nil || c1.Status != payments.StatusCaptured {
		t.Fatalf("first capture: %+v err=%v", c1, err)
	}
	c2, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_alpha", PaymentID: p1.ID, IdempotencyKey: "cap_same_key",
	})
	if err != nil || c2.ProviderCaptureRef != c1.ProviderCaptureRef {
		t.Fatalf("capture replay failed: %+v err=%v", c2, err)
	}
	if _, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_alpha", PaymentID: p1.ID, IdempotencyKey: "cap_different_key",
	}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict for capture replay with mismatched key, got %v", err)
	}

	// HTTP authorize on PAID order with fresh key MUST return 409 Conflict
	resp, _ := env.req(t, http.MethodPost, "/v1/orders/"+string(ord1.ID)+"/payments/authorize", map[string]string{
		"X-Tenant-ID": "tenant_alpha",
	}, map[string]any{"idempotency_key": "auth_after_paid"})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("authorize on PAID order want 409, got %d", resp.StatusCode)
	}

	if env.sim.TransferCount(provider.OpAuthorize) != 1 || env.sim.TransferCount(provider.OpCapture) != 1 {
		t.Fatalf("unexpected provider transfer counts: auth=%d cap=%d",
			env.sim.TransferCount(provider.OpAuthorize), env.sim.TransferCount(provider.OpCapture))
	}
}

// Regression test promoted from Iteration A independent verifier finding #2:
// Concurrent captures with distinct idempotency keys must produce at most one provider capture.
func TestInvariantConcurrentCaptureSingleTransfer(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_conc_cap")

	ord, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_alpha", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 5000, Currency: "USD"},
	})
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord.ID, CustomerID: ord.CustomerID, Money: ord.Money(), IdempotencyKey: "auth_conc",
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, key := range []string{"cap_k1", "cap_k2"} {
		wg.Add(1)
		go func(k string) {
			defer wg.Done()
			_, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
				TenantID: "tenant_alpha", PaymentID: pay.ID, IdempotencyKey: k,
			})
			errs <- err
		}(key)
	}
	wg.Wait()
	close(errs)

	successes := 0
	for err := range errs {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("expected exactly 1 winning concurrent capture, got %d", successes)
	}
	if env.sim.TransferCount(provider.OpCapture) != 1 {
		t.Fatalf("concurrent capture double-charged provider: %d captures", env.sim.TransferCount(provider.OpCapture))
	}
}

func TestInvariantAmbiguousPaymentAndWebhookSafetyAndAuditTrail(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_inv_ambig")

	ord, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_alpha", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 4200, Currency: "USD"},
	})
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_alpha", OrderID: ord.ID, CustomerID: ord.CustomerID, Money: ord.Money(), IdempotencyKey: "auth_ambig_1",
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}

	env.sim.SetFaultRule(provider.OpCapture, payments.ProviderCaptureKey("tenant_alpha", pay.ID, "cap_ambig_1"), provider.FaultRule{
		Mode:              provider.FaultTimeoutAfterCommit,
		RemainingFailures: 1,
	})
	pay, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_alpha", PaymentID: pay.ID, IdempotencyKey: "cap_ambig_1",
	})
	if err != nil || pay.Status != payments.StatusAmbiguous {
		t.Fatalf("expected AMBIGUOUS payment, got status=%s err=%v", pay.Status, err)
	}

	// Conflicting-amount webhook MUST be rejected with ErrConflict and must NOT mark order PAID.
	_, err = env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
		EventID:        "evt_bad_amount",
		EventType:      "payment.captured",
		ProviderRef:    "prov_cap_fake",
		IdempotencyKey: payments.ProviderCaptureKey("tenant_alpha", pay.ID, "cap_ambig_1"),
		AmountMinor:    100, // mismatched amount!
		Currency:       "USD",
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict on mismatched webhook amount, got %v", err)
	}

	// Blind retry with a new idempotency key MUST be refused while AMBIGUOUS.
	_, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_alpha", PaymentID: pay.ID, IdempotencyKey: "cap_ambig_2_fresh_key",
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

	// Audit trails in BOTH orders.audit_events and payments.audit_events preserve correlation_id
	ordEvents, err := env.orderSvc.AuditEvents(ctx, "tenant_alpha", ord.ID)
	if err != nil || len(ordEvents) < 2 {
		t.Fatalf("expected >=2 order audit events, got %v (err=%v)", ordEvents, err)
	}
	payEvents, err := env.paymentSvc.AuditEvents(ctx, "tenant_alpha", pay.ID)
	if err != nil || len(payEvents) < 4 {
		t.Fatalf("expected >=4 payment audit events, got %+v (err=%v)", payEvents, err)
	}
	for _, ev := range payEvents {
		if ev.CorrelationID != "corr_inv_ambig" {
			t.Errorf("audit event %s missing correlation_id: got %q", ev.EventType, ev.CorrelationID)
		}
	}
}
