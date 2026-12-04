package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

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

	hookMu                        sync.Mutex
	simulatePartialCrashAfterCall bool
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
	tenantID, err := domain.NewTenantID(string(in.TenantID))
	if err != nil {
		return Payment{}, err
	}
	orderID, err := domain.NewOrderID(string(in.OrderID))
	if err != nil {
		return Payment{}, err
	}
	customerID, err := domain.NewCustomerID(string(in.CustomerID))
	if err != nil {
		return Payment{}, err
	}
	idempKey := strings.TrimSpace(in.IdempotencyKey)
	if idempKey == "" {
		return Payment{}, fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation)
	}
	money, err := domain.NewMoney(in.Money.AmountMinor, in.Money.Currency)
	if err != nil {
		return Payment{}, err
	}

	now := s.clock.Now()
	candidate := Payment{
		ID:              domain.PaymentID(domain.GenerateID("pay")),
		TenantID:        tenantID,
		OrderID:         orderID,
		CustomerID:      customerID,
		AmountMinor:     money.AmountMinor,
		Currency:        money.Currency,
		Status:          StatusPending,
		IdempotencyKey:  idempKey,
		ProviderAuthKey: ProviderAuthKey(tenantID, idempKey),
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	p, created, err := s.store.CreatePending(ctx, candidate)
	if err != nil {
		return Payment{}, err
	}
	if !created {
		if p.OrderID != orderID || p.AmountMinor != money.AmountMinor || p.Currency != money.Currency {
			return Payment{}, fmt.Errorf("%w: idempotency_key %q was already used for a different order or amount", domain.ErrConflict, idempKey)
		}
		return p, nil
	}

	rec, err := s.provider.Authorize(ctx, p.ProviderAuthKey, money)
	persistCtx, cancel := detachedPersistCtx(ctx)
	defer cancel()

	p.UpdatedAt = s.clock.Now()
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrProviderDeclined):
			p.Status = StatusRejected
			p.LastError = err.Error()
			updated, uerr := s.store.UpdatePaymentGuarded(persistCtx, p, []Status{StatusPending}, "payment.rejected", map[string]any{"error": err.Error()})
			if uerr != nil {
				return Payment{}, fmt.Errorf("persist rejected payment: %w", uerr)
			}
			if !updated {
				return s.store.Get(persistCtx, p.TenantID, p.ID)
			}
			s.metrics.Inc("payments_rejected_total")
			return p, nil
		default:
			// Fail closed: any unknown, timeout, context, or provider-unavailable error is AMBIGUOUS.
			p.Status = StatusAmbiguous
			p.LastError = err.Error()
			updated, uerr := s.store.UpdatePaymentGuarded(persistCtx, p, []Status{StatusPending}, "payment.ambiguous", map[string]any{"phase": "authorize", "error": err.Error()})
			if uerr != nil {
				return Payment{}, fmt.Errorf("persist ambiguous authorize: %w", uerr)
			}
			if !updated {
				return s.store.Get(persistCtx, p.TenantID, p.ID)
			}
			s.metrics.Inc("payments_ambiguous_total")
			return p, nil
		}
	}

	p.Status = StatusAuthorized
	p.ProviderAuthRef = rec.ProviderRef
	p.LastError = ""
	updated, err := s.store.UpdatePaymentGuarded(persistCtx, p, []Status{StatusPending, StatusAmbiguous}, "payment.authorized", map[string]any{"provider_auth_ref": rec.ProviderRef})
	if err != nil {
		return Payment{}, err
	}
	if !updated {
		return s.store.Get(persistCtx, p.TenantID, p.ID)
	}
	s.metrics.Inc("payments_authorized_total")
	return p, nil
}

func (s *Service) Capture(ctx context.Context, in CaptureInput) (Payment, error) {
	tenantID, err := domain.NewTenantID(string(in.TenantID))
	if err != nil {
		return Payment{}, err
	}
	paymentID, err := domain.NewPaymentID(string(in.PaymentID))
	if err != nil {
		return Payment{}, err
	}
	captureKey := strings.TrimSpace(in.IdempotencyKey)
	if captureKey == "" {
		return Payment{}, fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation)
	}

	p, alreadyCaptured, err := s.store.ClaimCapture(ctx, tenantID, paymentID, captureKey, s.clock.Now())
	if err != nil {
		return Payment{}, err
	}
	if alreadyCaptured {
		// Ensure idempotent order-paid notification succeeds even if an earlier attempt dropped after capture commit.
		if s.orderPaidNotifier != nil {
			if err := s.orderPaidNotifier(ctx, p.TenantID, p.OrderID); err != nil {
				return p, fmt.Errorf("notify order paid on capture replay: %w", err)
			}
		}
		return p, nil
	}

	money := domain.Money{AmountMinor: p.AmountMinor, Currency: p.Currency}
	rec, err := s.provider.Capture(ctx, p.ProviderAuthRef, p.ProviderCaptureKey, money)
	persistCtx, cancel := detachedPersistCtx(ctx)
	defer cancel()

	p.UpdatedAt = s.clock.Now()
	if err != nil {
		if errors.Is(err, domain.ErrProviderDeclined) || errors.Is(err, domain.ErrValidation) {
			p.Status = StatusAuthorized
			p.CaptureIdempKey = ""
			p.ProviderCaptureKey = ""
			p.LastError = err.Error()
			if _, uerr := s.store.UpdatePaymentGuarded(persistCtx, p, []Status{StatusCapturing}, "payment.capture_failed", map[string]any{"error": err.Error()}); uerr != nil {
				return Payment{}, fmt.Errorf("revert failed capture: %w", uerr)
			}
			return Payment{}, err
		}
		// Fail closed: any timeout, unavailable, context, or unknown provider error is AMBIGUOUS.
		p.Status = StatusAmbiguous
		p.LastError = err.Error()
		updated, uerr := s.store.UpdatePaymentGuarded(persistCtx, p, []Status{StatusCapturing}, "payment.ambiguous", map[string]any{"phase": "capture", "error": err.Error()})
		if uerr != nil {
			return Payment{}, fmt.Errorf("persist ambiguous capture: %w", uerr)
		}
		if !updated {
			return s.store.Get(persistCtx, p.TenantID, p.ID)
		}
		s.metrics.Inc("payments_ambiguous_total")
		return p, nil
	}

	p.Status = StatusCaptured
	p.CapturedAmountMinor = rec.AmountMinor
	p.ProviderCaptureRef = rec.ProviderRef
	p.LastError = ""
	updated, err := s.store.UpdatePaymentGuarded(persistCtx, p, []Status{StatusCapturing, StatusAmbiguous}, "payment.captured", map[string]any{
		"provider_capture_ref":  rec.ProviderRef,
		"captured_amount_minor": rec.AmountMinor,
	})
	if err != nil {
		return Payment{}, err
	}
	if !updated {
		p, err = s.store.Get(persistCtx, p.TenantID, p.ID)
		if err != nil {
			return Payment{}, err
		}
	} else {
		s.metrics.Inc("payments_captured_total")
	}

	if p.Status == StatusCaptured && s.orderPaidNotifier != nil {
		if err := s.orderPaidNotifier(persistCtx, p.TenantID, p.OrderID); err != nil {
			return p, fmt.Errorf("notify order paid: %w", err)
		}
	}
	return p, nil
}

func (s *Service) GetPayment(ctx context.Context, tenantID domain.TenantID, id domain.PaymentID) (Payment, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return Payment{}, err
	}
	pid, err := domain.NewPaymentID(string(id))
	if err != nil {
		return Payment{}, err
	}
	return s.store.Get(ctx, tid, pid)
}

func (s *Service) GetPaymentForCustomer(ctx context.Context, tenantID domain.TenantID, customerID domain.CustomerID, id domain.PaymentID) (Payment, error) {
	cid, err := domain.NewCustomerID(string(customerID))
	if err != nil {
		return Payment{}, err
	}
	p, err := s.GetPayment(ctx, tenantID, id)
	if err != nil {
		return Payment{}, err
	}
	if p.CustomerID != cid {
		return Payment{}, fmt.Errorf("%w: customer does not own payment", domain.ErrForbidden)
	}
	return p, nil
}

func (s *Service) GetPaymentByOrderID(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (Payment, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return Payment{}, err
	}
	oid, err := domain.NewOrderID(string(orderID))
	if err != nil {
		return Payment{}, err
	}
	return s.store.GetByOrderID(ctx, tid, oid)
}

func (s *Service) GetPaymentByIdempotencyKey(ctx context.Context, tenantID domain.TenantID, key string) (Payment, bool, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return Payment{}, false, err
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return Payment{}, false, nil
	}
	return s.store.FindByIdempotencyKey(ctx, tid, key)
}

func (s *Service) HandleWebhook(ctx context.Context, wh WebhookInput) (bool, error) {
	wh.EventID = strings.TrimSpace(wh.EventID)
	wh.EventType = strings.TrimSpace(wh.EventType)
	wh.ProviderRef = strings.TrimSpace(wh.ProviderRef)
	wh.IdempotencyKey = strings.TrimSpace(wh.IdempotencyKey)
	if wh.EventID == "" || wh.EventType == "" || wh.ProviderRef == "" {
		return false, fmt.Errorf("%w: event_id, event_type, and provider_ref are required", domain.ErrValidation)
	}
	money, err := domain.NewMoney(wh.AmountMinor, wh.Currency)
	if err != nil {
		return false, err
	}
	wh.AmountMinor = money.AmountMinor
	wh.Currency = money.Currency

	if wh.EventType == "refund.confirmed" {
		processed, matched, confirmedNow, lateAck, err := s.store.ApplyRefundWebhookTx(ctx, wh, s.clock.Now())
		if err != nil {
			return false, err
		}
		if !processed {
			s.metrics.Inc("webhooks_deduplicated_total")
			return false, nil
		}
		if !matched {
			s.metrics.Inc("webhooks_unmatched_total")
			return true, nil
		}
		if confirmedNow {
			s.metrics.Inc("refunds_confirmed_total")
		}
		if lateAck {
			s.metrics.Inc("refund_late_webhooks_acknowledged_total")
		}
		s.metrics.Inc("webhooks_processed_total")
		return true, nil
	}

	processed, matched, capturedPayment, err := s.store.ApplyWebhookTx(ctx, wh, s.clock.Now())
	if err != nil {
		return false, err
	}
	if !processed {
		s.metrics.Inc("webhooks_deduplicated_total")
		return false, nil
	}
	if !matched {
		s.metrics.Inc("webhooks_unmatched_total")
		return true, nil
	}

	if capturedPayment != nil && s.orderPaidNotifier != nil {
		if err := s.orderPaidNotifier(ctx, capturedPayment.TenantID, capturedPayment.OrderID); err != nil {
			return false, fmt.Errorf("notify order paid after webhook: %w", err)
		}
	}
	s.metrics.Inc("webhooks_processed_total")
	return true, nil
}

// ReconcileAmbiguousPayments resolves ambiguous or stale in-flight (older than 30s lease)
// authorize/capture states via provider lookup using tenant-namespaced keys instead of blind resubmission.
func (s *Service) ReconcileAmbiguousPayments(ctx context.Context) (ReconcileResult, error) {
	staleBefore := s.clock.Now().Add(-30 * time.Second)
	list, err := s.store.ListAmbiguous(ctx, staleBefore)
	if err != nil {
		return ReconcileResult{}, err
	}

	var res ReconcileResult
	for _, p := range list {
		res.Checked++
		if p.ProviderCaptureKey != "" {
			matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpCapture, p.ProviderCaptureKey)
			if err != nil {
				res.StillAmbiguous++
				continue
			}
			if len(matches) == 1 {
				rec := matches[0]
				if rec.AmountMinor != p.AmountMinor || rec.Currency != p.Currency {
					res.StillAmbiguous++
					continue
				}
				p.Status = StatusCaptured
				p.ProviderCaptureRef = rec.ProviderRef
				p.CapturedAmountMinor = rec.AmountMinor
				p.LastError = ""
				p.UpdatedAt = s.clock.Now()
				updated, err := s.store.UpdatePaymentGuarded(ctx, p, []Status{StatusAmbiguous, StatusCapturing}, "payment.reconciled_captured", map[string]any{
					"provider_capture_ref": rec.ProviderRef,
				})
				if err != nil {
					return res, err
				}
				if updated {
					if s.orderPaidNotifier != nil {
						if err := s.orderPaidNotifier(ctx, p.TenantID, p.OrderID); err != nil {
							return res, fmt.Errorf("notify order paid for reconciled payment %s: %w", p.ID, err)
						}
					}
					res.ResolvedCapture++
					s.metrics.Inc("payments_reconciled_total")
				}
				continue
			}
			if len(matches) == 0 {
				p.Status = StatusAuthorized
				p.CaptureIdempKey = ""
				p.ProviderCaptureKey = ""
				p.LastError = "reconciled: no capture found at provider"
				p.UpdatedAt = s.clock.Now()
				updated, err := s.store.UpdatePaymentGuarded(ctx, p, []Status{StatusAmbiguous, StatusCapturing}, "payment.reconciled_no_capture", map[string]any{})
				if err != nil {
					return res, err
				}
				if updated {
					res.ResolvedToAuth++
					s.metrics.Inc("payments_reconciled_total")
				}
				continue
			}
			res.StillAmbiguous++
			continue
		}

		matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpAuthorize, p.ProviderAuthKey)
		if err != nil {
			res.StillAmbiguous++
			continue
		}
		if len(matches) == 1 {
			rec := matches[0]
			if rec.AmountMinor != p.AmountMinor || rec.Currency != p.Currency {
				res.StillAmbiguous++
				continue
			}
			p.Status = StatusAuthorized
			p.ProviderAuthRef = rec.ProviderRef
			p.LastError = ""
			p.UpdatedAt = s.clock.Now()
			updated, err := s.store.UpdatePaymentGuarded(ctx, p, []Status{StatusAmbiguous, StatusPending}, "payment.reconciled_authorized", map[string]any{
				"provider_auth_ref": rec.ProviderRef,
			})
			if err != nil {
				return res, err
			}
			if updated {
				res.ResolvedToAuth++
				s.metrics.Inc("payments_reconciled_total")
			}
		} else if len(matches) == 0 {
			p.Status = StatusFailed
			p.LastError = "reconciled: no authorization found at provider"
			p.UpdatedAt = s.clock.Now()
			updated, err := s.store.UpdatePaymentGuarded(ctx, p, []Status{StatusAmbiguous, StatusPending}, "payment.reconciled_failed", map[string]any{})
			if err != nil {
				return res, err
			}
			if updated {
				res.ResolvedFailed++
				s.metrics.Inc("payments_reconciled_total")
			}
		} else {
			res.StillAmbiguous++
		}
	}
	return res, nil
}

func (s *Service) AuditEvents(ctx context.Context, tenantID domain.TenantID, paymentID domain.PaymentID) ([]AuditRecord, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return nil, err
	}
	return s.store.AuditEvents(ctx, tid, paymentID)
}

func (s *Service) ListRefundsByOrder(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) ([]Refund, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return nil, err
	}
	oid, err := domain.NewOrderID(string(orderID))
	if err != nil {
		return nil, err
	}
	return s.store.ListRefundsByOrder(ctx, tid, oid)
}

const defaultPartialRefundReason = "support_partial_refund"

// SetSimulatePartialRefundCrashOnce causes the next CreatePartialRefund outbound provider call
// to return an error before persisting the provider response, simulating a process crash while
// the row remains PENDING with submitted_at set.
func (s *Service) SetSimulatePartialRefundCrashOnce(enable bool) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.simulatePartialCrashAfterCall = enable
}

func (s *Service) consumePartialCrashFlag() bool {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	if s.simulatePartialCrashAfterCall {
		s.simulatePartialCrashAfterCall = false
		return true
	}
	return false
}

// LookupPartialRefundReplay checks whether an idempotency key already belongs to a partial refund
// for this tenant. Returns (existing, true, nil) on exact replay, ErrConflict on payload mismatch,
// ErrProviderDeclined on replay of a previously declined (FAILED) refund, and (Refund{}, false, nil)
// if the key has not been seen yet.
func (s *Service) LookupPartialRefundReplay(ctx context.Context, in PartialRefundInput) (Refund, bool, error) {
	tid, oid, idempKey, money, rawReason, err := validatePartialRefundInput(in)
	if err != nil {
		return Refund{}, false, err
	}
	existing, found, err := s.store.FindRefundByIdempotencyKey(ctx, tid, idempKey)
	if err != nil || !found {
		return Refund{}, false, err
	}
	if !partialRefundMatches(existing, oid, money, rawReason) {
		return Refund{}, false, fmt.Errorf("%w: idempotency_key %q was already used for a different order, amount, currency, or reason", domain.ErrConflict, idempKey)
	}
	if existing.Status == RefundStatusFailed {
		return Refund{}, true, replayFailedRefundError(existing)
	}
	return existing, true, nil
}

// CreatePartialRefund creates and submits a support-initiated partial refund against a CAPTURED payment.
// It atomically persists a stable RefundID, tenant-namespaced ProviderRefundKey, and submitted_at
// BEFORE calling the external provider, enforces SUM(non-failed refunds) <= captured_amount_minor
// and cancellation exclusion under a PostgreSQL payment row lock, and fails closed to AMBIGUOUS on
// provider timeouts/503s for lookup-based reconciliation (never blind retries).
func (s *Service) CreatePartialRefund(ctx context.Context, in PartialRefundInput) (Refund, bool, error) {
	tid, oid, idempKey, money, rawReason, err := validatePartialRefundInput(in)
	if err != nil {
		return Refund{}, false, err
	}
	reason := rawReason
	if reason == "" {
		reason = defaultPartialRefundReason
	}

	now := s.clock.Now()
	submittedAt := now
	refundID := domain.RefundID(domain.GenerateID("ref"))
	candidate := Refund{
		ID:                refundID,
		TenantID:          tid,
		OrderID:           oid,
		IdempotencyKey:    idempKey,
		Reason:            reason,
		AmountMinor:       money.AmountMinor,
		Currency:          money.Currency,
		Status:            RefundStatusPending,
		ProviderRefundKey: ProviderRefundKey(tid, refundID),
		SubmittedAt:       &submittedAt,
		CreatedAt:         now,
		UpdatedAt:         now,
	}

	ref, captureRef, created, err := s.store.CreatePendingPartialRefund(ctx, candidate)
	if err != nil {
		return Refund{}, false, err
	}
	if !created {
		if !partialRefundMatches(ref, oid, money, rawReason) {
			return Refund{}, false, fmt.Errorf("%w: idempotency_key %q was already used for a different order, amount, currency, or reason", domain.ErrConflict, idempKey)
		}
		if ref.Status == RefundStatusFailed {
			return Refund{}, false, replayFailedRefundError(ref)
		}
		return ref, false, nil
	}

	rec, err := s.provider.Refund(ctx, captureRef, ref.ProviderRefundKey, money)
	if s.consumePartialCrashFlag() {
		return Refund{}, false, fmt.Errorf("simulated server crash after outbound partial refund call")
	}
	persistCtx, cancel := detachedPersistCtx(ctx)
	defer cancel()
	doneTime := s.clock.Now()

	confirmable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous}
	ambiguatable := []RefundStatus{RefundStatusPending, RefundStatusAmbiguous}

	if err != nil {
		if errors.Is(err, domain.ErrProviderDeclined) || errors.Is(err, domain.ErrValidation) {
			ref.Status = RefundStatusFailed
			ref.LastError = err.Error()
			ref.UpdatedAt = doneTime
			updated, uerr := s.store.UpdateRefundGuarded(persistCtx, ref, ambiguatable, "refund.failed", map[string]any{
				"refund_id":       string(ref.ID),
				"idempotency_key": ref.IdempotencyKey,
				"error":           err.Error(),
			}, nil)
			if uerr != nil {
				return Refund{}, false, fmt.Errorf("persist failed partial refund: %w", uerr)
			}
			if !updated {
				reloaded, rerr := s.store.GetRefund(persistCtx, ref.TenantID, ref.ID)
				return reloaded, true, rerr
			}
			s.metrics.Inc("refunds_failed_total")
			return Refund{}, false, err
		}

		// Fail closed: any timeout, 503, context error, or unknown outcome is AMBIGUOUS and resolved
		// via lookup/reconciliation rather than blindly retried.
		ref.Status = RefundStatusAmbiguous
		ref.LastError = err.Error()
		ref.UpdatedAt = doneTime
		updated, uerr := s.store.UpdateRefundGuarded(persistCtx, ref, ambiguatable, "refund.ambiguous", map[string]any{
			"refund_id":       string(ref.ID),
			"idempotency_key": ref.IdempotencyKey,
			"error":           err.Error(),
		}, nil)
		if uerr != nil {
			return Refund{}, false, fmt.Errorf("persist ambiguous partial refund: %w", uerr)
		}
		if !updated {
			reloaded, rerr := s.store.GetRefund(persistCtx, ref.TenantID, ref.ID)
			return reloaded, true, rerr
		}
		s.metrics.Inc("refunds_ambiguous_total")
		s.logger.Warn("partial refund ambiguous",
			"correlation_id", domain.CorrelationIDFromContext(ctx),
			"tenant_id", string(ref.TenantID),
			"order_id", string(ref.OrderID),
			"payment_id", string(ref.PaymentID),
			"refund_id", string(ref.ID),
			"amount_minor", ref.AmountMinor,
			"currency", ref.Currency,
			"error", err.Error(),
		)
		return ref, true, nil
	}

	if rec.AmountMinor != ref.AmountMinor || rec.Currency != ref.Currency {
		ref.Status = RefundStatusNeedsReconciliation
		ref.LastError = "provider refund response amount/currency mismatch"
		ref.UpdatedAt = doneTime
		updated, uerr := s.store.UpdateRefundGuarded(persistCtx, ref, confirmable, "refund.needs_reconciliation", map[string]any{
			"refund_id": string(ref.ID),
			"reason":    "provider_response_mismatch",
		}, &RefundTransitionSideEffects{
			TaskReason: "provider_response_mismatch",
			TaskDetails: map[string]any{
				"provider_ref":    rec.ProviderRef,
				"provider_amount": rec.AmountMinor,
				"recorded_amount": ref.AmountMinor,
				"provider_curr":   rec.Currency,
				"recorded_curr":   ref.Currency,
			},
		})
		if uerr != nil {
			return Refund{}, false, fmt.Errorf("escalate mismatched partial refund: %w", uerr)
		}
		if updated {
			s.metrics.Inc("refunds_escalated_total")
		} else {
			reloaded, rerr := s.store.GetRefund(persistCtx, ref.TenantID, ref.ID)
			return reloaded, true, rerr
		}
		return ref, true, nil
	}

	switch rec.Status {
	case "PENDING":
		ref.Status = RefundStatusSubmitted
		ref.ProviderRefundRef = rec.ProviderRef
		ref.LastError = ""
		ref.UpdatedAt = doneTime
		updated, uerr := s.store.UpdateRefundGuarded(persistCtx, ref, ambiguatable, "refund.submitted", map[string]any{
			"refund_id":       string(ref.ID),
			"idempotency_key": ref.IdempotencyKey,
			"provider_ref":    rec.ProviderRef,
		}, nil)
		if uerr != nil {
			return Refund{}, false, uerr
		}
		if updated {
			s.metrics.Inc("refunds_submitted_total")
		} else {
			reloaded, rerr := s.store.GetRefund(persistCtx, ref.TenantID, ref.ID)
			return reloaded, true, rerr
		}

	case "REFUNDED":
		ref.Status = RefundStatusConfirmed
		ref.ProviderRefundRef = rec.ProviderRef
		ref.ConfirmedAt = &doneTime
		ref.LastError = ""
		ref.UpdatedAt = doneTime
		updated, uerr := s.store.UpdateRefundGuarded(persistCtx, ref, confirmable, "refund.confirmed", map[string]any{
			"refund_id":       string(ref.ID),
			"idempotency_key": ref.IdempotencyKey,
			"provider_ref":    rec.ProviderRef,
		}, nil)
		if uerr != nil {
			return Refund{}, false, uerr
		}
		if updated {
			s.metrics.Inc("refunds_confirmed_total")
		} else {
			reloaded, rerr := s.store.GetRefund(persistCtx, ref.TenantID, ref.ID)
			return reloaded, true, rerr
		}

	default:
		ref.Status = RefundStatusNeedsReconciliation
		ref.LastError = fmt.Sprintf("unexpected provider refund status %q", rec.Status)
		ref.UpdatedAt = doneTime
		updated, uerr := s.store.UpdateRefundGuarded(persistCtx, ref, confirmable, "refund.needs_reconciliation", map[string]any{
			"refund_id": string(ref.ID),
			"reason":    "provider_unexpected_status",
		}, &RefundTransitionSideEffects{
			TaskReason: "provider_unexpected_status",
			TaskDetails: map[string]any{
				"provider_ref":    rec.ProviderRef,
				"provider_status": rec.Status,
			},
		})
		if uerr != nil {
			return Refund{}, false, fmt.Errorf("escalate unexpected partial refund status: %w", uerr)
		}
		if updated {
			s.metrics.Inc("refunds_escalated_total")
		} else {
			reloaded, rerr := s.store.GetRefund(persistCtx, ref.TenantID, ref.ID)
			return reloaded, true, rerr
		}
	}

	s.logger.Info("partial refund processed",
		"correlation_id", domain.CorrelationIDFromContext(ctx),
		"tenant_id", string(ref.TenantID),
		"order_id", string(ref.OrderID),
		"payment_id", string(ref.PaymentID),
		"refund_id", string(ref.ID),
		"amount_minor", ref.AmountMinor,
		"currency", ref.Currency,
		"status", string(ref.Status),
		"provider_refund_ref", ref.ProviderRefundRef,
	)
	return ref, true, nil
}

func validatePartialRefundInput(in PartialRefundInput) (domain.TenantID, domain.OrderID, string, domain.Money, string, error) {
	tid, err := domain.NewTenantID(string(in.TenantID))
	if err != nil {
		return "", "", "", domain.Money{}, "", err
	}
	oid, err := domain.NewOrderID(string(in.OrderID))
	if err != nil {
		return "", "", "", domain.Money{}, "", err
	}
	idempKey := strings.TrimSpace(in.IdempotencyKey)
	if idempKey == "" {
		return "", "", "", domain.Money{}, "", fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation)
	}
	money, err := domain.NewMoney(in.Money.AmountMinor, in.Money.Currency)
	if err != nil {
		return "", "", "", domain.Money{}, "", err
	}
	return tid, oid, idempKey, money, strings.TrimSpace(in.Reason), nil
}

func partialRefundMatches(existing Refund, orderID domain.OrderID, money domain.Money, rawReason string) bool {
	if existing.OrderID != orderID || existing.AmountMinor != money.AmountMinor || existing.Currency != money.Currency {
		return false
	}
	if rawReason != "" && existing.Reason != rawReason {
		return false
	}
	return true
}

func replayFailedRefundError(ref Refund) error {
	if ref.LastError != "" {
		return fmt.Errorf("%w: %s", domain.ErrProviderDeclined, ref.LastError)
	}
	return domain.ErrProviderDeclined
}

func (s *Service) ListOpenReconciliationTasks(ctx context.Context, tenantID domain.TenantID) ([]ReconciliationTask, error) {
	if tenantID != "" {
		tid, err := domain.NewTenantID(string(tenantID))
		if err != nil {
			return nil, err
		}
		return s.store.ListOpenReconciliationTasks(ctx, tid)
	}
	return s.store.ListOpenReconciliationTasks(ctx, "")
}

func (s *Service) EnsureRefundRecordForTest(ctx context.Context, r Refund) (Refund, bool, error) {
	return s.store.EnsureRefundRecord(ctx, r)
}

func detachedPersistCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}
