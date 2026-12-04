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
)

func TestOrderFilteringAndStatusReporting(t *testing.T) {
	env := setupEnv(t)
	ctx := domain.WithCorrelationID(context.Background(), "corr_iter_c")

	t0 := env.clock.Now()
	ord1, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_a", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 1000, Currency: "USD"},
	})
	env.clock.Advance(10 * time.Minute)
	ord2, _ := env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_a", CustomerID: "cust_2", Money: domain.Money{AmountMinor: 2000, Currency: "USD"},
	})
	// Pay ord2 so status becomes PAID
	p2, err := env.paymentSvc.Authorize(ctx, payments.AuthorizeInput{
		TenantID: "tenant_a", OrderID: ord2.ID, CustomerID: ord2.CustomerID, Money: ord2.Money(), IdempotencyKey: "auth_c_2",
	})
	if err != nil {
		t.Fatalf("authorize ord2: %v", err)
	}
	if _, err := env.paymentSvc.Capture(ctx, payments.CaptureInput{
		TenantID: "tenant_a", PaymentID: p2.ID, IdempotencyKey: "cap_c_2",
	}); err != nil {
		t.Fatalf("capture ord2: %v", err)
	}

	env.clock.Advance(10 * time.Minute)
	// Create another tenant's order that MUST NEVER leak into tenant_a's filter results
	_, _ = env.orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_b", CustomerID: "cust_1", Money: domain.Money{AmountMinor: 9999, Currency: "USD"},
	})

	hA := map[string]string{"X-Tenant-ID": "tenant_a"}

	// 1. Tenant isolation: tenant_a sees only its 2 orders (newest first)
	resp, raw := env.doJSON(t, http.MethodGet, "/v1/orders", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list orders want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var listResp struct {
		Orders []orders.Order `json:"orders"`
		Count  int            `json:"count"`
	}
	_ = json.Unmarshal(raw, &listResp)
	if listResp.Count != 2 || listResp.Orders[0].ID != ord2.ID || listResp.Orders[1].ID != ord1.ID {
		t.Fatalf("unexpected list result: %+v", listResp)
	}

	// 2. Filter by status=PAID
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?status=PAID", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter status want 200, got %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &listResp)
	if listResp.Count != 1 || listResp.Orders[0].ID != ord2.ID {
		t.Fatalf("expected only PAID ord2, got %+v", listResp)
	}

	// 3. Date-range filter [t0+5m, t0+15m] captures only ord2
	q := url.Values{}
	q.Set("from", t0.Add(5*time.Minute).Format(time.RFC3339))
	q.Set("to", t0.Add(15*time.Minute).Format(time.RFC3339))
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders?"+q.Encode(), hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("filter range want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &listResp)
	if listResp.Count != 1 || listResp.Orders[0].ID != ord2.ID {
		t.Fatalf("expected only ord2 in range, got %+v", listResp)
	}

	// 4. Customer scoping via X-Customer-ID header + conflict rejection on mismatched customer_id query
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders", map[string]string{
		"X-Tenant-ID":   "tenant_a",
		"X-Customer-ID": "cust_1",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("customer scoped list want 200, got %d", resp.StatusCode)
	}
	_ = json.Unmarshal(raw, &listResp)
	if listResp.Count != 1 || listResp.Orders[0].ID != ord1.ID {
		t.Fatalf("expected only cust_1 ord1, got %+v", listResp)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders?customer_id=cust_2", map[string]string{
		"X-Tenant-ID":   "tenant_a",
		"X-Customer-ID": "cust_1",
	}, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("conflicting customer_id query want 403, got %d", resp.StatusCode)
	}

	// 5. Validation edges: invalid status, from > to, limit > 100
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders?status=UNKNOWN", hA, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid status want 400, got %d", resp.StatusCode)
	}
	badRange := url.Values{}
	badRange.Set("from", t0.Add(20*time.Minute).Format(time.RFC3339))
	badRange.Set("to", t0.Format(time.RFC3339))
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders?"+badRange.Encode(), hA, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("from > to want 400, got %d", resp.StatusCode)
	}
	resp, _ = env.doJSON(t, http.MethodGet, "/v1/orders?limit=500", hA, nil)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("limit=500 want 400, got %d", resp.StatusCode)
	}

	// 6. Combined order status endpoint: unpaid order has payment: null; paid order includes payment summary
	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord1.ID)+"/status", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status unpaid want 200, got %d (%s)", resp.StatusCode, raw)
	}
	var stResp struct {
		Order   orders.Order      `json:"order"`
		Payment *payments.Payment `json:"payment"`
	}
	_ = json.Unmarshal(raw, &stResp)
	if stResp.Order.ID != ord1.ID || stResp.Payment != nil {
		t.Fatalf("expected ord1 with nil payment, got %+v", stResp)
	}

	resp, raw = env.doJSON(t, http.MethodGet, "/v1/orders/"+string(ord2.ID)+"/status", hA, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status paid want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &stResp)
	if stResp.Order.Status != orders.StatusPaid || stResp.Payment == nil || stResp.Payment.ID != p2.ID || stResp.Payment.Status != payments.StatusCaptured {
		t.Fatalf("expected ord2 PAID with captured payment, got %+v", stResp)
	}
}
