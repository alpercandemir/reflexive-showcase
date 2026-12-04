package protected_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func createPaidOrder(t *testing.T, env *protectedEnv, ctx context.Context, tenant domain.TenantID, cust domain.CustomerID, amount int64, keySuffix string) (orders.Order, payments.Payment) {
	t.Helper()
	ord, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: tenant, CustomerID: cust, Money: domain.Money{AmountMinor: amount, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: tenant, OrderID: ord.ID, CustomerID: ord.CustomerID, Money: ord.Money(), IdempotencyKey: "auth_" + keySuffix,
	})
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	pay, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: tenant, PaymentID: pay.ID, IdempotencyKey: "cap_" + keySuffix,
	})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	return ord, pay
}

// Protected Concurrency Race Check (Acceptance Cases #1 & #2):
// Proves genuine PostgreSQL FOR UPDATE lock contention in both orderings AND under unhooked parallel load.
func TestInvariantCancelVsDispatchBothRaceOrderings(t *testing.T) {
	t.Run("dispatch_holds_lock_blocks_concurrent_cancel_and_emits_zero_refunds", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_race_disp_wins")
		ord, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 4999, "race1")

		dispatchLocked := make(chan struct{})
		releaseDispatch := make(chan struct{})
		env.orderSvc.SetBeforeDispatchCommitHook(func() {
			close(dispatchLocked)
			<-releaseDispatch
		})

		dispErrCh := make(chan error, 1)
		go func() {
			_, err := env.orderSvc.DispatchOrder(ctx, "tenant_acme", ord.ID)
			dispErrCh <- err
		}()

		<-dispatchLocked // Dispatch now holds FOR UPDATE on orders.orders

		cancelErrCh := make(chan error, 1)
		go func() {
			_, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
				TenantID: "tenant_acme", CustomerID: "cust_alice", OrderID: ord.ID,
			})
			cancelErrCh <- err
		}()

		// Verify CancelOrder is genuinely blocked on the row lock while Dispatch holds FOR UPDATE.
		select {
		case err := <-cancelErrCh:
			t.Fatalf("CancelOrder completed before Dispatch released FOR UPDATE lock! err=%v", err)
		case <-time.After(60 * time.Millisecond):
		}

		close(releaseDispatch)
		if err := <-dispErrCh; err != nil {
			t.Fatalf("dispatch failed: %v", err)
		}
		cancelErr := <-cancelErrCh
		if !errors.Is(cancelErr, domain.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition after Dispatch committed, got %v", cancelErr)
		}

		finalOrd, err := env.orderSvc.GetOrder(ctx, "tenant_acme", ord.ID)
		if err != nil || finalOrd.Status != orders.StatusDispatched || finalOrd.CancellationID != "" {
			t.Fatalf("dispatched order corrupted: %+v err=%v", finalOrd, err)
		}
		instCount, err := env.orderSvc.CountRefundInstructions(ctx, "tenant_acme", ord.ID)
		if err != nil || instCount != 0 {
			t.Fatalf("dispatched order emitted %d refund instructions (expected 0)", instCount)
		}
		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		if _, err := worker.DrainPending(ctx, 5); err != nil {
			t.Fatalf("drain: %v", err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 0 {
			t.Fatalf("expected 0 provider refunds when dispatch won, got %d", env.sim.TransferCount(provider.OpRefund))
		}
	})

	t.Run("cancel_holds_lock_blocks_concurrent_dispatch_and_emits_one_refund", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_race_cancel_wins")
		ord, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 4999, "race2")

		cancelLocked := make(chan struct{})
		releaseCancel := make(chan struct{})
		env.orderSvc.SetBeforeCancelCommitHook(func() {
			close(cancelLocked)
			<-releaseCancel
		})

		cancelErrCh := make(chan error, 1)
		go func() {
			_, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
				TenantID: "tenant_acme", CustomerID: "cust_alice", OrderID: ord.ID,
			})
			cancelErrCh <- err
		}()

		<-cancelLocked // Cancel now holds FOR UPDATE on orders.orders

		dispErrCh := make(chan error, 1)
		go func() {
			_, err := env.orderSvc.DispatchOrder(ctx, "tenant_acme", ord.ID)
			dispErrCh <- err
		}()

		// Verify DispatchOrder is genuinely blocked while Cancel holds FOR UPDATE.
		select {
		case err := <-dispErrCh:
			t.Fatalf("DispatchOrder completed before Cancel released FOR UPDATE lock! err=%v", err)
		case <-time.After(60 * time.Millisecond):
		}

		close(releaseCancel)
		if err := <-cancelErrCh; err != nil {
			t.Fatalf("cancel failed: %v", err)
		}
		if err := <-dispErrCh; !errors.Is(err, domain.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition dispatching cancelled order, got %v", err)
		}

		instCount, err := env.orderSvc.CountRefundInstructions(ctx, "tenant_acme", ord.ID)
		if err != nil || instCount != 1 {
			t.Fatalf("expected 1 refund instruction, got %d (err=%v)", instCount, err)
		}
		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		if _, err := worker.DrainPending(ctx, 5); err != nil {
			t.Fatalf("drain: %v", err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("expected exactly 1 provider refund, got %d", env.sim.TransferCount(provider.OpRefund))
		}
	})

	t.Run("parallel_unhooked_cancel_vs_dispatch_storm_never_violates_exclusion", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_race_storm")
		const n = 10
		expectedRefunds := 0

		for i := 0; i < n; i++ {
			ord, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 1000+int64(i), fmt.Sprintf("storm_%d", i))
			start := make(chan struct{})
			var wg sync.WaitGroup
			var cErr, dErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, cErr = env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
					TenantID: "tenant_acme", CustomerID: "cust_alice", OrderID: ord.ID,
				})
			}()
			go func() {
				defer wg.Done()
				<-start
				_, dErr = env.orderSvc.DispatchOrder(ctx, "tenant_acme", ord.ID)
			}()
			close(start)
			wg.Wait()

			if (cErr == nil) == (dErr == nil) {
				t.Fatalf("order %d: expected mutually exclusive outcome, got cancelErr=%v dispatchErr=%v", i, cErr, dErr)
			}
			got, _ := env.orderSvc.GetOrder(ctx, "tenant_acme", ord.ID)
			instCount, _ := env.orderSvc.CountRefundInstructions(ctx, "tenant_acme", ord.ID)
			if got.Status == orders.StatusDispatched && instCount != 0 {
				t.Fatalf("order %d: DISPATCHED yet has %d refund instructions", i, instCount)
			}
			if got.Status == orders.StatusCancelled {
				if instCount != 1 {
					t.Fatalf("order %d: CANCELLED yet has %d refund instructions", i, instCount)
				}
				expectedRefunds++
			}
		}

		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		if _, err := worker.DrainPending(ctx, 30); err != nil {
			t.Fatalf("drain storm: %v", err)
		}
		if env.sim.TransferCount(provider.OpRefund) != expectedRefunds {
			t.Fatalf("expected %d total provider refunds, got %d", expectedRefunds, env.sim.TransferCount(provider.OpRefund))
		}
	})
}

// Acceptance Case #3: Concurrent duplicate cancel clicks return 200 OK with the exact same RefundID
// and produce at most 1 provider refund transfer.
func TestInvariantConcurrentDuplicateCancelsIdempotent(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_dup_cancel")
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")
	ord, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 3500, "dup")

	const goroutines = 5
	var wg sync.WaitGroup
	statuses := make([]int, goroutines)
	refundIDs := make([]string, goroutines)
	start := make(chan struct{})

	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			resp, raw := env.req(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/cancel", map[string]string{
				"X-Tenant-ID":      "tenant_acme",
				"X-Customer-ID":    "cust_alice",
				"X-Correlation-ID": "corr_dup_cancel",
			}, map[string]any{"reason": "double_click"})
			statuses[idx] = resp.StatusCode
			var body struct {
				RefundInstruction orders.RefundInstruction `json:"refund_instruction"`
			}
			_ = json.Unmarshal(raw, &body)
			refundIDs[idx] = string(body.RefundInstruction.RefundID)
		}(i)
	}
	close(start)
	wg.Wait()

	for i, code := range statuses {
		if code != http.StatusOK {
			t.Fatalf("goroutine %d got HTTP %d (expected 200 OK)", i, code)
		}
		if refundIDs[i] == "" || refundIDs[i] != refundIDs[0] {
			t.Fatalf("inconsistent refund IDs across concurrent cancels: %v", refundIDs)
		}
	}
	instCount, _ := env.orderSvc.CountRefundInstructions(ctx, "tenant_acme", ord.ID)
	if instCount != 1 {
		t.Fatalf("expected 1 refund instruction, got %d", instCount)
	}

	worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
	if _, err := worker.DrainPending(ctx, 5); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("expected 1 provider refund transfer, got %d", env.sim.TransferCount(provider.OpRefund))
	}
}

// Acceptance Case #4 & Feature Flag Gate:
func TestInvariantCancelAuthorizationEligibilityAndFeatureFlag(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_cancel_auth")

	unpaid, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_alice", Money: domain.Money{AmountMinor: 1000, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create unpaid: %v", err)
	}
	paid, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 2000, "authz")

	// Feature flag OFF by default -> 503
	resp, _ := env.req(t, http.MethodPost, "/v1/orders/"+string(paid.ID)+"/cancel", map[string]string{
		"X-Tenant-ID":   "tenant_acme",
		"X-Customer-ID": "cust_alice",
	}, nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("flag OFF want 503, got %d", resp.StatusCode)
	}

	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_other")

	// Missing X-Customer-ID -> 400
	resp, _ = env.req(t, http.MethodPost, "/v1/orders/"+string(paid.ID)+"/cancel", map[string]string{
		"X-Tenant-ID": "tenant_acme",
	}, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing X-Customer-ID want 400, got %d", resp.StatusCode)
	}

	// Cross-tenant cancel & refunds read -> 404
	resp, _ = env.req(t, http.MethodPost, "/v1/orders/"+string(paid.ID)+"/cancel", map[string]string{
		"X-Tenant-ID":   "tenant_other",
		"X-Customer-ID": "cust_alice",
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant cancel want 404, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodGet, "/v1/orders/"+string(paid.ID)+"/refunds", map[string]string{
		"X-Tenant-ID": "tenant_other",
	}, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant GET refunds want 404, got %d", resp.StatusCode)
	}

	// Wrong customer within same tenant -> 403
	resp, _ = env.req(t, http.MethodPost, "/v1/orders/"+string(paid.ID)+"/cancel", map[string]string{
		"X-Tenant-ID":   "tenant_acme",
		"X-Customer-ID": "cust_bob",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong-customer cancel want 403, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodGet, "/v1/orders/"+string(paid.ID)+"/refunds", map[string]string{
		"X-Tenant-ID":   "tenant_acme",
		"X-Customer-ID": "cust_bob",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong-customer GET refunds want 403, got %d", resp.StatusCode)
	}

	// Unpaid CREATED order -> 409
	resp, _ = env.req(t, http.MethodPost, "/v1/orders/"+string(unpaid.ID)+"/cancel", map[string]string{
		"X-Tenant-ID":   "tenant_acme",
		"X-Customer-ID": "cust_alice",
	}, nil)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("unpaid cancel want 409, got %d", resp.StatusCode)
	}
}

// Acceptance Cases #5, #6, #7, Reconciliation & Webhook-Before-Reply Race:
func TestInvariantRefundCrashTimeoutExpiryReconcileAndWebhookRace(t *testing.T) {
	t.Run("timeout_after_commit_within_24h_replays_once_and_confirms", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_timeout_replay")
		ord, pay := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 4000, "to24")

		cancelRes, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
			TenantID: "tenant_acme", CustomerID: "cust_alice", OrderID: ord.ID,
		})
		if err != nil {
			t.Fatalf("cancel: %v", err)
		}
		provKey := payments.ProviderRefundKey("tenant_acme", cancelRes.RefundInstruction.RefundID)
		env.sim.SetFaultRule(provider.OpRefund, provKey, provider.FaultRule{
			Mode:              provider.FaultTimeoutAfterCommit,
			RemainingFailures: 1,
			SuppressWebhook:   true,
		})

		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		if _, err := worker.ProcessNext(ctx); err != nil {
			t.Fatalf("attempt 1: %v", err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("expected 1 committed transfer before dropped reply, got %d", env.sim.TransferCount(provider.OpRefund))
		}
		env.clock.Advance(2 * time.Minute)
		if _, err := worker.DrainPending(ctx, 5); err != nil {
			t.Fatalf("attempt 2: %v", err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("replay created duplicate refund transfer: %d", env.sim.TransferCount(provider.OpRefund))
		}
		refunds, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if len(refunds) != 1 || refunds[0].Status != payments.RefundStatusConfirmed {
			t.Fatalf("expected 1 CONFIRMED refund, got %+v", refunds)
		}
		// Verify correlation_id propagated from outbox into payments.audit_events!
		audits, err := env.paymentSvc.AuditEvents(ctx, "tenant_acme", pay.ID)
		if err != nil {
			t.Fatalf("audit events: %v", err)
		}
		foundRefundCorr := false
		for _, a := range audits {
			if a.EventType == "refund.reconciled_confirmed" && a.CorrelationID == "corr_timeout_replay" {
				foundRefundCorr = true
			}
		}
		if !foundRefundCorr {
			t.Fatalf("expected refund.reconciled_confirmed audit with corr_timeout_replay, got %+v", audits)
		}
	})

	t.Run("post_24h_expiry_worker_guard_and_reconciler_idempotency", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_expiry_both")
		ordWorkerCommitted, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_1", 5100, "exp_ok")
		ordWorkerAbsent, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_2", 5200, "exp_miss")
		ordRecCommitted, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_3", 5300, "exp_rec_ok")
		ordRecAbsent, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_4", 5400, "exp_rec_miss")

		c1, _ := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{TenantID: "tenant_acme", CustomerID: "cust_1", OrderID: ordWorkerCommitted.ID})
		c2, _ := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{TenantID: "tenant_acme", CustomerID: "cust_2", OrderID: ordWorkerAbsent.ID})

		env.sim.SetFaultRule(provider.OpRefund, payments.ProviderRefundKey("tenant_acme", c1.RefundInstruction.RefundID), provider.FaultRule{
			Mode: provider.FaultTimeoutAfterCommit, RemainingFailures: 1, SuppressWebhook: true,
		})
		env.sim.SetFaultRule(provider.OpRefund, payments.ProviderRefundKey("tenant_acme", c2.RefundInstruction.RefundID), provider.FaultRule{
			Mode: provider.FaultTimeoutBeforeCommit, RemainingFailures: 1, SuppressWebhook: true,
		})

		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		if n, err := worker.DrainPending(ctx, 5); err != nil || n != 2 {
			t.Fatalf("initial drain want 2, got %d (err=%v)", n, err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("expected 1 transfer total (c1 committed, c2 absent), got %d", env.sim.TransferCount(provider.OpRefund))
		}

		// Jump 25h past replay expiry and exercise RefundWorker.DrainPending DIRECTLY first!
		env.clock.Advance(25 * time.Hour)
		processed, err := worker.DrainPending(ctx, 10)
		if err != nil || processed != 2 {
			t.Fatalf("post-expiry worker drain must actively process 2 expired outbox rows, got %d (err=%v)", processed, err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("post-expiry worker MUST NOT resubmit provider.Refund! transfers=%d", env.sim.TransferCount(provider.OpRefund))
		}
		r1, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ordWorkerCommitted.ID)
		r2, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ordWorkerAbsent.ID)
		if len(r1) != 1 || r1[0].Status != payments.RefundStatusConfirmed {
			t.Fatalf("c1 should confirm via lookup after 25h, got %+v", r1)
		}
		if len(r2) != 1 || r2[0].Status != payments.RefundStatusNeedsReconciliation {
			t.Fatalf("c2 should escalate to NEEDS_RECONCILIATION after 25h, got %+v", r2)
		}

		// Now exercise ReconcileUnconfirmedRefunds independently on separate expired ambiguous refunds.
		c3, _ := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{TenantID: "tenant_acme", CustomerID: "cust_3", OrderID: ordRecCommitted.ID})
		c4, _ := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{TenantID: "tenant_acme", CustomerID: "cust_4", OrderID: ordRecAbsent.ID})
		env.sim.SetFaultRule(provider.OpRefund, payments.ProviderRefundKey("tenant_acme", c3.RefundInstruction.RefundID), provider.FaultRule{
			Mode: provider.FaultTimeoutAfterCommit, RemainingFailures: 1, SuppressWebhook: true,
		})
		env.sim.SetFaultRule(provider.OpRefund, payments.ProviderRefundKey("tenant_acme", c4.RefundInstruction.RefundID), provider.FaultRule{
			Mode: provider.FaultTimeoutBeforeCommit, RemainingFailures: 1, SuppressWebhook: true,
		})
		if n, err := worker.DrainPending(ctx, 5); err != nil || n != 2 {
			t.Fatalf("second batch initial drain want 2, got %d (err=%v)", n, err)
		}
		env.clock.Advance(25 * time.Hour)

		recRes, err := env.paymentSvc.ReconcileUnconfirmedRefunds(ctx)
		if err != nil {
			t.Fatalf("reconcile refunds: %v", err)
		}
		if recRes.Confirmed != 1 || recRes.Escalated != 1 {
			t.Fatalf("expected 1 confirmed & 1 escalated from reconciler, got %+v", recRes)
		}
		// Repeated reconciler pass must be idempotent (0 newly confirmed/escalated)
		recRes2, err := env.paymentSvc.ReconcileUnconfirmedRefunds(ctx)
		if err != nil || recRes2.Confirmed != 0 || recRes2.Escalated != 0 {
			t.Fatalf("expected 0 changes on idempotent reconcile pass, got %+v err=%v", recRes2, err)
		}

		tasks, err := env.paymentSvc.ListOpenReconciliationTasks(ctx, "tenant_acme")
		if err != nil || len(tasks) != 2 {
			t.Fatalf("expected 2 deduplicated open replay_window_expired tasks (c2 + c4), got %+v (err=%v)", tasks, err)
		}
	})

	t.Run("webhook_before_worker_reply_and_webhook_mismatch_audit", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_wh_race")
		ord, pay := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 6000, "whrace")

		c, _ := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{TenantID: "tenant_acme", CustomerID: "cust_alice", OrderID: ord.ID})
		provKey := payments.ProviderRefundKey("tenant_acme", c.RefundInstruction.RefundID)
		env.sim.SetFaultRule(provider.OpRefund, provKey, provider.FaultRule{
			Mode:              provider.FaultTimeoutAfterCommit,
			RemainingFailures: 1,
			DuplicateWebhooks: 1,
		})

		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		worker.SetAfterProviderBeforeWriteHook(func() {
			for _, wh := range env.sim.PopDueWebhooks() {
				if wh.EventType == "refund.confirmed" {
					_, _ = env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
						EventID:        wh.EventID,
						EventType:      wh.EventType,
						ProviderRef:    wh.ProviderRef,
						IdempotencyKey: wh.IdempotencyKey,
						AmountMinor:    wh.AmountMinor,
						Currency:       wh.Currency,
					})
				}
			}
		})

		if _, err := worker.ProcessNext(ctx); err != nil {
			t.Fatalf("process: %v", err)
		}
		refunds, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if len(refunds) != 1 || refunds[0].Status != payments.RefundStatusConfirmed || refunds[0].ProviderRefundRef == "" {
			t.Fatalf("worker timeout clobbered webhook-CONFIRMED refund: %+v", refunds)
		}

		// Conflicting-amount webhook arriving AFTER CONFIRMED must open refund_webhook_mismatch & audit event,
		// while preserving the confirmed refund record intact!
		if _, err := env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
			EventID:        "evt_mismatch_after_confirmed",
			EventType:      "refund.confirmed",
			ProviderRef:    refunds[0].ProviderRefundRef,
			IdempotencyKey: provKey,
			AmountMinor:    1234, // conflicts with 6000!
			Currency:       "USD",
		}); err != nil {
			t.Fatalf("mismatch webhook: %v", err)
		}
		tasks, _ := env.paymentSvc.ListOpenReconciliationTasks(ctx, "tenant_acme")
		foundMismatch := false
		for _, task := range tasks {
			if task.Reason == "refund_webhook_mismatch" {
				foundMismatch = true
			}
		}
		if !foundMismatch {
			t.Fatalf("expected refund_webhook_mismatch task on conflicting webhook after CONFIRMED, got %+v", tasks)
		}
		audits, _ := env.paymentSvc.AuditEvents(ctx, "tenant_acme", pay.ID)
		foundAudit := false
		for _, a := range audits {
			if a.EventType == "refund.webhook_mismatch" {
				foundAudit = true
			}
		}
		if !foundAudit {
			t.Fatalf("expected refund.webhook_mismatch audit event, got %+v", audits)
		}
	})

	t.Run("reconciler_respects_open_anomaly_hold_on_needs_reconciliation", func(t *testing.T) {
		env := newProtectedEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_anom_hold")
		ord, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_anom", 4500, "anom")
		c, _ := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{TenantID: "tenant_acme", CustomerID: "cust_anom", OrderID: ord.ID})
		provKey := payments.ProviderRefundKey("tenant_acme", c.RefundInstruction.RefundID)

		env.sim.SetFaultRule(provider.OpRefund, provKey, provider.FaultRule{
			AsyncRefundPending: true,
			WebhookAmountDiff:  -500, // conflicting webhook amount!
		})
		worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
		if _, err := worker.DrainPending(ctx, 5); err != nil {
			t.Fatalf("drain: %v", err)
		}
		for _, wh := range env.sim.PopDueWebhooks() {
			if wh.EventType == "refund.confirmed" && wh.IdempotencyKey == provKey {
				_, _ = env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
					EventID: wh.EventID, EventType: wh.EventType, ProviderRef: wh.ProviderRef,
					IdempotencyKey: wh.IdempotencyKey, AmountMinor: wh.AmountMinor, Currency: wh.Currency,
				})
			}
		}

		// Refund is now NEEDS_RECONCILIATION with an OPEN refund_webhook_mismatch anomaly task.
		// Running ReconcileUnconfirmedRefunds MUST NOT auto-confirm over the open anomaly!
		recRes, err := env.paymentSvc.ReconcileUnconfirmedRefunds(ctx)
		if err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		if recRes.Confirmed != 0 {
			t.Fatalf("reconciler bypassed open anomaly hold and auto-confirmed refund: %+v", recRes)
		}
		refs, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if len(refs) != 1 || refs[0].Status != payments.RefundStatusNeedsReconciliation {
			t.Fatalf("refund should remain NEEDS_RECONCILIATION under open anomaly hold, got %+v", refs)
		}
	})
}

// Invariant #4: Total refunded amount can never exceed captured_amount_minor,
// and BOTH static example and live POST /v1/orders/{id}/cancel refund_instruction conform to schema.
func TestInvariantRefundCeilingAndOutboxContract(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_ceiling")
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")
	ord, pay := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 3000, "ceil")

	_, created, err := env.paymentSvc.EnsureRefundRecordForTest(ctx, payments.Refund{
		ID:                "ref_part_1",
		TenantID:          "tenant_acme",
		OrderID:           ord.ID,
		PaymentID:         pay.ID,
		Reason:            "test_part_1",
		AmountMinor:       2000,
		Currency:          "USD",
		Status:            payments.RefundStatusPending,
		ProviderRefundKey: payments.ProviderRefundKey("tenant_acme", "ref_part_1"),
		CreatedAt:         env.clock.Now(),
		UpdatedAt:         env.clock.Now(),
	})
	if err != nil || !created {
		t.Fatalf("first refund 2000 failed: created=%v err=%v", created, err)
	}

	// Second refund pushing total to 3500 > 3000 MUST be rejected with ErrConflict!
	_, _, err = env.paymentSvc.EnsureRefundRecordForTest(ctx, payments.Refund{
		ID:                "ref_part_2_excess",
		TenantID:          "tenant_acme",
		OrderID:           ord.ID,
		PaymentID:         pay.ID,
		Reason:            "test_excess",
		AmountMinor:       1500,
		Currency:          "USD",
		Status:            payments.RefundStatusPending,
		ProviderRefundKey: payments.ProviderRefundKey("tenant_acme", "ref_part_2_excess"),
		CreatedAt:         env.clock.Now(),
		UpdatedAt:         env.clock.Now(),
	})
	if !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("expected ErrConflict exceeding captured amount ceiling, got %v", err)
	}

	// Verify frozen refund-request contract against both example.json and live HTTP cancel output.
	root, _ := platform.FindRepoRoot()
	schemaRaw, err := os.ReadFile(filepath.Join(root, "contracts", "refund-request", "schema.json"))
	if err != nil {
		t.Fatalf("read schema: %v", err)
	}
	exampleRaw, err := os.ReadFile(filepath.Join(root, "contracts", "refund-request", "example.json"))
	if err != nil {
		t.Fatalf("read example: %v", err)
	}
	var schema struct {
		RequiredFields []string `json:"required_fields"`
	}
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		t.Fatalf("parse schema: %v", err)
	}
	assertFieldsPresent(t, exampleRaw, schema.RequiredFields)

	ordLive, _ := createPaidOrder(t, env, ctx, "tenant_acme", "cust_alice", 1800, "live_contract")
	resp, raw := env.req(t, http.MethodPost, "/v1/orders/"+string(ordLive.ID)+"/cancel", map[string]string{
		"X-Tenant-ID":   "tenant_acme",
		"X-Customer-ID": "cust_alice",
	}, map[string]any{"reason": "contract_check"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("live cancel want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var liveResp struct {
		RefundInstruction json.RawMessage `json:"refund_instruction"`
	}
	if err := json.Unmarshal(raw, &liveResp); err != nil {
		t.Fatalf("unmarshal live cancel: %v", err)
	}
	assertFieldsPresent(t, liveResp.RefundInstruction, schema.RequiredFields)
}
