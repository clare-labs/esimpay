package main

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/stellar/go-stellar-sdk/strkey"

	"github.com/clare-labs/esimpay/backend/internal/auth"
	"github.com/clare-labs/esimpay/backend/internal/kyc"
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
	auth     *auth.Server
	kyc      *kyc.Store
	toml     string // SEP-1 stellar.toml
	payg     *payg  // nil hides pay-as-you-go plans
}

// payg is the balance contract that holds pay-as-you-go deposits.
type payg struct {
	contract string        // C...
	token    string        // its USDC Stellar Asset Contract
	validity time.Duration // PAYG_VALIDITY_SECONDS; 0 means the plan's validity_days
}

type planJSON struct {
	ID           string `json:"id"`
	Country      string `json:"country"`
	CountryName  string `json:"country_name"`
	DataMB       int    `json:"data_mb"`
	ValidityDays int    `json:"validity_days"`
	PriceUSDC    string `json:"price_usdc"`
	KYCRequired  bool   `json:"kyc_required"`
	// Pay-as-you-go only. price_usdc is then the deposit.
	Payg           bool   `json:"payg,omitempty"`
	PricePerMBUSDC string `json:"price_per_mb_usdc,omitempty"`
	DepositUSDC    string `json:"deposit_usdc,omitempty"`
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
	Payg         *paygJSON `json:"payg,omitempty"`
}

// paygJSON is what a wallet needs to open the plan, and its usage and outcome. Amounts are USDC.
type paygJSON struct {
	ContractID        string    `json:"contract_id"`
	PlanKey           string    `json:"plan_key"`
	Account           string    `json:"account"`
	Deposit           string    `json:"deposit"`
	PricePerMB        string    `json:"price_per_mb"`
	ExpiresAt         time.Time `json:"expires_at"`
	TokenContractID   string    `json:"token_contract_id"`
	NetworkPassphrase string    `json:"network_passphrase"`
	// Usage is simulated: a sandbox eSIM carries no traffic.
	UsageSimulated bool         `json:"usage_simulated"`
	MBUsed         int64        `json:"mb_used"`
	Charged        string       `json:"charged"`
	Remaining      string       `json:"remaining"`
	Refunded       string       `json:"refunded,omitempty"` // read from the close transaction
	OpenTx         string       `json:"open_tx_hash,omitempty"`
	Charges        []chargeJSON `json:"charges"`
	CloseTx        string       `json:"close_tx_hash,omitempty"`
	CloseReason    string       `json:"close_reason,omitempty"`
}

type chargeJSON struct {
	ReportID int64     `json:"report_id"`
	MB       int64     `json:"mb"`
	Amount   string    `json:"amount"`
	TxHash   string    `json:"tx_hash"`
	At       time.Time `json:"at"`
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
	mux.HandleFunc("POST /orders/{id}/close", a.closeOrder)

	mux.HandleFunc("GET /.well-known/stellar.toml", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, a.toml)
	})
	mux.HandleFunc("GET /auth", a.auth.Challenge)
	mux.HandleFunc("POST /auth", a.auth.Token)
	k := &kyc.Handler{Store: a.kyc, Account: a.auth.Account, Unauthorized: auth.Unauthorized, Now: a.now}
	mux.HandleFunc("GET /kyc/customer", k.Get)
	mux.HandleFunc("PUT /kyc/customer", k.Put)
	mux.HandleFunc("DELETE /kyc/customer/{account}", k.Delete)
	return cors(mux)
}

// cors lets browser wallets on any origin call the SEP endpoints. They authenticate with a
// bearer token, never cookies, so no credentials are allowed. Other routes are unchanged.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if p != "/auth" && p != "/.well-known/stellar.toml" && !strings.HasPrefix(p, "/kyc/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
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
		if (p.Payg != nil && a.payg == nil) || (country != "" && !strings.EqualFold(country, p.Country)) {
			continue
		}
		j := planJSON{p.ID, p.Country, p.CountryName, p.DataMB, p.ValidityDays,
			orders.FormatAmount(orders.Price(p.WholesaleCents, a.markup)), p.KYCRequired, false, "", ""}
		if p.Payg != nil {
			deposit, price := a.paygTerms(p)
			j.PriceUSDC, j.Payg, j.PricePerMBUSDC, j.DepositUSDC = orders.FormatAmount(deposit), true, orders.FormatAmount(price), orders.FormatAmount(deposit)
		}
		list = append(list, j)
	}
	writeJSON(w, http.StatusOK, list)
}

// paygTerms returns the deposit and the price per MB of a pay-as-you-go plan, in stroops.
func (a *api) paygTerms(p supplier.Plan) (deposit, pricePerMB int64) {
	return p.Payg.DepositCents * 100_000, orders.PricePerMB(p.Payg.WholesaleMicroUSDPerMB, a.markup)
}

func (a *api) createOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PlanID  string `json:"plan_id"`
		Account string `json:"account"` // pay-as-you-go: the account that opens the plan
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
		if p.ID == req.PlanID && p.Payg != nil && a.payg != nil {
			if !strkey.IsValidEd25519PublicKey(req.Account) {
				writeError(w, http.StatusBadRequest, "account must be the G... Stellar account that opens the pay-as-you-go plan")
				return
			}
			deposit, price := a.paygTerms(p)
			validity := a.payg.validity
			if validity == 0 {
				validity = time.Duration(p.ValidityDays) * 24 * time.Hour
			}
			o, err := a.store.CreatePayg(r.Context(), p.ID, orders.Payg{Account: req.Account, Contract: a.payg.contract,
				Deposit: deposit, PricePerMB: price, Until: a.now().Add(validity)}, a.ttl, a.now())
			if err != nil {
				internalError(w, err)
				return
			}
			w.Header().Set("Location", "/orders/"+o.ID)
			writeJSON(w, http.StatusCreated, a.orderJSON(o, nil))
			return
		}
		if p.ID == req.PlanID && p.Payg == nil {
			var account string
			if p.KYCRequired {
				if account, err = a.auth.Account(r); err != nil {
					auth.Unauthorized(w, err)
					return
				}
				c, err := a.kyc.Get(r.Context(), account)
				if err != nil && !errors.Is(err, kyc.ErrNotFound) {
					internalError(w, err)
					return
				}
				if c.Status() != kyc.StatusAccepted {
					writeJSON(w, http.StatusForbidden, map[string]string{"code": "kyc_required",
						"error": "this plan needs an accepted identity: complete SEP-12 KYC at KYC_SERVER from /.well-known/stellar.toml"})
					return
				}
			}
			o, err := a.store.Create(r.Context(), p.ID, account, orders.Price(p.WholesaleCents, a.markup), a.ttl, a.now())
			if err != nil {
				internalError(w, err)
				return
			}
			w.Header().Set("Location", "/orders/"+o.ID)
			writeJSON(w, http.StatusCreated, a.orderJSON(o, nil))
			return
		}
	}
	writeError(w, http.StatusUnprocessableEntity, "unknown plan_id")
}

func (a *api) getOrder(w http.ResponseWriter, r *http.Request) {
	a.writeOrder(w, r, http.StatusOK)
}

func (a *api) writeOrder(w http.ResponseWriter, r *http.Request, status int) {
	o, err := a.store.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, orders.ErrNotFound) {
		writeError(w, http.StatusNotFound, "order not found")
		return
	}
	var reports []orders.Report
	if err == nil && o.Payg != nil {
		reports, err = a.store.Reports(r.Context(), o.ID)
	}
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, status, a.orderJSON(o, reports))
}

// closeOrder ends an active pay-as-you-go plan early. The worker closes it on the contract; the
// order is closing until then. Asking again while closing or closed changes nothing.
func (a *api) closeOrder(w http.ResponseWriter, r *http.Request) {
	o, err := a.store.Get(r.Context(), r.PathValue("id"))
	if errors.Is(err, orders.ErrNotFound) || (err == nil && o.Payg == nil) {
		writeError(w, http.StatusNotFound, "no pay-as-you-go order with this id")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	switch o.Status(a.now()) {
	case orders.StatusActive:
		if _, err := a.store.RequestClose(r.Context(), o.ID, orders.CloseUser); err != nil {
			internalError(w, err)
			return
		}
		a.writeOrder(w, r, http.StatusAccepted)
	case orders.StatusClosing, orders.StatusClosed:
		a.writeOrder(w, r, http.StatusOK)
	default:
		writeError(w, http.StatusConflict, "only an active pay-as-you-go plan can be ended")
	}
}

// orderJSON renders o; reports are its usage reports for a pay-as-you-go order.
func (a *api) orderJSON(o orders.Order, reports []orders.Report) orderJSON {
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
	if p := o.Payg; p != nil {
		var token string
		if a.payg != nil {
			token = a.payg.token
		}
		pj := &paygJSON{ContractID: p.Contract, PlanKey: p.Key, Account: p.Account, Deposit: orders.FormatAmount(p.Deposit),
			PricePerMB: orders.FormatAmount(p.PricePerMB), ExpiresAt: p.Until.UTC(), TokenContractID: token,
			NetworkPassphrase: testnet.Passphrase, UsageSimulated: true, OpenTx: o.PaidTx, Charges: []chargeJSON{}, CloseReason: p.Close}
		var charged int64
		for _, r := range reports {
			if r.State == orders.StateCharged {
				charged += r.Amount
				pj.MBUsed += r.MB
				pj.Charges = append(pj.Charges, chargeJSON{r.ID, r.MB, orders.FormatAmount(r.Amount), r.Tx, r.At.UTC()})
			}
		}
		pj.Charged, pj.Remaining = orders.FormatAmount(charged), orders.FormatAmount(p.Deposit-charged)
		if j.Status == orders.StatusClosed || j.Status == orders.StatusRefunded {
			// From the close transaction's Closed event.
			pj.Charged, pj.Refunded, pj.Remaining, pj.CloseTx = orders.FormatAmount(p.Charged), orders.FormatAmount(p.Refunded), orders.FormatAmount(0), o.RefundTx
		}
		if o.SupplierOrderID != "" && j.Status != orders.StatusRefunded {
			j.ESIM = &esimJSON{o.SupplierOrderID, o.ICCID, o.LPA}
		}
		j.Payg = pj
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
