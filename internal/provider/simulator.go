package provider

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
)

type OperationKind string

const (
	OpAuthorize OperationKind = "AUTHORIZE"
	OpCapture   OperationKind = "CAPTURE"
	OpRefund    OperationKind = "REFUND"
)

type FaultMode string

const (
	FaultNone                 FaultMode = "NONE"
	FaultDecline              FaultMode = "DECLINE"
	FaultTimeoutAfterCommit   FaultMode = "TIMEOUT_AFTER_COMMIT"
	FaultTimeoutBeforeCommit  FaultMode = "TIMEOUT_BEFORE_COMMIT"
	FaultTemporaryUnavailable FaultMode = "TEMPORARY_UNAVAILABLE"
)

// FaultRule injects deterministic external provider behavior on matching calls.
type FaultRule struct {
	Mode              FaultMode
	RemainingFailures int // 0 means always apply (or apply once for timeout-after-commit unless >1)
	WebhookDelay      time.Duration
	SuppressWebhook   bool
	DuplicateWebhooks int
	WebhookAmountDiff int64 // non-zero injects a conflicting webhook amount anomaly
}

type ProviderRecord struct {
	ProviderRef    string        `json:"provider_ref"`
	Kind           OperationKind `json:"kind"`
	ParentRef      string        `json:"parent_ref,omitempty"`
	IdempotencyKey string        `json:"idempotency_key"`
	AmountMinor    int64         `json:"amount_minor"`
	Currency       string        `json:"currency"`
	Status         string        `json:"status"`
	CreatedAt      time.Time     `json:"created_at"`
}

type ScheduledWebhook struct {
	EventID        string    `json:"event_id"`
	EventType      string    `json:"event_type"`
	ProviderRef    string    `json:"provider_ref"`
	IdempotencyKey string    `json:"idempotency_key"`
	AmountMinor    int64     `json:"amount_minor"`
	Currency       string    `json:"currency"`
	DeliverAt      time.Time `json:"deliver_at"`
	Delivered      bool      `json:"delivered"`
}

// Simulator behaves like an external payment processor with independent ledger state,
// replay window expiry, fault injection, and delayed/duplicate webhooks.
type Simulator struct {
	mu           sync.Mutex
	clock        domain.Clock
	replayWindow time.Duration
	seq          atomic.Int64

	recordsByRef  map[string]*ProviderRecord
	idempIndex    map[string]*ProviderRecord // key: kind + ":" + idempotency_key
	rulesByKey    map[string]*FaultRule      // key: kind + ":" + idempotency_key
	defaultRule   map[OperationKind]*FaultRule
	webhooks      []*ScheduledWebhook
	callCount     map[OperationKind]int
	transferCount map[OperationKind]int
}

func NewSimulator(clock domain.Clock) *Simulator {
	if clock == nil {
		clock = domain.RealClock{}
	}
	return &Simulator{
		clock:         clock,
		replayWindow:  24 * time.Hour,
		recordsByRef:  make(map[string]*ProviderRecord),
		idempIndex:    make(map[string]*ProviderRecord),
		rulesByKey:    make(map[string]*FaultRule),
		defaultRule:   make(map[OperationKind]*FaultRule),
		callCount:     make(map[OperationKind]int),
		transferCount: make(map[OperationKind]int),
	}
}

func (s *Simulator) SetReplayWindow(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replayWindow = d
}

func (s *Simulator) SetFaultRule(kind OperationKind, idempotencyKey string, rule FaultRule) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := rule
	if idempotencyKey == "" {
		s.defaultRule[kind] = &cp
		return
	}
	s.rulesByKey[string(kind)+":"+idempotencyKey] = &cp
}

func (s *Simulator) ClearFaultRules() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rulesByKey = make(map[string]*FaultRule)
	s.defaultRule = make(map[OperationKind]*FaultRule)
}

func (s *Simulator) Authorize(ctx context.Context, idempotencyKey string, money domain.Money) (ProviderRecord, error) {
	return s.execute(ctx, OpAuthorize, "", idempotencyKey, money, "AUTHORIZED", "payment.authorized")
}

func (s *Simulator) Capture(ctx context.Context, authRef, idempotencyKey string, money domain.Money) (ProviderRecord, error) {
	s.mu.Lock()
	auth, ok := s.recordsByRef[authRef]
	s.mu.Unlock()
	if !ok || auth.Kind != OpAuthorize {
		return ProviderRecord{}, fmt.Errorf("%w: unknown authorization ref %s", domain.ErrValidation, authRef)
	}
	return s.execute(ctx, OpCapture, authRef, idempotencyKey, money, "CAPTURED", "payment.captured")
}

func (s *Simulator) Refund(ctx context.Context, captureRef, idempotencyKey string, money domain.Money) (ProviderRecord, error) {
	s.mu.Lock()
	capRec, ok := s.recordsByRef[captureRef]
	s.mu.Unlock()
	if !ok || capRec.Kind != OpCapture {
		return ProviderRecord{}, fmt.Errorf("%w: unknown capture ref %s", domain.ErrValidation, captureRef)
	}
	return s.execute(ctx, OpRefund, captureRef, idempotencyKey, money, "REFUNDED", "refund.confirmed")
}

func (s *Simulator) execute(_ context.Context, kind OperationKind, parentRef, idempotencyKey string, money domain.Money, status, webhookType string) (ProviderRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock.Now()
	s.callCount[kind]++

	compositeKey := string(kind) + ":" + idempotencyKey
	if existing, ok := s.idempIndex[compositeKey]; ok {
		// Provider only deduplicates within its idempotency replay window!
		// After expiry, a blind retry creates a SECOND real transfer at the provider.
		if now.Sub(existing.CreatedAt) <= s.replayWindow {
			return *existing, nil
		}
	}

	rule := s.consumeRuleLocked(kind, idempotencyKey)
	if rule != nil {
		switch rule.Mode {
		case FaultDecline:
			return ProviderRecord{}, fmt.Errorf("%w: provider declined %s", domain.ErrProviderDeclined, kind)
		case FaultTemporaryUnavailable:
			return ProviderRecord{}, fmt.Errorf("%w: provider 503 during %s", domain.ErrProviderDown, kind)
		case FaultTimeoutBeforeCommit:
			return ProviderRecord{}, fmt.Errorf("%w: network timeout before commit on %s", domain.ErrAmbiguousOutcome, kind)
		}
	}

	ref := fmt.Sprintf("prov_%s_%04d", prefixFor(kind), s.seq.Add(1))
	rec := &ProviderRecord{
		ProviderRef:    ref,
		Kind:           kind,
		ParentRef:      parentRef,
		IdempotencyKey: idempotencyKey,
		AmountMinor:    money.AmountMinor,
		Currency:       money.Currency,
		Status:         status,
		CreatedAt:      now,
	}
	s.recordsByRef[ref] = rec
	s.idempIndex[compositeKey] = rec
	s.transferCount[kind]++

	s.enqueueWebhooksLocked(rec, webhookType, rule, now)

	if rule != nil && rule.Mode == FaultTimeoutAfterCommit {
		// External side effect HAS committed, but the caller loses the response!
		return ProviderRecord{}, fmt.Errorf("%w: network reply dropped after provider commit", domain.ErrAmbiguousOutcome)
	}
	return *rec, nil
}

func (s *Simulator) consumeRuleLocked(kind OperationKind, idempotencyKey string) *FaultRule {
	key := string(kind) + ":" + idempotencyKey
	if r, ok := s.rulesByKey[key]; ok {
		return consumeCounter(r, func() { delete(s.rulesByKey, key) })
	}
	if r, ok := s.defaultRule[kind]; ok {
		return consumeCounter(r, func() { delete(s.defaultRule, kind) })
	}
	return nil
}

func consumeCounter(r *FaultRule, remove func()) *FaultRule {
	if r == nil {
		return nil
	}
	cp := *r
	if r.RemainingFailures > 0 {
		r.RemainingFailures--
		if r.RemainingFailures == 0 {
			remove()
		}
	}
	return &cp
}

func (s *Simulator) enqueueWebhooksLocked(rec *ProviderRecord, eventType string, rule *FaultRule, now time.Time) {
	if rule != nil && rule.SuppressWebhook {
		return
	}
	delay := time.Duration(0)
	copies := 1
	amount := rec.AmountMinor
	if rule != nil {
		delay = rule.WebhookDelay
		if rule.DuplicateWebhooks > 0 {
			copies += rule.DuplicateWebhooks
		}
		if rule.WebhookAmountDiff != 0 {
			amount += rule.WebhookAmountDiff
		}
	}
	baseEventID := fmt.Sprintf("evt_%s_%d", rec.ProviderRef, s.seq.Add(1))
	for i := 0; i < copies; i++ {
		evtID := baseEventID
		if i > 0 {
			// Emit both identical duplicate event IDs and distinct-ID redeliveries if needed:
			// First duplicate keeps same EventID to test exact dedupe; further ones get distinct IDs.
			if i > 1 {
				evtID = fmt.Sprintf("%s_redeliv_%d", baseEventID, i)
			}
		}
		s.webhooks = append(s.webhooks, &ScheduledWebhook{
			EventID:        evtID,
			EventType:      eventType,
			ProviderRef:    rec.ProviderRef,
			IdempotencyKey: rec.IdempotencyKey,
			AmountMinor:    amount,
			Currency:       rec.Currency,
			DeliverAt:      now.Add(delay),
		})
	}
}

// LookupByIdempotencyKey queries the provider ledger for all transfers matching an idempotency key,
// even after the replay window has expired (safe reconciliation path).
func (s *Simulator) LookupByIdempotencyKey(_ context.Context, kind OperationKind, idempotencyKey string) ([]ProviderRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var matches []ProviderRecord
	for _, rec := range s.recordsByRef {
		if rec.Kind == kind && rec.IdempotencyKey == idempotencyKey {
			matches = append(matches, *rec)
		}
	}
	return matches, nil
}

// PopDueWebhooks returns all undelivered webhooks whose DeliverAt <= clock.Now().
func (s *Simulator) PopDueWebhooks() []ScheduledWebhook {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	var due []ScheduledWebhook
	for _, wh := range s.webhooks {
		if !wh.Delivered && !wh.DeliverAt.After(now) {
			wh.Delivered = true
			due = append(due, *wh)
		}
	}
	return due
}

// ScheduleManualWebhook lets scenarios inject delayed, duplicate, or out-of-order callbacks explicitly.
func (s *Simulator) ScheduleManualWebhook(wh ScheduledWebhook) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := wh
	s.webhooks = append(s.webhooks, &cp)
}

func (s *Simulator) TransferCount(kind OperationKind) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.transferCount[kind]
}

func (s *Simulator) TransfersForParent(kind OperationKind, parentRef string) []ProviderRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res []ProviderRecord
	for _, rec := range s.recordsByRef {
		if rec.Kind == kind && rec.ParentRef == parentRef {
			res = append(res, *rec)
		}
	}
	return res
}

func (s *Simulator) AllRecords() []ProviderRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := make([]ProviderRecord, 0, len(s.recordsByRef))
	for _, rec := range s.recordsByRef {
		res = append(res, *rec)
	}
	return res
}

func prefixFor(kind OperationKind) string {
	switch kind {
	case OpAuthorize:
		return "auth"
	case OpCapture:
		return "cap"
	case OpRefund:
		return "ref"
	default:
		return "tx"
	}
}
