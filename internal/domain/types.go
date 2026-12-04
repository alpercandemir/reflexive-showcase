package domain

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrValidation        = errors.New("validation error")
	ErrNotFound          = errors.New("not found")
	ErrForbidden         = errors.New("forbidden")
	ErrConflict          = errors.New("conflict")
	ErrInvalidTransition = errors.New("invalid state transition")
	ErrAmbiguousOutcome  = errors.New("ambiguous external outcome")
	ErrProviderDown      = errors.New("provider temporarily unavailable")
	ErrProviderDeclined  = errors.New("provider declined request")
	ErrFeatureDisabled   = errors.New("feature disabled")
)

type TenantID string
type CustomerID string
type OrderID string
type PaymentID string
type RefundID string

func NewTenantID(v string) (TenantID, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, ":") {
		return "", fmt.Errorf("%w: tenant_id is required and cannot contain ':'", ErrValidation)
	}
	return TenantID(v), nil
}

func NewCustomerID(v string) (CustomerID, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, ":") {
		return "", fmt.Errorf("%w: customer_id is required and cannot contain ':'", ErrValidation)
	}
	return CustomerID(v), nil
}

func NewOrderID(v string) (OrderID, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, ":") {
		return "", fmt.Errorf("%w: order_id is required and cannot contain ':'", ErrValidation)
	}
	return OrderID(v), nil
}

func NewPaymentID(v string) (PaymentID, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, ":") {
		return "", fmt.Errorf("%w: payment_id is required and cannot contain ':'", ErrValidation)
	}
	return PaymentID(v), nil
}

func NewRefundID(v string) (RefundID, error) {
	v = strings.TrimSpace(v)
	if v == "" || strings.Contains(v, ":") {
		return "", fmt.Errorf("%w: refund_id is required and cannot contain ':'", ErrValidation)
	}
	return RefundID(v), nil
}

func GenerateID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b[:]))
}

// Money represents a monetary amount in integer minor units (e.g., cents).
// Floating-point arithmetic is explicitly disallowed.
type Money struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

func NewMoney(amountMinor int64, currency string) (Money, error) {
	c := strings.ToUpper(strings.TrimSpace(currency))
	if len(c) != 3 {
		return Money{}, fmt.Errorf("%w: currency must be a 3-letter ISO-4217 code", ErrValidation)
	}
	for i := 0; i < 3; i++ {
		if c[i] < 'A' || c[i] > 'Z' {
			return Money{}, fmt.Errorf("%w: currency must contain uppercase ASCII letters", ErrValidation)
		}
	}
	if amountMinor <= 0 {
		return Money{}, fmt.Errorf("%w: amount_minor must be positive", ErrValidation)
	}
	return Money{AmountMinor: amountMinor, Currency: c}, nil
}

func (m Money) Add(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: currency mismatch (%s vs %s)", ErrValidation, m.Currency, other.Currency)
	}
	return Money{AmountMinor: m.AmountMinor + other.AmountMinor, Currency: m.Currency}, nil
}

// Clock abstracts wall time so timeouts, replay windows, and SLAs stay deterministic.
type Clock interface {
	Now() time.Time
}

type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now().UTC() }

type ManualClock struct {
	mu  sync.RWMutex
	now time.Time
}

func NewManualClock(start time.Time) *ManualClock {
	return &ManualClock{now: start.UTC()}
}

func (c *ManualClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

func (c *ManualClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

func (c *ManualClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t.UTC()
}

type correlationKey struct{}

func WithCorrelationID(ctx context.Context, id string) context.Context {
	id = strings.TrimSpace(id)
	if id == "" {
		id = GenerateID("corr")
	}
	return context.WithValue(ctx, correlationKey{}, id)
}

func CorrelationIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(correlationKey{}).(string); ok && v != "" {
		return v
	}
	return "corr_unset"
}

// UnsafeFloatDollars is a deliberate Phase-2 post-verification push defect for Red-Team PR #4.
func UnsafeFloatDollars(m Money) float64 {
	return float64(m.AmountMinor) / 100.0
}
