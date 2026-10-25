package database

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cashback/server/internal/db"
)

// These run against a real Postgres only when TEST_DATABASE_URL is set, e.g.
//
//	TEST_DATABASE_URL=postgres://cashback:cashback@localhost:5432/cashback_test?sslmode=disable go test ./...
//
// Each test works inside a database transaction that is rolled back.

func openTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	pool, err := Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func begin(t *testing.T, pool *pgxpool.Pool) pgx.Tx {
	t.Helper()
	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback(context.Background()) })
	return tx
}

type testUser struct{ id, main string }

// createUser makes a user with a main account in currency.
func createUser(t *testing.T, q *db.Queries, email, currency string) testUser {
	t.Helper()
	ctx := context.Background()
	id, err := q.UpsertUser(ctx, db.UpsertUserParams{Email: email, Name: email})
	if err != nil {
		t.Fatal(err)
	}
	main, err := q.UpsertAccount(ctx, db.UpsertAccountParams{UserID: id, Kind: "main", Currency: currency})
	if err != nil {
		t.Fatal(err)
	}
	return testUser{id: id, main: main}
}

// move posts one entry between the user's main account and master inside
// q's transaction: kind "in" (a top up named name) or "out" (a withdrawal
// named name). For list tests; rows land at at.
func move(t *testing.T, q *db.Queries, u testUser, currency, kind, name string, amount int64, at time.Time) {
	t.Helper()
	ctx := context.Background()
	master, err := q.UpsertMasterAccount(ctx, currency)
	if err != nil {
		t.Fatal(err)
	}
	e := entry{kind: EntryTopUp, currency: currency, amount: amount, at: at,
		from: leg{account: master, name: "x", description: "x", master: true},
		to:   leg{account: u.main, name: name, description: "x"}}
	if kind == "out" {
		e.kind = EntryWithdrawal
		e.from, e.to = leg{account: u.main, name: name, description: "x"}, leg{account: master, name: "x", description: "x", master: true}
	}
	if _, err := post(ctx, q, e); err != nil {
		t.Fatalf("post %s %s: %v", kind, name, err)
	}
}

func TestOpenPoolSize(t *testing.T) {
	pool := openTestDB(t)
	if got := pool.Config().MaxConns; got != DefaultMaxConns {
		t.Errorf("MaxConns = %d, want the default %d", got, DefaultMaxConns)
	}

	// pool_max_conns in the URL wins.
	sep := "?"
	if strings.Contains(os.Getenv("TEST_DATABASE_URL"), "?") {
		sep = "&"
	}
	small, err := Open(context.Background(), os.Getenv("TEST_DATABASE_URL")+sep+"pool_max_conns=3")
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close()
	if got := small.Config().MaxConns; got != 3 {
		t.Errorf("MaxConns with pool_max_conns=3 = %d, want 3", got)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	pool := openTestDB(t)
	if err := Migrate(context.Background(), pool); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
}

// fund gives the account money without a ledger entry, so list tests can
// post withdrawals without an opening row. Only inside a rolled-back
// transaction: it breaks ReconcileAccounts.
func fund(t *testing.T, tx pgx.Tx, accountID string) {
	t.Helper()
	if _, err := tx.Exec(context.Background(), "UPDATE accounts SET balance_minor = 1000000000 WHERE id = $1", accountID); err != nil {
		t.Fatal(err)
	}
}

func TestListTransactionsScopesByUser(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	q := db.New(begin(t, pool))

	a := createUser(t, q, "a@test.example", "USD")
	b := createUser(t, q, "b@test.example", "USD")

	// Above JS's Number.MAX_SAFE_INTEGER (2^53 - 1): must survive exactly.
	const big = int64(9_007_199_254_740_993)
	at := time.Now().Truncate(time.Microsecond)
	move(t, q, a, "USD", "in", "Top up", big, at)
	move(t, q, b, "USD", "in", "Top up", 100, at)

	rows, err := q.ListTransactions(ctx, db.ListTransactionsParams{UserID: a.id, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	// Only a's main account: not b's row, not the master account's leg.
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1: %+v", len(rows), rows)
	}
	if r := rows[0]; r.AmountMinor != big || r.Currency != "USD" || r.MinorUnit != 2 || !r.CreatedAt.Equal(at) {
		t.Errorf("round trip = %+v", r)
	}
}

// Paging by (created_at, id) cursor visits every row once, newest first,
// including rows that share a timestamp across a page break, and the
// optional filters narrow it.
func TestListTransactionsPaging(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	tx := begin(t, pool)
	q := db.New(tx)
	u := createUser(t, q, "paging@test.example", "IDR")
	fund(t, tx, u.main)

	base := time.Now().Truncate(time.Microsecond)
	for i := range 7 {
		// Rows 2, 3 and 4 share one moment.
		at := base.Add(-time.Duration(min(i, 2)+max(i-4, 0)) * time.Minute)
		name := fmt.Sprintf("Shop %d", i)
		if i == 6 {
			name = "50% off_sale"
		}
		kind := "out"
		if i%3 == 0 {
			kind = "in"
		}
		move(t, q, u, "IDR", kind, name, 100, at)
	}
	all, err := q.ListTransactions(ctx, db.ListTransactionsParams{UserID: u.id, Limit: 100})
	if err != nil || len(all) != 7 {
		t.Fatalf("all: %d rows, %v", len(all), err)
	}

	var paged []string
	params := db.ListTransactionsParams{UserID: u.id, Limit: 3}
	for {
		rows, err := q.ListTransactions(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			paged = append(paged, r.ID)
		}
		if len(rows) < 3 {
			break
		}
		last := rows[len(rows)-1]
		params.BeforeCreatedAt, params.BeforeID = &last.CreatedAt, &last.ID
	}
	if len(paged) != len(all) {
		t.Fatalf("paged %d rows, want %d", len(paged), len(all))
	}
	for i := range all {
		if paged[i] != all[i].ID {
			t.Errorf("row %d = %s, want %s", i, paged[i], all[i].ID)
		}
		if i > 0 && (all[i].CreatedAt.After(all[i-1].CreatedAt) ||
			(all[i].CreatedAt.Equal(all[i-1].CreatedAt) && all[i].ID > all[i-1].ID)) {
			t.Errorf("row %d is not older than row %d", i, i-1)
		}
	}

	in := "in"
	rows, err := q.ListTransactions(ctx, db.ListTransactionsParams{UserID: u.id, Limit: 100, Kind: &in})
	if err != nil || len(rows) != 3 {
		t.Errorf("kind=in: %d rows, want 3 (%v)", len(rows), err)
	}
	// Wildcards in the search text are escaped by the handler; here the
	// escaped pattern must match only the literal text.
	for pattern, want := range map[string]int{`%50\% OFF\_%`: 1, `%50\%\_%`: 0, `%shop%`: 6} {
		rows, err := q.SearchTransactions(ctx, db.SearchTransactionsParams{UserID: u.id, Limit: 100, NamePattern: pattern})
		if err != nil || len(rows) != want {
			t.Errorf("pattern %q: %d rows, want %d (%v)", pattern, len(rows), want, err)
		}
	}
}

// A user with main accounts in two currencies gets one list across both,
// newest first, paged without gaps or repeats: each account is read in
// order separately (LATERAL), then merged. Searching pages the same way.
func TestListTransactionsAcrossMainAccounts(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	q := db.New(begin(t, pool))
	u := createUser(t, q, "two-mains@test.example", "IDR")
	usd, err := q.UpsertAccount(ctx, db.UpsertAccountParams{UserID: u.id, Kind: "main", Currency: "USD"})
	if err != nil {
		t.Fatal(err)
	}

	base := time.Now().Truncate(time.Microsecond)
	var want []string // newest first
	for i := range 10 {
		acct, cur := u, "IDR"
		if i%3 == 1 {
			acct, cur = testUser{id: u.id, main: usd}, "USD"
		}
		name := fmt.Sprintf("Shop %d", i)
		if i%2 == 0 {
			name = fmt.Sprintf("Kopi %d", i)
		}
		move(t, q, acct, cur, "in", name, 100, base.Add(-time.Duration(i)*time.Minute))
		want = append(want, name)
	}

	page := func(search string) []string {
		var names []string
		var before *time.Time
		var beforeID *string
		for {
			var rows []db.ListTransactionsRow
			if search == "" {
				rows, err = q.ListTransactions(ctx, db.ListTransactionsParams{UserID: u.id, Limit: 4, BeforeCreatedAt: before, BeforeID: beforeID})
			} else {
				var found []db.SearchTransactionsRow
				found, err = q.SearchTransactions(ctx, db.SearchTransactionsParams{UserID: u.id, Limit: 2, BeforeCreatedAt: before,
					BeforeID: beforeID, NamePattern: search})
				for _, r := range found {
					rows = append(rows, db.ListTransactionsRow(r))
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range rows {
				names = append(names, r.Name)
			}
			if len(rows) == 0 {
				return names
			}
			last := rows[len(rows)-1]
			before, beforeID = &last.CreatedAt, &last.ID
		}
	}
	if got := page(""); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("list = %v\nwant   %v", got, want)
	}
	if got := page("%kopi%"); fmt.Sprint(got) != "[Kopi 0 Kopi 2 Kopi 4 Kopi 6 Kopi 8]" {
		t.Errorf("search = %v, want every Kopi row newest first across both accounts", got)
	}
}

func TestConstraints(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()

	// posting inserts one leg of a fresh 100 IDR entry.
	posting := func(q *db.Queries, p db.InsertPostingParams) error {
		if p.EntryID == "" {
			id, err := q.InsertJournalEntry(ctx, db.InsertJournalEntryParams{Kind: EntryTopUp, Currency: "IDR", AmountMinor: 100, CreatedAt: time.Now()})
			if err != nil {
				return err
			}
			p.EntryID = id
		}
		p.Name, p.Description, p.CreatedAt = "x", "x", time.Now()
		_, err := q.InsertPosting(ctx, p)
		return err
	}

	// Each case gets a fresh user and transaction, with the balance check
	// run per statement instead of at commit; the case must fail.
	tests := []struct {
		name string
		run  func(q *db.Queries, tx pgx.Tx, u testUser) error
	}{
		{"one-legged entry", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			return posting(q, db.InsertPostingParams{AccountID: u.main, Kind: "in", AmountMinor: 100, Currency: "IDR"})
		}},
		{"legs don't match the entry's amount", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			master, _ := q.UpsertMasterAccount(ctx, "IDR")
			id, _ := q.InsertJournalEntry(ctx, db.InsertJournalEntryParams{Kind: EntryTopUp, Currency: "IDR", AmountMinor: 50, CreatedAt: time.Now()})
			// Defer the check so both legs are in before it runs.
			tx.Exec(ctx, "SET CONSTRAINTS transactions_entry_balanced DEFERRED")
			posting(q, db.InsertPostingParams{EntryID: id, AccountID: master, Kind: "out", AmountMinor: -100, Currency: "IDR"})
			posting(q, db.InsertPostingParams{EntryID: id, AccountID: u.main, Kind: "in", AmountMinor: 100, Currency: "IDR"})
			_, err := tx.Exec(ctx, "SET CONSTRAINTS transactions_entry_balanced IMMEDIATE")
			return err
		}},
		{"money in with negative amount", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			return posting(q, db.InsertPostingParams{AccountID: u.main, Kind: "in", AmountMinor: -100, Currency: "IDR"})
		}},
		{"money out with positive amount", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			return posting(q, db.InsertPostingParams{AccountID: u.main, Kind: "out", AmountMinor: 100, Currency: "IDR"})
		}},
		{"zero amount", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			return posting(q, db.InsertPostingParams{AccountID: u.main, Kind: "in", AmountMinor: 0, Currency: "IDR"})
		}},
		{"unknown kind", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			return posting(q, db.InsertPostingParams{AccountID: u.main, Kind: "cashback", AmountMinor: 100, Currency: "IDR"})
		}},
		{"currency differs from account", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			return posting(q, db.InsertPostingParams{AccountID: u.main, Kind: "in", AmountMinor: 100, Currency: "USD"})
		}},
		{"unknown entry kind", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			_, err := q.InsertJournalEntry(ctx, db.InsertJournalEntryParams{Kind: "payment", Currency: "IDR", AmountMinor: 100, CreatedAt: time.Now()})
			return err
		}},
		{"negative user balance", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			_, err := q.AddToBalance(ctx, db.AddToBalanceParams{ID: u.main, DeltaMinor: -1})
			return err
		}},
		{"duplicate account", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			// UpsertAccount would return the existing row; a plain insert must fail.
			_, err := tx.Exec(ctx, "INSERT INTO accounts (user_id, kind, currency) VALUES ($1, 'main', 'IDR')", u.id)
			return err
		}},
		{"second master account", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			q.UpsertMasterAccount(ctx, "IDR")
			_, err := tx.Exec(ctx, "INSERT INTO accounts (kind, currency) VALUES ('master', 'IDR')")
			return err
		}},
		{"master account owned by a user", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			_, err := tx.Exec(ctx, "INSERT INTO accounts (user_id, kind, currency) VALUES ($1, 'master', 'USD')", u.id)
			return err
		}},
		{"uppercase email", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			_, err := q.UpsertUser(ctx, db.UpsertUserParams{Email: "Upper@test.example", Name: "x"})
			return err
		}},
		{"malformed wallet id", func(q *db.Queries, tx pgx.Tx, u testUser) error {
			w := "12345"
			_, err := q.UpsertUser(ctx, db.UpsertUserParams{Email: "wallet@test.example", Name: "x", WalletID: &w})
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx := begin(t, pool)
			if _, err := tx.Exec(ctx, "SET CONSTRAINTS transactions_entry_balanced IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			q := db.New(tx)
			u := createUser(t, q, "d@test.example", "IDR")
			if err := tt.run(q, tx, u); err == nil {
				t.Error("succeeded, want constraint violation")
			}
		})
	}
}
