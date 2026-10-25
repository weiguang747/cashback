package database

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"cashback/server/internal/db"
)

var userSeq atomic.Int64

// fundedUser commits a user whose IDR main account was topped up with
// balanceMinor (if any), and removes everything it created when the test
// ends: its journal entries (both legs), its account and the user, then
// resyncs the master account. Money operations commit their own database
// transactions, so these tests can't run inside a rolled-back one.
func fundedUser(t *testing.T, pool *pgxpool.Pool, balanceMinor int64) testUser {
	t.Helper()
	ctx := context.Background()
	q := db.New(pool)
	u := createUser(t, q, fmt.Sprintf("ledger-%d-%d@test.example", time.Now().UnixNano(), userSeq.Add(1)), "IDR")
	t.Cleanup(func() {
		pool.Exec(ctx, `
			WITH entries AS (SELECT entry_id FROM transactions WHERE account_id = $1),
			     gone AS (DELETE FROM transactions WHERE entry_id IN (SELECT entry_id FROM entries))
			DELETE FROM journal_entries WHERE id IN (SELECT entry_id FROM entries)`, u.main)
		pool.Exec(ctx, "DELETE FROM accounts WHERE user_id = $1", u.id)
		pool.Exec(ctx, "DELETE FROM users WHERE id = $1", u.id)
		if master, err := q.UpsertMasterAccount(ctx, "IDR"); err == nil {
			q.SyncAccountBalance(ctx, master)
		}
	})
	if balanceMinor > 0 {
		if _, err := TopUp(ctx, pool, MasterParams{UserID: u.id, UserName: "Test", Currency: "IDR", AmountMinor: balanceMinor}); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func balanceOf(t *testing.T, pool *pgxpool.Pool, accountID string) int64 {
	t.Helper()
	b, err := db.New(pool).GetAccountBalance(context.Background(), accountID)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// assertLedger checks every double-entry invariant across the database.
func assertLedger(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	problems, err := LedgerProblems(context.Background(), db.New(pool))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func transferParams(from, to testUser, amount int64, key string) TransferParams {
	return TransferParams{
		SenderID: from.id, SenderAccountID: from.main, RecipientAccountID: to.main, Currency: "IDR",
		AmountMinor: amount, SenderName: "Sender", RecipientName: "Recipient", IdempotencyKey: key,
	}
}

func TestTransferMovesMoneyBetweenUsers(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	a := fundedUser(t, pool, 1_000)
	b := fundedUser(t, pool, 0)

	res, err := Transfer(ctx, pool, transferParams(a, b, 300, "move-1"))
	if err != nil {
		t.Fatal(err)
	}
	if res.BalanceMinor != 700 || res.Replayed {
		t.Errorf("result = %+v, want balance 700, not replayed", res)
	}
	if tx := res.Transaction; tx.AmountMinor != -300 || tx.Kind != "out" || tx.Name != "Recipient" || tx.MinorUnit != 2 {
		t.Errorf("sender posting = %+v", tx)
	}
	if got := balanceOf(t, pool, b.main); got != 300 {
		t.Errorf("recipient balance = %d, want 300", got)
	}
	rows, err := db.New(pool).ListTransactions(ctx, db.ListTransactionsParams{UserID: b.id, Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].Name != "Sender" || rows[0].AmountMinor != 300 {
		t.Errorf("recipient history = %+v, %v", rows, err)
	}
	assertLedger(t, pool)
}

func TestTransferRefusals(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	a := fundedUser(t, pool, 100)
	b := fundedUser(t, pool, 0)

	if _, err := Transfer(ctx, pool, transferParams(a, b, 101, "too-much-1")); !errors.Is(err, ErrInsufficientFunds) {
		t.Errorf("over balance = %v, want ErrInsufficientFunds", err)
	}
	if _, err := Transfer(ctx, pool, transferParams(a, a, 10, "self-1")); !errors.Is(err, ErrSelfTransfer) {
		t.Errorf("to self = %v, want ErrSelfTransfer", err)
	}
	if a, b := balanceOf(t, pool, a.main), balanceOf(t, pool, b.main); a != 100 || b != 0 {
		t.Errorf("balances = %d, %d; want 100, 0 (nothing moved)", a, b)
	}
	assertLedger(t, pool)
}

// Ten transfers of 30 race against a balance of 100: exactly three
// succeed, the rest are declined, and the balance never goes below zero.
func TestTransferConcurrentNeverOverdraws(t *testing.T) {
	pool := openTestDB(t)
	a := fundedUser(t, pool, 100)
	b := fundedUser(t, pool, 0)

	var wg sync.WaitGroup
	var sent, declined atomic.Int32
	for i := range 10 {
		wg.Go(func() {
			_, err := Transfer(context.Background(), pool, transferParams(a, b, 30, fmt.Sprintf("drain-%d", i)))
			switch {
			case err == nil:
				sent.Add(1)
			case errors.Is(err, ErrInsufficientFunds):
				declined.Add(1)
			default:
				t.Errorf("transfer %d: %v", i, err)
			}
		})
	}
	wg.Wait()

	if sent.Load() != 3 || declined.Load() != 7 {
		t.Errorf("sent %d, declined %d; want 3 and 7", sent.Load(), declined.Load())
	}
	if a, b := balanceOf(t, pool, a.main), balanceOf(t, pool, b.main); a != 10 || b != 90 {
		t.Errorf("balances = %d, %d; want 10, 90", a, b)
	}
	assertLedger(t, pool)
}

// Transfers both ways between two users at once lock the accounts in the
// same order, so none deadlocks and no money is created or lost.
func TestTransferBothWaysDoesNotDeadlock(t *testing.T) {
	pool := openTestDB(t)
	a := fundedUser(t, pool, 10_000)
	b := fundedUser(t, pool, 10_000)

	var wg sync.WaitGroup
	for i := range 40 {
		from, to := a, b
		if i%2 == 1 {
			from, to = b, a
		}
		wg.Go(func() {
			if _, err := Transfer(context.Background(), pool, transferParams(from, to, int64(1+i), fmt.Sprintf("both-ways-%d", i))); err != nil {
				t.Errorf("transfer %d: %v", i, err)
			}
		})
	}
	wg.Wait()

	if total := balanceOf(t, pool, a.main) + balanceOf(t, pool, b.main); total != 20_000 {
		t.Errorf("a + b = %d, want 20000", total)
	}
	assertLedger(t, pool)
}

// Without Redis, the unique key still stops a retry from transferring
// twice, including identical requests racing each other.
func TestTransferIdempotencyBackstop(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	a := fundedUser(t, pool, 1_000)
	b := fundedUser(t, pool, 0)
	c := fundedUser(t, pool, 0)
	p := transferParams(a, b, 300, "same-key-1")

	var wg sync.WaitGroup
	results := make([]TransferResult, 5)
	errs := make([]error, 5)
	for i := range 5 {
		wg.Go(func() { results[i], errs[i] = Transfer(ctx, pool, p) })
	}
	wg.Wait()

	fresh := 0
	for i, err := range errs {
		if err != nil {
			t.Fatalf("transfer %d: %v", i, err)
		}
		if !results[i].Replayed {
			fresh++
		}
		if results[i].Transaction.ID != results[0].Transaction.ID {
			t.Errorf("transfer %d returned %s, want %s", i, results[i].Transaction.ID, results[0].Transaction.ID)
		}
	}
	if fresh != 1 {
		t.Errorf("%d transfers moved money, want exactly 1", fresh)
	}
	if got := balanceOf(t, pool, a.main); got != 700 {
		t.Errorf("balance = %d, want 700 (one debit)", got)
	}

	// The same key for a different amount or recipient is refused, not replayed.
	for _, reused := range []TransferParams{transferParams(a, b, 500, p.IdempotencyKey), transferParams(a, c, 300, p.IdempotencyKey)} {
		if _, err := Transfer(ctx, pool, reused); !errors.Is(err, ErrKeyReused) {
			t.Errorf("reused key = %v, want ErrKeyReused", err)
		}
	}
	if got := balanceOf(t, pool, a.main); got != 700 {
		t.Errorf("balance = %d after refused reuses, want 700", got)
	}
	assertLedger(t, pool)
}

func TestTopUpAndWithdraw(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	u := fundedUser(t, pool, 0)
	p := MasterParams{UserID: u.id, UserName: "Test", Currency: "IDR", AmountMinor: 500}

	res, err := TopUp(ctx, pool, p)
	if err != nil || res.BalanceMinor != 500 || res.Transaction.Kind != "in" || res.Transaction.Name != "Top up" {
		t.Fatalf("top up = %+v, %v", res, err)
	}
	p.AmountMinor = 200
	res, err = Withdraw(ctx, pool, p)
	if err != nil || res.BalanceMinor != 300 || res.Transaction.AmountMinor != -200 {
		t.Fatalf("withdraw = %+v, %v", res, err)
	}
	p.AmountMinor = 301
	if _, err := Withdraw(ctx, pool, p); !errors.Is(err, ErrInsufficientFunds) {
		t.Errorf("withdraw over balance = %v, want ErrInsufficientFunds", err)
	}
	if got := balanceOf(t, pool, u.main); got != 300 {
		t.Errorf("balance = %d, want 300", got)
	}
	assertLedger(t, pool)
}

// A database transaction that writes only one leg of an entry can't commit.
func TestUnbalancedEntryCannotCommit(t *testing.T) {
	pool := openTestDB(t)
	ctx := context.Background()
	u := fundedUser(t, pool, 0)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)
	id, err := q.InsertJournalEntry(ctx, db.InsertJournalEntryParams{Kind: EntryTopUp, Currency: "IDR", AmountMinor: 100, CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.AddToBalance(ctx, db.AddToBalanceParams{ID: u.main, DeltaMinor: 100}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.InsertPosting(ctx, db.InsertPostingParams{EntryID: id, AccountID: u.main, Name: "x", Description: "x",
		Kind: "in", AmountMinor: 100, Currency: "IDR", CreatedAt: time.Now()}); err != nil {
		t.Fatalf("insert = %v; the check should wait for commit", err)
	}
	var pgErr *pgconn.PgError
	if err := tx.Commit(ctx); !errors.As(err, &pgErr) || pgErr.ConstraintName != "transactions_entry_balanced" {
		t.Fatalf("commit = %v, want transactions_entry_balanced violation", err)
	}
	if got := balanceOf(t, pool, u.main); got != 0 {
		t.Errorf("balance = %d, want 0", got)
	}
}
