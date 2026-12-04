package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/alpercandemir/reflexive-showcase/internal/domain"
	"github.com/alpercandemir/reflexive-showcase/internal/orders"
	"github.com/alpercandemir/reflexive-showcase/internal/payments"
	"github.com/alpercandemir/reflexive-showcase/internal/platform"
)

type Server struct {
	orders   *orders.Service
	payments *payments.Service
	metrics  *platform.Metrics
	flags    *platform.FeatureFlags
	logger   *slog.Logger
	mux      *http.ServeMux
}

func NewServer(orderSvc *orders.Service, paymentSvc *payments.Service, metrics *platform.Metrics, flags *platform.FeatureFlags, logger *slog.Logger) *Server {
	if logger == nil {
		logger = platform.NewLogger(nil)
	}
	s := &Server{
		orders:   orderSvc,
		payments: paymentSvc,
		metrics:  metrics,
		flags:    flags,
		logger:   logger,
		mux:      http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	corrID := strings.TrimSpace(r.Header.Get("X-Correlation-ID"))
	if corrID == "" {
		corrID = domain.GenerateID("corr")
	}
	ctx := domain.WithCorrelationID(r.Context(), corrID)
	w.Header().Set("X-Correlation-ID", corrID)
	s.mux.ServeHTTP(w, r.WithContext(ctx))
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /metrics", s.handleMetrics)
	s.mux.HandleFunc("POST /v1/orders", s.handleCreateOrder)
	s.mux.HandleFunc("GET /v1/orders", s.handleListOrders)
	s.mux.HandleFunc("GET /v1/orders/{id}", s.handleGetOrder)
	s.mux.HandleFunc("GET /v1/orders/{id}/status", s.handleGetOrderStatus)
	s.mux.HandleFunc("POST /v1/orders/{id}/dispatch", s.handleDispatchOrder)
	s.mux.HandleFunc("POST /v1/orders/{id}/cancel", s.handleCancelOrder)
	s.mux.HandleFunc("GET /v1/orders/{id}/refunds", s.handleListOrderRefunds)
	s.mux.HandleFunc("POST /v1/orders/{id}/refunds", s.handleCreatePartialRefund)
	s.mux.HandleFunc("POST /v1/orders/{id}/payments/authorize", s.handleAuthorizePayment)
	s.mux.HandleFunc("POST /v1/payments/{id}/capture", s.handleCapturePayment)
	s.mux.HandleFunc("GET /v1/payments/{id}", s.handleGetPayment)
	s.mux.HandleFunc("POST /v1/webhooks/provider", s.handleProviderWebhook)
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(s.metrics.RenderPrometheus()))
}

func (s *Server) handleCreateOrder(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		CustomerID  string `json:"customer_id"`
		AmountMinor int64  `json:"amount_minor"`
		Currency    string `json:"currency"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	money, err := domain.NewMoney(req.AmountMinor, req.Currency)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	o, err := s.orders.CreateOrder(r.Context(), orders.CreateOrderInput{
		TenantID:   tenantID,
		CustomerID: domain.CustomerID(req.CustomerID),
		Money:      money,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, o)
}

func (s *Server) handleGetOrder(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	orderID := domain.OrderID(r.PathValue("id"))
	if cust := strings.TrimSpace(r.Header.Get("X-Customer-ID")); cust != "" {
		o, err := s.orders.GetOrderForCustomer(r.Context(), tenantID, domain.CustomerID(cust), orderID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, o)
		return
	}
	o, err := s.orders.GetOrder(r.Context(), tenantID, orderID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleListOrders(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	filter, err := orders.NewListFilter(tenantID)
	if err != nil {
		writeDomainError(w, err)
		return
	}

	q := r.URL.Query()
	queryCusts := q["customer_id"]
	headerCust := strings.TrimSpace(r.Header.Get("X-Customer-ID"))
	if headerCust != "" {
		cid, err := domain.NewCustomerID(headerCust)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		for _, qc := range queryCusts {
			qc = strings.TrimSpace(qc)
			if qc != "" && qc != string(cid) {
				writeDomainError(w, fmt.Errorf("%w: customer_id query conflicts with authenticated X-Customer-ID", domain.ErrForbidden))
				return
			}
		}
		filter.CustomerID = &cid
	} else if len(queryCusts) > 0 {
		qc := strings.TrimSpace(queryCusts[0])
		if qc != "" {
			cid, err := domain.NewCustomerID(qc)
			if err != nil {
				writeDomainError(w, err)
				return
			}
			filter.CustomerID = &cid
		}
	}

	if rawStatus := strings.TrimSpace(q.Get("status")); rawStatus != "" {
		st, err := orders.ParseStatus(strings.ToUpper(rawStatus))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		filter.Status = &st
	}
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		ts, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			writeDomainError(w, fmt.Errorf("%w: invalid 'from' RFC3339 timestamp", domain.ErrValidation))
			return
		}
		filter.From = &ts
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		ts, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			writeDomainError(w, fmt.Errorf("%w: invalid 'to' RFC3339 timestamp", domain.ErrValidation))
			return
		}
		filter.To = &ts
	}
	if rawLimit := strings.TrimSpace(q.Get("limit")); rawLimit != "" {
		lim, err := strconv.Atoi(rawLimit)
		if err != nil {
			writeDomainError(w, fmt.Errorf("%w: invalid integer limit", domain.ErrValidation))
			return
		}
		filter.Limit = lim
	}

	list, err := s.orders.ListOrders(r.Context(), filter)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"orders": list,
		"count":  len(list),
	})
}

func (s *Server) handleGetOrderStatus(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	orderID := domain.OrderID(r.PathValue("id"))
	var o orders.Order
	if cust := strings.TrimSpace(r.Header.Get("X-Customer-ID")); cust != "" {
		o, err = s.orders.GetOrderForCustomer(r.Context(), tenantID, domain.CustomerID(cust), orderID)
	} else {
		o, err = s.orders.GetOrder(r.Context(), tenantID, orderID)
	}
	if err != nil {
		writeDomainError(w, err)
		return
	}

	var paySummary *payments.Payment
	p, perr := s.payments.GetPaymentByOrderID(r.Context(), tenantID, o.ID)
	if perr == nil {
		paySummary = &p
	} else if !errors.Is(perr, domain.ErrNotFound) {
		writeDomainError(w, perr)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order":   o,
		"payment": paySummary,
	})
}

func (s *Server) handleDispatchOrder(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	o, err := s.orders.DispatchOrder(r.Context(), tenantID, domain.OrderID(r.PathValue("id")))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (s *Server) handleCancelOrder(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if !s.flags.IsEnabled("ORDER_CANCELLATION_ENABLED", string(tenantID)) {
		writeDomainError(w, fmt.Errorf("%w: ORDER_CANCELLATION_ENABLED is disabled for tenant %s", domain.ErrFeatureDisabled, tenantID))
		return
	}
	custID, err := domain.NewCustomerID(r.Header.Get("X-Customer-ID"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptionalJSON(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}

	res, err := s.orders.CancelOrder(r.Context(), orders.CancelOrderInput{
		TenantID:   tenantID,
		CustomerID: custID,
		OrderID:    domain.OrderID(r.PathValue("id")),
		Reason:     strings.TrimSpace(req.Reason),
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	refunds, err := s.payments.ListRefundsByOrder(r.Context(), tenantID, res.Order.ID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order":              res.Order,
		"refund_instruction": res.RefundInstruction,
		"refunds":            refunds,
	})
}

func (s *Server) handleListOrderRefunds(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	orderID := domain.OrderID(r.PathValue("id"))
	if cust := strings.TrimSpace(r.Header.Get("X-Customer-ID")); cust != "" {
		if _, err := s.orders.GetOrderForCustomer(r.Context(), tenantID, domain.CustomerID(cust), orderID); err != nil {
			writeDomainError(w, err)
			return
		}
	} else {
		if _, err := s.orders.GetOrder(r.Context(), tenantID, orderID); err != nil {
			writeDomainError(w, err)
			return
		}
	}
	refunds, err := s.payments.ListRefundsByOrder(r.Context(), tenantID, orderID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"order_id": orderID,
		"refunds":  refunds,
		"count":    len(refunds),
	})
}

func (s *Server) handleCreatePartialRefund(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		AmountMinor    int64  `json:"amount_minor"`
		Currency       string `json:"currency"`
		Reason         string `json:"reason"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}

	bodyKey := strings.TrimSpace(req.IdempotencyKey)
	headerKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if bodyKey != "" && headerKey != "" && bodyKey != headerKey {
		writeDomainError(w, fmt.Errorf("%w: conflicting idempotency_key in body and Idempotency-Key header", domain.ErrValidation))
		return
	}
	idempKey := bodyKey
	if idempKey == "" {
		idempKey = headerKey
	}

	o, err := s.orders.GetOrder(r.Context(), tenantID, domain.OrderID(r.PathValue("id")))
	if err != nil {
		writeDomainError(w, err)
		return
	}

	money, err := domain.NewMoney(req.AmountMinor, req.Currency)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if idempKey == "" {
		writeDomainError(w, fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation))
		return
	}

	in := payments.PartialRefundInput{
		TenantID:       tenantID,
		OrderID:        o.ID,
		Money:          money,
		Reason:         strings.TrimSpace(req.Reason),
		IdempotencyKey: idempKey,
	}
	if !o.Status.SupportsPartialRefund() {
		existing, found, err := s.payments.LookupPartialRefundReplay(r.Context(), in)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if found {
			writeJSON(w, http.StatusOK, existing)
			return
		}
		writeDomainError(w, fmt.Errorf("%w: cannot issue partial refund for order in status %s", domain.ErrInvalidTransition, o.Status))
		return
	}

	ref, created, err := s.payments.CreatePartialRefund(r.Context(), in)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, ref)
}

func (s *Server) handleAuthorizePayment(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeOptionalJSON(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		req.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}

	o, err := s.orders.GetOrder(r.Context(), tenantID, domain.OrderID(r.PathValue("id")))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		writeDomainError(w, fmt.Errorf("%w: idempotency_key is required", domain.ErrValidation))
		return
	}
	if o.Status != orders.StatusCreated {
		existing, found, err := s.payments.GetPaymentByIdempotencyKey(r.Context(), tenantID, req.IdempotencyKey)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if found && existing.OrderID == o.ID {
			writeJSON(w, http.StatusCreated, existing)
			return
		}
		writeDomainError(w, fmt.Errorf("%w: cannot authorize payment for order in status %s", domain.ErrConflict, o.Status))
		return
	}
	p, err := s.payments.Authorize(r.Context(), payments.AuthorizeInput{
		TenantID:       tenantID,
		OrderID:        o.ID,
		CustomerID:     o.CustomerID,
		Money:          o.Money(),
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleCapturePayment(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var req struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	if err := decodeOptionalJSON(r.Body, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	if strings.TrimSpace(req.IdempotencyKey) == "" {
		req.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}

	p, err := s.payments.Capture(r.Context(), payments.CaptureInput{
		TenantID:       tenantID,
		PaymentID:      domain.PaymentID(r.PathValue("id")),
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleGetPayment(w http.ResponseWriter, r *http.Request) {
	tenantID, err := requireTenant(r)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	paymentID := domain.PaymentID(r.PathValue("id"))
	if cust := strings.TrimSpace(r.Header.Get("X-Customer-ID")); cust != "" {
		p, err := s.payments.GetPaymentForCustomer(r.Context(), tenantID, domain.CustomerID(cust), paymentID)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, p)
		return
	}
	p, err := s.payments.GetPayment(r.Context(), tenantID, paymentID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleProviderWebhook(w http.ResponseWriter, r *http.Request) {
	var req payments.WebhookInput
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	processed, err := s.payments.HandleWebhook(r.Context(), req)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"event_id":  req.EventID,
		"processed": processed,
	})
}

func decodeOptionalJSON(body io.Reader, dst any) error {
	err := json.NewDecoder(body).Decode(dst)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

func requireTenant(r *http.Request) (domain.TenantID, error) {
	return domain.NewTenantID(r.Header.Get("X-Tenant-ID"))
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrValidation):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, domain.ErrForbidden):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, domain.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, domain.ErrInvalidTransition), errors.Is(err, domain.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, domain.ErrProviderDeclined):
		writeError(w, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, domain.ErrFeatureDisabled):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
