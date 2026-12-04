package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

func main() {
	stateFileFlag := flag.String("provider-state", strings.TrimSpace(os.Getenv("PROVIDER_STATE_FILE")), "path to shared provider simulator state JSON ledger")
	flag.Parse()

	ctx := domain.WithCorrelationID(context.Background(), "corr_cli_reconcile")
	logger := platform.NewLogger(os.Stderr)

	root, err := platform.FindRepoRoot()
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	statePath := *stateFileFlag
	if statePath == "" {
		statePath = filepath.Join(root, "tmp", "provider_state.json")
	}

	sim, err := provider.NewSimulatorWithStateFile(domain.RealClock{}, statePath, true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: cannot reconcile without existing provider ledger (%s): %v\n", statePath, err)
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

	payRes, err := paymentSvc.ReconcileAmbiguousPayments(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reconcile payments failed: %v\n", err)
		os.Exit(1)
	}
	refRes, err := paymentSvc.ReconcileUnconfirmedRefunds(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reconcile refunds failed: %v\n", err)
		os.Exit(1)
	}
	out, _ := json.MarshalIndent(map[string]any{
		"payments": payRes,
		"refunds":  refRes,
	}, "", "  ")
	fmt.Println(string(out))
}
