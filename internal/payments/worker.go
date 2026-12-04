package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
	"github.com/alpercandemir/reflexive-showcase/internal/provider"
)

const (
	// Safe replay threshold strictly inside the provider's 24h idempotency window.
	safeReplayMargin = 23 * time.Hour
)

type RefundWorker struct {
	store    *Store
	provider ProviderClient
	clock    domain.Clock
	logger   *slog.Logger
	metrics  *platform.Metrics
	// Optional hook to simulate a worker crash immediately after provider commit before DB write.
	SimulateCrashAfterProviderCall bool
}

func NewRefundWorker(store *Store, providerClient ProviderClient, clock domain.Clock, logger *slog.Logger, metrics *platform.Metrics) *RefundWorker {
	if clock == nil {
		clock = domain.RealClock{}
	}
	if logger == nil {
		logger = platform.NewLogger(nil)
	}
	return &RefundWorker{
		store:    store,
		provider: providerClient,
		clock:    clock,
		logger:   logger,
		metrics:  metrics,
	}
}

// ProcessNext claims and processes one due instruction from orders.refund_instructions.
// Returns (true, nil) if an instruction was processed, (false, nil) if none was due.
func (w *RefundWorker) ProcessNext(ctx context.Context) (bool, error) {
	now := w.clock.Now()
	inst, err := w.store.ClaimNextRefundInstruction(ctx, now)
	if err != nil {
		return false, err
	}
	if inst == nil {
		return false, nil
	}

	pay, err := w.store.GetByOrderID(ctx, inst.TenantID, inst.OrderID)
	if err != nil {
		_ = w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "PENDING", now.Add(30*time.Second), err.Error(), now)
		return true, fmt.Errorf("load payment for order %s: %w", inst.OrderID, err)
	}

	// Persist deterministic RefundID and namespaced ProviderRefundKey BEFORE calling the provider.
	refCandidate := Refund{
		ID:                inst.RefundID,
		TenantID:          inst.TenantID,
		OrderID:           inst.OrderID,
		PaymentID:         pay.ID,
		CancellationID:    inst.CancellationID,
		Reason:            inst.Reason,
		AmountMinor:       inst.AmountMinor,
		Currency:          inst.Currency,
		Status:            RefundStatusPending,
		ProviderRefundKey: ProviderRefundKey(inst.TenantID, inst.RefundID),
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	ref, _, err := w.store.EnsureRefundRecord(ctx, refCandidate)
	if err != nil {
		_ = w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "NEEDS_RECONCILIATION", now, err.Error(), now)
		return true, err
	}

	if ref.Status == RefundStatusConfirmed {
		_ = w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "COMPLETED", now, "", now)
		return true, nil
	}

	// Distinguish 4 external-dependency strategies:
	// 1) Safe lookup before resubmitting if a previous attempt occurred or window may have expired.
	// 2) Safe retry with stable idempotency identity ONLY while strictly inside replay window (<23h).
	// 3) Reconcile ambiguous outcome via lookup.
	// 4) Escalate to NEEDS_RECONCILIATION when replay window expired without a confirmed match.
	if ref.SubmittedAt != nil {
		matches, lerr := w.provider.LookupByIdempotencyKey(ctx, provider.OpRefund, ref.ProviderRefundKey)
		if lerr == nil && len(matches) == 1 {
			rec := matches[0]
			if rec.AmountMinor == ref.AmountMinor && rec.Currency == ref.Currency {
				t := w.clock.Now()
				ref.Status = RefundStatusConfirmed
				ref.ProviderRefundRef = rec.ProviderRef
				ref.ConfirmedAt = &t
				ref.LastError = ""
				ref.UpdatedAt = t
				if err := w.store.UpdateRefund(ctx, ref, "refund.reconciled_confirmed", map[string]any{
					"refund_id":    string(ref.ID),
					"provider_ref": rec.ProviderRef,
				}); err != nil {
					return true, err
				}
				_ = w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "COMPLETED", t, "", t)
				w.metrics.Inc("refunds_confirmed_total")
				return true, nil
			}
		}

		// If the provider replay window has expired (or lookup returned unexpected multi-match),
		// NEVER blindly resubmit provider.Refund — escalate cleanly for reconciliation!
		if now.Sub(*ref.SubmittedAt) >= safeReplayMargin || len(matches) > 1 {
			ref.Status = RefundStatusNeedsReconciliation
			ref.LastError = "provider replay window expired without confirmed transfer; manual reconciliation required"
			ref.UpdatedAt = now
			if err := w.store.UpdateRefund(ctx, ref, "refund.needs_reconciliation", map[string]any{
				"refund_id":   string(ref.ID),
				"match_count": len(matches),
			}); err != nil {
				return true, err
			}
			_, _ = w.store.CreateReconciliationTask(ctx, ref.TenantID, ref.ID, "replay_window_expired", map[string]any{
				"provider_refund_key": ref.ProviderRefundKey,
				"submitted_at":        ref.SubmittedAt,
				"match_count":         len(matches),
			}, now)
			_ = w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "NEEDS_RECONCILIATION", now, ref.LastError, now)
			w.metrics.Inc("refunds_escalated_total")
			return true, nil
		}
	}

	// Record first attempt timestamp BEFORE outbound provider call so crash recovery knows replay age.
	attemptTime := w.clock.Now()
	if err := w.store.MarkRefundSubmittedAttempt(ctx, ref.TenantID, ref.ID, attemptTime); err != nil {
		return true, err
	}
	if ref.SubmittedAt == nil {
		ref.SubmittedAt = &attemptTime
	}

	money := domain.Money{AmountMinor: ref.AmountMinor, Currency: ref.Currency}
	rec, err := w.provider.Refund(ctx, pay.ProviderCaptureRef, ref.ProviderRefundKey, money)

	// Optional deterministic crash simulation: worker dies AFTER provider committed transfer,
	// BEFORE updating payments.refunds or orders.refund_instructions!
	if w.SimulateCrashAfterProviderCall {
		w.SimulateCrashAfterProviderCall = false
		return true, fmt.Errorf("simulated worker crash after outbound provider refund call")
	}

	persistCtx, cancel := detachedPersistCtx(ctx)
	defer cancel()
	doneTime := w.clock.Now()

	if err != nil {
		if errors.Is(err, domain.ErrProviderDown) || errors.Is(err, domain.ErrAmbiguousOutcome) {
			ref.Status = RefundStatusAmbiguous
			ref.LastError = err.Error()
			ref.UpdatedAt = doneTime
			_ = w.store.UpdateRefund(persistCtx, ref, "refund.ambiguous", map[string]any{
				"refund_id": string(ref.ID),
				"error":     err.Error(),
			})
			backoff := time.Duration(inst.Attempts) * 30 * time.Second
			_ = w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "PENDING", doneTime.Add(backoff), err.Error(), doneTime)
			w.metrics.Inc("refunds_ambiguous_total")
			return true, nil
		}
		ref.Status = RefundStatusNeedsReconciliation
		ref.LastError = err.Error()
		ref.UpdatedAt = doneTime
		_ = w.store.UpdateRefund(persistCtx, ref, "refund.needs_reconciliation", map[string]any{
			"refund_id": string(ref.ID),
			"error":     err.Error(),
		})
		_, _ = w.store.CreateReconciliationTask(persistCtx, ref.TenantID, ref.ID, "provider_refund_error", map[string]any{
			"error": err.Error(),
		}, doneTime)
		_ = w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "NEEDS_RECONCILIATION", doneTime, err.Error(), doneTime)
		w.metrics.Inc("refunds_escalated_total")
		return true, nil
	}

	if rec.Status == "PENDING" {
		// Async provider acceptance: transfer submitted, waiting for refund.confirmed webhook.
		ref.Status = RefundStatusSubmitted
		ref.ProviderRefundRef = rec.ProviderRef
		ref.LastError = ""
		ref.UpdatedAt = doneTime
		if err := w.store.UpdateRefund(persistCtx, ref, "refund.submitted", map[string]any{
			"refund_id":    string(ref.ID),
			"provider_ref": rec.ProviderRef,
		}); err != nil {
			return true, err
		}
		_ = w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "COMPLETED", doneTime, "", doneTime)
		w.metrics.Inc("refunds_submitted_total")
		return true, nil
	}

	ref.Status = RefundStatusConfirmed
	ref.ProviderRefundRef = rec.ProviderRef
	ref.ConfirmedAt = &doneTime
	ref.LastError = ""
	ref.UpdatedAt = doneTime
	if err := w.store.UpdateRefund(persistCtx, ref, "refund.confirmed", map[string]any{
		"refund_id":    string(ref.ID),
		"provider_ref": rec.ProviderRef,
	}); err != nil {
		return true, err
	}
	_ = w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "COMPLETED", doneTime, "", doneTime)
	w.metrics.Inc("refunds_confirmed_total")
	return true, nil
}

func (w *RefundWorker) DrainPending(ctx context.Context, maxIterations int) (int, error) {
	if maxIterations <= 0 {
		maxIterations = 100
	}
	processed := 0
	for i := 0; i < maxIterations; i++ {
		ok, err := w.ProcessNext(ctx)
		if err != nil {
			return processed, err
		}
		if !ok {
			return processed, nil
		}
		processed++
	}
	return processed, nil
}

type RefundReconcileResult struct {
	Checked   int `json:"checked"`
	Confirmed int `json:"confirmed"`
	Escalated int `json:"escalated"`
}

// ReconcileUnconfirmedRefunds queries the provider ledger for SUBMITTED/AMBIGUOUS/NEEDS_RECONCILIATION
// refunds and confirms matched transfers without resubmitting external money transfers.
func (s *Service) ReconcileUnconfirmedRefunds(ctx context.Context) (RefundReconcileResult, error) {
	list, err := s.store.ListUnconfirmedRefunds(ctx)
	if err != nil {
		return RefundReconcileResult{}, err
	}
	var res RefundReconcileResult
	now := s.clock.Now()
	for _, ref := range list {
		res.Checked++
		matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpRefund, ref.ProviderRefundKey)
		if err != nil {
			continue
		}
		if len(matches) == 1 {
			rec := matches[0]
			if rec.AmountMinor == ref.AmountMinor && rec.Currency == ref.Currency {
				t := now
				ref.Status = RefundStatusConfirmed
				ref.ProviderRefundRef = rec.ProviderRef
				ref.ConfirmedAt = &t
				ref.LastError = ""
				ref.UpdatedAt = t
				if err := s.store.UpdateRefund(ctx, ref, "refund.reconciled_confirmed", map[string]any{
					"refund_id":    string(ref.ID),
					"provider_ref": rec.ProviderRef,
				}); err != nil {
					return res, err
				}
				if ref.CancellationID != "" {
					_ = s.store.UpdateRefundInstruction(ctx, ref.CancellationID, "COMPLETED", t, "", t)
				}
				res.Confirmed++
				s.metrics.Inc("refunds_confirmed_total")
				continue
			}
			// Amount/currency mismatch at provider -> escalate!
			ref.Status = RefundStatusNeedsReconciliation
			ref.LastError = "provider lookup amount/currency mismatch"
			ref.UpdatedAt = now
			_ = s.store.UpdateRefund(ctx, ref, "refund.reconcile_mismatch", map[string]any{"refund_id": string(ref.ID)})
			_, _ = s.store.CreateReconciliationTask(ctx, ref.TenantID, ref.ID, "provider_amount_mismatch", map[string]any{
				"provider_amount": rec.AmountMinor,
				"recorded_amount": ref.AmountMinor,
			}, now)
			res.Escalated++
		}
	}
	return res, nil
}
