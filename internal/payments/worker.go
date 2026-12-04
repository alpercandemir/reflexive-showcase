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
		if errors.Is(err, domain.ErrConflict) || errors.Is(err, domain.ErrInvalidTransition) || errors.Is(err, domain.ErrValidation) {
			if _, terr := w.store.CreateReconciliationTask(ctx, inst.TenantID, inst.RefundID, "refund_ensure_rejected", map[string]any{"error": err.Error()}, now); terr != nil {
				return true, fmt.Errorf("ensure refund (%v) and create task (%w)", err, terr)
			}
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

	if ref.Status == RefundStatusConfirmed || ref.Status == RefundStatusSubmitted {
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
	// 4) Escalate atomically to NEEDS_RECONCILIATION on amount mismatch, multi-match, or expired replay window.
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
			if ref.ProviderRefundRef != "" && ref.ProviderRefundRef != rec.ProviderRef {
				return true, w.escalateRefund(ctx, ref, inst.CancellationID, "provider_ref_mismatch",
					"provider lookup reference conflicts with recorded provider_refund_ref",
					map[string]any{
						"provider_ref":       rec.ProviderRef,
						"recorded_reference": ref.ProviderRefundRef,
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
				}, &RefundTransitionSideEffects{
					CancellationID:    inst.CancellationID,
					InstructionStatus: "COMPLETED",
				})
				if err != nil {
					return true, err
				}
				if updated {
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
			details := map[string]any{"provider_refund_key": ref.ProviderRefundKey, "submitted_at": ref.SubmittedAt, "match_count": len(matches)}
			if lerr != nil {
				details["lookup_error"] = lerr.Error()
			}
			return true, w.escalateRefund(ctx, ref, inst.CancellationID, "replay_window_expired",
				"provider replay window expired without confirmed transfer; manual reconciliation required",
				details, now)
		}
	}

	attemptTime := w.clock.Now()
	claimedAttempt, err := w.store.MarkRefundSubmittedAttempt(ctx, ref.TenantID, ref.ID, attemptTime)
	if err != nil {
		return true, err
	}
	if !claimedAttempt {
		// Refund transitioned concurrently (e.g., settled/escalated by another worker or webhook); stop safely.
		return true, nil
	}
	if ref.SubmittedAt == nil {
		ref.SubmittedAt = &attemptTime
	}

	money := domain.Money{AmountMinor: ref.AmountMinor, Currency: ref.Currency}
	rec, err := w.provider.Refund(ctx, pay.ProviderCaptureRef, ref.ProviderRefundKey, money)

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
		ref.Status = RefundStatusAmbiguous
		ref.LastError = err.Error()
		ref.UpdatedAt = doneTime
		backoff := time.Duration(inst.Attempts) * 30 * time.Second
		updated, uerr := w.store.UpdateRefundGuarded(persistCtx, ref, ambiguatable, "refund.ambiguous", map[string]any{
			"refund_id": string(ref.ID),
			"error":     err.Error(),
		}, &RefundTransitionSideEffects{
			CancellationID:         inst.CancellationID,
			InstructionStatus:      "PENDING",
			InstructionNextAttempt: doneTime.Add(backoff),
			InstructionLastError:   err.Error(),
		})
		if uerr != nil {
			return true, fmt.Errorf("persist ambiguous refund: %w", uerr)
		}
		if updated {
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
		}, &RefundTransitionSideEffects{
			CancellationID:    inst.CancellationID,
			InstructionStatus: "COMPLETED",
		})
		if err != nil {
			return true, err
		}
		if updated {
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
		}, &RefundTransitionSideEffects{
			CancellationID:    inst.CancellationID,
			InstructionStatus: "COMPLETED",
		})
		if err != nil {
			return true, err
		}
		if updated {
			w.metrics.Inc("refunds_confirmed_total")
		}
		return true, nil

	default:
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
		[]RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous},
		"refund.needs_reconciliation", map[string]any{"refund_id": string(ref.ID), "reason": taskReason},
		&RefundTransitionSideEffects{
			CancellationID:       cancellationID,
			InstructionStatus:    "NEEDS_RECONCILIATION",
			InstructionLastError: msg,
			TaskReason:           taskReason,
			TaskDetails:          details,
		})
	if err != nil {
		return fmt.Errorf("escalate refund atomically: %w", err)
	}
	if updated {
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

// SweepPreDeadlineRefunds proactively checks SUBMITTED/AMBIGUOUS refunds older than minAge
// (e.g., T+8m ahead of the 10-minute confirmation SLA) via read-only provider lookup so delayed
// webhooks do not breach customer SLAs and never trigger duplicate provider transfers.
func (s *Service) SweepPreDeadlineRefunds(ctx context.Context, minAge time.Duration) (RefundReconcileResult, error) {
	cutoff := s.clock.Now().Add(-minAge)
	list, err := s.store.ListPreDeadlineRefunds(ctx, cutoff)
	if err != nil {
		return RefundReconcileResult{}, err
	}
	return s.reconcileRefundList(ctx, list)
}

// ReconcileUnconfirmedRefunds queries the provider ledger for unconfirmed refunds and confirms
// matched transfers or atomically escalates anomalies without resubmitting external money transfers.
func (s *Service) ReconcileUnconfirmedRefunds(ctx context.Context) (RefundReconcileResult, error) {
	list, err := s.store.ListUnconfirmedRefunds(ctx)
	if err != nil {
		return RefundReconcileResult{}, err
	}
	return s.reconcileRefundList(ctx, list)
}

func (s *Service) reconcileRefundList(ctx context.Context, list []Refund) (RefundReconcileResult, error) {
	var res RefundReconcileResult
	now := s.clock.Now()
	reconcilable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous, RefundStatusNeedsReconciliation}
	escalatable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous}
	anomalyEscalatable := []RefundStatus{RefundStatusPending, RefundStatusSubmitted, RefundStatusAmbiguous, RefundStatusNeedsReconciliation}

	for _, ref := range list {
		res.Checked++
		matches, err := s.provider.LookupByIdempotencyKey(ctx, provider.OpRefund, ref.ProviderRefundKey)
		if err != nil {
			continue
		}
		if len(matches) == 1 {
			rec := matches[0]
			if rec.AmountMinor != ref.AmountMinor || rec.Currency != ref.Currency {
				ref.Status = RefundStatusNeedsReconciliation
				ref.LastError = "provider lookup amount/currency mismatch"
				ref.UpdatedAt = now
				updated, err := s.store.UpdateRefundGuarded(ctx, ref, anomalyEscalatable, "refund.reconcile_mismatch",
					map[string]any{"refund_id": string(ref.ID)},
					&RefundTransitionSideEffects{
						CancellationID:       ref.CancellationID,
						InstructionStatus:    "NEEDS_RECONCILIATION",
						InstructionLastError: ref.LastError,
						TaskReason:           "provider_amount_mismatch",
						TaskDetails: map[string]any{
							"provider_amount": rec.AmountMinor,
							"recorded_amount": ref.AmountMinor,
						},
					})
				if err != nil {
					return res, err
				}
				if updated {
					res.Escalated++
				}
				continue
			}
			if ref.ProviderRefundRef != "" && ref.ProviderRefundRef != rec.ProviderRef {
				ref.Status = RefundStatusNeedsReconciliation
				ref.LastError = "provider lookup reference conflicts with recorded provider_refund_ref"
				ref.UpdatedAt = now
				updated, err := s.store.UpdateRefundGuarded(ctx, ref, anomalyEscalatable, "refund.reconcile_ref_mismatch",
					map[string]any{"refund_id": string(ref.ID), "provider_ref": rec.ProviderRef, "recorded_ref": ref.ProviderRefundRef},
					&RefundTransitionSideEffects{
						CancellationID:       ref.CancellationID,
						InstructionStatus:    "NEEDS_RECONCILIATION",
						InstructionLastError: ref.LastError,
						TaskReason:           "provider_ref_mismatch",
						TaskDetails: map[string]any{
							"provider_ref":       rec.ProviderRef,
							"recorded_reference": ref.ProviderRefundRef,
						},
					})
				if err != nil {
					return res, err
				}
				if updated {
					res.Escalated++
				}
				continue
			}
			if rec.Status == "REFUNDED" {
				t := now
				ref.Status = RefundStatusConfirmed
				ref.ProviderRefundRef = rec.ProviderRef
				ref.ConfirmedAt = &t
				ref.LastError = ""
				ref.UpdatedAt = t
				updated, err := s.store.UpdateRefundGuarded(ctx, ref, reconcilable, "refund.reconciled_confirmed", map[string]any{
					"refund_id":    string(ref.ID),
					"provider_ref": rec.ProviderRef,
				}, &RefundTransitionSideEffects{
					CancellationID:    ref.CancellationID,
					InstructionStatus: "COMPLETED",
				})
				if err != nil {
					return res, err
				}
				if updated {
					res.Confirmed++
					s.metrics.Inc("refunds_confirmed_total")
				}
			}
			continue
		}
		if len(matches) > 1 {
			ref.Status = RefundStatusNeedsReconciliation
			ref.LastError = "multiple provider refund transfers found"
			ref.UpdatedAt = now
			updated, err := s.store.UpdateRefundGuarded(ctx, ref, anomalyEscalatable, "refund.reconcile_duplicates",
				map[string]any{"match_count": len(matches)},
				&RefundTransitionSideEffects{
					CancellationID:       ref.CancellationID,
					InstructionStatus:    "NEEDS_RECONCILIATION",
					InstructionLastError: ref.LastError,
					TaskReason:           "provider_duplicate_transfers",
					TaskDetails:          map[string]any{"match_count": len(matches)},
				})
			if err != nil {
				return res, err
			}
			if updated {
				res.Escalated++
			}
			continue
		}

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
			updated, err := s.store.UpdateRefundGuarded(ctx, ref, escalatable, "refund.reconcile_missing",
				map[string]any{"refund_id": string(ref.ID), "reason": reason},
				&RefundTransitionSideEffects{
					CancellationID:       ref.CancellationID,
					InstructionStatus:    "NEEDS_RECONCILIATION",
					InstructionLastError: ref.LastError,
					TaskReason:           reason,
					TaskDetails: map[string]any{
						"provider_refund_key": ref.ProviderRefundKey,
						"submitted_at":        ref.SubmittedAt,
					},
				})
			if err != nil {
				return res, err
			}
			if updated {
				res.Escalated++
			}
		}
	}
	return res, nil
}
