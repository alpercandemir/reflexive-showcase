package provider

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
)

func TestSimulatorIdempotencyAndReplayExpiry(t *testing.T) {
	start := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	clk := domain.NewManualClock(start)
	sim := NewSimulator(clk)
	money, _ := domain.NewMoney(5000, "USD")

	auth1, err := sim.Authorize(context.Background(), "auth-key-1", money)
	if err != nil {
		t.Fatalf("authorize failed: %v", err)
	}
	// Within 24h window: replay returns exact same provider ref, no second transfer.
	clk.Advance(12 * time.Hour)
	auth2, err := sim.Authorize(context.Background(), "auth-key-1", money)
	if err != nil {
		t.Fatalf("authorize replay failed: %v", err)
	}
	if auth1.ProviderRef != auth2.ProviderRef {
		t.Fatalf("expected same provider ref within window: %s vs %s", auth1.ProviderRef, auth2.ProviderRef)
	}
	if sim.TransferCount(OpAuthorize) != 1 {
		t.Fatalf("expected 1 authorize transfer, got %d", sim.TransferCount(OpAuthorize))
	}

	// Past 24h window: blind resubmission creates a second external transfer!
	clk.Advance(13 * time.Hour)
	auth3, err := sim.Authorize(context.Background(), "auth-key-1", money)
	if err != nil {
		t.Fatalf("authorize post-expiry failed: %v", err)
	}
	if auth3.ProviderRef == auth1.ProviderRef {
		t.Fatalf("expected distinct transfer after replay window expiry")
	}
	if sim.TransferCount(OpAuthorize) != 2 {
		t.Fatalf("expected 2 transfers after expiry blind retry, got %d", sim.TransferCount(OpAuthorize))
	}
}

func TestSimulatorTimeoutAfterCommitAndLookup(t *testing.T) {
	clk := domain.NewManualClock(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	sim := NewSimulator(clk)
	money, _ := domain.NewMoney(2500, "USD")

	sim.SetFaultRule(OpAuthorize, "auth-timeout", FaultRule{
		Mode:              FaultTimeoutAfterCommit,
		RemainingFailures: 1,
	})

	_, err := sim.Authorize(context.Background(), "auth-timeout", money)
	if !errors.Is(err, domain.ErrAmbiguousOutcome) {
		t.Fatalf("expected ErrAmbiguousOutcome, got %v", err)
	}
	// External provider actually committed 1 transfer.
	matches, err := sim.LookupByIdempotencyKey(context.Background(), OpAuthorize, "auth-timeout")
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected 1 committed record in provider lookup, got %d (err=%v)", len(matches), err)
	}
}
