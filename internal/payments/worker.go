package payments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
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

	hookMu                       sync.Mutex
	simulateCrashAfterProvider   bool
	afterProviderBeforeWriteHook func()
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

func (w *RefundWorker) SetSimulateCrashOnce(enable bool) {
	w.hookMu.Lock()
	defer w.hookMu.Unlock()
	w.simulateCrashAfterProvider = enable
}

func (w *RefundWorker) SetAfterProviderBeforeWriteHook(fn func()) {
	w.hookMu.Lock()
	defer w.hookMu.Unlock()
	w.afterProviderBeforeWriteHook = fn
}

func (w *RefundWorker) consumeCrashFlag() bool {
	w.hookMu.Lock()
	defer w.hookMu.Unlock()
	if w.simulateCrashAfterProvider {
		w.simulateCrashAfterProvider = false
		return true
	}
	return false
}

func (w *RefundWorker) runAfterProviderHook() {
	w.hookMu.Lock()
	fn := w.afterProviderBeforeWriteHook
	w.hookMu.Unlock()
	if fn != nil {
		fn()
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

	if inst.CorrelationID != "" {
		ctx = domain.WithCorrelationID(ctx, inst.CorrelationID)
	}

	pay, err := w.store.GetByOrderID(ctx, inst.TenantID, inst.OrderID)
	if err != nil {
		if uerr := w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "PENDING", now.Add(30*time.Second), err.Error(), now); uerr != nil {
			return true, fmt.Errorf("load payment (%v) and reschedule (%w)", err, uerr)
		}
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
		// Only permanent domain conflicts/validation errors escalate; transient DB failures reschedule.
		if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidTransition) || errors.Is(err, domain.ErrValidation) {
			_, _ = w.store.CreateReconciliationTask(ctx, inst.TenantID, inst.RefundID, "refund_ensure_rejected", map[string]any{"error": err.Error()}, now)
			if uerr := w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "NEEDS_RECONCILIATION", now, err.Error(), now); uerr != nil {
				return true, fmt.Errorf("ensure refund (%v) and mark instruction (%w)", err, uerr)
			}
			return true, err
		}
		if uerr := w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "PENDING", now.Add(30*time.Second), err.Error(), now); uerr != nil {
			return true, fmt.Errorf("ensure refund (%v) and reschedule (%w)", err, uerr)
		}
		return true, err
	}

	if ref.Status == RefundStatusConfirmed {
		if err := w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "COMPLETED", now, "", now); err != nil {
			return true, err
		}
		return true, nil
	}
	if ref.Status == RefundStatusNeedsReconciliation || ref.Status == RefundStatusFailed {
		if err := w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "NEEDS_RECONCILIATION", now, ref.LastError, now); err != nil {
			return true, err
		}
		return true, nil
	}

	confirmable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous}
	ambiguatable := []RefundStatus{RefundStatusPending, RefundStatusAmbiguous}

	// Distinguish 4 external-dependency strategies:
	// 1) Safe read-only lookup if a prior outbound attempt was recorded.
	// 2) Safe retry with stable idempotency key ONLY while strictly inside replay window (<23h).
	// 3) Reconcile ambiguous outcome via lookup.
	// 4) Escalate to NEEDS_RECONCILIATION on amount mismatch, multi-match, or expired replay window.
	if ref.SubmittedAt != nil {
		matches, lerr := w.provider.LookupByIdempotencyKey(ctx, provider.OpRefund, ref.ProviderRefundKey)
		if lerr == nil && len(matches) == 1 {
			rec := matches[0]
			if rec.AmountMinor != ref.AmountMinor || rec.Currency != ref.Currency {
				return true, w.escalateRefund(ctx, ref, inst.CancellationID, "provider_lookup_mismatch",
					"provider lookup amount/currency mismatch; manual reconciliation required",
					map[string]any{
						"provider_ref":    rec.ProviderRef,
						"provider_amount": rec.AmountMinor,
						"recorded_amount": ref.AmountMinor,
						"provider_curr":   rec.Currency,
						"recorded_curr":   ref.Currency,
					}, now)
			}
			if rec.Status == "REFUNDED" {
				t := w.clock.Now()
				ref.Status = RefundStatusConfirmed
				ref.ProviderRefundRef = rec.ProviderRef
				ref.ConfirmedAt = &t
				ref.LastError = ""
				ref.UpdatedAt = t
				updated, err := w.store.UpdateRefundGuarded(ctx, ref, confirmable, "refund.reconciled_confirmed", map[string]any{
					"refund_id":    string(ref.ID),
					"provider_ref": rec.ProviderRef,
				})
				if err != nil {
					return true, err
				}
				if updated {
					if err := w.store.UpdateRefundInstruction(ctx, inst.CancellationID, "COMPLETED", t, "", t); err != nil {
						return true, err
					}
					w.metrics.Inc("refunds_confirmed_total")
				}
				return true, nil
			}
		}

		if len(matches) > 1 {
			return true, w.escalateRefund(ctx, ref, inst.CancellationID, "provider_duplicate_transfers",
				"multiple provider refund transfers found for single refund identity",
				map[string]any{"provider_refund_key": ref.ProviderRefundKey, "match_count": len(matches)}, now)
		}

		// If the provider replay window has expired, NEVER blindly resubmit provider.Refund!
		if now.Sub(*ref.SubmittedAt) >= safeReplayMargin {
			return true, w.escalateRefund(ctx, ref, inst.CancellationID, "replay_window_expired",
				"provider replay window expired without confirmed transfer; manual reconciliation required",
				map[string]any{"provider_refund_key": ref.ProviderRefundKey, "submitted_at": ref.SubmittedAt, "match_count": len(matches)}, now)
		}
	}

	attemptTime := w.clock.Now()
	if err := w.store.MarkRefundSubmittedAttempt(ctx, ref.TenantID, ref.ID, attemptTime); err != nil {
		return true, err
	}
	if ref.SubmittedAt == nil {
		ref.SubmittedAt = &attemptTime
	}

	money := domain.Money{AmountMinor: ref.AmountMinor, Currency: ref.Currency}
	rec, err := w.provider.Refund(ctx, pay.ProviderCaptureRef, ref.ProviderRefundKey, money)

	// Deterministic test hooks for crash simulation or webhook-before-reply interleaving.
	w.runAfterProviderHook()
	if w.consumeCrashFlag() {
		return true, fmt.Errorf("simulated worker crash after outbound provider refund call")
	}

	persistCtx, cancel := detachedPersistCtx(ctx)
	defer cancel()
	doneTime := w.clock.Now()

	if err != nil {
		if errors.Is(err, domain.ErrProviderDeclined) || errors.Is(err, domain.ErrValidation) {
			return true, w.escalateRefund(persistCtx, ref, inst.CancellationID, "provider_refund_rejected", err.Error(),
				map[string]any{"error": err.Error()}, doneTime)
		}
		// Fail closed: any timeout, unavailable, or unknown error marks AMBIGUOUS (never regressing SUBMITTED/CONFIRMED).
		ref.Status = RefundStatusAmbiguous
		ref.LastError = err.Error()
		ref.UpdatedAt = doneTime
		updated, uerr := w.store.UpdateRefundGuarded(persistCtx, ref, ambiguatable, "refund.ambiguous", map[string]any{
			"refund_id": string(ref.ID),
			"error":     err.Error(),
		})
		if uerr != nil {
			return true, fmt.Errorf("persist ambiguous refund: %w", uerr)
		}
		if updated {
			backoff := time.Duration(inst.Attempts) * 30 * time.Second
			if ierr := w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "PENDING", doneTime.Add(backoff), err.Error(), doneTime); ierr != nil {
				return true, fmt.Errorf("reschedule ambiguous instruction: %w", ierr)
			}
			w.metrics.Inc("refunds_ambiguous_total")
		}
		return true, nil
	}

	if rec.AmountMinor != ref.AmountMinor || rec.Currency != ref.Currency {
		return true, w.escalateRefund(persistCtx, ref, inst.CancellationID, "provider_response_mismatch",
			"provider refund response amount/currency mismatch",
			map[string]any{"provider_ref": rec.ProviderRef, "provider_amount": rec.AmountMinor, "recorded_amount": ref.AmountMinor}, doneTime)
	}

	switch rec.Status {
	case "PENDING":
		ref.Status = RefundStatusSubmitted
		ref.ProviderRefundRef = rec.ProviderRef
		ref.LastError = ""
		ref.UpdatedAt = doneTime
		updated, err := w.store.UpdateRefundGuarded(persistCtx, ref, ambiguatable, "refund.submitted", map[string]any{
			"refund_id":    string(ref.ID),
			"provider_ref": rec.ProviderRef,
		})
		if err != nil {
			return true, err
		}
		if updated {
			if err := w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "COMPLETED", doneTime, "", doneTime); err != nil {
				return true, err
			}
			w.metrics.Inc("refunds_submitted_total")
		}
		return true, nil

	case "REFUNDED":
		ref.Status = RefundStatusConfirmed
		ref.ProviderRefundRef = rec.ProviderRef
		ref.ConfirmedAt = &doneTime
		ref.LastError = ""
		ref.UpdatedAt = doneTime
		updated, err := w.store.UpdateRefundGuarded(persistCtx, ref, confirmable, "refund.confirmed", map[string]any{
			"refund_id":    string(ref.ID),
			"provider_ref": rec.ProviderRef,
		})
		if err != nil {
			return true, err
		}
		if updated {
			if err := w.store.UpdateRefundInstruction(persistCtx, inst.CancellationID, "COMPLETED", doneTime, "", doneTime); err != nil {
				return true, err
			}
			w.metrics.Inc("refunds_confirmed_total")
		}
		return true, nil

	default:
		// Fail closed on unexpected provider refund status instead of assuming CONFIRMED.
		return true, w.escalateRefund(persistCtx, ref, inst.CancellationID, "provider_unexpected_status",
			fmt.Sprintf("unexpected provider refund status %q", rec.Status),
			map[string]any{"provider_ref": rec.ProviderRef, "provider_status": rec.Status}, doneTime)
	}
}

func (w *RefundWorker) escalateRefund(ctx context.Context, ref Refund, cancellationID, taskReason, msg string, details map[string]any, now time.Time) error {
	ref.Status = RefundStatusNeedsReconciliation
	ref.LastError = msg
	ref.UpdatedAt = now
	updated, err := w.store.UpdateRefundGuarded(ctx, ref,
		[]RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous, RefundStatusNeedsReconciliation},
		"refund.needs_reconciliation", map[string]any{"refund_id": string(ref.ID), "reason": taskReason})
	if err != nil {
		return fmt.Errorf("escalate refund status: %w", err)
	}
	if updated {
		if _, err := w.store.CreateReconciliationTask(ctx, ref.TenantID, ref.ID, taskReason, details, now); err != nil {
			return fmt.Errorf("create reconciliation task: %w", err)
		}
		if err := w.store.UpdateRefundInstruction(ctx, cancellationID, "NEEDS_RECONCILIATION", now, msg, now); err != nil {
			return fmt.Errorf("mark instruction needs_reconciliation: %w", err)
		}
		w.metrics.Inc("refunds_escalated_total")
	}
	return nil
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
	reconcilable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous, RefundStatusNeedsReconciliation}
	escalatable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous}

	for _, ref := range list {
		res.Checked++
		matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpRefund, ref.ProviderRefundKey)
		if err != nil {
			continue
		}
		if len(matches) == 1 {
			rec := matches[0]
			if rec.AmountMinor == ref.AmountMinor && rec.Currency == ref.Currency && rec.Status == "REFUNDED" {
				t := now
				ref.Status = RefundStatusConfirmed
				ref.ProviderRefundRef = rec.ProviderRef
				ref.ConfirmedAt = &t
				ref.LastError = ""
				ref.UpdatedAt = t
				updated, err := s.store.UpdateRefundGuarded(ctx, ref, reconcilable, "refund.reconciled_confirmed", map[string]any{
					"refund_id":    string(ref.ID),
					"provider_ref": rec.ProviderRef,
				})
				if err != nil {
					return res, err
				}
				if updated {
					if ref.CancellationID != "" {
						if err := s.store.UpdateRefundInstruction(ctx, ref.CancellationID, "COMPLETED", t, "", t); err != nil {
							return res, err
						}
					}
					res.Confirmed++
					s.metrics.Inc("refunds_confirmed_total")
				}
				continue
			}
			if rec.AmountMinor != ref.AmountMinor || rec.Currency != ref.Currency {
				ref.Status = RefundStatusNeedsReconciliation
				ref.LastError = "provider lookup amount/currency mismatch"
				ref.UpdatedAt = now
				updated, err := s.store.UpdateRefundGuarded(ctx, ref, escalatable, "refund.reconcile_mismatch", map[string]any{"refund_id": string(ref.ID)})
				if err != nil {
					return res, err
				}
				if updated {
					if _, err := s.store.CreateReconciliationTask(ctx, ref.TenantID, ref.ID, "provider_amount_mismatch", map[string]any{
						"provider_amount": rec.AmountMinor,
						"recorded_amount": ref.AmountMinor,
					}, now); err != nil {
						return res, err
					}
					if ref.CancellationID != "" {
						if err := s.store.UpdateRefundInstruction(ctx, ref.CancellationID, "NEEDS_RECONCILIATION", now, ref.LastError, now); err != nil {
							return res, err
						}
					}
					res.Escalated++
				}
			}
			continue
		}
		if len(matches) > 1 {
			ref.Status = RefundStatusNeedsReconciliation
			ref.LastError = "multiple provider refund transfers found"
			ref.UpdatedAt = now
			updated, err := s.store.UpdateRefundGuarded(ctx, ref, escalatable, "refund.reconcile_duplicates", map[string]any{"match_count": len(matches)})
			if err != nil {
				return res, err
			}
			if updated {
				if _, err := s.store.CreateReconciliationTask(ctx, ref.TenantID, ref.ID, "provider_duplicate_transfers", map[string]any{
					"match_count": len(matches),
				}, now); err != nil {
					return res, err
				}
				if ref.CancellationID != "" {
					if err := s.store.UpdateRefundInstruction(ctx, ref.CancellationID, "NEEDS_RECONCILIATION", now, ref.LastError, now); err != nil {
						return res, err
					}
				}
				res.Escalated++
			}
			continue
		}
		// len(matches) == 0: escalate if replay window expired or SUBMITTED transfer is missing at provider.
		expired := ref.SubmittedAt != nil && now.Sub(*ref.SubmittedAt) >= safeReplayMargin
		orphanedSubmitted := ref.Status == RefundStatusSubmitted
		if expired || orphanedSubmitted {
			reason := "replay_window_expired"
			if orphanedSubmitted && !expired {
				reason = "submitted_refund_missing_at_provider"
			}
			ref.Status = RefundStatusNeedsReconciliation
			ref.LastError = "reconciler found 0 provider matches; manual reconciliation required"
			ref.UpdatedAt = now
			updated, err := s.store.UpdateRefundGuarded(ctx, ref, escalatable, "refund.reconcile_missing", map[string]any{
				"refund_id": string(ref.ID),
				"reason":    reason,
			})
			if err != nil {
				return res, err
			}
			if updated {
				if _, err := s.store.CreateReconciliationTask(ctx, ref.TenantID, ref.ID, reason, map[string]any{
					"provider_refund_key": ref.ProviderRefundKey,
					"submitted_at":        ref.SubmittedAt,
				}, now); err != nil {
					return res, err
				}
				if ref.CancellationID != "" {
					if err := s.store.UpdateRefundInstruction(ctx, ref.CancellationID, "NEEDS_RECONCILIATION", now, ref.LastError, now); err != nil {
						return res, err
					}
				}
				res.Escalated++
			}
		}
	}
	return res, nil
}
