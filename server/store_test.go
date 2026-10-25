package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"cashback/server/internal/database"
	"cashback/server/internal/db"
	"cashback/server/internal/idempotency"
)

const (
	andiID  = "11111111-1111-4111-8111-111111111111"
	sarahID = "22222222-2222-4222-8222-222222222222"
	budiID  = "44444444-4444-4444-8444-444444444444"

	andiWallet  = "8100000001"
	sarahWallet = "8100000002"
	budiWallet  = "8100000003"
)

var wib = time.FixedZone("WIB", 7*60*60)

// fakeStore serves fixed rows the way the real queries do: per user,
// newest first, and pgx.ErrNoRows for unknown users.
type fakeStore struct {
	users       []db.GetUserRow
	accounts    map[string][]db.ListAccountsRow     // by user id
	txns        map[string][]db.ListTransactionsRow // by user id
	err         error
	transferErr error                   // returned by Transfer when set
	sent        map[string]sentTransfer // by idempotency key
}

type sentTransfer struct {
	row       db.InsertPostingRow
	recipient string // account id
}

func (f fakeStore) GetUser(_ context.Context, id string) (db.GetUserRow, error) {
	if f.err != nil {
		return db.GetUserRow{}, f.err
	}
	for _, u := range f.users {
		if u.ID == id {
			return u, nil
		}
	}
	return db.GetUserRow{}, pgx.ErrNoRows
}

func (f fakeStore) GetUserByEmail(_ context.Context, email string) (db.GetUserByEmailRow, error) {
	if f.err != nil {
		return db.GetUserByEmailRow{}, f.err
	}
	for _, u := range f.users {
		if u.Email == email {
			return db.GetUserByEmailRow(u), nil
		}
	}
	return db.GetUserByEmailRow{}, pgx.ErrNoRows
}

func (f fakeStore) ListAccounts(_ context.Context, userID string) ([]db.ListAccountsRow, error) {
	return f.accounts[userID], f.err
}

func (f fakeStore) ListTransactions(_ context.Context, arg db.ListTransactionsParams) ([]db.ListTransactionsRow, error) {
	return f.transactions(arg, nil)
}

func (f fakeStore) SearchTransactions(_ context.Context, arg db.SearchTransactionsParams) ([]db.SearchTransactionsRow, error) {
	rows, err := f.transactions(db.ListTransactionsParams{
		UserID: arg.UserID, Limit: arg.Limit, BeforeCreatedAt: arg.BeforeCreatedAt, BeforeID: arg.BeforeID, Kind: arg.Kind,
	}, &arg.NamePattern)
	out := make([]db.SearchTransactionsRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, db.SearchTransactionsRow(r))
	}
	return out, err
}

// transactions filters the user's rows like the queries do; namePattern is
// SearchTransactions' ILIKE pattern, nil for ListTransactions.
func (f fakeStore) transactions(arg db.ListTransactionsParams, namePattern *string) ([]db.ListTransactionsRow, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []db.ListTransactionsRow
	for _, r := range f.txns[arg.UserID] {
		if !beforeCursor(r.CreatedAt, r.ID, arg.BeforeCreatedAt, arg.BeforeID) ||
			(arg.Kind != nil && r.Kind != *arg.Kind) ||
			(namePattern != nil && !likeMatch(r.Name, *namePattern)) {
			continue
		}
		out = append(out, r)
	}
	return limitRows(out, arg.Limit), nil
}

func (f fakeStore) GetMainAccount(_ context.Context, arg db.GetMainAccountParams) (db.GetMainAccountRow, error) {
	if f.err != nil {
		return db.GetMainAccountRow{}, f.err
	}
	for _, a := range f.accounts[arg.UserID] {
		if a.Kind == "main" && a.Currency == arg.Currency {
			return db.GetMainAccountRow{ID: a.ID, Currency: a.Currency, MinorUnit: a.MinorUnit, BalanceMinor: a.BalanceMinor}, nil
		}
	}
	return db.GetMainAccountRow{}, pgx.ErrNoRows
}

func (f fakeStore) GetUserByWalletID(_ context.Context, walletID string) (db.GetUserByWalletIDRow, error) {
	if f.err != nil {
		return db.GetUserByWalletIDRow{}, f.err
	}
	for _, u := range f.users {
		if u.WalletID == walletID {
			return db.GetUserByWalletIDRow{ID: u.ID, Name: u.Name, WalletID: u.WalletID}, nil
		}
	}
	return db.GetUserByWalletIDRow{}, pgx.ErrNoRows
}

func (f fakeStore) GetRecipient(ctx context.Context, arg db.GetRecipientParams) (db.GetRecipientRow, error) {
	u, err := f.GetUserByWalletID(ctx, arg.WalletID)
	if err != nil {
		return db.GetRecipientRow{}, err
	}
	r := db.GetRecipientRow{UserID: u.ID, Name: u.Name, WalletID: u.WalletID}
	if a, err := f.GetMainAccount(ctx, db.GetMainAccountParams{UserID: u.ID, Currency: arg.Currency}); err == nil {
		r.AccountID = &a.ID
	}
	return r, nil
}

// beforeCursor is the queries' (created_at, id) < (cursor) row comparison;
// rows are already newest first. A nil cursor is the first page.
func beforeCursor(at time.Time, id string, cursorAt *time.Time, cursorID *string) bool {
	if cursorAt == nil {
		return true
	}
	return at.Before(*cursorAt) || (at.Equal(*cursorAt) && id < *cursorID)
}

// likeMatch is ILIKE for the "%text%" patterns listTransactions builds.
func likeMatch(name, pattern string) bool {
	text := strings.NewReplacer(`\%`, "%", `\_`, "_", `\\`, `\`).Replace(strings.TrimSuffix(strings.TrimPrefix(pattern, "%"), "%"))
	return strings.Contains(strings.ToLower(name), strings.ToLower(text))
}

func limitRows[T any](rows []T, limit int32) []T {
	if int(limit) < len(rows) {
		return rows[:limit]
	}
	return rows
}

// Transfer mimics database.Transfer: refuses to overdraw, moves the money
// in place, and replays a key that already transferred.
func (f fakeStore) Transfer(_ context.Context, p database.TransferParams) (database.TransferResult, error) {
	if f.transferErr != nil {
		return database.TransferResult{}, f.transferErr
	}
	from, to := f.account(p.SenderAccountID), f.account(p.RecipientAccountID)
	if from == nil || to == nil {
		return database.TransferResult{}, pgx.ErrNoRows
	}
	if p.SenderAccountID == p.RecipientAccountID {
		return database.TransferResult{}, database.ErrSelfTransfer
	}
	if t, ok := f.sent[p.IdempotencyKey]; ok {
		if t.row.AmountMinor != -p.AmountMinor || t.recipient != p.RecipientAccountID {
			return database.TransferResult{}, database.ErrKeyReused
		}
		return database.TransferResult{Transaction: t.row, BalanceMinor: from.BalanceMinor, Replayed: true}, nil
	}
	if from.BalanceMinor < p.AmountMinor {
		return database.TransferResult{}, database.ErrInsufficientFunds
	}
	from.BalanceMinor -= p.AmountMinor
	to.BalanceMinor += p.AmountMinor
	row := db.InsertPostingRow{
		ID: "transfer-" + p.IdempotencyKey, Name: p.RecipientName, Description: "Transfer", Kind: "out",
		AmountMinor: -p.AmountMinor, Currency: p.Currency, MinorUnit: from.MinorUnit,
		CreatedAt: time.Date(2026, 10, 13, 8, 0, 0, 0, time.UTC),
	}
	f.sent[p.IdempotencyKey] = sentTransfer{row: row, recipient: p.RecipientAccountID}
	return database.TransferResult{Transaction: row, BalanceMinor: from.BalanceMinor}, nil
}

// account finds an account row by id, to change its balance in place.
func (f fakeStore) account(id string) *db.ListAccountsRow {
	for _, accounts := range f.accounts {
		for i := range accounts {
			if accounts[i].ID == id {
				return &accounts[i]
			}
		}
	}
	return nil
}

// fakeIdem is an in-memory idempotency.Store.
type fakeIdem struct {
	mu      sync.Mutex
	records map[string]fakeIdemRecord
	err     error // returned by Begin when set
}

type fakeIdemRecord struct {
	fingerprint string
	done        bool
	resp        idempotency.Response
}

func newFakeIdem() *fakeIdem { return &fakeIdem{records: map[string]fakeIdemRecord{}} }

func (f *fakeIdem) Begin(_ context.Context, scope, key, fp string) (idempotency.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return idempotency.Result{}, f.err
	}
	rec, ok := f.records[scope+":"+key]
	switch {
	case !ok:
		f.records[scope+":"+key] = fakeIdemRecord{fingerprint: fp}
		return idempotency.Result{Outcome: idempotency.Started}, nil
	case rec.fingerprint != fp:
		return idempotency.Result{Outcome: idempotency.Mismatch}, nil
	case rec.done:
		return idempotency.Result{Outcome: idempotency.Replay, Response: rec.resp}, nil
	default:
		return idempotency.Result{Outcome: idempotency.InProgress}, nil
	}
}

func (f *fakeIdem) Complete(_ context.Context, scope, key, fp string, resp idempotency.Response) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records[scope+":"+key] = fakeIdemRecord{fingerprint: fp, done: true, resp: resp}
	return nil
}

func (f *fakeIdem) Release(_ context.Context, scope, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.records, scope+":"+key)
	return nil
}

func testRouter(s store) *gin.Engine { return setupRouter(s, newFakeIdem()) }

// demoStore has Andi with n transactions and Sarah with one.
func demoStore(n int) fakeStore {
	andi := make([]db.ListTransactionsRow, n)
	for i := range andi {
		andi[i] = db.ListTransactionsRow{
			ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Name: "Kopi Kenangan", Description: "Transfer", Kind: "out",
			AmountMinor: -3_500_000, Currency: "IDR", MinorUnit: 2,
			CreatedAt: time.Date(2026, 10, 13, 8, 42-i, 0, 0, wib),
		}
	}
	return fakeStore{
		sent: map[string]sentTransfer{},
		users: []db.GetUserRow{
			{ID: andiID, Email: "andi@example.com", Name: "Andi Pratama", WalletID: andiWallet},
			{ID: sarahID, Email: "sarah@example.com", Name: "Sarah Wijaya", WalletID: sarahWallet},
			// Has no main account, so can't receive anything.
			{ID: budiID, Email: "budi@example.com", Name: "Budi Santoso", WalletID: budiWallet},
		},
		accounts: map[string][]db.ListAccountsRow{
			andiID: {
				{ID: "acc-main", Kind: "main", Currency: "IDR", MinorUnit: 2, BalanceMinor: 1_245_000_000},
			},
			sarahID: {
				{ID: "acc-sarah", Kind: "main", Currency: "IDR", MinorUnit: 2, BalanceMinor: 0},
			},
		},
		txns: map[string][]db.ListTransactionsRow{
			andiID: andi,
			sarahID: {{ID: "00000000-0000-4000-8000-100000000001", Name: "Netflix", Description: "Subscription", Kind: "out",
				AmountMinor: -18_600_000, Currency: "IDR", MinorUnit: 2, CreatedAt: time.Date(2026, 10, 9, 23, 0, 0, 0, wib)}},
		},
	}
}

// get sends a GET as the given user ("" for no X-User-ID header).
func get(h http.Handler, path, userID string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if userID != "" {
		req.Header.Set("X-User-ID", userID)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}
