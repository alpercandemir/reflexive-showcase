package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func main() {
	ctx := domain.WithCorrelationID(context.Background(), "corr_cli_reconcile")
	logger := platform.NewLogger(os.Stderr)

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

	clock := domain.RealClock{}
	metrics := platform.NewMetrics()
	sim := provider.NewSimulator(clock)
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

	res, err := paymentSvc.ReconcileAmbiguousPayments(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reconcile failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(res, "", "  ")
	fmt.Println(string(out))
}
