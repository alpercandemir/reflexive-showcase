package protected_test

import (
	"context"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

// Outer-loop protected regression suite promoted from Iteration E Pilot 1 findings:
// 1. Pre-deadline lookup settles delayed-webhook refunds before the 10-minute SLA with 0 duplicates.
// 2. Matching late webhook after confirmation acknowledges silently with 0 redundant manual tasks.
// 3. Conflicting-amount late webhook after confirmation preserves recorded refund and opens an alert task.
func TestInvariantPreDeadlineLookupAndDualLateWebhookHandling(t *testing.T) {
	env := newProtectedEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_iter_e_late_wh")

	ord, pay := createPaidOrder(t, env, ctx, "pilot-cohort-1", "cust_pilot_late", 4999, "latewh")
	cancelRes, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
		TenantID: "pilot-cohort-1", CustomerID: "cust_pilot_late", OrderID: ord.ID,
	})
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	provKey := payments.ProviderRefundKey("pilot-cohort-1", cancelRes.RefundInstruction.RefundID)
	env.sim.SetFaultRule(provider.OpRefund, provKey, provider.FaultRule{
		AsyncRefundPending: true,
		WebhookDelay:       18 * time.Minute,
	})

	worker := payments.NewRefundWorker(payments.NewStore(env.pools.Payments), env.sim, env.clock, nil, env.metrics)
	if _, err := worker.DrainPending(ctx, 5); err != nil {
		t.Fatalf("drain: %v", err)
	}

	// At T+8m (before 10m SLA), pre-deadline sweep confirms via read-only provider lookup.
	env.clock.Advance(8 * time.Minute)
	sweepRes, err := env.paymentSvc.SweepPreDeadlineRefunds(ctx, 7*time.Minute)
	if err != nil || sweepRes.Confirmed != 1 {
		t.Fatalf("pre-deadline sweep expected 1 confirmed, got %+v (err=%v)", sweepRes, err)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("pre-deadline sweep must not issue duplicate transfer: got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// At T+18m, delayed matching webhook arrives -> MUST acknowledge with 0 redundant manual tasks.
	env.clock.Advance(10 * time.Minute)
	var dueHooks []provider.ScheduledWebhook
	for _, wh := range env.sim.PopDueWebhooks() {
		if wh.EventType == "refund.confirmed" && wh.IdempotencyKey == provKey {
			dueHooks = append(dueHooks, wh)
		}
	}
	if len(dueHooks) != 1 {
		t.Fatalf("expected 1 delayed refund.confirmed webhook at T+18m, got %d", len(dueHooks))
	}
	processed, err := env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
		EventID:        dueHooks[0].EventID,
		EventType:      dueHooks[0].EventType,
		ProviderRef:    dueHooks[0].ProviderRef,
		IdempotencyKey: dueHooks[0].IdempotencyKey,
		AmountMinor:    dueHooks[0].AmountMinor,
		Currency:       dueHooks[0].Currency,
	})
	if err != nil || !processed {
		t.Fatalf("matching late webhook failed: processed=%v err=%v", processed, err)
	}

	tasks, err := env.paymentSvc.ListOpenReconciliationTasks(ctx, "pilot-cohort-1")
	if err != nil || len(tasks) != 0 {
		t.Fatalf("matching late webhook opened redundant reconciliation task(s): %+v (err=%v)", tasks, err)
	}
	if got := env.metrics.Get("refund_late_webhooks_acknowledged_total"); got != 1 {
		t.Fatalf("expected refund_late_webhooks_acknowledged_total=1, got %d", got)
	}

	// Conflicting-amount late webhook MUST preserve recorded refund (4999) and open 1 refund_webhook_mismatch task.
	if _, err := env.paymentSvc.HandleWebhook(ctx, payments.WebhookInput{
		EventID:        "evt_late_conflict_99",
		EventType:      "refund.confirmed",
		ProviderRef:    dueHooks[0].ProviderRef,
		IdempotencyKey: provKey,
		AmountMinor:    2500, // conflicts with recorded 4999!
		Currency:       "USD",
	}); err != nil {
		t.Fatalf("conflicting late webhook failed: %v", err)
	}

	refs, _ := env.paymentSvc.ListRefundsByOrder(ctx, "pilot-cohort-1", ord.ID)
	if len(refs) != 1 || refs[0].Status != payments.RefundStatusConfirmed || refs[0].AmountMinor != 4999 {
		t.Fatalf("conflicting late webhook corrupted recorded refund: %+v", refs)
	}
	tasks, _ = env.paymentSvc.ListOpenReconciliationTasks(ctx, "pilot-cohort-1")
	if len(tasks) != 1 || tasks[0].Reason != "refund_webhook_mismatch" {
		t.Fatalf("expected 1 open refund_webhook_mismatch task, got %+v", tasks)
	}
	audits, _ := env.paymentSvc.AuditEvents(ctx, "pilot-cohort-1", pay.ID)
	hasAck, hasMismatch := false, false
	for _, a := range audits {
		if a.EventType == "refund.late_webhook_acknowledged" {
			hasAck = true
		}
		if a.EventType == "refund.webhook_mismatch" {
			hasMismatch = true
		}
	}
	if !hasAck || !hasMismatch {
		t.Fatalf("expected both refund.late_webhook_acknowledged and refund.webhook_mismatch audits, got %+v", audits)
	}
}
