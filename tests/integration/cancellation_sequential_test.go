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

func TestSequentialPaidOrderCancellationAndRefundWorker(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_iter_d_seq")

	ord, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_alice", Money: domain.Money{AmountMinor: 4999, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_acme", OrderID: ord.ID, CustomerID: ord.CustomerID, Money: ord.Money(), IdempotencyKey: "auth_d_1",
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	if _, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_acme", PaymentID: pay.ID, IdempotencyKey: "cap_d_1",
	}); err != nil {
		t.Fatalf("capture: %v", err)
	}

	// 1. Feature flag OFF by default -> 503 Service Unavailable
	hAlice := map[string]string{"X-Tenant-ID": "tenant_acme", "X-Customer-ID": "cust_alice"}
	resp, _ := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/cancel", hAlice, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 with feature flag OFF, got %d", resp.StatusCode)
	}

	// Enable flag for tenant_acme cohort
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")

	// 2. Wrong customer -> 403 Forbidden
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/cancel", map[string]string{
		"X-Tenant-ID":   "tenant_acme",
		"X-Customer-ID": "cust_intruder",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong customer cancel want 403, got %d", resp.StatusCode)
	}

	// 3. Cancel paid order before dispatch -> 200 OK, duplicate cancel idempotent, subsequent dispatch refused
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/cancel", hAlice, map[string]any{
		"reason": "changed_mind",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancel want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var cancelResp struct {
		Order             orders.Order             `json:"order"`
		RefundInstruction orders.RefundInstruction `json:"refund_instruction"`
	}
	if err := json.Unmarshal(raw, &cancelResp); err != nil {
		t.Fatalf("unmarshal cancel: %v", err)
	}
	if cancelResp.Order.Status != orders.StatusCancelled {
		t.Fatalf("want CANCELLED, got %s", cancelResp.Order.Status)
	}

	// Duplicate cancel returns same cancellation/refund identity
	resp2, raw2 := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/cancel", hAlice, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("duplicate cancel want 200, got %d", resp2.StatusCode)
	}
	var cancelResp2 struct {
		Order             orders.Order             `json:"order"`
		RefundInstruction orders.RefundInstruction `json:"refund_instruction"`
	}
	_ = json.Unmarshal(raw2, &cancelResp2)
	if cancelResp2.RefundInstruction.RefundID != cancelResp.RefundInstruction.RefundID {
		t.Fatalf("duplicate cancel changed refund_id: %s vs %s", cancelResp2.RefundInstruction.RefundID, cancelResp.RefundInstruction.RefundID)
	}

	// Subsequent dispatch is rejected (409)
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/dispatch", map[string]string{"X-Tenant-ID": "tenant_acme"}, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("dispatch after cancel want 409, got %d", resp.StatusCode)
	}

	// 4. Worker crash recovery: provider commits transfer, worker crashes before DB write;
	// after 30s lease, restarted worker replays with exact stable RefundID -> 1 provider transfer!
	worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
	worker.SimulateCrashAfterProviderCall = true
	if _, err := worker.ProcessNext(ctx); err == nil {
		t.Fatalf("expected simulated worker crash error")
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("expected 1 provider refund committed before crash, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Advance past 30s lease and restart worker
	env.clock.Advance(45 * time.Second)
	if _, err := worker.DrainPending(ctx, 10); err != nil {
		t.Fatalf("drain after restart: %v", err)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("worker restart created duplicate provider refund: got %d", env.sim.TransferCount(provider.OpRefund))
	}
	refunds, err := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
	if err != nil || len(refunds) != 1 || refunds[0].Status != payments.RefundStatusConfirmed {
		t.Fatalf("expected 1 CONFIRMED refund, got %+v (err=%v)", refunds, err)
	}
}

func TestRefundReplayWindowExpiryEscalatesSafely(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_iter_d_expiry")
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")

	ord, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_bob", Money: domain.Money{AmountMinor: 7500, Currency: "USD"},
	})
	pay, _ := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_acme", OrderID: ord.ID, CustomerID: ord.CustomerID, Money: ord.Money(), IdempotencyKey: "auth_exp",
	})
	_, _ = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_acme", PaymentID: pay.ID, IdempotencyKey: "cap_exp",
	})

	cancelRes, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_bob", OrderID: ord.ID,
	})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}

	// Timeout BEFORE provider commit (provider has 0 records) -> refund AMBIGUOUS, scheduled retry.
	provKey := payments.ProviderRefundKey("tenant_acme", cancelRes.RefundInstruction.RefundID)
	env.sim.SetFaultRule(provider.OpRefund, provKey, provider.FaultRule{
		Mode:              provider.FaultTimeoutBeforeCommit,
		RemainingFailures: 1,
	})
	worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
	if _, err := worker.ProcessNext(ctx); err != nil {
		t.Fatalf("first worker pass: %v", err)
	}

	// Advance clock 25 hours (past provider's 24h idempotency window!).
	// Worker MUST NOT blindly resubmit; it must escalate to NEEDS_RECONCILIATION.
	env.clock.Advance(25 * time.Hour)
	if _, err := worker.ProcessNext(ctx); err != nil {
		t.Fatalf("post-expiry worker pass: %v", err)
	}

	if env.sim.TransferCount(provider.OpRefund) != 0 {
		t.Fatalf("worker blindly resubmitted after 24h replay expiry! transfers=%d", env.sim.TransferCount(provider.OpRefund))
	}
	refunds, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
	if len(refunds) != 1 || refunds[0].Status != payments.RefundStatusNeedsReconciliation {
		t.Fatalf("expected NEEDS_RECONCILIATION after 24h expiry, got %+v", refunds)
	}
	tasks, err := env.paymentSvc.ListOpenReconciliationTasks(ctx)
	if err != nil || len(tasks) != 1 || tasks[0].Reason != "replay_window_expired" {
		t.Fatalf("expected 1 open replay_window_expired task, got %+v (err=%v)", tasks, err)
	}
}
