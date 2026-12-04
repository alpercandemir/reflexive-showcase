package main

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/httpapi"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func main() {
	logger := platform.NewLogger(os.Stdout)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	root, err := platform.FindRepoRoot()
	if err != nil {
		logger.Error("locate repo root", "error", err)
		os.Exit(1)
	}

	pools, err := platform.OpenPools(ctx, platform.DBConfigFromEnv())
	if err != nil {
		logger.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer pools.Close()

	if err := platform.RunMigrations(ctx, pools.Migrator, filepath.Join(root, "db", "migrations")); err != nil {
		logger.Error("migrations failed", "error", err)
		os.Exit(1)
	}

	clock := domain.RealClock{}
	metrics := platform.NewMetrics()
	flags := platform.NewFeatureFlags()
	// Feature flag defaults to OFF (inactive merge; explicit cohort or env activation required).
	if strings.EqualFold(strings.TrimSpace(os.Getenv("ORDER_CANCELLATION_ENABLED")), "true") {
		flags.SetGlobal("ORDER_CANCELLATION_ENABLED", true)
	}
	for _, tenant := range strings.Split(os.Getenv("ORDER_CANCELLATION_COHORTS"), ",") {
		if t := strings.TrimSpace(tenant); t != "" {
			flags.AllowCohort("ORDER_CANCELLATION_ENABLED", t)
		}
	}

	statePath := strings.TrimSpace(os.Getenv("PROVIDER_STATE_FILE"))
	if statePath == "" {
		statePath = filepath.Join(root, "tmp", "provider_state.json")
	}
	sim, err := provider.NewSimulatorWithStateFile(clock, statePath, false)
	if err != nil {
		logger.Error("initialize provider simulator state", "path", statePath, "error", err)
		os.Exit(1)
	}

	orderSvc := orders.NewService(orders.NewStore(pools.Orders), clock, logger, metrics)
	payStore := payments.NewStore(pools.Payments)
	paymentSvc := payments.NewService(
		payStore,
		sim,
		clock,
		logger,
		metrics,
		func(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) error {
			_, err := orderSvc.MarkPaid(ctx, tenantID, orderID)
			return err
		},
	)

	// Start background Payments outbox refund worker and wait for graceful exit before closing DB pools.
	worker := payments.NewRefundWorker(payStore, sim, clock, logger, metrics)
	var workerWG sync.WaitGroup
	workerWG.Add(1)
	go func() {
		defer workerWG.Done()
		ticker := time.NewTicker(250 * time.Millisecond)
		sweepTicker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		defer sweepTicker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if _, err := worker.DrainPending(ctx, 20); err != nil && ctx.Err() == nil {
					logger.Error("refund worker drain error", "error", err)
				}
			case <-sweepTicker.C:
				if _, err := paymentSvc.SweepPreDeadlineRefunds(ctx, 8*time.Minute); err != nil && ctx.Err() == nil {
					logger.Error("pre-deadline refund sweep error", "error", err)
				}
			}
		}
	}()
	defer workerWG.Wait()

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           httpapi.NewServer(orderSvc, paymentSvc, metrics, flags, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()

	logger.Info("starting order-payment service", "addr", srv.Addr, "provider_state_file", statePath)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server exited", "error", err)
		stop()
		<-shutdownDone
		os.Exit(1)
	}
	<-shutdownDone
}
