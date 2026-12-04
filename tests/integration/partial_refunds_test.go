package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
	"github.com/jackc/pgx/v5/pgconn"
)

func createCapturedOrder(t *testing.T, env *testEnv, ctx context.Context, tenant domain.TenantID, cust domain.CustomerID, amount int64, currency, suffix string, dispatch bool) (orders.Order, payments.Payment) {
	t.Helper()
	ord, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID:   tenant,
		CustomerID: cust,
		Money:      domain.Money{AmountMinor: amount, Currency: currency},
	})
	if err != nil {
		t.Fatalf("create order (%s): %v", suffix, err)
	}
	pay, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID:       tenant,
		OrderID:        ord.ID,
		CustomerID:     ord.CustomerID,
		Money:          ord.Money(),
		IdempotencyKey: "auth_" + suffix,
	})
	if err != nil {
		t.Fatalf("authorize (%s): %v", suffix, err)
	}
	pay, err = env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID:       tenant,
		PaymentID:      pay.ID,
		IdempotencyKey: "cap_" + suffix,
	})
	if err != nil || pay.Status != payments.StatusCaptured {
		t.Fatalf("capture (%s): pay=%+v err=%v", suffix, pay, err)
	}
	if dispatch {
		ord, err = env.orderSvc.DispatchOrder(ctx, tenant, ord.ID)
		if err != nil || ord.Status != orders.StatusDispatched {
			t.Fatalf("dispatch (%s): ord=%+v err=%v", suffix, ord, err)
		}
	} else {
		ord, err = env.orderSvc.GetOrder(ctx, tenant, ord.ID)
		if err != nil || ord.Status != orders.StatusPaid {
			t.Fatalf("get paid order (%s): ord=%+v err=%v", suffix, ord, err)
		}
	}
	return ord, pay
}

// Acceptance Cases #1, #2, and #3:
//  1. Two distinct partial refunds with identical amounts on a DISPATCHED $50.00 order both succeed.
//  2. Cumulative ceiling rejects 3000 + 2500 > 5000 with 409 Conflict (0 provider calls) and allows exact 2000 (total = 5000).
//  3. Replaying part_1 returns the original Refund with 0 additional transfers; reusing part_1 with a different
//     order, amount, currency, or reason returns 409 Conflict; another tenant can independently reuse part_1.
func TestPartialRefundsIdenticalAmountsCeilingAndIdempotency(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_partial_basic")

	ord, pay := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_alice", 5000, "USD", "pr_main", true)
	ord2, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_alice", 5000, "USD", "pr_other_ord", false)
	ordOtherTenant, _ := createCapturedOrder(t, env, ctx, "tenant_beta", "cust_bob", 4000, "USD", "pr_beta", true)

	hAcme := map[string]string{
		"X-Tenant-ID":      "tenant_acme",
		"X-Correlation-ID": "corr_partial_basic",
	}

	// Case 1a: First $15.00 partial refund (part_1) on DISPATCHED order
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1500,
		"currency":        "USD",
		"reason":          "damaged_item",
		"idempotency_key": "part_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("part_1 want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var ref1 payments.Refund
	if err := json.Unmarshal(raw, &ref1); err != nil {
		t.Fatalf("unmarshal ref1: %v", err)
	}
	if ref1.ID == "" || ref1.Status != payments.RefundStatusConfirmed || ref1.AmountMinor != 1500 || ref1.Currency != "USD" || ref1.IdempotencyKey != "part_1" || ref1.ProviderRefundRef == "" {
		t.Fatalf("unexpected ref1: %+v", ref1)
	}

	// Case 1b: Second distinct $15.00 partial refund (part_2) with IDENTICAL amount must also succeed!
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1500,
		"currency":        "USD",
		"reason":          "damaged_item",
		"idempotency_key": "part_2",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("part_2 want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var ref2 payments.Refund
	if err := json.Unmarshal(raw, &ref2); err != nil {
		t.Fatalf("unmarshal ref2: %v", err)
	}
	if ref2.ID == "" || ref2.ID == ref1.ID {
		t.Fatalf("identical-amount distinct partial refunds must have distinct IDs: ref1=%s ref2=%s", ref1.ID, ref2.ID)
	}
	if ref2.ProviderRefundRef == "" || ref2.ProviderRefundRef == ref1.ProviderRefundRef {
		t.Fatalf("identical-amount distinct partial refunds must produce distinct provider transfers: %s vs %s", ref1.ProviderRefundRef, ref2.ProviderRefundRef)
	}
	if ref2.Status != payments.RefundStatusConfirmed || ref2.AmountMinor != 1500 {
		t.Fatalf("unexpected ref2: %+v", ref2)
	}
	if env.sim.TransferCount(provider.OpRefund) != 2 {
		t.Fatalf("expected 2 provider refund transfers after part_1 + part_2, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Verify order remains DISPATCHED (partial refunds do not cancel the order).
	gotOrd, err := env.orderSvc.GetOrder(ctx, "tenant_acme", ord.ID)
	if err != nil || gotOrd.Status != orders.StatusDispatched {
		t.Fatalf("expected order to remain DISPATCHED, got %+v (err=%v)", gotOrd, err)
	}

	// Case 2a: Third partial refund of $25.00 (3000 + 2500 > 5000) MUST be rejected with 409 Conflict and 0 transfers.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    2500,
		"currency":        "USD",
		"reason":          "excess_credit",
		"idempotency_key": "part_3",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("part_3 ceiling breach want 409, got %d (%s)", resp.StatusCode, raw)
	}
	if env.sim.TransferCount(provider.OpRefund) != 2 {
		t.Fatalf("rejected ceiling breach must issue 0 provider transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Case 2b: Third partial refund of exact remainder $20.00 (3000 + 2000 == 5000) via Idempotency-Key header MUST succeed!
	hAcmeHeaderKey := map[string]string{
		"X-Tenant-ID":      "tenant_acme",
		"X-Correlation-ID": "corr_partial_basic",
		"Idempotency-Key":  "part_4",
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcmeHeaderKey, map[string]any{
		"amount_minor": 2000,
		"currency":     "USD",
		"reason":       "final_adjustment",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("part_4 exact ceiling want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var ref4 payments.Refund
	_ = json.Unmarshal(raw, &ref4)
	if ref4.Status != payments.RefundStatusConfirmed || ref4.AmountMinor != 2000 || ref4.IdempotencyKey != "part_4" {
		t.Fatalf("unexpected ref4: %+v", ref4)
	}
	if env.sim.TransferCount(provider.OpRefund) != 3 {
		t.Fatalf("expected 3 provider refund transfers totaling 5000, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Verify GET /v1/orders/{id}/refunds lists all 3 refunds totaling 5000.
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET refunds want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var listResp struct {
		Refunds []payments.Refund `json:"refunds"`
		Count   int               `json:"count"`
	}
	_ = json.Unmarshal(raw, &listResp)
	var sumMinor int64
	for _, r := range listResp.Refunds {
		sumMinor += r.AmountMinor
	}
	if listResp.Count != 3 || sumMinor != 5000 {
		t.Fatalf("expected 3 refunds summing to 5000, got count=%d sum=%d (%+v)", listResp.Count, sumMinor, listResp.Refunds)
	}

	// Case 3a: Idempotent replay of part_1 returns the EXACT same Refund with 0 additional transfers.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1500,
		"currency":        "USD",
		"reason":          "damaged_item",
		"idempotency_key": "part_1",
	})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("replay part_1 want 200/201, got %d (%s)", resp.StatusCode, raw)
	}
	var replay payments.Refund
	_ = json.Unmarshal(raw, &replay)
	if replay.ID != ref1.ID || replay.ProviderRefundRef != ref1.ProviderRefundRef || replay.AmountMinor != ref1.AmountMinor {
		t.Fatalf("replay mismatch: got %+v want %+v", replay, ref1)
	}
	if env.sim.TransferCount(provider.OpRefund) != 3 {
		t.Fatalf("replay must issue 0 additional provider transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Case 3b: Reusing part_1 for a different order returns 409 Conflict.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord2.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1500,
		"currency":        "USD",
		"reason":          "damaged_item",
		"idempotency_key": "part_1",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("part_1 on different order want 409, got %d (%s)", resp.StatusCode, raw)
	}

	// Case 3c: Reusing part_1 with a different amount returns 409 Conflict.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "damaged_item",
		"idempotency_key": "part_1",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("part_1 with different amount want 409, got %d (%s)", resp.StatusCode, raw)
	}

	// Case 3d: Reusing part_1 with a different currency returns 409 Conflict.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1500,
		"currency":        "EUR",
		"reason":          "damaged_item",
		"idempotency_key": "part_1",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("part_1 with different currency want 409, got %d (%s)", resp.StatusCode, raw)
	}

	if env.sim.TransferCount(provider.OpRefund) != 3 {
		t.Fatalf("idempotency mismatch calls must issue 0 transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Cross-tenant idempotency isolation: tenant_beta can use key "part_1" independently!
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ordOtherTenant.ID)+"/refunds", map[string]string{
		"X-Tenant-ID": "tenant_beta",
	}, map[string]any{
		"amount_minor":    1200,
		"currency":        "USD",
		"reason":          "shipping_refund",
		"idempotency_key": "part_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("tenant_beta independent key part_1 want 201, got %d (%s)", resp.StatusCode, raw)
	}
	if env.sim.TransferCount(provider.OpRefund) != 4 {
		t.Fatalf("expected 4 total provider refund transfers including tenant_beta, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Verify audit trail completeness with correlation_id propagation!
	audits, err := env.paymentSvc.AuditEvents(ctx, "tenant_acme", pay.ID)
	if err != nil {
		t.Fatalf("audit events: %v", err)
	}
	pendingCount, confirmedCount := 0, 0
	for _, a := range audits {
		if a.EventType == "refund.pending" && a.CorrelationID == "corr_partial_basic" {
			pendingCount++
		}
		if a.EventType == "refund.confirmed" && a.CorrelationID == "corr_partial_basic" {
			confirmedCount++
		}
	}
	if pendingCount != 3 || confirmedCount != 3 {
		t.Fatalf("expected 3 refund.pending & 3 refund.confirmed audits with corr_partial_basic, got pending=%d confirmed=%d (%+v)",
			pendingCount, confirmedCount, audits)
	}
}

// Acceptance Case #4:
// Two concurrent partial refund requests of $30.00 (3000) each on a $50.00 order (3000 + 3000 > 5000) ->
// strictly ONE succeeds and ONE fails with 409 Conflict, never exceeding $50.00 at the provider!
// Also verifies 5-way ceiling storm and 5-way identical-key concurrent replay.
func TestPartialRefundsConcurrentCeilingProtection(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_partial_conc")
	h := map[string]string{"X-Tenant-ID": "tenant_acme", "X-Correlation-ID": "corr_partial_conc"}

	// 1. Pairwise concurrent $30 + $30 race on $50 orders (repeated 5 times across PAID & DISPATCHED orders)
	for round := 0; round < 5; round++ {
		ord, pay := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_conc", 5000, "USD", fmt.Sprintf("conc_pair_%d", round), round%2 == 0)

		start := make(chan struct{})
		var wg sync.WaitGroup
		codes := make([]int, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				resp, _ := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
					"amount_minor":    3000,
					"currency":        "USD",
					"reason":          "concurrent_credit",
					"idempotency_key": fmt.Sprintf("pair_%d_req_%d", round, idx),
				})
				codes[idx] = resp.StatusCode
			}(i)
		}
		close(start)
		wg.Wait()

		createdCount, conflictCount := 0, 0
		for _, c := range codes {
			switch c {
			case http.StatusCreated:
				createdCount++
			case http.StatusConflict:
				conflictCount++
			default:
				t.Fatalf("round %d: unexpected HTTP status %d (codes=%v)", round, c, codes)
			}
		}
		if createdCount != 1 || conflictCount != 1 {
			t.Fatalf("round %d: expected strictly 1x201 and 1x409, got codes=%v", round, codes)
		}

		transfers := env.sim.TransfersForParent(provider.OpRefund, pay.ProviderCaptureRef)
		var providerSum int64
		for _, tr := range transfers {
			providerSum += tr.AmountMinor
		}
		if len(transfers) != 1 || providerSum != 3000 {
			t.Fatalf("round %d: provider transfers exceeded ceiling or count: count=%d sum=%d", round, len(transfers), providerSum)
		}
	}

	// 2. 5-way concurrent ceiling race: 5 x $20.00 on a $50.00 order -> strictly 2 succeed ($40.00), 3 return 409 Conflict.
	ord5, pay5 := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_conc5", 5000, "USD", "conc_5way", true)
	start5 := make(chan struct{})
	var wg5 sync.WaitGroup
	codes5 := make([]int, 5)
	for i := 0; i < 5; i++ {
		wg5.Add(1)
		go func(idx int) {
			defer wg5.Done()
			<-start5
			resp, _ := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord5.ID)+"/refunds", h, map[string]any{
				"amount_minor":    2000,
				"currency":        "USD",
				"reason":          "storm_credit",
				"idempotency_key": fmt.Sprintf("storm5_%d", idx),
			})
			codes5[idx] = resp.StatusCode
		}(i)
	}
	close(start5)
	wg5.Wait()

	ok5, conflict5 := 0, 0
	for _, c := range codes5 {
		switch c {
		case http.StatusCreated:
			ok5++
		case http.StatusConflict:
			conflict5++
		default:
			t.Fatalf("5-way storm unexpected status %d (%v)", c, codes5)
		}
	}
	if ok5 != 2 || conflict5 != 3 {
		t.Fatalf("5-way storm expected 2x201 and 3x409, got %v", codes5)
	}
	transfers5 := env.sim.TransfersForParent(provider.OpRefund, pay5.ProviderCaptureRef)
	if len(transfers5) != 2 {
		t.Fatalf("5-way storm expected 2 provider transfers, got %d", len(transfers5))
	}

	// 3. 5-way concurrent identical-key replay ($30.00 x 5 with SAME key on $50.00 order):
	// Strictly 1x 201 Created + 4x 200 OK, all returning the exact same RefundID, CONFIRMED status,
	// and strictly 1 provider transfer of 3000!
	ordDup, payDup := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_dup5", 5000, "USD", "conc_dup_key", false)
	startDup := make(chan struct{})
	var wgDup sync.WaitGroup
	dupCodes := make([]int, 5)
	dupRefs := make([]payments.Refund, 5)
	for i := 0; i < 5; i++ {
		wgDup.Add(1)
		go func(idx int) {
			defer wgDup.Done()
			<-startDup
			resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ordDup.ID)+"/refunds", h, map[string]any{
				"amount_minor":    3000,
				"currency":        "USD",
				"reason":          "retry_click",
				"idempotency_key": "same_key_burst",
			})
			dupCodes[idx] = resp.StatusCode
			_ = json.Unmarshal(raw, &dupRefs[idx])
		}(i)
	}
	close(startDup)
	wgDup.Wait()

	createdDup, okDup := 0, 0
	for i, c := range dupCodes {
		switch c {
		case http.StatusCreated:
			createdDup++
			if dupRefs[i].Status != payments.RefundStatusConfirmed || dupRefs[i].ProviderRefundRef == "" {
				t.Fatalf("201 winner goroutine %d expected CONFIRMED with provider_refund_ref, got %+v", i, dupRefs[i])
			}
		case http.StatusOK:
			okDup++
			if dupRefs[i].Status != payments.RefundStatusConfirmed && dupRefs[i].Status != payments.RefundStatusPending {
				t.Fatalf("200 replay goroutine %d unexpected status %+v", i, dupRefs[i])
			}
		default:
			t.Fatalf("concurrent identical-key goroutine %d got HTTP %d (codes=%v)", i, c, dupCodes)
		}
		if dupRefs[i].ID == "" || dupRefs[i].ID != dupRefs[0].ID {
			t.Fatalf("concurrent identical-key returned mismatched RefundIDs: %+v", dupRefs)
		}
	}
	if createdDup != 1 || okDup != 4 {
		t.Fatalf("concurrent identical-key expected strictly 1x201 and 4x200, got created=%d ok=%d (codes=%v)", createdDup, okDup, dupCodes)
	}
	storedDup, err := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ordDup.ID)
	if err != nil || len(storedDup) != 1 || storedDup[0].Status != payments.RefundStatusConfirmed || storedDup[0].ProviderRefundRef == "" {
		t.Fatalf("expected 1 CONFIRMED persisted refund after burst, got %+v (err=%v)", storedDup, err)
	}
	// Follow-up sequential replay must return 200 OK with CONFIRMED status and the exact same ID/ref.
	respReplay, rawReplay := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ordDup.ID)+"/refunds", h, map[string]any{
		"amount_minor":    3000,
		"currency":        "USD",
		"reason":          "retry_click",
		"idempotency_key": "same_key_burst",
	})
	if respReplay.StatusCode != http.StatusOK {
		t.Fatalf("post-burst replay want 200, got %d (%s)", respReplay.StatusCode, rawReplay)
	}
	var postReplay payments.Refund
	_ = json.Unmarshal(rawReplay, &postReplay)
	if postReplay.ID != storedDup[0].ID || postReplay.Status != payments.RefundStatusConfirmed || postReplay.ProviderRefundRef != storedDup[0].ProviderRefundRef {
		t.Fatalf("post-burst replay expected CONFIRMED %+v, got %+v", storedDup[0], postReplay)
	}
	transfersDup := env.sim.TransfersForParent(provider.OpRefund, payDup.ProviderCaptureRef)
	if len(transfersDup) != 1 || transfersDup[0].AmountMinor != 3000 {
		t.Fatalf("concurrent identical-key expected 1 provider transfer of 3000, got %+v", transfersDup)
	}

	// 4. Concurrent same idempotency_key targeting TWO DIFFERENT orders in the same tenant:
	// Exercises DB unique index (tenant_id, idempotency_key) across separate payment row locks ->
	// strictly 1 succeeds (201), 1 fails (409 Conflict), and strictly 1 provider transfer!
	ordX1, payX1 := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_x1", 4000, "USD", "conc_x1", false)
	ordX2, payX2 := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_x2", 4000, "USD", "conc_x2", false)
	startX := make(chan struct{})
	var wgX sync.WaitGroup
	codesX := make([]int, 2)
	targetOrds := []domain.OrderID{ordX1.ID, ordX2.ID}
	for i := 0; i < 2; i++ {
		wgX.Add(1)
		go func(idx int) {
			defer wgX.Done()
			<-startX
			resp, _ := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(targetOrds[idx])+"/refunds", h, map[string]any{
				"amount_minor":    1000,
				"currency":        "USD",
				"reason":          "cross_order_race",
				"idempotency_key": "shared_key_cross_order",
			})
			codesX[idx] = resp.StatusCode
		}(i)
	}
	close(startX)
	wgX.Wait()

	okX, conflictX := 0, 0
	for _, c := range codesX {
		switch c {
		case http.StatusCreated:
			okX++
		case http.StatusConflict:
			conflictX++
		default:
			t.Fatalf("cross-order key race unexpected status %d (%v)", c, codesX)
		}
	}
	if okX != 1 || conflictX != 1 {
		t.Fatalf("cross-order key race expected 1x201 and 1x409, got %v", codesX)
	}
	totalXTransfers := len(env.sim.TransfersForParent(provider.OpRefund, payX1.ProviderCaptureRef)) +
		len(env.sim.TransfersForParent(provider.OpRefund, payX2.ProviderCaptureRef))
	if totalXTransfers != 1 {
		t.Fatalf("cross-order key race expected strictly 1 provider transfer across both orders, got %d", totalXTransfers)
	}
}

// Acceptance Case #5:
// Provider timeout-after-commit on a partial refund persists AMBIGUOUS (never blind retry);
// ReconcileUnconfirmedRefunds confirms it via lookup with 1 transfer;
// matching late refund.confirmed webhook acknowledges cleanly with 0 redundant manual tasks!
// Also verifies async SUBMITTED partial refunds and provider DECLINE not consuming ceiling.
func TestPartialRefundAmbiguousReconciliationAndLateWebhook(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_partial_ambig")
	h := map[string]string{"X-Tenant-ID": "tenant_acme", "X-Correlation-ID": "corr_partial_ambig"}

	ord, pay := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_ambig", 5000, "USD", "pr_ambig", false)

	// Inject timeout-after-commit with a 15-minute delayed webhook on the next refund call.
	env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
		Mode:              provider.FaultTimeoutAfterCommit,
		RemainingFailures: 1,
		WebhookDelay:      15 * time.Minute,
	})

	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1800,
		"currency":        "USD",
		"reason":          "shipping_delay_credit",
		"idempotency_key": "part_ambig_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("ambiguous partial refund want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var ambigRef payments.Refund
	_ = json.Unmarshal(raw, &ambigRef)
	if ambigRef.Status != payments.RefundStatusAmbiguous || ambigRef.SubmittedAt == nil {
		t.Fatalf("expected AMBIGUOUS partial refund with submitted_at set, got %+v", ambigRef)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("expected 1 committed provider transfer before timeout, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Replaying the same idempotency_key while AMBIGUOUS must NOT blindly retry the provider!
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1800,
		"currency":        "USD",
		"reason":          "shipping_delay_credit",
		"idempotency_key": "part_ambig_1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replay while AMBIGUOUS want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var replayAmbig payments.Refund
	_ = json.Unmarshal(raw, &replayAmbig)
	if replayAmbig.ID != ambigRef.ID || replayAmbig.Status != payments.RefundStatusAmbiguous {
		t.Fatalf("expected same AMBIGUOUS refund on replay, got %+v", replayAmbig)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("replay while AMBIGUOUS triggered blind retry! transfers=%d", env.sim.TransferCount(provider.OpRefund))
	}

	// Non-failed AMBIGUOUS refund (1800) must still count against the ceiling (1800 + 3500 > 5000 -> 409).
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    3500,
		"currency":        "USD",
		"reason":          "exceeds_with_ambig",
		"idempotency_key": "part_ambig_over",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("ceiling check must include AMBIGUOUS refund: want 409, got %d", resp.StatusCode)
	}

	// ReconcileUnconfirmedRefunds confirms via read-only lookup with still 1 transfer!
	recRes, err := env.paymentSvc.ReconcileUnconfirmedRefunds(ctx)
	if err != nil || recRes.Confirmed != 1 || recRes.Escalated != 0 {
		t.Fatalf("expected 1 confirmed & 0 escalated from reconciler, got %+v (err=%v)", recRes, err)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("reconciler must issue 0 extra transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}
	refs, err := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
	if err != nil || len(refs) != 1 || refs[0].Status != payments.RefundStatusConfirmed || refs[0].ProviderRefundRef == "" {
		t.Fatalf("expected 1 CONFIRMED partial refund after reconcile, got %+v (err=%v)", refs, err)
	}

	// Advance clock past 15m webhook delay -> deliver matching late refund.confirmed webhook.
	env.clock.Advance(16 * time.Minute)
	provKey := payments.ProviderRefundKey("tenant_acme", ambigRef.ID)
	var dueHooks []provider.ScheduledWebhook
	for _, wh := range env.sim.PopDueWebhooks() {
		if wh.EventType == "refund.confirmed" && wh.IdempotencyKey == provKey {
			dueHooks = append(dueHooks, wh)
		}
	}
	if len(dueHooks) != 1 {
		t.Fatalf("expected 1 delayed refund.confirmed webhook for partial refund, got %d", len(dueHooks))
	}
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/webhooks/provider", nil, dueHooks[0])
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("late webhook want 200, got %d (%s)", resp.StatusCode, raw)
	}

	tasks, err := env.paymentSvc.ListOpenReconciliationTasks(ctx, "tenant_acme")
	if err != nil || len(tasks) != 0 {
		t.Fatalf("matching late webhook must open 0 redundant reconciliation tasks, got %+v (err=%v)", tasks, err)
	}
	if got := env.metrics.Get("refund_late_webhooks_acknowledged_total"); got != 1 {
		t.Fatalf("expected refund_late_webhooks_acknowledged_total=1, got %d", got)
	}

	audits, err := env.paymentSvc.AuditEvents(ctx, "tenant_acme", pay.ID)
	if err != nil {
		t.Fatalf("audit events: %v", err)
	}
	hasAmbig, hasReconciled, hasLateAck := false, false, false
	for _, a := range audits {
		switch a.EventType {
		case "refund.ambiguous":
			hasAmbig = true
		case "refund.reconciled_confirmed":
			hasReconciled = true
		case "refund.late_webhook_acknowledged":
			hasLateAck = true
		}
	}
	if !hasAmbig || !hasReconciled || !hasLateAck {
		t.Fatalf("expected refund.ambiguous, refund.reconciled_confirmed, and refund.late_webhook_acknowledged audits, got %+v", audits)
	}

	// Verify provider DECLINE marks refund FAILED (422), replays consistently as 422 with 0 extra
	// provider calls, rejects payload mismatch with 409, and does NOT consume the refundable ceiling.
	env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
		Mode:              provider.FaultDecline,
		RemainingFailures: 1,
	})
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    3200,
		"currency":        "USD",
		"reason":          "declined_attempt",
		"idempotency_key": "part_declined_1",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("provider decline attempt 1 want 422, got %d (%s)", resp.StatusCode, raw)
	}
	// Replay of the exact same declined idempotency_key MUST also return 422 with 0 extra provider calls
	// (RemainingFailures is now 0, so calling the provider again would have created transfer #2!).
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    3200,
		"currency":        "USD",
		"reason":          "declined_attempt",
		"idempotency_key": "part_declined_1",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("provider decline replay want 422, got %d (%s)", resp.StatusCode, raw)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("replaying declined idempotency_key must issue 0 extra provider calls/transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}
	// Reusing the declined idempotency_key with a different amount MUST still return 409 Conflict.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "declined_attempt",
		"idempotency_key": "part_declined_1",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reusing declined key with mismatched amount want 409, got %d (%s)", resp.StatusCode, raw)
	}
	// Because the declined refund is FAILED, the full remaining $32.00 (5000 - 1800) is still refundable!
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    3200,
		"currency":        "USD",
		"reason":          "retry_after_decline",
		"idempotency_key": "part_after_decline",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("refund after failed decline want 201, got %d (%s)", resp.StatusCode, raw)
	}
	if env.sim.TransferCount(provider.OpRefund) != 2 {
		t.Fatalf("expected 2 total provider refund transfers (1800 + 3200), got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// Verify async provider PENDING partial refund returns SUBMITTED and settles via refund.confirmed webhook.
	ordAsync, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_async", 2500, "USD", "pr_async", true)
	env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
		AsyncRefundPending: true,
		RemainingFailures:  1,
		WebhookDelay:       2 * time.Minute,
	})
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ordAsync.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "async_partial",
		"idempotency_key": "part_async_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("async partial refund want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var asyncRef payments.Refund
	_ = json.Unmarshal(raw, &asyncRef)
	if asyncRef.Status != payments.RefundStatusSubmitted {
		t.Fatalf("expected SUBMITTED for async partial refund, got %+v", asyncRef)
	}
	env.clock.Advance(3 * time.Minute)
	asyncKey := payments.ProviderRefundKey("tenant_acme", asyncRef.ID)
	for _, wh := range env.sim.PopDueWebhooks() {
		if wh.EventType == "refund.confirmed" && wh.IdempotencyKey == asyncKey {
			r, _ := env.doJSON(t, http.MethodPost, "/v1/webhooks/provider", nil, wh)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("async webhook want 200, got %d", r.StatusCode)
			}
		}
	}
	asyncRefs, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ordAsync.ID)
	if len(asyncRefs) != 1 || asyncRefs[0].Status != payments.RefundStatusConfirmed {
		t.Fatalf("expected async partial refund CONFIRMED after webhook, got %+v", asyncRefs)
	}

	// Verify provider 503 (FaultTemporaryUnavailable) fails closed to AMBIGUOUS and escalates to
	// NEEDS_RECONCILIATION after 24h replay window expiry with 0 blind retries.
	ord503, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_503", 3000, "USD", "pr_503", true)
	env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
		Mode:              provider.FaultTemporaryUnavailable,
		RemainingFailures: 1,
	})
	transfersBefore503 := env.sim.TransferCount(provider.OpRefund)
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord503.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "provider_503_case",
		"idempotency_key": "part_503_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("503 partial refund want 201 with AMBIGUOUS, got %d (%s)", resp.StatusCode, raw)
	}
	var ref503 payments.Refund
	_ = json.Unmarshal(raw, &ref503)
	if ref503.Status != payments.RefundStatusAmbiguous {
		t.Fatalf("expected AMBIGUOUS on provider 503, got %+v", ref503)
	}
	// Advance past 24h replay window and run reconciler -> must escalate without resubmitting!
	env.clock.Advance(25 * time.Hour)
	expRes, err := env.paymentSvc.ReconcileUnconfirmedRefunds(ctx)
	if err != nil || expRes.Escalated != 1 || expRes.Confirmed != 0 {
		t.Fatalf("expected 1 escalated after 25h replay expiry, got %+v (err=%v)", expRes, err)
	}
	if env.sim.TransferCount(provider.OpRefund) != transfersBefore503 {
		t.Fatalf("reconciler must never blindly resubmit after 503/expiry: before=%d after=%d",
			transfersBefore503, env.sim.TransferCount(provider.OpRefund))
	}
	refs503, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord503.ID)
	if len(refs503) != 1 || refs503[0].Status != payments.RefundStatusNeedsReconciliation {
		t.Fatalf("expected NEEDS_RECONCILIATION after replay expiry, got %+v", refs503)
	}
}

// Acceptance Case #6:
// Cross-tenant POST /v1/orders/{id}/refunds returns 404 Not Found;
// unpaid CREATED or CANCELLED order (or non-CAPTURED payment) returns 409 Conflict;
// 0/negative amount, mismatched currency, invalid currency, missing/conflicting idempotency key, or float amount returns 400 Bad Request.
func TestPartialRefundTenantStatusAndValidationBoundaries(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_partial_bounds")
	env.flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "tenant_acme")

	paidOrd, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_alice", 5000, "USD", "b_paid", false)
	cancelledOrd, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_alice", 4000, "USD", "b_canc", false)
	if _, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_alice", OrderID: cancelledOrd.ID, Reason: "cancel_before_partial",
	}); err != nil {
		t.Fatalf("cancel order: %v", err)
	}

	createdOrd, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_alice", Money: domain.Money{AmountMinor: 3000, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create unpaid order: %v", err)
	}

	// Order marked PAID directly without a CAPTURED payment (payment is still AUTHORIZED).
	authOnlyOrd, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_alice", Money: domain.Money{AmountMinor: 2000, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create authOnlyOrd: %v", err)
	}
	if _, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_acme", OrderID: authOnlyOrd.ID, CustomerID: authOnlyOrd.CustomerID, Money: authOnlyOrd.Money(), IdempotencyKey: "auth_only_1",
	}); err != nil {
		t.Fatalf("authorize authOnlyOrd: %v", err)
	}
	if _, err := env.orderSvc.MarkPaid(ctx, "tenant_acme", authOnlyOrd.ID); err != nil {
		t.Fatalf("mark paid authOnlyOrd: %v", err)
	}

	hAcme := map[string]string{"X-Tenant-ID": "tenant_acme"}
	hOther := map[string]string{"X-Tenant-ID": "tenant_other"}

	// 1. Cross-tenant POST -> 404 Not Found
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(paidOrd.ID)+"/refunds", hOther, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "xtenant",
		"idempotency_key": "k_xtenant",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant partial refund want 404, got %d (%s)", resp.StatusCode, raw)
	}

	// 2. Non-existent order -> 404 Not Found
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/ord_missing_999/refunds", hAcme, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "missing",
		"idempotency_key": "k_missing",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing order partial refund want 404, got %d (%s)", resp.StatusCode, raw)
	}

	// 3. Unpaid CREATED order -> 409 Conflict
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(createdOrd.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "unpaid",
		"idempotency_key": "k_created",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("CREATED order partial refund want 409, got %d (%s)", resp.StatusCode, raw)
	}

	// 4. CANCELLED order -> 409 Conflict
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(cancelledOrd.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "already_cancelled",
		"idempotency_key": "k_cancelled",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("CANCELLED order partial refund want 409, got %d (%s)", resp.StatusCode, raw)
	}

	// 5. PAID order whose payment is AUTHORIZED (not CAPTURED) -> 409 Conflict
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(authOnlyOrd.ID)+"/refunds", hAcme, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "not_captured",
		"idempotency_key": "k_not_captured",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("non-CAPTURED payment partial refund want 409, got %d (%s)", resp.StatusCode, raw)
	}

	// 6. Validation failures -> 400 Bad Request
	badRequests := []struct {
		name    string
		headers map[string]string
		body    map[string]any
	}{
		{
			name:    "zero amount",
			headers: hAcme,
			body:    map[string]any{"amount_minor": 0, "currency": "USD", "reason": "zero", "idempotency_key": "k_zero"},
		},
		{
			name:    "negative amount",
			headers: hAcme,
			body:    map[string]any{"amount_minor": -500, "currency": "USD", "reason": "neg", "idempotency_key": "k_neg"},
		},
		{
			name:    "mismatched currency",
			headers: hAcme,
			body:    map[string]any{"amount_minor": 1000, "currency": "EUR", "reason": "curr", "idempotency_key": "k_curr"},
		},
		{
			name:    "invalid currency format",
			headers: hAcme,
			body:    map[string]any{"amount_minor": 1000, "currency": "US", "reason": "badcurr", "idempotency_key": "k_badcurr"},
		},
		{
			name:    "missing idempotency key",
			headers: hAcme,
			body:    map[string]any{"amount_minor": 1000, "currency": "USD", "reason": "nokey"},
		},
		{
			name:    "conflicting body and header idempotency keys",
			headers: map[string]string{"X-Tenant-ID": "tenant_acme", "Idempotency-Key": "hdr_key"},
			body:    map[string]any{"amount_minor": 1000, "currency": "USD", "reason": "conflict_key", "idempotency_key": "body_key"},
		},
		{
			name:    "missing tenant header",
			headers: nil,
			body:    map[string]any{"amount_minor": 1000, "currency": "USD", "reason": "notenant", "idempotency_key": "k_notenant"},
		},
	}

	for _, tc := range badRequests {
		t.Run(tc.name, func(t *testing.T) {
			resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(paidOrd.ID)+"/refunds", tc.headers, tc.body)
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s want 400, got %d (%s)", tc.name, resp.StatusCode, raw)
			}
		})
	}

	// Raw float amount in JSON must be rejected with 400 Bad Request.
	rawFloatReq, err := http.NewRequest(http.MethodPost, env.server.URL+"/v1/orders/"+string(paidOrd.ID)+"/refunds",
		bytes.NewReader([]byte(`{"amount_minor":12.50,"currency":"USD","reason":"float","idempotency_key":"k_float"}`)))
	if err != nil {
		t.Fatalf("new float req: %v", err)
	}
	rawFloatReq.Header.Set("Content-Type", "application/json")
	rawFloatReq.Header.Set("X-Tenant-ID", "tenant_acme")
	floatResp, err := http.DefaultClient.Do(rawFloatReq)
	if err != nil {
		t.Fatalf("do float req: %v", err)
	}
	_, _ = io.ReadAll(floatResp.Body)
	floatResp.Body.Close()
	if floatResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("float amount_minor want 400, got %d", floatResp.StatusCode)
	}

	// Zero external refund transfers should have been issued across all rejected requests!
	if env.sim.TransferCount(provider.OpRefund) != 0 {
		t.Fatalf("expected 0 provider refund transfers for all rejected boundary calls, got %d", env.sim.TransferCount(provider.OpRefund))
	}
}

// Regression test for Finding #1:
// CreatePendingPartialRefund persists submitted_at atomically on INSERT (no zombie PENDING row with submitted_at IS NULL),
// and SweepPreDeadlineRefunds recovers crashed/stale PENDING partial refunds cleanly without duplicate transfers.
func TestPartialRefundCrashPendingRecoveryByPreDeadlineSweep(t *testing.T) {
	t.Run("crash_after_provider_commit_recovered_by_pre_deadline_sweep", func(t *testing.T) {
		env := setupEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_partial_crash_sweep")

		ord, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_crash", 5000, "USD", "pr_crash", true)

		// Suppress webhook so recovery must happen strictly through SweepPreDeadlineRefunds.
		env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
			SuppressWebhook:   true,
			RemainingFailures: 1,
		})
		env.paymentSvc.SetSimulatePartialRefundCrashOnce(true)

		_, _, err := env.paymentSvc.CreatePartialRefund(ctx, payments.PartialRefundInput{
			TenantID:       "tenant_acme",
			OrderID:        ord.ID,
			Money:          domain.Money{AmountMinor: 1200, Currency: "USD"},
			Reason:         "crashed_partial",
			IdempotencyKey: "part_crash_pending_1",
		})
		if err == nil {
			t.Fatalf("expected simulated crash error")
		}

		// Row MUST already have status=PENDING and non-nil submitted_at committed atomically!
		refs, err := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if err != nil || len(refs) != 1 {
			t.Fatalf("expected 1 persisted partial refund after crash, got %+v (err=%v)", refs, err)
		}
		if refs[0].Status != payments.RefundStatusPending || refs[0].SubmittedAt == nil || refs[0].ProviderRefundRef != "" {
			t.Fatalf("expected PENDING refund with atomic submitted_at set, got %+v", refs[0])
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("expected 1 committed provider transfer before crash, got %d", env.sim.TransferCount(provider.OpRefund))
		}

		// Advance clock 8m -> SweepPreDeadlineRefunds confirms via read-only lookup with 0 extra transfers.
		env.clock.Advance(8 * time.Minute)
		sweepRes, err := env.paymentSvc.SweepPreDeadlineRefunds(ctx, 7*time.Minute)
		if err != nil || sweepRes.Confirmed != 1 || sweepRes.Escalated != 0 {
			t.Fatalf("SweepPreDeadlineRefunds expected 1 confirmed & 0 escalated, got %+v (err=%v)", sweepRes, err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 1 {
			t.Fatalf("sweep must not issue duplicate provider transfer: got %d", env.sim.TransferCount(provider.OpRefund))
		}
		refs, err = env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if err != nil || len(refs) != 1 || refs[0].Status != payments.RefundStatusConfirmed || refs[0].ProviderRefundRef == "" {
			t.Fatalf("expected CONFIRMED refund after pre-deadline sweep, got %+v (err=%v)", refs, err)
		}
	})

	t.Run("crash_before_provider_commit_escalates_on_replay_expiry", func(t *testing.T) {
		env := setupEnv(t)
		ctx := domain.WithCorrelationID(context.Background(), "corr_partial_crash_exp")

		ord, _ := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_crash2", 5000, "USD", "pr_crash2", false)

		env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
			Mode:              provider.FaultTimeoutBeforeCommit,
			RemainingFailures: 1,
		})
		env.paymentSvc.SetSimulatePartialRefundCrashOnce(true)

		if _, _, err := env.paymentSvc.CreatePartialRefund(ctx, payments.PartialRefundInput{
			TenantID:       "tenant_acme",
			OrderID:        ord.ID,
			Money:          domain.Money{AmountMinor: 1400, Currency: "USD"},
			Reason:         "crashed_before_commit",
			IdempotencyKey: "part_crash_pending_2",
		}); err == nil {
			t.Fatalf("expected simulated crash error")
		}

		refs, _ := env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if len(refs) != 1 || refs[0].Status != payments.RefundStatusPending || refs[0].SubmittedAt == nil {
			t.Fatalf("expected PENDING with atomic submitted_at, got %+v", refs)
		}
		if env.sim.TransferCount(provider.OpRefund) != 0 {
			t.Fatalf("expected 0 provider transfers before commit, got %d", env.sim.TransferCount(provider.OpRefund))
		}

		env.clock.Advance(25 * time.Hour)
		sweepRes, err := env.paymentSvc.SweepPreDeadlineRefunds(ctx, 7*time.Minute)
		if err != nil || sweepRes.Escalated != 1 || sweepRes.Confirmed != 0 {
			t.Fatalf("expected 1 escalated stale PENDING refund after 25h, got %+v (err=%v)", sweepRes, err)
		}
		if env.sim.TransferCount(provider.OpRefund) != 0 {
			t.Fatalf("sweep must never blindly resubmit stale PENDING refund: got %d", env.sim.TransferCount(provider.OpRefund))
		}
		refs, _ = env.paymentSvc.ListRefundsByOrder(ctx, "tenant_acme", ord.ID)
		if len(refs) != 1 || refs[0].Status != payments.RefundStatusNeedsReconciliation {
			t.Fatalf("expected NEEDS_RECONCILIATION after 25h sweep, got %+v", refs)
		}
	})
}

// Regression test for Finding #2 & Migration 003 DB CHECK constraint:
//  1. CreatePartialRefund called directly after CancelOrder (before RefundWorker drains) is rejected
//     with ErrInvalidTransition (409 Conflict) and 0 provider transfers.
//  2. Replaying a pre-cancellation partial refund idempotency_key STILL returns the original refund (200 OK).
//  3. Declined (FAILED) pre-cancellation key replay via HTTP after cancellation still returns 422.
//  4. Migration 003 rejects blank/whitespace idempotency_key at the PostgreSQL CHECK constraint layer.
func TestPartialRefundCancelOrderTOCTOUAndPreCancelReplay(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_partial_cancel_toctou")
	h := map[string]string{"X-Tenant-ID": "tenant_acme", "X-Correlation-ID": "corr_partial_cancel_toctou"}

	ord, pay := createCapturedOrder(t, env, ctx, "tenant_acme", "cust_toctou", 5000, "USD", "pr_toctou", false)

	// 1. Issue a pre-cancellation partial refund ($10.00) while order is PAID.
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "pre_cancel_credit",
		"idempotency_key": "part_pre_cancel",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("pre-cancel partial refund want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var preRef payments.Refund
	_ = json.Unmarshal(raw, &preRef)

	// Also issue a declined (FAILED) partial refund before cancellation to verify 422 replay after CANCELLED.
	env.sim.SetFaultRule(provider.OpRefund, "", provider.FaultRule{
		Mode:              provider.FaultDecline,
		RemainingFailures: 1,
	})
	resp, _ = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    500,
		"currency":        "USD",
		"reason":          "pre_cancel_declined",
		"idempotency_key": "part_pre_cancel_declined",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("pre-cancel declined refund want 422, got %d", resp.StatusCode)
	}

	// 2. Cancel the PAID order -> inserts orders.refund_instructions (do NOT run RefundWorker yet!).
	if _, err := env.orderSvc.CancelOrder(ctx, orders.CancelOrderInput{
		TenantID: "tenant_acme", CustomerID: "cust_toctou", OrderID: ord.ID, Reason: "customer_cancelled",
	}); err != nil {
		t.Fatalf("cancel order: %v", err)
	}

	// 3. Direct payments.Service.CreatePartialRefund (simulating TOCTOU where HTTP saw PAID right before CancelOrder)
	// MUST be rejected with ErrInvalidTransition and issue 0 provider transfers!
	_, _, err := env.paymentSvc.CreatePartialRefund(ctx, payments.PartialRefundInput{
		TenantID:       "tenant_acme",
		OrderID:        ord.ID,
		Money:          domain.Money{AmountMinor: 1000, Currency: "USD"},
		Reason:         "after_cancel_direct",
		IdempotencyKey: "part_after_cancel_direct",
	})
	if !errors.Is(err, domain.ErrInvalidTransition) {
		t.Fatalf("direct CreatePartialRefund after CancelOrder expected ErrInvalidTransition, got %v", err)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("TOCTOU rejected refund must issue 0 extra provider transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// HTTP POST with fresh key on CANCELLED order also returns 409 Conflict with 0 extra transfers.
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "after_cancel_http",
		"idempotency_key": "part_after_cancel_http",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("HTTP new partial refund after CancelOrder want 409, got %d (%s)", resp.StatusCode, raw)
	}

	// 4. Replaying pre-cancellation partial refund key via HTTP MUST still return 200 OK with the exact original Refund!
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    1000,
		"currency":        "USD",
		"reason":          "pre_cancel_credit",
		"idempotency_key": "part_pre_cancel",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HTTP replay of pre-cancel partial refund want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var replayHTTP payments.Refund
	_ = json.Unmarshal(raw, &replayHTTP)
	if replayHTTP.ID != preRef.ID || replayHTTP.ProviderRefundRef != preRef.ProviderRefundRef || replayHTTP.Status != payments.RefundStatusConfirmed {
		t.Fatalf("HTTP pre-cancel replay mismatch: got %+v want %+v", replayHTTP, preRef)
	}

	// Replaying pre-cancellation partial refund key directly via CreatePartialRefund MUST also return original Refund!
	replayDirect, created, err := env.paymentSvc.CreatePartialRefund(ctx, payments.PartialRefundInput{
		TenantID:       "tenant_acme",
		OrderID:        ord.ID,
		Money:          domain.Money{AmountMinor: 1000, Currency: "USD"},
		Reason:         "pre_cancel_credit",
		IdempotencyKey: "part_pre_cancel",
	})
	if err != nil || created || replayDirect.ID != preRef.ID {
		t.Fatalf("direct pre-cancel replay mismatch: ref=%+v created=%v err=%v", replayDirect, created, err)
	}

	// Replaying pre-cancellation DECLINED key on CANCELLED order via HTTP MUST consistently return 422!
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/refunds", h, map[string]any{
		"amount_minor":    500,
		"currency":        "USD",
		"reason":          "pre_cancel_declined",
		"idempotency_key": "part_pre_cancel_declined",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("HTTP replay of pre-cancel declined key want 422, got %d (%s)", resp.StatusCode, raw)
	}
	if env.sim.TransferCount(provider.OpRefund) != 1 {
		t.Fatalf("replays after cancellation must issue 0 extra transfers, got %d", env.sim.TransferCount(provider.OpRefund))
	}

	// 5. Verify Migration 003 DB CHECK constraint rejects blank/whitespace idempotency_key.
	_, checkErr := env.pools.Payments.Exec(ctx, `
		INSERT INTO payments.refunds (
			id, tenant_id, order_id, payment_id, idempotency_key, reason,
			amount_minor, currency, status, provider_refund_key, created_at, updated_at
		)
		VALUES ('ref_blank_key', 'tenant_acme', $1, $2, '   ', 'test', 100, 'USD', 'PENDING', 'tenant_acme:ref:ref_blank_key', NOW(), NOW())
	`, string(ord.ID), string(pay.ID))
	var pgErr *pgconn.PgError
	if !errors.As(checkErr, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("expected PostgreSQL check_violation (23514) for whitespace idempotency_key, got %v", checkErr)
	}
}
