package kyc

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"mime"
	"net/http"
	"time"
)

const maxBody = 16 << 10

// Handler serves GET /kyc/customer, PUT /kyc/customer and DELETE /kyc/customer/{account}.
// The customer is always the account of the SEP-10 token.
type Handler struct {
	Store *Store
	// Account returns the request's SEP-10 account, or an error answered by Unauthorized.
	Account      func(*http.Request) (string, error)
	Unauthorized func(http.ResponseWriter, error)
	Now          func() time.Time
}

type fieldJSON struct {
	Type        string   `json:"type"`
	Description string   `json:"description"`
	Choices     []string `json:"choices,omitempty"`
	Status      string   `json:"status,omitempty"`
}

type customerJSON struct {
	ID             string               `json:"id,omitempty"`
	Status         string               `json:"status"`
	Fields         map[string]fieldJSON `json:"fields,omitempty"`
	ProvidedFields map[string]fieldJSON `json:"provided_fields,omitempty"`
}

func (h *Handler) token(w http.ResponseWriter, r *http.Request) (string, bool) {
	account, err := h.Account(r)
	if err != nil {
		h.Unauthorized(w, err)
		return "", false
	}
	return account, true
}

// sameCustomer checks that request parameters naming a customer agree with the token's account.
func sameCustomer(w http.ResponseWriter, account string, param func(string) string) bool {
	if a := param("account"); a != "" && a != account {
		writeError(w, http.StatusForbidden, "account does not match the authenticated account")
		return false
	}
	if param("memo") != "" {
		writeError(w, http.StatusBadRequest, "memo is not supported: shared accounts are not supported")
		return false
	}
	return true
}

// customer loads the caller's customer; ok is false if a response was written.
func (h *Handler) customer(w http.ResponseWriter, r *http.Request, account, id string) (Customer, bool) {
	c, err := h.Store.Get(r.Context(), account)
	if err != nil && !errors.Is(err, ErrNotFound) {
		internalError(w, err)
		return c, false
	}
	if id != "" && id != c.ID {
		writeError(w, http.StatusNotFound, "customer not found for id: "+id)
		return c, false
	}
	return c, true
}

func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	account, ok := h.token(w, r)
	if !ok || !sameCustomer(w, account, q.Get) {
		return
	}
	c, ok := h.customer(w, r, account, q.Get("id"))
	if !ok {
		return
	}
	out := customerJSON{ID: c.ID, Status: c.Status()}
	for _, f := range Fields {
		j := fieldJSON{Type: f.Type, Description: f.Description, Choices: f.Choices}
		if _, provided := c.Values[f.Name]; provided {
			j.Status = StatusAccepted
			if out.ProvidedFields == nil {
				out.ProvidedFields = map[string]fieldJSON{}
			}
			out.ProvidedFields[f.Name] = j
		} else {
			if out.Fields == nil {
				out.Fields = map[string]fieldJSON{}
			}
			out.Fields[f.Name] = j
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// Put stores SEP-9 fields sent as JSON, multipart/form-data or application/x-www-form-urlencoded.
// Nothing is stored unless every field is valid.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request) {
	account, ok := h.token(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	params, status, err := readParams(r)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if !sameCustomer(w, account, func(k string) string { return params[k] }) {
		return
	}
	if _, ok := h.customer(w, r, account, params["id"]); !ok {
		return
	}
	values := map[string]string{}
	for k, v := range params {
		switch k {
		case "id", "account", "memo", "memo_type", "type", "transaction_id", "lang":
			continue // request parameters, not SEP-9 fields
		}
		if contains(BinaryFields, k) {
			writeError(w, http.StatusBadRequest, k+" is a document upload: eSIM Pay does not accept files or photos")
			return
		}
		f, ok := field(k)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("field %q is not collected; accepted fields: %s", k, names()))
			return
		}
		if err := f.Validate(v, h.Now()); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		values[k] = v
	}
	id, err := h.Store.Merge(r.Context(), account, values, h.Now())
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"id": id})
}

// readParams returns the body's top-level string values. Values are never logged.
func readParams(r *http.Request) (map[string]string, int, error) {
	params := map[string]string{}
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch ct {
	case "application/json":
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			return nil, bodyStatus(err), errors.New("request body must be a JSON object of SEP-9 fields")
		}
		for k, v := range raw {
			s, ok := v.(string)
			if !ok {
				return nil, http.StatusBadRequest, fmt.Errorf("%s must be a string", k)
			}
			params[k] = s
		}
		return params, 0, nil
	case "multipart/form-data":
		if err := r.ParseMultipartForm(maxBody); err != nil {
			return nil, bodyStatus(err), errors.New("request body is not valid multipart/form-data")
		}
		for k := range r.MultipartForm.File {
			return nil, http.StatusBadRequest, errors.New(k + " is a file: eSIM Pay does not accept files or photos")
		}
	case "application/x-www-form-urlencoded":
		if err := r.ParseForm(); err != nil {
			return nil, bodyStatus(err), errors.New("request body is not a valid form")
		}
	default:
		return nil, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json, multipart/form-data or application/x-www-form-urlencoded")
	}
	for k, v := range r.PostForm {
		if len(v) != 1 {
			return nil, http.StatusBadRequest, errors.New(k + " must be sent once")
		}
		params[k] = v[0]
	}
	return params, 0, nil
}

func bodyStatus(err error) int {
	if errors.As(err, new(*http.MaxBytesError)) {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusBadRequest
}

func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	account, ok := h.token(w, r)
	if !ok {
		return
	}
	if r.PathValue("account") != account {
		writeError(w, http.StatusForbidden, "you can delete only the authenticated account's data")
		return
	}
	if err := h.Store.Delete(r.Context(), account); errors.Is(err, ErrNotFound) {
		writeError(w, http.StatusNotFound, "no data stored for this account")
		return
	} else if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct{}{})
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
