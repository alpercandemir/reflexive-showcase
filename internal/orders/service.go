package orders

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
)

type Service struct {
	store   *Store
	clock   domain.Clock
	logger  *slog.Logger
	metrics *platform.Metrics
}

func NewService(store *Store, clock domain.Clock, logger *slog.Logger, metrics *platform.Metrics) *Service {
	if clock == nil {
		clock = domain.RealClock{}
	}
	if logger == nil {
		logger = platform.NewLogger(nil)
	}
	return &Service{
		store:   store,
		clock:   clock,
		logger:  logger,
		metrics: metrics,
	}
}

func (s *Service) CreateOrder(ctx context.Context, in CreateOrderInput) (Order, error) {
	tenantID, err := domain.NewTenantID(string(in.TenantID))
	if err != nil {
		return Order{}, err
	}
	customerID, err := domain.NewCustomerID(string(in.CustomerID))
	if err != nil {
		return Order{}, err
	}
	money, err := domain.NewMoney(in.Money.AmountMinor, in.Money.Currency)
	if err != nil {
		return Order{}, err
	}

	now := s.clock.Now()
	o := Order{
		ID:          domain.OrderID(domain.GenerateID("ord")),
		TenantID:    tenantID,
		CustomerID:  customerID,
		AmountMinor: money.AmountMinor,
		Currency:    money.Currency,
		Status:      StatusCreated,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.store.Create(ctx, o); err != nil {
		return Order{}, err
	}
	s.metrics.Inc("orders_created_total")
	s.logger.Info("order created",
		"correlation_id", domain.CorrelationIDFromContext(ctx),
		"tenant_id", string(o.TenantID),
		"order_id", string(o.ID),
		"amount_minor", o.AmountMinor,
		"currency", o.Currency,
	)
	return o, nil
}

func (s *Service) GetOrder(ctx context.Context, tenantID domain.TenantID, id domain.OrderID) (Order, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return Order{}, err
	}
	oid, err := domain.NewOrderID(string(id))
	if err != nil {
		return Order{}, err
	}
	return s.store.Get(ctx, tid, oid)
}

func (s *Service) ListOrders(ctx context.Context, filter ListFilter) ([]Order, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	return s.store.List(ctx, filter)
}

func (s *Service) GetOrderForCustomer(ctx context.Context, tenantID domain.TenantID, customerID domain.CustomerID, id domain.OrderID) (Order, error) {
	cid, err := domain.NewCustomerID(string(customerID))
	if err != nil {
		return Order{}, err
	}
	o, err := s.GetOrder(ctx, tenantID, id)
	if err != nil {
		return Order{}, err
	}
	if o.CustomerID != cid {
		return Order{}, fmt.Errorf("%w: customer does not own order", domain.ErrForbidden)
	}
	return o, nil
}

func (s *Service) MarkPaid(ctx context.Context, tenantID domain.TenantID, id domain.OrderID) (Order, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return Order{}, err
	}
	oid, err := domain.NewOrderID(string(id))
	if err != nil {
		return Order{}, err
	}
	o, changed, err := s.store.TransitionStatus(ctx, tid, oid, StatusPaid, s.clock.Now())
	if err != nil {
		return Order{}, err
	}
	if changed {
		s.metrics.Inc("orders_marked_paid_total")
	}
	return o, nil
}

func (s *Service) DispatchOrder(ctx context.Context, tenantID domain.TenantID, id domain.OrderID) (Order, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return Order{}, err
	}
	oid, err := domain.NewOrderID(string(id))
	if err != nil {
		return Order{}, err
	}
	o, changed, err := s.store.TransitionStatus(ctx, tid, oid, StatusDispatched, s.clock.Now())
	if err != nil {
		return Order{}, err
	}
	if changed {
		s.metrics.Inc("orders_dispatched_total")
		s.logger.Info("order dispatched",
			"correlation_id", domain.CorrelationIDFromContext(ctx),
			"tenant_id", string(o.TenantID),
			"order_id", string(o.ID),
		)
	}
	return o, nil
}

func (s *Service) CancelOrder(ctx context.Context, in CancelOrderInput) (CancelOrderResult, error) {
	tid, err := domain.NewTenantID(string(in.TenantID))
	if err != nil {
		return CancelOrderResult{}, err
	}
	cid, err := domain.NewCustomerID(string(in.CustomerID))
	if err != nil {
		return CancelOrderResult{}, err
	}
	oid, err := domain.NewOrderID(string(in.OrderID))
	if err != nil {
		return CancelOrderResult{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "customer_requested_before_dispatch"
	}

	res, created, err := s.store.CancelOrder(ctx, tid, cid, oid, reason, s.clock.Now())
	if err != nil {
		return CancelOrderResult{}, err
	}
	if created {
		s.metrics.Inc("orders_cancelled_total")
		s.logger.Info("order cancelled",
			"correlation_id", domain.CorrelationIDFromContext(ctx),
			"tenant_id", string(tid),
			"order_id", string(oid),
			"cancellation_id", res.RefundInstruction.CancellationID,
			"refund_id", string(res.RefundInstruction.RefundID),
		)
	}
	return res, nil
}

func (s *Service) CountRefundInstructions(ctx context.Context, tenantID domain.TenantID, orderID domain.OrderID) (int, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return 0, err
	}
	oid, err := domain.NewOrderID(string(orderID))
	if err != nil {
		return 0, err
	}
	return s.store.CountRefundInstructions(ctx, tid, oid)
}

func (s *Service) SetBeforeCancelCommitHook(fn func()) {
	s.store.SetBeforeCancelCommitHook(fn)
}

func (s *Service) SetBeforeDispatchCommitHook(fn func()) {
	s.store.SetBeforeDispatchCommitHook(fn)
}

func (s *Service) AuditEvents(ctx context.Context, tenantID domain.TenantID, id domain.OrderID) ([]string, error) {
	tid, err := domain.NewTenantID(string(tenantID))
	if err != nil {
		return nil, err
	}
	return s.store.AuditEvents(ctx, tid, id)
}
