package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

type Service struct {
	store             *Store
	provider          ProviderClient
	clock             domain.Clock
	logger            *slog.Logger
	metrics           *platform.Metrics
	orderPaidNotifier OrderPaidNotifier
}

func NewService(store *Store, providerClient ProviderClient, clock domain.Clock, logger *slog.Logger, metrics *platform.Metrics, notifier OrderPaidNotifier) *Service {
	if clock == nil {
		clock = domain.RealClock{}
	}
	if logger == nil {
		logger = platform.NewLogger(nil)
	}
	return &Service{
		store:             store,
		provider:          providerClient,
		clock:             clock,
		logger:            logger,
		metrics:           metrics,
		orderPaidNotifier: notifier,
	}
}

func (s *Service) Authorize(ctx context.Context, in AuthorizeInput) (Payment, error) {
	if _, err := domain.NewTenantID(string(in.TenantID)); err != nil {
		return Payment{}, err
	}
	if _, err := domain.NewOrderID(string(in.OrderID)); err != nil {
		return Payment{}, err
	}
	if _, err := domain.NewCustomerID(string(in.CustomerID)); err != nil {
		return Payment{}, err
	}
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return Payment{}, fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation)
	}
	money, err := domain.NewMoney(in.Money.AmountMinor, in.Money.Currency)
	if err != nil {
		return Payment{}, err
	}

	now := s.clock.Now()
	candidate := Payment{
		ID:             domain.PaymentID(domain.GenerateID("pay")),
		TenantID:       in.TenantID,
		OrderID:        in.OrderID,
		CustomerID:     in.CustomerID,
		AmountMinor:    money.AmountMinor,
		Currency:       money.Currency,
		Status:         StatusPending,
		IdempotencyKey: strings.TrimSpace(in.IdempotencyKey),
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	p, created, err := s.store.CreatePending(ctx, candidate)
	if err != nil {
		return Payment{}, err
	}
	if !created {
		// Idempotent replay: return existing record without issuing a duplicate call.
		return p, nil
	}

	rec, err := s.provider.Authorize(ctx, p.IdempotencyKey, money)
	p.UpdatedAt = s.clock.Now()
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrProviderDeclined):
			p.Status = StatusRejected
			p.LastError = err.Error()
			_ = s.store.UpdatePayment(ctx, p, "payment.rejected", map[string]any{"error": err.Error()})
			s.metrics.Inc("payments_rejected_total")
			return p, nil
		case errors.Is(err, domain.ErrAmbiguousOutcome), errors.Is(err, domain.ErrProviderDown):
			p.Status = StatusAmbiguous
			p.LastError = err.Error()
			_ = s.store.UpdatePayment(ctx, p, "payment.ambiguous", map[string]any{"phase": "authorize", "error": err.Error()})
			s.metrics.Inc("payments_ambiguous_total")
			return p, nil
		default:
			p.Status = StatusFailed
			p.LastError = err.Error()
			_ = s.store.UpdatePayment(ctx, p, "payment.failed", map[string]any{"error": err.Error()})
			return p, err
		}
	}

	p.Status = StatusAuthorized
	p.ProviderAuthRef = rec.ProviderRef
	p.LastError = ""
	if err := s.store.UpdatePayment(ctx, p, "payment.authorized", map[string]any{"provider_auth_ref": rec.ProviderRef}); err != nil {
		return Payment{}, err
	}
	s.metrics.Inc("payments_authorized_total")
	return p, nil
}

func (s *Service) Capture(ctx context.Context, in CaptureInput) (Payment, error) {
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return Payment{}, fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation)
	}
	p, err := s.store.Get(ctx, in.TenantID, in.PaymentID)
	if err != nil {
		return Payment{}, err
	}

	// Idempotent replay on already captured payment.
	if p.Status == StatusCaptured {
		if p.CaptureIdempKey == in.IdempotencyKey || p.CaptureIdempKey == "" {
			return p, nil
		}
		return p, nil
	}
	if p.Status == StatusAmbiguous {
		return Payment{}, fmt.Errorf("%w: payment %s is ambiguous and requires reconciliation before retrying", domain.ErrConflict, p.ID)
	}
	if p.Status != StatusAuthorized {
		return Payment{}, fmt.Errorf("%w: cannot capture payment in status %s", domain.ErrInvalidTransition, p.Status)
	}

	// Persist stable capture idempotency key BEFORE calling the external provider
	// so recovery/reconciliation knows the exact key even on timeout or crash.
	if p.CaptureIdempKey == "" {
		p.CaptureIdempKey = strings.TrimSpace(in.IdempotencyKey)
		p.UpdatedAt = s.clock.Now()
		if err := s.store.UpdatePayment(ctx, p, "payment.capture_started", map[string]any{
			"capture_idempotency_key": p.CaptureIdempKey,
		}); err != nil {
			return Payment{}, err
		}
	}

	money := domain.Money{AmountMinor: p.AmountMinor, Currency: p.Currency}
	rec, err := s.provider.Capture(ctx, p.ProviderAuthRef, p.CaptureIdempKey, money)
	p.UpdatedAt = s.clock.Now()
	if err != nil {
		if errors.Is(err, domain.ErrAmbiguousOutcome) || errors.Is(err, domain.ErrProviderDown) {
			p.Status = StatusAmbiguous
			p.LastError = err.Error()
			_ = s.store.UpdatePayment(ctx, p, "payment.ambiguous", map[string]any{"phase": "capture", "error": err.Error()})
			s.metrics.Inc("payments_ambiguous_total")
			return p, nil
		}
		return Payment{}, err
	}

	p.Status = StatusCaptured
	p.CapturedAmountMinor = rec.AmountMinor
	p.ProviderCaptureRef = rec.ProviderRef
	p.LastError = ""
	if err := s.store.UpdatePayment(ctx, p, "payment.captured", map[string]any{
		"provider_capture_ref":  rec.ProviderRef,
		"captured_amount_minor": rec.AmountMinor,
	}); err != nil {
		return Payment{}, err
	}
	s.metrics.Inc("payments_captured_total")

	if s.orderPaidNotifier != nil {
		if err := s.orderPaidNotifier(ctx, p.TenantID, p.OrderID); err != nil {
			return p, fmt.Errorf("notify order paid: %w", err)
		}
	}
	return p, nil
}

func (s *Service) GetPayment(ctx context.Context, tenantID domain.TenantID, id domain.PaymentID) (Payment, error) {
	return s.store.Get(ctx, tenantID, id)
}

func (s *Service) GetPaymentByOrderID(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (Payment, error) {
	return s.store.GetByOrderID(ctx, tenantID, orderID)
}

func (s *Service) HandleWebhook(ctx context.Context, wh WebhookInput) (bool, error) {
	if strings.TrimSpace(wh.EventID) == "" || strings.TrimSpace(wh.ProviderRef) == "" {
		return false, fmt.Errorf("%w: event_id and provider_ref are required", domain.ErrValidation)
	}
	isNew, err := s.store.RecordWebhookIfNew(ctx, wh, s.clock.Now())
	if err != nil {
		return false, err
	}
	if !isNew {
		s.metrics.Inc("webhooks_deduplicated_total")
		return false, nil
	}

	p, err := s.store.FindByProviderRefOrKey(ctx, wh.ProviderRef, wh.IdempotencyKey)
	if errors.Is(err, domain.ErrNotFound) {
		s.metrics.Inc("webhooks_unmatched_total")
		return true, nil
	}
	if err != nil {
		return false, err
	}

	p.UpdatedAt = s.clock.Now()
	switch wh.EventType {
	case "payment.authorized":
		if p.Status == StatusAmbiguous || p.Status == StatusPending {
			p.Status = StatusAuthorized
			p.ProviderAuthRef = wh.ProviderRef
			p.LastError = ""
			if err := s.store.UpdatePayment(ctx, p, "payment.webhook_authorized", map[string]any{"event_id": wh.EventID}); err != nil {
				return false, err
			}
		}
	case "payment.captured":
		if p.Status == StatusAmbiguous || p.Status == StatusAuthorized {
			p.Status = StatusCaptured
			p.ProviderCaptureRef = wh.ProviderRef
			p.CapturedAmountMinor = wh.AmountMinor
			p.LastError = ""
			if err := s.store.UpdatePayment(ctx, p, "payment.webhook_captured", map[string]any{"event_id": wh.EventID}); err != nil {
				return false, err
			}
			if s.orderPaidNotifier != nil {
				if err := s.orderPaidNotifier(ctx, p.TenantID, p.OrderID); err != nil {
					return false, err
				}
			}
		}
	}
	s.metrics.Inc("webhooks_processed_total")
	return true, nil
}

// ReconcileAmbiguousPayments resolves ambiguous authorize/capture states via provider lookup
// instead of blindly resubmitting external transfers.
func (s *Service) ReconcileAmbiguousPayments(ctx context.Context) (ReconcileResult, error) {
	list, err := s.store.ListAmbiguous(ctx)
	if err != nil {
		return ReconcileResult{}, err
	}

	var res ReconcileResult
	for _, p := range list {
		res.Checked++
		if p.CaptureIdempKey != "" {
			matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpCapture, p.CaptureIdempKey)
			if err != nil {
				res.StillAmbiguous++
				continue
			}
			if len(matches) == 1 {
				rec := matches[0]
				p.Status = StatusCaptured
				p.ProviderCaptureRef = rec.ProviderRef
				p.CapturedAmountMinor = rec.AmountMinor
				p.LastError = ""
				p.UpdatedAt = s.clock.Now()
				if err := s.store.UpdatePayment(ctx, p, "payment.reconciled_captured", map[string]any{
					"provider_capture_ref": rec.ProviderRef,
				}); err != nil {
					return res, err
				}
				if s.orderPaidNotifier != nil {
					_ = s.orderPaidNotifier(ctx, p.TenantID, p.OrderID)
				}
				res.ResolvedCapture++
				s.metrics.Inc("payments_reconciled_total")
				continue
			}
			if len(matches) == 0 {
				// Provider never committed the capture; safe to return to AUTHORIZED.
				p.Status = StatusAuthorized
				p.LastError = "reconciled: no capture found at provider"
				p.UpdatedAt = s.clock.Now()
				if err := s.store.UpdatePayment(ctx, p, "payment.reconciled_no_capture", map[string]any{}); err != nil {
					return res, err
				}
				res.ResolvedToAuth++
				s.metrics.Inc("payments_reconciled_total")
				continue
			}
			res.StillAmbiguous++
			continue
		}

		matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpAuthorize, p.IdempotencyKey)
		if err != nil {
			res.StillAmbiguous++
			continue
		}
		if len(matches) == 1 {
			rec := matches[0]
			p.Status = StatusAuthorized
			p.ProviderAuthRef = rec.ProviderRef
			p.LastError = ""
			p.UpdatedAt = s.clock.Now()
			if err := s.store.UpdatePayment(ctx, p, "payment.reconciled_authorized", map[string]any{
				"provider_auth_ref": rec.ProviderRef,
			}); err != nil {
				return res, err
			}
			res.ResolvedToAuth++
			s.metrics.Inc("payments_reconciled_total")
		} else if len(matches) == 0 {
			p.Status = StatusFailed
			p.LastError = "reconciled: no authorization found at provider"
			p.UpdatedAt = s.clock.Now()
			if err := s.store.UpdatePayment(ctx, p, "payment.reconciled_failed", map[string]any{}); err != nil {
				return res, err
			}
			res.ResolvedFailed++
			s.metrics.Inc("payments_reconciled_total")
		} else {
			res.StillAmbiguous++
		}
	}
	return res, nil
}
