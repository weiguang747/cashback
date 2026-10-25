package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"cashback/server/internal/httpx"
)

const toSarah = `{"recipientWalletId":"` + sarahWallet + `","amount":{"value":"35000","currency":"IDR"}}`

// send sends POST /v1/transfers ("" key or user means no header).
func send(h http.Handler, userID, key, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/transfers", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if userID != "" {
		req.Header.Set("X-User-ID", userID)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func mainBalance(s fakeStore, userID string) int64 { return s.accounts[userID][0].BalanceMinor }

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var resp httpx.ErrorResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.Error == "" {
		t.Fatalf("body = %s, want a JSON error", w.Body)
	}
	return resp.Code
}

func TestCreateTransfer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := demoStore(0)
	router := testRouter(s)

	w := send(router, andiID, "key-00000001", toSarah)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
	for _, want := range []string{
		`"name":"Sarah Wijaya"`,
		`"amount":{"value":"-35000.00","currency":"IDR"}`,
		`"kind":"out"`,
		`"balance":{"value":"12415000.00","currency":"IDR"}`,
		`"recipient":{"name":"Sarah Wijaya","walletId":"` + sarahWallet + `"}`,
	} {
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("body missing %s\nbody: %s", want, w.Body)
		}
	}
	// The recipient's private details stay private.
	if strings.Contains(w.Body.String(), sarahID) || strings.Contains(w.Body.String(), "sarah@example.com") {
		t.Errorf("body leaks the recipient's id or email: %s", w.Body)
	}
	if a, b := mainBalance(s, andiID), mainBalance(s, sarahID); a != 1_241_500_000 || b != 3_500_000 {
		t.Errorf("balances = %d, %d; want 1241500000, 3500000", a, b)
	}

	// The wallet id may be typed with spaces, as the app shows it.
	spaced := strings.Replace(toSarah, sarahWallet, "8100 0000 02", 1)
	if w := send(router, andiID, "key-00000002", spaced); w.Code != http.StatusCreated {
		t.Errorf("spaced wallet id = %d %s, want 201", w.Code, w.Body)
	}
}

func TestCreateTransferIdempotency(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := demoStore(0)
	router := testRouter(s)

	first := send(router, andiID, "key-00000001", toSarah)
	second := send(router, andiID, "key-00000001", toSarah)
	if second.Code != first.Code || second.Body.String() != first.Body.String() {
		t.Errorf("replay = %d %s, want %d %s", second.Code, second.Body, first.Code, first.Body)
	}
	if second.Header().Get("Idempotent-Replayed") != "true" {
		t.Error("replay is missing Idempotent-Replayed header")
	}
	if got := mainBalance(s, andiID); got != 1_241_500_000 {
		t.Errorf("balance = %d after a replay, want one debit (1241500000)", got)
	}

	// Same key, different transfer.
	other := strings.Replace(toSarah, `"35000"`, `"50000"`, 1)
	w := send(router, andiID, "key-00000001", other)
	if w.Code != http.StatusUnprocessableEntity || errorCode(t, w) != "idempotency_key_reused" {
		t.Errorf("reused key = %d %s, want 422 idempotency_key_reused", w.Code, w.Body)
	}

	// A new key is a new transfer.
	if w := send(router, andiID, "key-00000002", toSarah); w.Code != http.StatusCreated {
		t.Errorf("new key = %d, want 201", w.Code)
	}
	if got := mainBalance(s, andiID); got != 1_238_000_000 {
		t.Errorf("balance = %d, want two debits (1238000000)", got)
	}
}

func TestCreateTransferInProgress(t *testing.T) {
	gin.SetMode(gin.TestMode)
	idem := newFakeIdem()
	router := setupRouter(demoStore(0), idem)
	// Another request with this key started and hasn't finished.
	if _, err := idem.Begin(t.Context(), andiID, "key-00000001", fingerprint("transfer", sarahWallet, "35000", "IDR")); err != nil {
		t.Fatal(err)
	}
	w := send(router, andiID, "key-00000001", toSarah)
	if w.Code != http.StatusConflict || errorCode(t, w) != "in_progress" {
		t.Errorf("got %d %s, want 409 in_progress", w.Code, w.Body)
	}
}

func TestCreateTransferInsufficientFunds(t *testing.T) {
	gin.SetMode(gin.TestMode)
	s := demoStore(0)
	router := testRouter(s)

	tooMuch := strings.Replace(toSarah, `"35000"`, `"12450000.01"`, 1)
	w := send(router, andiID, "key-00000001", tooMuch)
	if w.Code != http.StatusUnprocessableEntity || errorCode(t, w) != "insufficient_funds" {
		t.Fatalf("got %d %s, want 422 insufficient_funds", w.Code, w.Body)
	}
	if got := mainBalance(s, andiID); got != 1_245_000_000 {
		t.Errorf("balance = %d, want unchanged", got)
	}

	// The whole balance is fine.
	exact := strings.Replace(toSarah, `"35000"`, `"12450000"`, 1)
	if w := send(router, andiID, "key-00000002", exact); w.Code != http.StatusCreated {
		t.Errorf("sending the exact balance = %d %s, want 201", w.Code, w.Body)
	}
	if got := mainBalance(s, andiID); got != 0 {
		t.Errorf("balance = %d, want 0", got)
	}
}

func TestCreateTransferValidation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := testRouter(demoStore(0))
	body := func(wallet, v, cur string) string {
		return `{"recipientWalletId":"` + wallet + `","amount":{"value":"` + v + `","currency":"` + cur + `"}}`
	}

	tests := []struct {
		name, user, key, body string
		wantCode              int
		wantErrCode           string
	}{
		{"not signed in", "", "key-00000001", toSarah, http.StatusUnauthorized, ""},
		{"no idempotency key", andiID, "", toSarah, http.StatusBadRequest, "invalid_idempotency_key"},
		{"short idempotency key", andiID, "abc", toSarah, http.StatusBadRequest, "invalid_idempotency_key"},
		{"bad characters in key", andiID, "key with spaces", toSarah, http.StatusBadRequest, "invalid_idempotency_key"},
		{"malformed JSON", andiID, "key-00000001", `{"recipientWalletId":`, http.StatusBadRequest, ""},
		{"no recipient", andiID, "key-00000001", `{"amount":{"value":"1","currency":"IDR"}}`, http.StatusBadRequest, "invalid_wallet_id"},
		{"malformed wallet id", andiID, "key-00000001", body("81000000x2", "1", "IDR"), http.StatusBadRequest, "invalid_wallet_id"},
		{"a user id is not a wallet id", andiID, "key-00000001", body(sarahID, "1", "IDR"), http.StatusBadRequest, "invalid_wallet_id"},
		{"unknown wallet", andiID, "key-00000001", body("8199999999", "1", "IDR"), http.StatusNotFound, "recipient_not_found"},
		{"to yourself", andiID, "key-00000001", body(andiWallet, "1", "IDR"), http.StatusUnprocessableEntity, "self_transfer"},
		{"recipient has no account in currency", andiID, "key-00000001", body(budiWallet, "1", "IDR"), http.StatusUnprocessableEntity, "unsupported_currency"},
		{"zero", andiID, "key-00000001", body(sarahWallet, "0", "IDR"), http.StatusBadRequest, "invalid_amount"},
		{"negative", andiID, "key-00000001", body(sarahWallet, "-5", "IDR"), http.StatusBadRequest, "invalid_amount"},
		{"too many decimals", andiID, "key-00000001", body(sarahWallet, "1.234", "IDR"), http.StatusBadRequest, "invalid_amount"},
		{"not a number", andiID, "key-00000001", body(sarahWallet, "1e3", "IDR"), http.StatusBadRequest, "invalid_amount"},
		{"no account in currency", andiID, "key-00000001", body(sarahWallet, "10", "USD"), http.StatusUnprocessableEntity, "unsupported_currency"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := send(router, tt.user, tt.key, tt.body)
			if w.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d (body: %s)", w.Code, tt.wantCode, w.Body)
			}
			if w.Code < 400 {
				return
			}
			if code := errorCode(t, w); code != tt.wantErrCode {
				t.Errorf("code = %q, want %q", code, tt.wantErrCode)
			}
		})
	}
}

func TestCreateTransferFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("redis down fails closed", func(t *testing.T) {
		s := demoStore(0)
		idem := newFakeIdem()
		idem.err = errors.New("connection refused")
		w := send(setupRouter(s, idem), andiID, "key-00000001", toSarah)
		if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "unavailable" {
			t.Errorf("got %d %s, want 503 unavailable", w.Code, w.Body)
		}
		if got := mainBalance(s, andiID); got != 1_245_000_000 {
			t.Errorf("balance = %d, want unchanged", got)
		}
	})

	t.Run("database error releases the key for a retry", func(t *testing.T) {
		s := demoStore(0)
		s.transferErr = errors.New("db down")
		idem := newFakeIdem()
		if w := send(setupRouter(s, idem), andiID, "key-00000001", toSarah); w.Code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", w.Code)
		}

		s.transferErr = nil
		if w := send(setupRouter(s, idem), andiID, "key-00000001", toSarah); w.Code != http.StatusCreated {
			t.Errorf("retry with the same key = %d %s, want 201", w.Code, w.Body)
		}
	})

	t.Run("database catches a key Redis lost", func(t *testing.T) {
		s := demoStore(0)
		send(testRouter(s), andiID, "key-00000001", toSarah)
		// A fresh fakeIdem has forgotten the key, like a Redis flush.
		w := send(testRouter(s), andiID, "key-00000001", toSarah)
		if w.Code != http.StatusCreated || w.Header().Get("Idempotent-Replayed") != "true" {
			t.Errorf("got %d replayed=%q, want 201 replayed", w.Code, w.Header().Get("Idempotent-Replayed"))
		}
		if got := mainBalance(s, andiID); got != 1_241_500_000 {
			t.Errorf("balance = %d, want one debit", got)
		}
	})
}

func TestLookupUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := testRouter(demoStore(0))

	w := get(router, "/v1/users/lookup?walletId=8100%200000%2002", andiID)
	if w.Code != http.StatusOK || w.Body.String() != `{"user":{"name":"Sarah Wijaya","walletId":"`+sarahWallet+`"}}` {
		t.Errorf("lookup = %d %s", w.Code, w.Body)
	}
	for path, want := range map[string]int{
		"/v1/users/lookup?walletId=8199999999": http.StatusNotFound,
		"/v1/users/lookup?walletId=abc":        http.StatusBadRequest,
		"/v1/users/lookup":                     http.StatusBadRequest,
	} {
		if w := get(router, path, andiID); w.Code != want {
			t.Errorf("%s = %d, want %d", path, w.Code, want)
		}
	}
	if w := get(router, "/v1/users/lookup?walletId="+sarahWallet, ""); w.Code != http.StatusUnauthorized {
		t.Errorf("signed out = %d, want 401", w.Code)
	}
}
