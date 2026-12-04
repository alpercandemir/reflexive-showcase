package payments

import (
	"context"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

type Status string

const (
	StatusPending    Status = "PENDING"
	StatusAuthorized Status = "AUTHORIZED"
	StatusCaptured   Status = "CAPTURED"
	StatusRejected   Status = "REJECTED"
	StatusAmbiguous  Status = "AMBIGUOUS"
	StatusFailed     Status = "FAILED"
)

type Payment struct {
	ID                  domain.PaymentID  `json:"id"`
	TenantID            domain.TenantID   `json:"tenant_id"`
	OrderID             domain.OrderID    `json:"order_id"`
	CustomerID          domain.CustomerID `json:"customer_id"`
	AmountMinor         int64             `json:"amount_minor"`
	CapturedAmountMinor int64             `json:"captured_amount_minor"`
	Currency            string            `json:"currency"`
	Status              Status            `json:"status"`
	IdempotencyKey      string            `json:"idempotency_key"`
	ProviderAuthRef     string            `json:"provider_auth_ref,omitempty"`
	ProviderCaptureRef  string            `json:"provider_capture_ref,omitempty"`
	CaptureIdempKey     string            `json:"capture_idempotency_key,omitempty"`
	LastError           string            `json:"last_error,omitempty"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
}

type AuthorizeInput struct {
	TenantID       domain.TenantID
	OrderID        domain.OrderID
	CustomerID     domain.CustomerID
	Money          domain.Money
	IdempotencyKey string
}

type CaptureInput struct {
	TenantID       domain.TenantID
	PaymentID      domain.PaymentID
	IdempotencyKey string
}

type WebhookInput struct {
	EventID        string `json:"event_id"`
	EventType      string `json:"event_type"`
	ProviderRef    string `json:"provider_ref"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
}

type ProviderClient interface {
	Authorize(ctx context.Context, idempotencyKey string, money domain.Money) (provider.ProviderRecord, error)
	Capture(ctx context.Context, authRef, idempotencyKey string, money domain.Money) (provider.ProviderRecord, error)
	Refund(ctx context.Context, captureRef, idempotencyKey string, money domain.Money) (provider.ProviderRecord, error)
	LookupByIdempotencyKey(ctx context.Context, kind provider.OperationKind, idempotencyKey string) ([]provider.ProviderRecord, error)
}

type OrderPaidNotifier func(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) error

type ReconcileResult struct {
	Checked         int `json:"checked"`
	ResolvedToAuth  int `json:"resolved_to_authorized"`
	ResolvedCapture int `json:"resolved_to_captured"`
	ResolvedFailed  int `json:"resolved_to_failed"`
	StillAmbiguous  int `json:"still_ambiguous"`
}
