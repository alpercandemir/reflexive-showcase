package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/httpapi"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

type testEnv struct {
	pools      *platform.DBPools
	clock      *domain.ManualClock
	sim        *provider.Simulator
	orderSvc   *orders.Service
	paymentSvc *payments.Service
	metrics    *platform.Metrics
	flags      *platform.FeatureFlags
	server     *httptest.Server
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}
	pools, err := platform.OpenPools(ctx, platform.DBConfigFromEnv())
	if err != nil {
		t.Fatalf("open pools: %v", err)
	}
	if err := platform.RunMigrations(ctx, pools.Migrator, filepath.Join(root, "db", "migrations")); err != nil {
		pools.Close()
		t.Fatalf("migrations: %v", err)
	}
	if err := platform.TruncateAllTables(ctx, pools.Migrator); err != nil {
		pools.Close()
		t.Fatalf("truncate: %v", err)
	}

	clk := domain.NewManualClock(time.Date(2026, 12, 4, 14, 0, 0, 0, time.UTC))
	logger := platform.NewLogger(io.Discard)
	metrics := platform.NewMetrics()
	flags := platform.NewFeatureFlags()
	sim := provider.NewSimulator(clk)

	orderSvc := orders.NewService(orders.NewStore(pools.Orders), clk, logger, metrics)
	paymentSvc := payments.NewService(
		payments.NewStore(pools.Payments),
		sim,
		clk,
		logger,
		metrics,
		func(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) error {
			_, err := orderSvc.MarkPaid(ctx, tenantID, orderID)
			return err
		},
	)
	srv := httptest.NewServer(httpapi.NewServer(orderSvc, paymentSvc, metrics, flags, logger))
	t.Cleanup(func() {
		srv.Close()
		pools.Close()
	})
	return &testEnv{
		pools:      pools,
		clock:      clk,
		sim:        sim,
		orderSvc:   orderSvc,
		paymentSvc: paymentSvc,
		metrics:    metrics,
		flags:      flags,
		server:     srv,
	}
}

func (e *testEnv) doJSON(t *testing.T, method, path string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var buf io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		buf = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.server.URL+path, buf)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)
	return resp, rawResp
}

func TestBaselineLifecycleAndReconciliation(t *testing.T) {
	env := setupEnv(t)
	h := map[string]string{"X-Tenant-ID": "tenant_acme", "X-Correlation-ID": "corr_demo_1"}

	// 1. Create order
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders", h, map[string]any{
		"customer_id":  "cust_alice",
		"amount_minor": 4999,
		"currency":     "USD",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create order: want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var ord orders.Order
	_ = json.Unmarshal(raw, &ord)
	if ord.Status != orders.StatusCreated {
		t.Fatalf("want CREATED, got %s", ord.Status)
	}

	// 2. Authorize payment
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/payments/authorize", h, map[string]any{
		"idempotency_key": "auth_alice_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("authorize: want 201, got %d (%s)", resp.StatusCode, raw)
	}
	var pay payments.Payment
	_ = json.Unmarshal(raw, &pay)
	if pay.Status != payments.StatusAuthorized {
		t.Fatalf("want AUTHORIZED, got %s", pay.Status)
	}

	// 3. Inject timeout-after-commit on capture -> AMBIGUOUS outcome
	env.sim.SetFaultRule(provider.OpCapture, "cap_alice_1", provider.FaultRule{
		Mode:              provider.FaultTimeoutAfterCommit,
		RemainingFailures: 1,
	})
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/payments/"+string(pay.ID)+"/capture", h, map[string]any{
		"idempotency_key": "cap_alice_1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("capture ambiguous: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &pay)
	if pay.Status != payments.StatusAmbiguous {
		t.Fatalf("want AMBIGUOUS after timeout, got %s", pay.Status)
	}

	// 4. Reconcile settles AMBIGUOUS -> CAPTURED and marks order PAID without duplicate transfer
	res, err := env.paymentSvc.ReconcileAmbiguousPayments(context.Background())
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.ResolvedCapture != 1 {
		t.Fatalf("want 1 resolved capture, got %+v", res)
	}
	if env.sim.TransferCount(provider.OpCapture) != 1 {
		t.Fatalf("want exactly 1 provider capture transfer, got %d", env.sim.TransferCount(provider.OpCapture))
	}

	// 5. Dispatch paid order
	resp, raw = env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/dispatch", h, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dispatch: want 200, got %d (%s)", resp.StatusCode, raw)
	}
	_ = json.Unmarshal(raw, &ord)
	if ord.Status != orders.StatusDispatched || ord.DispatchedAt == nil {
		t.Fatalf("want DISPATCHED with timestamp, got %+v", ord)
	}
}

func TestRejectedPaymentAndDuplicateWebhooks(t *testing.T) {
	env := setupEnv(t)
	h := map[string]string{"X-Tenant-ID": "tenant_acme"}

	// Create order
	_, raw := env.doJSON(t, http.MethodPost, "/v1/orders", h, map[string]any{
		"customer_id":  "cust_bob",
		"amount_minor": 1500,
		"currency":     "EUR",
	})
	var ord orders.Order
	_ = json.Unmarshal(raw, &ord)

	// Provider rejects authorization
	env.sim.SetFaultRule(provider.OpAuthorize, "auth_declined", provider.FaultRule{
		Mode:              provider.FaultDecline,
		RemainingFailures: 1,
	})
	resp, raw := env.doJSON(t, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/payments/authorize", h, map[string]any{
		"idempotency_key": "auth_declined",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("want 201 with REJECTED payment, got %d (%s)", resp.StatusCode, raw)
	}
	var pay payments.Payment
	_ = json.Unmarshal(raw, &pay)
	if pay.Status != payments.StatusRejected {
		t.Fatalf("want REJECTED, got %s", pay.Status)
	}

	// Duplicate webhook delivery deduplicates cleanly
	whPayload := map[string]any{
		"event_id":     "evt_dup_1",
		"event_type":   "payment.authorized",
		"provider_ref": "prov_auth_9999",
		"amount_minor": 1500,
		"currency":     "EUR",
	}
	_, raw1 := env.doJSON(t, http.MethodPost, "/v1/webhooks/provider", nil, whPayload)
	_, raw2 := env.doJSON(t, http.MethodPost, "/v1/webhooks/provider", nil, whPayload)
	var r1, r2 map[string]any
	_ = json.Unmarshal(raw1, &r1)
	_ = json.Unmarshal(raw2, &r2)
	if r1["processed"] != true || r2["processed"] != false {
		t.Fatalf("expected first webhook processed=true, duplicate processed=false; got %v / %v", r1, r2)
	}
}
