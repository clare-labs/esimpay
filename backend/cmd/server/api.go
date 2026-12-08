package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/clare-labs/esimpay/backend/internal/orders"
	"github.com/clare-labs/esimpay/backend/internal/supplier"
	"github.com/clare-labs/esimpay/backend/internal/testnet"
)

const maxBody = 4 << 10

type api struct {
	supplier supplier.Supplier
	store    *orders.Store
	markup   int64 // percent
	ttl      time.Duration
	merchant string // public key
	now      func() time.Time
}

type planJSON struct {
	ID           string `json:"id"`
	Country      string `json:"country"`
	CountryName  string `json:"country_name"`
	DataMB       int    `json:"data_mb"`
	ValidityDays int    `json:"validity_days"`
	PriceUSDC    string `json:"price_usdc"`
	KYCRequired  bool   `json:"kyc_required"`
}

type orderJSON struct {
	ID           string    `json:"id"`
	PlanID       string    `json:"plan_id"`
	AmountUSDC   string    `json:"amount_usdc"`
	AssetCode    string    `json:"asset_code"`
	AssetIssuer  string    `json:"asset_issuer"`
	PayTo        string    `json:"pay_to"`
	MemoType     string    `json:"memo_type"`
	Memo         string    `json:"memo"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	PaymentTx    string    `json:"payment_tx_hash,omitempty"`
	PaymentPayer string    `json:"payer,omitempty"`
	ESIM         *esimJSON `json:"esim,omitempty"`
	RefundTx     string    `json:"refund_tx_hash,omitempty"`
	RefundError  string    `json:"refund_error,omitempty"`
}

type esimJSON struct {
	SupplierOrderID string `json:"supplier_order_id"`
	ICCID           string `json:"iccid"`
	LPA             string `json:"lpa"`
}

func (a *api) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ok"}`)
	})
	mux.HandleFunc("GET /plans", a.listPlans)
	mux.HandleFunc("POST /orders", a.createOrder)
	mux.HandleFunc("GET /orders/{id}", a.getOrder)
	return mux
}

func (a *api) listPlans(w http.ResponseWriter, r *http.Request) {
	plans, err := a.supplier.Plans(r.Context())
	if err != nil {
		internalError(w, err)
		return
	}
	country := r.URL.Query().Get("country")
	list := []planJSON{}
	for _, p := range plans {
		if country == "" || strings.EqualFold(country, p.Country) {
			list = append(list, planJSON{p.ID, p.Country, p.CountryName, p.DataMB, p.ValidityDays,
				orders.FormatAmount(orders.Price(p.WholesaleCents, a.markup)), p.KYCRequired})
		}
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *api) createOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlanID string `json:"plan_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody)).Decode(&req); err != nil {
		if errors.As(err, new(*http.MaxBytesError)) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "request body must be JSON like {\"plan_id\": \"...\"}")
		}
		return
	}
	if req.PlanID == "" {
		writeError(w, http.StatusBadRequest, "plan_id is required")
		return
	}
	plans, err := a.supplier.Plans(r.Context())
	if err != nil {
		internalError(w, err)
		return
	}
	for _, p := range plans {
		if p.ID == req.PlanID {
			o, err := a.store.Create(r.Context(), p.ID, orders.Price(p.WholesaleCents, a.markup), a.ttl, a.now())
			if err != nil {
				internalError(w, err)
				return
			}
			w.Header().Set("Location", "/orders/"+o.ID)
			writeJSON(w, http.StatusCreated, a.orderJSON(o))
			return
		}
	}
	writeError(w, http.StatusUnprocessableEntity, "unknown plan_id")
}

func (a *api) getOrder(w http.ResponseWriter, r *http.Request) {
	o, err := a.store.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, orders.ErrNotFound) {
		writeError(w, http.StatusNotFound, "order not found")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, a.orderJSON(o))
}

func (a *api) orderJSON(o orders.Order) orderJSON {
	j := orderJSON{
		ID: o.ID, PlanID: o.PlanID, AmountUSDC: orders.FormatAmount(o.Amount),
		AssetCode: testnet.USDCCode, AssetIssuer: testnet.USDCIssuer, PayTo: a.merchant,
		MemoType: "text", Memo: o.Memo, Status: o.Status(a.now()),
		CreatedAt: o.CreatedAt.UTC(), ExpiresAt: o.ExpiresAt.UTC(),
		PaymentTx: o.PaidTx, PaymentPayer: o.PaidFrom,
	}
	switch j.Status {
	case orders.StatusFulfilled:
		j.ESIM = &esimJSON{o.SupplierOrderID, o.ICCID, o.LPA}
	case orders.StatusRefunded:
		j.RefundTx = o.RefundTx
	case orders.StatusRefundFailed:
		j.RefundError = o.Reason
	}
	return j
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func internalError(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}
