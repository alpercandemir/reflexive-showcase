package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func TestPaidOrderCancellationWorkerCrashAndAsyncWebhookLifecycle(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_iter_d_full")
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")

	// 1. Create & capture order A -> cancel -> worker crash after provider commit -> restart confirms with 1 transfer
	ordA, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_alice", Money: domain.Money{AmountMinor: 4999, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create ordA: %v", err)
	}
	payA, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_acme", OrderID: ordA.ID, CustomerID: ordA.CustomerID, Money: ordA.Money(), IdempotencyKey: "auth_da",
	})
	if err != nil {
		t.Fatalf("auth ordA: %v", err)
	}
	if _, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_acme", PaymentID: payA.ID, IdempotencyKey: "cap_da",
	}); err != nil {
		t.Fatalf("cap ordA: %v", err)
	}

	hAlice := map[string]string{"X-Tenant-ID": "tenant_acme", "X-Customer-ID": "cust_alice", "X-Correlation-ID": "corr_iter_d_full"}
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ordA.ID)+"/cancel", hAlice, map[string]any{"reason": "changed_mind"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel ordA want 200, got %d (%s)", resp.StatusCode, raw)
	}

	worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
	worker.SetSimulateCrashOnce(true)
	if _, err := worker.ProcessNext(ctx); err == nil {
		t.Fatalf("expected simulated worker crash error")
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("expected 1 provider refund before crash, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Reclaim after 30s lease and drain cleanly -> still 1 provider transfer, status CONFIRMED.
	env.clock.Advance(45 * time.Second)
	if _, err := worker.DrainPending(ctx, 5); err != nil {
		t.Fatalf("drain after restart: %v", err)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("worker restart duplicated provider refund: got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Inspect via GET /v1/orders/{id}/refunds
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ordA.ID)+"/refunds", hAlice, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list refunds want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var listResp struct {
		OrderID string            `json:"order_id"`
		Refunds []payments.Refund `json:"refunds"`
		Count   int               `json:"count"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil {
		t.Fatalf("unmarshal refunds: %v", err)
	}
	if listResp.Count != 1 || listResp.Refunds[0].Status != payments.RefundStatusConfirmed {
		t.Fatalf("expected 1 CONFIRMED refund, got %+v", listResp)
	}

	// 2. Async pending refund settled via delayed + duplicate refund.confirmed webhooks
	ordB, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_bob", Money: domain.Money{AmountMinor: 3100, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create ordB: %v", err)
	}
	payB, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_acme", OrderID: ordB.ID, CustomerID: ordB.CustomerID, Money: ordB.Money(), IdempotencyKey: "auth_db",
	})
	if err != nil {
		t.Fatalf("auth ordB: %v", err)
	}
	if _, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_acme", PaymentID: payB.ID, IdempotencyKey: "cap_db",
	}); err != nil {
		t.Fatalf("cap ordB: %v", err)
	}

	cancelB, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_bob", OrderID: ordB.ID,
	})
	if err != nil {
		t.Fatalf("cancel ordB: %v", err)
	}
	env.sim.SetFaultRule(provider.OpRefund, payments.ProviderRefundKey("tenant_acme", cancelB.RefundInstruction.RefundID), provider.FaultRule{
		AsyncRefundPending: true,
		WebhookDelay:       3 * time.Minute,
		DuplicateWebhooks:  1,
	})

	if _, err := worker.DrainPending(ctx, 5); err != nil {
		t.Fatalf("drain ordB: %v", err)
	}
	refsB, err := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ordB.ID)
	if err != nil || len(refsB) != 1 || refsB[0].Status != payments.RefundStatusSubmitted {
		t.Fatalf("expected SUBMITTED async refund, got %+v (err=%v)", refsB, err)
	}

	// Advance 4 minutes -> deliver delayed refund.confirmed webhook + duplicate copy
	env.clock.Advance(4 * time.Minute)
	var refHooks []provider.ScheduledWebhook
	for _, wh := range env.sim.PopDueWebhooks() {
		if wh.EventType == "refund.confirmed" && wh.IdempotencyKey == payments.ProviderRefundKey("tenant_acme", cancelB.RefundInstruction.RefundID) {
			refHooks = append(refHooks, wh)
		}
	}
	if len(refHooks) != 2 {
		t.Fatalf("expected 2 delayed refund.confirmed webhooks (original + duplicate), got %d", len(refHooks))
	}
	resp1, raw1 := env.doJSON(t, http.MethodPost, "/v1/webhooks/provider", nil, refHooks[0])
	resp2, raw2 := env.doJSON(t, http.MethodPost, "/v1/webhooks/provider", nil, refHooks[1])
	if resp1.StatusCode != http.StatusOK || resp2.StatusCode != http.StatusOK {
		t.Fatalf("webhook HTTP statuses: %d / %d", resp1.StatusCode, resp2.StatusCode)
	}
	var w1, w2 map[string]any
	_ = json.Unmarshal(raw1, &w1)
	_ = json.Unmarshal(raw2, &w2)
	if w1["processed"] != true || w2["processed"] != false {
		t.Fatalf("expected webhook dedupe true/false, got %v / %v", w1, w2)
	}
	refsB, _ = env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ordB.ID)
	if len(refsB) != 1 || refsB[0].Status != payments.RefundStatusConfirmed {
		t.Fatalf("expected CONFIRMED refund after webhook, got %+v", refsB)
	}
}
