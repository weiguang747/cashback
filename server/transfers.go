package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"cashback/server/internal/database"
	"cashback/server/internal/db"
	"cashback/server/internal/httpx"
	"cashback/server/internal/idempotency"
	"cashback/server/internal/logx"
	"cashback/server/internal/money"
)

type transferRequest struct {
	RecipientWalletID string `json:"recipientWalletId"`
	Amount            struct {
		Value    string `json:"value"`
		Currency string `json:"currency"`
	} `json:"amount"`
}

// payee is another user as the API shows them: never their id or email.
type payee struct {
	Name     string `json:"name"`
	WalletID string `json:"walletId"`
}

type transferResult struct {
	Transaction transaction `json:"transaction"` // the sender's side: money out
	Balance     money.Money `json:"balance"`     // main account balance after sending
	Recipient   payee       `json:"recipient"`
}

type transferResponse struct {
	Transfer transferResult `json:"transfer"`
}

var (
	idempotencyKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)
	walletIDPattern       = regexp.MustCompile(`^[0-9]{10}$`)
)

// normalizeWalletID accepts the id as people type or read it out
// ("8123 4567 89"), and reports whether it's well-formed.
func normalizeWalletID(raw string) (string, bool) {
	id := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(raw))
	return id, walletIDPattern.MatchString(id)
}

// lookupUser finds who owns a wallet id, so the app can show the name
// before sending money: GET /v1/users/lookup?walletId=8123456789.
func lookupUser(s store) gin.HandlerFunc {
	return func(c *gin.Context) {
		id, ok := normalizeWalletID(c.Query("walletId"))
		if !ok {
			httpx.ErrorCode(c, http.StatusBadRequest, "invalid_wallet_id", "a wallet ID is 10 digits")
			return
		}
		row, err := s.GetUserByWalletID(c.Request.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.ErrorCode(c, http.StatusNotFound, "recipient_not_found", "no wallet has this ID")
			return
		}
		if err != nil {
			httpx.InternalError(c, "look up wallet failed", err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"user": payee{Name: row.Name, WalletID: row.WalletID}})
	}
}

// createTransfer sends money from the signed-in user's main account to
// another user's. Clients must send an Idempotency-Key header (a fresh
// UUID per transfer, reused on retries): repeating a request with the same
// key returns the first response and never sends twice.
func createTransfer(s store, idem idempotency.Store) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		sender := currentUser(c)

		key, ok := idempotencyKey(c)
		if !ok {
			return
		}

		var req transferRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			httpx.Error(c, http.StatusBadRequest, "invalid transfer")
			return
		}
		walletID, ok := normalizeWalletID(req.RecipientWalletID)
		if !ok {
			httpx.ErrorCode(c, http.StatusBadRequest, "invalid_wallet_id", "a wallet ID is 10 digits")
			return
		}

		account, err := s.GetMainAccount(ctx, db.GetMainAccountParams{UserID: sender.ID, Currency: req.Amount.Currency})
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.ErrorCode(c, http.StatusUnprocessableEntity, "unsupported_currency", "you don't have an account in this currency")
			return
		}
		if err != nil {
			httpx.InternalError(c, "get main account failed", err)
			return
		}
		amount, err := money.Parse(req.Amount.Value, int(account.MinorUnit))
		if err != nil {
			httpx.ErrorCode(c, http.StatusBadRequest, "invalid_amount", err.Error())
			return
		}

		recipient, err := s.GetRecipient(ctx, db.GetRecipientParams{WalletID: walletID, Currency: account.Currency})
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.ErrorCode(c, http.StatusNotFound, "recipient_not_found", "no wallet has this ID")
			return
		}
		if err != nil {
			httpx.InternalError(c, "get recipient failed", err)
			return
		}
		if recipient.UserID == sender.ID {
			httpx.ErrorCode(c, http.StatusUnprocessableEntity, "self_transfer", "you can't send money to yourself")
			return
		}
		if recipient.AccountID == nil {
			httpx.ErrorCode(c, http.StatusUnprocessableEntity, "unsupported_currency",
				"this wallet can't receive "+account.Currency)
			return
		}

		fp := fingerprint("transfer", walletID, req.Amount.Value, req.Amount.Currency)
		runIdempotent(c, idem, key, fp, func() (outcome, error) {
			result, err := s.Transfer(ctx, database.TransferParams{
				SenderID:           sender.ID,
				SenderAccountID:    account.ID,
				RecipientAccountID: *recipient.AccountID,
				Currency:           account.Currency,
				AmountMinor:        amount,
				SenderName:         sender.Name,
				RecipientName:      recipient.Name,
				IdempotencyKey:     key,
			})
			log := logx.From(c.Request.Context()).With("recipient_id", recipient.UserID, "amount_minor", amount, "currency", account.Currency)
			switch {
			case errors.Is(err, database.ErrInsufficientFunds):
				log.Info("transfer declined", "reason", "insufficient_funds")
				return outcome{Status: http.StatusUnprocessableEntity, Body: httpx.ErrorResponse{
					Code: "insufficient_funds", Error: "you don't have enough balance for this transfer"}}, nil
			case errors.Is(err, database.ErrKeyReused):
				log.Warn("transfer declined", "reason", "idempotency_key_reused")
				return keyReused, nil
			case err != nil:
				return outcome{}, err
			}

			// Balances are deliberately not logged; ids and amounts are enough
			// to trace a transfer, and the database has the rest.
			log.Info("transfer completed", "transaction_id", result.Transaction.ID, "replayed", result.Replayed)
			return outcome{Status: http.StatusCreated, Replayed: result.Replayed, Body: transferResponse{Transfer: transferResult{
				Transaction: toTransaction(txRow(result.Transaction)),
				Balance:     money.Money{Minor: result.BalanceMinor, Currency: account.Currency, Exponent: int(account.MinorUnit)},
				Recipient:   payee{Name: recipient.Name, WalletID: recipient.WalletID},
			}}}, nil
		})
	}
}

// fingerprint identifies the request body, so a reused key with a
// different transfer is caught instead of replaying the wrong response.
func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
