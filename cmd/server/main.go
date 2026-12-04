package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
	ctx := context.Background()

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
	paymentSvc := payments.NewService(
		payments.NewStore(pools.Payments),
		sim,
		clock,
		logger,
		metrics,
		func(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) error {
			_, err := orderSvc.MarkPaid(ctx, tenantID, orderID)
			return err
		},
	)

	srv := &http.Server{
		Addr:              ":8080",
		Handler:           httpapi.NewServer(orderSvc, paymentSvc, metrics, flags, logger),
		ReadHeaderTimeout: 5 * time.Second,
	}

	logger.Info("starting order-payment service", "addr", srv.Addr, "provider_state_file", statePath)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server exited", "error", err)
		os.Exit(1)
	}
}
