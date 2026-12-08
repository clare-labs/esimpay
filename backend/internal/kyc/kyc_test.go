package kyc

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

const (
	alice = "GALICE"
	bob   = "GBOB"
)

var now = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

var identity = map[string]string{
	"first_name": "Test", "last_name": "Traveller", "birth_date": "1990-04-23", "email_address": "test@example.com",
	"address_country_code": "VNM", "id_type": "passport", "id_number": "TEST-0001",
}

// newHandler uses "Authorization: Bearer <account>" in place of a SEP-10 token.
func newHandler(t *testing.T) (*Handler, http.Handler) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "kyc.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := NewStore(db)
	if err != nil {
		t.Fatal(err)
	}
	h := &Handler{
		Store: store,
		Account: func(r *http.Request) (string, error) {
			a, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				return "", errors.New("no token")
			}
			return a, nil
		},
		Unauthorized: func(w http.ResponseWriter, err error) { writeError(w, http.StatusUnauthorized, err.Error()) },
		Now:          func() time.Time { return now },
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /kyc/customer", h.Get)
	mux.HandleFunc("PUT /kyc/customer", h.Put)
	mux.HandleFunc("DELETE /kyc/customer/{account}", h.Delete)
	return h, mux
}

func call(t *testing.T, mux http.Handler, account, method, path, contentType string, body []byte, wantStatus int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if account != "" {
		req.Header.Set("Authorization", "Bearer "+account)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != wantStatus {
		t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body, wantStatus)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %s: %v", rec.Body, err)
	}
	if wantStatus >= 400 && out["error"] == "" {
		t.Errorf("error response without error: %v", out)
	}
	return out
}

func putJSON(t *testing.T, mux http.Handler, account string, fields map[string]string, wantStatus int) map[string]any {
	t.Helper()
	b, _ := json.Marshal(fields)
	return call(t, mux, account, "PUT", "/kyc/customer", "application/json", b, wantStatus)
}

func pick(keys ...string) map[string]string {
	m := map[string]string{}
	for _, k := range keys {
		m[k] = identity[k]
	}
	return m
}

func keys(v any) []string {
	m, _ := v.(map[string]any)
	var list []string
	for k := range m {
		list = append(list, k)
	}
	sort.Strings(list)
	return list
}

func fieldNames(except ...string) []string {
	var list []string
	for _, f := range Fields {
		if !contains(except, f.Name) {
			list = append(list, f.Name)
		}
	}
	sort.Strings(list)
	return list
}

func TestUnknownCustomerGetsFieldList(t *testing.T) {
	_, mux := newHandler(t)
	got := call(t, mux, alice, "GET", "/kyc/customer", "", nil, http.StatusOK)
	if got["status"] != StatusNeedsInfo || got["id"] != nil || got["provided_fields"] != nil {
		t.Errorf("unknown customer = %v", got)
	}
	if k := keys(got["fields"]); !reflect.DeepEqual(k, fieldNames()) {
		t.Errorf("fields = %v", k)
	}
	fields := got["fields"].(map[string]any)
	birth := fields["birth_date"].(map[string]any)
	if birth["type"] != "date" || birth["description"] == "" {
		t.Errorf("birth_date = %v", birth)
	}
	if choices := fields["id_type"].(map[string]any)["choices"]; len(choices.([]any)) != 3 {
		t.Errorf("id_type choices = %v", choices)
	}
}

func TestPartialThenComplete(t *testing.T) {
	h, mux := newHandler(t)
	first := []string{"first_name", "last_name", "email_address"}
	id := putJSON(t, mux, alice, pick(first...), http.StatusAccepted)["id"]
	if id == "" || id == nil {
		t.Fatal("no id")
	}

	got := call(t, mux, alice, "GET", "/kyc/customer", "", nil, http.StatusOK)
	if got["status"] != StatusNeedsInfo || got["id"] != id {
		t.Errorf("partial = %v", got)
	}
	if k := keys(got["fields"]); !reflect.DeepEqual(k, fieldNames(first...)) {
		t.Errorf("missing fields = %v", k)
	}
	sort.Strings(first)
	if k := keys(got["provided_fields"]); !reflect.DeepEqual(k, first) {
		t.Errorf("provided fields = %v", k)
	}
	if s := got["provided_fields"].(map[string]any)["first_name"].(map[string]any)["status"]; s != StatusAccepted {
		t.Errorf("provided field status = %v", s)
	}

	// The rest as a form, with a changed first name: later values win, earlier ones stay.
	rest := url.Values{"first_name": {"Tess"}}
	for _, f := range fieldNames(first...) {
		rest.Set(f, identity[f])
	}
	again := call(t, mux, alice, "PUT", "/kyc/customer", "application/x-www-form-urlencoded", []byte(rest.Encode()), http.StatusAccepted)
	if again["id"] != id {
		t.Errorf("id changed: %v -> %v", id, again["id"])
	}
	got = call(t, mux, alice, "GET", "/kyc/customer?account="+alice, "", nil, http.StatusOK)
	if got["status"] != StatusAccepted || got["fields"] != nil || !reflect.DeepEqual(keys(got["provided_fields"]), fieldNames()) {
		t.Errorf("complete = %v", got)
	}
	for _, v := range got["provided_fields"].(map[string]any) {
		if strings.Contains(strings.ToLower(v.(map[string]any)["description"].(string)), "traveller") {
			t.Error("response echoes a value")
		}
	}

	c, err := h.Store.Get(context.Background(), alice)
	if err != nil {
		t.Fatal(err)
	}
	want := pick(fieldNames()...)
	want["first_name"] = "Tess"
	if !reflect.DeepEqual(c.Values, want) || c.Status() != StatusAccepted {
		t.Errorf("stored = %v", c.Values)
	}
}

func TestValidationRules(t *testing.T) {
	_, mux := newHandler(t)
	for _, c := range []struct{ field, value, want string }{
		{"birth_date", "2027-01-01", "future"},
		{"birth_date", "2010-05-01", "18 years"},
		{"birth_date", "2008-12-09", "18 years"}, // one day short
		{"birth_date", "01/02/1990", "ISO 8601"},
		{"birth_date", "1990-02-30", "ISO 8601"},
		{"address_country_code", "VN", "alpha-3"},
		{"address_country_code", "vnm", "alpha-3"},
		{"address_country_code", "VNMM", "at most 3"},
		{"email_address", "not-an-email", "email_address"},
		{"email_address", "Test <test@example.com>", "email_address"},
		{"email_address", "test@localhost", "email_address"},
		{"email_address", strings.Repeat("a", 250) + "@example.com", "at most 254"},
		{"id_type", "library_card", "one of"},
		{"id_number", "AB<script>", "letters, digits"},
		{"id_number", strings.Repeat("1", 65), "at most 64"},
		{"first_name", strings.Repeat("x", 101), "at most 100"},
		{"first_name", "  ", "empty"},
		{"last_name", "Line\nBreak", "control"},
		{"favourite_colour", "blue", "not collected"},
		{"photo_id_front", "aGVsbG8=", "does not accept files"},
	} {
		got := putJSON(t, mux, alice, map[string]string{"first_name": "Test", c.field: c.value}, http.StatusBadRequest)
		if msg, _ := got["error"].(string); !strings.Contains(msg, c.want) {
			t.Errorf("%s=%q: error %q, want %q", c.field, c.value, msg, c.want)
		}
		if strings.Contains(got["error"].(string), c.value) && len(c.value) > 3 {
			t.Errorf("%s: error echoes the value", c.field)
		}
	}
	call(t, mux, alice, "PUT", "/kyc/customer", "application/json", []byte(`{"birth_date": 19900101}`), http.StatusBadRequest)
	call(t, mux, alice, "PUT", "/kyc/customer", "application/json", []byte(`{"first_name": "Te`), http.StatusBadRequest)
	call(t, mux, alice, "PUT", "/kyc/customer", "text/plain", []byte(`first_name=Test`), http.StatusUnsupportedMediaType)
	big, _ := json.Marshal(map[string]string{"first_name": strings.Repeat("x", maxBody)})
	call(t, mux, alice, "PUT", "/kyc/customer", "application/json", big, http.StatusRequestEntityTooLarge)
	if got := call(t, mux, alice, "GET", "/kyc/customer", "", nil, http.StatusOK); got["id"] != nil {
		t.Errorf("rejected input was stored: %v", got)
	}
	// Exactly 18 today is old enough.
	putJSON(t, mux, alice, map[string]string{"birth_date": "2008-12-08"}, http.StatusAccepted)
}

func multipartBody(t *testing.T, fields map[string]string, file string) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for k, v := range fields {
		w.WriteField(k, v)
	}
	if file != "" {
		f, _ := w.CreateFormFile(file, "id.jpg")
		f.Write([]byte("\xff\xd8\xff"))
	}
	w.Close()
	return b.Bytes(), w.FormDataContentType()
}

func TestContentTypes(t *testing.T) {
	h, mux := newHandler(t)
	body, ct := multipartBody(t, pick("first_name", "last_name"), "")
	call(t, mux, alice, "PUT", "/kyc/customer", ct, body, http.StatusAccepted)
	form := url.Values{"birth_date": {identity["birth_date"]}, "id_type": {"id_card"}}
	call(t, mux, alice, "PUT", "/kyc/customer", "application/x-www-form-urlencoded", []byte(form.Encode()), http.StatusAccepted)
	putJSON(t, mux, alice, pick("email_address", "address_country_code", "id_number"), http.StatusAccepted)
	if c, _ := h.Store.Get(context.Background(), alice); c.Status() != StatusAccepted || c.Values["id_type"] != "id_card" {
		t.Errorf("after three content types: %v", c.Values)
	}

	body, ct = multipartBody(t, pick("first_name"), "photo_id_front")
	got := call(t, mux, bob, "PUT", "/kyc/customer", ct, body, http.StatusBadRequest)
	if !strings.Contains(got["error"].(string), "does not accept files") {
		t.Errorf("file upload: %v", got)
	}
	twice := []byte("first_name=A&first_name=B")
	call(t, mux, bob, "PUT", "/kyc/customer", "application/x-www-form-urlencoded", twice, http.StatusBadRequest)
	if _, err := h.Store.Get(context.Background(), bob); !errors.Is(err, ErrNotFound) {
		t.Errorf("rejected upload stored something: %v", err)
	}
}

func TestAccountMismatch(t *testing.T) {
	h, mux := newHandler(t)
	putJSON(t, mux, bob, identity, http.StatusAccepted)
	bobID := call(t, mux, bob, "GET", "/kyc/customer", "", nil, http.StatusOK)["id"].(string)

	call(t, mux, "", "GET", "/kyc/customer", "", nil, http.StatusUnauthorized)
	call(t, mux, "", "PUT", "/kyc/customer", "application/json", []byte(`{}`), http.StatusUnauthorized)
	call(t, mux, "", "DELETE", "/kyc/customer/"+bob, "", nil, http.StatusUnauthorized)

	call(t, mux, alice, "GET", "/kyc/customer?account="+bob, "", nil, http.StatusForbidden)
	call(t, mux, alice, "GET", "/kyc/customer?id="+bobID, "", nil, http.StatusNotFound)
	call(t, mux, alice, "GET", "/kyc/customer?memo=1", "", nil, http.StatusBadRequest)
	b, _ := json.Marshal(map[string]string{"account": bob, "first_name": "Mallory"})
	call(t, mux, alice, "PUT", "/kyc/customer", "application/json", b, http.StatusForbidden)
	b, _ = json.Marshal(map[string]string{"id": bobID, "first_name": "Mallory"})
	call(t, mux, alice, "PUT", "/kyc/customer", "application/json", b, http.StatusNotFound)
	call(t, mux, alice, "DELETE", "/kyc/customer/"+bob, "", nil, http.StatusForbidden)

	if _, err := h.Store.Get(context.Background(), alice); !errors.Is(err, ErrNotFound) {
		t.Error("a mismatched request created a customer for the caller")
	}
	if c, _ := h.Store.Get(context.Background(), bob); !reflect.DeepEqual(c.Values, identity) {
		t.Errorf("bob's data changed: %v", c.Values)
	}
}

func TestDelete(t *testing.T) {
	_, mux := newHandler(t)
	putJSON(t, mux, alice, identity, http.StatusAccepted)
	putJSON(t, mux, bob, identity, http.StatusAccepted)
	call(t, mux, alice, "DELETE", "/kyc/customer/"+alice, "", nil, http.StatusOK)
	got := call(t, mux, alice, "GET", "/kyc/customer", "", nil, http.StatusOK)
	if got["status"] != StatusNeedsInfo || got["id"] != nil || len(keys(got["fields"])) != len(Fields) {
		t.Errorf("after delete = %v", got)
	}
	call(t, mux, alice, "DELETE", "/kyc/customer/"+alice, "", nil, http.StatusNotFound)
	if got := call(t, mux, bob, "GET", "/kyc/customer", "", nil, http.StatusOK); got["status"] != StatusAccepted {
		t.Errorf("deleting alice touched bob: %v", got)
	}
}
