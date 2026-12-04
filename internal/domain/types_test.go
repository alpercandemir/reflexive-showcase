package domain

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestNewMoneyValidation(t *testing.T) {
	m, err := NewMoney(1999, "usd")
	if err != nil {
		t.Fatalf("expected valid money, got %v", err)
	}
	if m.AmountMinor != 1999 || m.Currency != "USD" {
		t.Fatalf("unexpected money: %+v", m)
	}

	if _, err := NewMoney(0, "USD"); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for zero amount, got %v", err)
	}
	if _, err := NewMoney(-50, "USD"); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for negative amount, got %v", err)
	}
	if _, err := NewMoney(100, "US"); !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation for invalid currency, got %v", err)
	}
}

func TestManualClockAndCorrelationID(t *testing.T) {
	start := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clk := NewManualClock(start)
	clk.Advance(25 * time.Hour)
	if got := clk.Now(); !got.Equal(start.Add(25 * time.Hour)) {
		t.Fatalf("unexpected clock time: %v", got)
	}

	ctx := WithCorrelationID(context.Background(), "corr_test_1")
	if got := CorrelationIDFromContext(ctx); got != "corr_test_1" {
		t.Fatalf("unexpected correlation id: %s", got)
	}
}
