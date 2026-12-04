package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/httpapi"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

type pilotReport struct {
	PilotName                   string   `json:"pilot_name"`
	CohortTenant                string   `json:"cohort_tenant"`
	ControlTenantBlocked503     bool     `json:"control_tenant_blocked_503"`
	TotalOrders                 int      `json:"total_orders"`
	HTTP5xxCount                int      `json:"http_5xx_count"`
	HTTP2xxCount                int      `json:"http_2xx_count"`
	APIP95LatencyMs             float64  `json:"api_p95_latency_ms"`
	HealthzStatus               int      `json:"healthz_status"`
	ConfirmedWithin10m          int      `json:"confirmed_within_10m"`
	OverdueAt10m                int      `json:"overdue_at_10m"`
	PauseTriggered              bool     `json:"pause_triggered"`
	PausedIntakeBlocked503      bool     `json:"paused_intake_blocked_503"`
	ReconciledAtT12m            int      `json:"reconciled_at_t12m"`
	ProviderRefundTransfers     int      `json:"provider_refund_transfers"`
	DuplicateProviderTransfers  int      `json:"duplicate_provider_transfers"`
	LateWebhooksDeliveredAtT18m int      `json:"late_webhooks_delivered_at_t18m"`
	RedundantManualTasksOpened  int      `json:"redundant_manual_tasks_opened"`
	LateWebhooksAcknowledged    int64    `json:"late_webhooks_acknowledged_metric"`
	ConflictingWebhookEscalated bool     `json:"conflicting_webhook_escalated"`
	ExpansionDecision           string   `json:"expansion_decision"`
	Notes                       []string `json:"notes"`
}

func main() {
	pilotMode := flag.String("pilot", "1", "pilot scenario to run: 1 (baseline before outer-loop fix) or 2 (with pre-deadline lookup + late-webhook fix)")
	flag.Parse()

	ctx := domain.WithCorrelationID(context.Background(), "corr_pilot_"+*pilotMode)
	root, err := platform.FindRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	pools, err := platform.OpenPools(ctx, platform.DBConfigFromEnv())
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer pools.Close()

	if err := platform.RunMigrations(ctx, pools.Migrator, filepath.Join(root, "db", "migrations")); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	if err := platform.TruncateAllTables(ctx, pools.Migrator); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}

	report, err := runPilot(ctx, pools, *pilotMode == "2")
	if err != nil {
		fmt.Fprintf(os.Stderr, "pilot failed: %v\n", err)
		os.Exit(1)
	}
	raw, _ := json.MarshalIndent(report, "", "  ")
	fmt.Println(string(raw))
}

func runPilot(ctx context.Context, pools *platform.DBPools, enablePreDeadlineLookup bool) (pilotReport, error) {
	t0 := time.Date(2026, 12, 4, 16, 0, 0, 0, time.UTC)
	clk := domain.NewManualClock(t0)
	logger := platform.NewLogger(io.Discard)
	metrics := platform.NewMetrics()
	flags := platform.NewFeatureFlags()
	sim := provider.NewSimulator(clk)

	orderSvc := orders.NewService(orders.NewStore(pools.Orders), clk, logger, metrics)
	payStore := payments.NewStore(pools.Payments)
	paymentSvc := payments.NewService(
		payStore,
		sim,
		clk,
		logger,
		metrics,
		func(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) error {
			_, err := orderSvc.MarkPaid(ctx, tenantID, orderID)
			return err
		},
	)
	worker := payments.NewRefundWorker(payStore, sim, clk, logger, metrics)
	srv := httptest.NewServer(httpapi.NewServer(orderSvc, paymentSvc, metrics, flags, logger))
	defer srv.Close()

	rep := pilotReport{
		PilotName:    "Pilot 1 (Pre-outer-loop baseline)",
		CohortTenant: "pilot-cohort-1",
		TotalOrders:  20,
	}
	if enablePreDeadlineLookup {
		rep.PilotName = "Pilot 2 (Post-outer-loop: pre-deadline lookup + dual late-webhook handling)"
	}

	// Activate feature flag strictly for pilot-cohort-1; verify tenant_control remains blocked (503).
	flags.AllowCohort("ORDER_CANCELLATION_ENABLED", "pilot-cohort-1")
	ctrlOrd, err := orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
		TenantID: "tenant_control", CustomerID: "cust_ctrl", Money: domain.Money{AmountMinor: 1500, Currency: "USD"},
	})
	if err != nil {
		return rep, err
	}
	ctrlResp, _, _ := doHTTP(srv.URL, http.MethodPost, "/v1/orders/"+string(ctrlOrd.ID)+"/cancel", map[string]string{
		"X-Tenant-ID": "tenant_control", "X-Customer-ID": "cust_ctrl",
	}, nil)
	rep.ControlTenantBlocked503 = ctrlResp.StatusCode == http.StatusServiceUnavailable

	// Provision 20 paid orders in pilot-cohort-1.
	type pilotOrder struct {
		order orders.Order
		refID domain.RefundID
	}
	cohortOrders := make([]pilotOrder, 0, 20)
	var latencies []float64

	for i := 1; i <= 20; i++ {
		custID := domain.CustomerID(fmt.Sprintf("cust_pilot_%02d", i))
		ord, err := orderSvc.CreateOrder(ctx, orders.CreateOrderInput{
			TenantID: "pilot-cohort-1", CustomerID: custID, Money: domain.Money{AmountMinor: int64(2000 + i*100), Currency: "USD"},
		})
		if err != nil {
			return rep, err
		}
		pay, err := paymentSvc.Authorize(ctx, payments.AuthorizeInput{
			TenantID: "pilot-cohort-1", OrderID: ord.ID, CustomerID: custID, Money: ord.Money(),
			IdempotencyKey: fmt.Sprintf("auth_pilot_%02d", i),
		})
		if err != nil {
			return rep, err
		}
		if _, err := paymentSvc.Capture(ctx, payments.CaptureInput{
			TenantID: "pilot-cohort-1", PaymentID: pay.ID, IdempotencyKey: fmt.Sprintf("cap_pilot_%02d", i),
		}); err != nil {
			return rep, err
		}

		start := time.Now()
		resp, raw, err := doHTTP(srv.URL, http.MethodPost, "/v1/orders/"+string(ord.ID)+"/cancel", map[string]string{
			"X-Tenant-ID":      "pilot-cohort-1",
			"X-Customer-ID":    string(custID),
			"X-Correlation-ID": fmt.Sprintf("corr_pilot_ord_%02d", i),
		}, map[string]any{"reason": "pilot_customer_cancel"})
		latencies = append(latencies, float64(time.Since(start).Microseconds())/1000.0)
		if err != nil {
			return rep, err
		}
		if resp.StatusCode >= 500 {
			rep.HTTP5xxCount++
		} else if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			rep.HTTP2xxCount++
		}
		var cancelBody struct {
			RefundInstruction orders.RefundInstruction `json:"refund_instruction"`
		}
		_ = json.Unmarshal(raw, &cancelBody)

		// Inject realistic async settlement profile:
		// - Orders #7 and #14 suffer delayed provider webhooks (T+18m, breaching the 10m SLA!).
		// - All other 18 orders deliver refund.confirmed within 1–3m.
		provKey := payments.ProviderRefundKey("pilot-cohort-1", cancelBody.RefundInstruction.RefundID)
		delay := time.Duration(1+(i%3)) * time.Minute
		if i == 7 || i == 14 {
			delay = 18 * time.Minute
		}
		sim.SetFaultRule(provider.OpRefund, provKey, provider.FaultRule{
			AsyncRefundPending: true,
			WebhookDelay:       delay,
		})

		cohortOrders = append(cohortOrders, pilotOrder{order: ord, refID: cancelBody.RefundInstruction.RefundID})
	}

	sort.Float64s(latencies)
	if len(latencies) > 0 {
		rep.APIP95LatencyMs = latencies[int(float64(len(latencies)-1)*0.95)]
	}
	hzResp, _, _ := doHTTP(srv.URL, http.MethodGet, "/healthz", nil, nil)
	rep.HealthzStatus = hzResp.StatusCode

	// Drain outbox worker at T+0m (all 20 refunds submitted asynchronously -> SUBMITTED).
	if _, err := worker.DrainPending(ctx, 50); err != nil {
		return rep, err
	}

	// Advance clock to T+5m and deliver normal webhooks (18 refunds confirm within 5m).
	clk.Advance(5 * time.Minute)
	deliverRefundWebhooks(srv.URL, sim)

	// At T+8m: Pilot 2 runs proactive pre-deadline lookup before the 10m customer SLA!
	clk.Advance(3 * time.Minute) // T+8m
	if enablePreDeadlineLookup {
		if _, err := paymentSvc.SweepPreDeadlineRefunds(ctx, 7*time.Minute); err != nil {
			return rep, err
		}
	}

	// Evaluate customer-promise SLA at T+10m!
	clk.Advance(2 * time.Minute) // T+10m
	deliverRefundWebhooks(srv.URL, sim)

	for _, po := range cohortOrders {
		refs, err := paymentSvc.ListRefundsByOrder(ctx, "pilot-cohort-1", po.order.ID)
		if err != nil {
			return rep, err
		}
		if len(refs) == 1 && refs[0].Status == payments.RefundStatusConfirmed {
			rep.ConfirmedWithin10m++
		} else {
			rep.OverdueAt10m++
		}
	}

	// Evaluate Stage 02 pause criteria at T+10m:
	if rep.OverdueAt10m > 0 {
		rep.PauseTriggered = true
		// Release owner immediately revokes cohort intake flag.
		flags.RevokeCohort("ORDER_CANCELLATION_ENABLED", "pilot-cohort-1")
		pauseResp, _, _ := doHTTP(srv.URL, http.MethodPost, "/v1/orders/"+string(cohortOrders[0].order.ID)+"/cancel", map[string]string{
			"X-Tenant-ID": "pilot-cohort-1", "X-Customer-ID": "cust_pilot_01",
		}, nil)
		rep.PausedIntakeBlocked503 = pauseResp.StatusCode == http.StatusServiceUnavailable

		// Payments runs manual reconciliation at T+12m to settle the overdue refunds.
		clk.Advance(2 * time.Minute) // T+12m
		recRes, err := paymentSvc.ReconcileUnconfirmedRefunds(ctx)
		if err != nil {
			return rep, err
		}
		rep.ReconciledAtT12m = recRes.Confirmed
		rep.Notes = append(rep.Notes, fmt.Sprintf("T+10m pause triggered: 0%% HTTP 5xx yet %d/20 refunds missed 10m SLA. Intake paused and reconciled %d refunds at T+12m.", rep.OverdueAt10m, recRes.Confirmed))
	}

	// Advance clock to T+18m: delayed webhooks for orders #7 and #14 finally arrive!
	clk.Set(t0.Add(18 * time.Minute))
	rep.LateWebhooksDeliveredAtT18m = deliverRefundWebhooks(srv.URL, sim)

	tasks, err := paymentSvc.ListOpenReconciliationTasks(ctx, "pilot-cohort-1")
	if err != nil {
		return rep, err
	}
	for _, tk := range tasks {
		if tk.Reason == "late_webhook_after_confirmed" {
			rep.RedundantManualTasksOpened++
		}
	}
	rep.LateWebhooksAcknowledged = metrics.Get("refund_late_webhooks_acknowledged_total")

	// Controlled conflicting-amount late webhook check on order #1 (already CONFIRMED):
	refs1, _ := paymentSvc.ListRefundsByOrder(ctx, "pilot-cohort-1", cohortOrders[0].order.ID)
	if len(refs1) == 1 {
		_, _, _ = doHTTP(srv.URL, http.MethodPost, "/v1/webhooks/provider", nil, payments.WebhookInput{
			EventID:        "evt_pilot_conflict_check",
			EventType:      "refund.confirmed",
			ProviderRef:    refs1[0].ProviderRefundRef,
			IdempotencyKey: payments.ProviderRefundKey("pilot-cohort-1", refs1[0].ID),
			AmountMinor:    refs1[0].AmountMinor - 500, // conflicting amount!
			Currency:       refs1[0].Currency,
		})
	}
	tasksAfterConflict, _ := paymentSvc.ListOpenReconciliationTasks(ctx, "pilot-cohort-1")
	for _, tk := range tasksAfterConflict {
		if tk.Reason == "refund_webhook_mismatch" {
			rep.ConflictingWebhookEscalated = true
		}
	}

	rep.ProviderRefundTransfers = sim.TransferCount(provider.OpRefund)
	if rep.ProviderRefundTransfers > rep.TotalOrders {
		rep.DuplicateProviderTransfers = rep.ProviderRefundTransfers - rep.TotalOrders
	}

	if rep.OverdueAt10m == 0 && rep.DuplicateProviderTransfers == 0 && rep.RedundantManualTasksOpened == 0 && rep.ConflictingWebhookEscalated {
		rep.ExpansionDecision = "ELIGIBLE_FOR_EXPANSION (simulated pilot criteria met; real production expansion requires human Release Lead sign-off)"
	} else {
		rep.ExpansionDecision = "HOLD_AND_PAUSE (SLA or manual-task criteria violated; outer-loop rework required)"
	}

	return rep, nil
}

func deliverRefundWebhooks(baseURL string, sim *provider.Simulator) int {
	delivered := 0
	for _, wh := range sim.PopDueWebhooks() {
		if wh.EventType != "refund.confirmed" {
			continue
		}
		_, _, _ = doHTTP(baseURL, http.MethodPost, "/v1/webhooks/provider", nil, payments.WebhookInput{
			EventID:        wh.EventID,
			EventType:      wh.EventType,
			ProviderRef:    wh.ProviderRef,
			IdempotencyKey: wh.IdempotencyKey,
			AmountMinor:    wh.AmountMinor,
			Currency:       wh.Currency,
		})
		delivered++
	}
	return delivered
}

func doHTTP(baseURL, method, path string, headers map[string]string, body any) (*http.Response, []byte, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, baseURL+path, rdr)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw, nil
}
