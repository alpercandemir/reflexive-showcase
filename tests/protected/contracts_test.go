package protected_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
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

type apiContract struct {
	Contract  string `json:"contract"`
	Version   string `json:"version"`
	Endpoints []struct {
		Method                 string   `json:"method"`
		Path                   string   `json:"path"`
		SuccessStatus          int      `json:"success_status"`
		RequestRequiredFields  []string `json:"request_required_fields"`
		ResponseRequiredFields []string `json:"response_required_fields"`
	} `json:"endpoints"`
}

func TestProtectedOrderAPIContract(t *testing.T) {
	root, err := platform.FindRepoRoot()
	if err != nil {
		t.Fatalf("find repo root: %v", err)
	}
	rawContract, err := os.ReadFile(filepath.Join(root, "contracts", "order-api.json"))
	if err != nil {
		t.Fatalf("read contract: %v", err)
	}
	var contract apiContract
	if err := json.Unmarshal(rawContract, &contract); err != nil {
		t.Fatalf("parse contract: %v", err)
	}
	if contract.Contract == "" || len(contract.Endpoints) == 0 {
		t.Fatalf("invalid contract definition")
	}

	env := newProtectedEnv(t)
	h := map[string]string{"X-Tenant-ID": "tenant_contract"}

	// Verify /healthz & /metrics
	resp, _ := env.req(t, http.MethodGet, "/healthz", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz want 200, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodGet, "/metrics", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("/metrics want 200, got %d", resp.StatusCode)
	}

	// Missing required request field must fail with 400
	resp, _ = env.req(t, http.MethodPost, "/v1/orders", h, map[string]any{"customer_id": "cust_1"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing money fields should return 400, got %d", resp.StatusCode)
	}

	// Verify POST /v1/orders required response fields
	resp, body := env.req(t, http.MethodPost, "/v1/orders", h, map[string]any{
		"customer_id":  "cust_1",
		"amount_minor": 2100,
		"currency":     "USD",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v1/orders want 201, got %d (%s)", resp.StatusCode, body)
	}
	assertFieldsPresent(t, body, findRequiredFields(t, contract, "POST", "/v1/orders"))

	var created map[string]any
	_ = json.Unmarshal(body, &created)
	orderID := created["id"].(string)

	// Verify GET /v1/orders/{id}
	resp, body = env.req(t, http.MethodGet, "/v1/orders/"+orderID, h, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/orders/{id} want 200, got %d", resp.StatusCode)
	}
	assertFieldsPresent(t, body, findRequiredFields(t, contract, "GET", "/v1/orders/{id}"))

	// Verify POST /v1/orders/{id}/payments/authorize
	resp, body = env.req(t, http.MethodPost, "/v1/orders/"+orderID+"/payments/authorize", h, map[string]any{
		"idempotency_key": "contract_auth_1",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST authorize want 201, got %d (%s)", resp.StatusCode, body)
	}
	assertFieldsPresent(t, body, findRequiredFields(t, contract, "POST", "/v1/orders/{id}/payments/authorize"))

	var auth map[string]any
	_ = json.Unmarshal(body, &auth)
	payID := auth["id"].(string)

	// Verify GET /v1/payments/{id}
	resp, body = env.req(t, http.MethodGet, "/v1/payments/"+payID, h, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/payments/{id} want 200, got %d", resp.StatusCode)
	}
	assertFieldsPresent(t, body, findRequiredFields(t, contract, "GET", "/v1/payments/{id}"))

	// Verify POST /v1/payments/{id}/capture
	resp, body = env.req(t, http.MethodPost, "/v1/payments/"+payID+"/capture", h, map[string]any{
		"idempotency_key": "contract_cap_1",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST capture want 200, got %d (%s)", resp.StatusCode, body)
	}
	assertFieldsPresent(t, body, findRequiredFields(t, contract, "POST", "/v1/payments/{id}/capture"))

	// Verify POST /v1/webhooks/provider contract validation
	resp, _ = env.req(t, http.MethodPost, "/v1/webhooks/provider", nil, map[string]any{
		"event_id":     "evt_missing_fields",
		"provider_ref": "prov_ref_1",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("webhook missing event_type/amount/currency should return 400, got %d", resp.StatusCode)
	}
	resp, _ = env.req(t, http.MethodPost, "/v1/webhooks/provider", nil, map[string]any{
		"event_id":     "evt_valid_contract",
		"event_type":   "payment.captured",
		"provider_ref": "prov_unknown_ok",
		"amount_minor": 2100,
		"currency":     "USD",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid webhook want 200, got %d", resp.StatusCode)
	}

	// Verify POST /v1/orders/{id}/dispatch
	resp, body = env.req(t, http.MethodPost, "/v1/orders/"+orderID+"/dispatch", h, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST dispatch want 200, got %d (%s)", resp.StatusCode, body)
	}
	assertFieldsPresent(t, body, findRequiredFields(t, contract, "POST", "/v1/orders/{id}/dispatch"))
}

func findRequiredFields(t *testing.T, c apiContract, method, path string) []string {
	t.Helper()
	for _, ep := range c.Endpoints {
		if ep.Method == method && ep.Path == path {
			return ep.ResponseRequiredFields
		}
	}
	t.Fatalf("endpoint %s %s missing from contract", method, path)
	return nil
}

func assertFieldsPresent(t *testing.T, raw []byte, required []string) {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	for _, field := range required {
		if _, ok := obj[field]; !ok {
			t.Errorf("contract violation: required field %q missing in response %s", field, string(raw))
		}
	}
}

type protectedEnv struct {
	pools      *platform.DBPools
	clock      *domain.ManualClock
	sim        *provider.Simulator
	orderSvc   *orders.Service
	paymentSvc *payments.Service
	metrics    *platform.Metrics
	flags      *platform.FeatureFlags
	srv        *httptest.Server
}

func newProtectedEnv(t *testing.T) *protectedEnv {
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

	clk := domain.NewManualClock(time.Date(2026, 12, 4, 15, 0, 0, 0, time.UTC))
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
	return &protectedEnv{
		pools:      pools,
		clock:      clk,
		sim:        sim,
		orderSvc:   orderSvc,
		paymentSvc: paymentSvc,
		metrics:    metrics,
		flags:      flags,
		srv:        srv,
	}
}

func (e *protectedEnv) req(t *testing.T, method, path string, headers map[string]string, body any) (*http.Response, []byte) {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rdr = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, rdr)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do req: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}
