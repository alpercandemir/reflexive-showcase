package integration_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func TestOrderFilteringAndStatusReporting(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_iter_c")

	t0 := env.clock.Now()
	ord1, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_a", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 1000, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create ord1: %v", err)
	}
	env.clock.Advance(10 * time.Minute)
	ord2, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_a", CustomerID: "cust_2", Money: domain.Money{AmountMinor: 2000, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create ord2: %v", err)
	}
	// First authorization attempt on ord2 is declined, followed by a same-timestamp retry that captures.
	// Verifies /status prefers the active/settled CAPTURED payment over an earlier REJECTED attempt.
	env.sim.SetFaultRule(provider.OpAuthorize, payments.ProviderAuthKey("tenant_a", "auth_c_2_declined"), provider.FaultRule{
		Mode:              provider.FaultDecline,
		RemainingFailures: 1,
	})
	pDeclined, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_a", OrderID: ord2.ID, CustomerID: ord2.CustomerID, Money: ord2.Money(), IdempotencyKey: "auth_c_2_declined",
	})
	if err != nil || pDeclined.Status != payments.StatusRejected {
		t.Fatalf("expected declined auth on ord2, got %+v err=%v", pDeclined, err)
	}

	p2, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_a", OrderID: ord2.ID, CustomerID: ord2.CustomerID, Money: ord2.Money(), IdempotencyKey: "auth_c_2",
	})
	if err != nil {
		t.Fatalf("authorize ord2 retry: %v", err)
	}
	if _, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_a", PaymentID: p2.ID, IdempotencyKey: "cap_c_2",
	}); err != nil {
		t.Fatalf("capture ord2: %v", err)
	}

	env.clock.Advance(10 * time.Minute)
	ordB, err := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_b", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 9999, Currency: "USD"},
	})
	if err != nil {
		t.Fatalf("create ordB: %v", err)
	}

	hA := map[string]string{"X-Tenant-ID": "tenant_a"}
	hB := map[string]string{"X-Tenant-ID": "tenant_b"}

	type listPayload struct {
		Orders []orders.Order `json:"orders"`
		Count  int            `json:"count"`
	}
	decodeList := func(raw []byte) listPayload {
		t.Helper()
		var p listPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatalf("unmarshal list: %v (%s)", err, raw)
		}
		if len(p.Orders) != p.Count {
			t.Fatalf("count mismatch: len=%d count=%d", len(p.Orders), p.Count)
		}
		return p
	}

	// 1. Tenant isolation: tenant_a sees only its 2 orders (newest first); tenant_b sees only ordB; empty tenant sees [].
	resp, raw := env.doJSON(t, http.MethodGet, "/v1/orders", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list orders want 200, got %d (%s)", resp.StatusCode, raw)
	}
	listResp := decodeList(raw)
	if listResp.Count != 2 || listResp.Orders[0].ID != ord2.ID || listResp.Orders[1].ID != ord1.ID {
		t.Fatalf("unexpected list result: %+v", listResp)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders", hB, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list tenant_b want 200, got %d", resp.StatusCode)
	}
	listB := decodeList(raw)
	if listB.Count != 1 || listB.Orders[0].ID != ordB.ID {
		t.Fatalf("unexpected tenant_b list: %+v", listB)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders", map[string]string{"X-Tenant-ID": "tenant_empty"}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list empty tenant want 200, got %d", resp.StatusCode)
	}
	if emptyList := decodeList(raw); emptyList.Count != 0 {
		t.Fatalf("expected 0 orders for empty tenant, got %+v", emptyList)
	}

	// 2. Limit=1 genuinely truncates result set to newest 1 order
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?limit=1", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("limit=1 want 200, got %d", resp.StatusCode)
	}
	if limList := decodeList(raw); limList.Count != 1 || limList.Orders[0].ID != ord2.ID {
		t.Fatalf("limit=1 failed to truncate to newest ord2: %+v", limList)
	}

	// 3. Filter by status=PAID and ?customer_id= without X-Customer-ID
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?status=PAID", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter status want 200, got %d", resp.StatusCode)
	}
	if listResp = decodeList(raw); listResp.Count != 1 || listResp.Orders[0].ID != ord2.ID {
		t.Fatalf("expected only PAID ord2, got %+v", listResp)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?customer_id=cust_2", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter customer_id want 200, got %d", resp.StatusCode)
	}
	if listResp = decodeList(raw); listResp.Count != 1 || listResp.Orders[0].ID != ord2.ID {
		t.Fatalf("expected only cust_2 ord2, got %+v", listResp)
	}

	// 4. Date-range filter [t0+5m, t0+15m] captures only ord2
	q := url.Values{}
	q.Set("from", t0.Add(5*time.Minute).Format(time.RFC3339))
	q.Set("to", t0.Add(15*time.Minute).Format(time.RFC3339))
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?"+q.Encode(), hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter range want 200, got %d (%s)", resp.StatusCode, raw)
	}
	if listResp = decodeList(raw); listResp.Count != 1 || listResp.Orders[0].ID != ord2.ID {
		t.Fatalf("expected only ord2 in range, got %+v", listResp)
	}

	// 5. Customer scoping via X-Customer-ID header (matching query allowed, conflicting or duplicate query rejected 403)
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?customer_id=cust_1", map[string]string{
		"X-Tenant-ID":   "tenant_a",
		"X-Customer-ID": "cust_1",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("matching customer_id want 200, got %d", resp.StatusCode)
	}
	if listResp = decodeList(raw); listResp.Count != 1 || listResp.Orders[0].ID != ord1.ID {
		t.Fatalf("expected only cust_1 ord1, got %+v", listResp)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders?customer_id=cust_1&customer_id=cust_2", map[string]string{
		"X-Tenant-ID":   "tenant_a",
		"X-Customer-ID": "cust_1",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("duplicate conflicting customer_id query want 403, got %d", resp.StatusCode)
	}

	// 6. Validation edges: invalid status, malformed from/to, from > to, limit <= 0 / > 100 / non-int
	badQueries := []string{
		"/v1/orders?status=UNKNOWN",
		"/v1/orders?from=not-a-timestamp",
		"/v1/orders?to=2026-99-99",
		"/v1/orders?limit=0",
		"/v1/orders?limit=-5",
		"/v1/orders?limit=101",
		"/v1/orders?limit=abc",
	}
	for _, path := range badQueries {
		resp, _ = env.doJSON(t, http.MethodGet, path, hA, nil)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s: want 400, got %d", path, resp.StatusCode)
		}
	}
	badRange := url.Values{}
	badRange.Set("from", t0.Add(20*time.Minute).Format(time.RFC3339))
	badRange.Set("to", t0.Format(time.RFC3339))
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders?"+badRange.Encode(), hA, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("from > to want 400, got %d", resp.StatusCode)
	}

	// 7. Combined /status endpoint: unpaid has explicit `"payment": null`; paid with prior decline returns CAPTURED payment
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord1.ID)+"/status", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status unpaid want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var rawMap map[string]any
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		t.Fatalf("unmarshal unpaid status: %v", err)
	}
	val, exists := rawMap["payment"]
	if !exists || val != nil {
		t.Fatalf("expected explicit JSON key \"payment\": null, got exists=%v val=%v (%s)", exists, val, raw)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord2.ID)+"/status", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status paid want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var stResp struct {
		Order   orders.Order      `json:"order"`
		Payment *payments.Payment `json:"payment"`
	}
	if err := json.Unmarshal(raw, &stResp); err != nil {
		t.Fatalf("unmarshal paid status: %v", err)
	}
	if stResp.Order.Status != orders.StatusPaid || stResp.Payment == nil || stResp.Payment.ID != p2.ID || stResp.Payment.Status != payments.StatusCaptured {
		t.Fatalf("expected ord2 PAID with CAPTURED retry payment %s (not declined %s), got %+v", p2.ID, pDeclined.ID, stResp)
	}

	// 8. /status isolation: cross-tenant 404, wrong-customer 403, owner-customer 200, unknown 404
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord2.ID)+"/status", hB, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant /status want 404, got %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord2.ID)+"/status", map[string]string{
		"X-Tenant-ID":   "tenant_a",
		"X-Customer-ID": "cust_1",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong-customer /status want 403, got %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord2.ID)+"/status", map[string]string{
		"X-Tenant-ID":   "tenant_a",
		"X-Customer-ID": "cust_2",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner-customer /status want 200, got %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders/ord_missing/status", hA, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown /status want 404, got %d", resp.StatusCode)
	}

	// 9. ErrProviderDeclined on capture maps to HTTP 422 Unprocessable Entity
	p1, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_a", OrderID: ord1.ID, CustomerID: ord1.CustomerID, Money: ord1.Money(), IdempotencyKey: "auth_c_1",
	})
	if err != nil {
		t.Fatalf("authorize ord1: %v", err)
	}
	env.sim.SetFaultRule(provider.OpCapture, payments.ProviderCaptureKey("tenant_a", p1.ID, "cap_declined_422"), provider.FaultRule{
		Mode:              provider.FaultDecline,
		RemainingFailures: 1,
	})
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/payments/"+string(p1.ID)+"/capture", hA, map[string]any{
		"idempotency_key": "cap_declined_422",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("declined capture want 422, got %d (%s)", resp.StatusCode, raw)
	}
}
