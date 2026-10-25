package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"cashback/server/internal/db"
)

var (
	// ErrInsufficientFunds: the account balance is lower than the amount.
	ErrInsufficientFunds = errors.New("insufficient funds")
	// ErrKeyReused: the idempotency key already moved money for a different request.
	ErrKeyReused = errors.New("idempotency key already used for a different transfer")
)

// Journal entry kinds (journal_entries.kind).
const (
	EntryTransfer   = "transfer"
	EntryTopUp      = "top_up"
	EntryWithdrawal = "withdrawal"
)

// leg is one side of a journal entry.
type leg struct {
	account     string
	name        string // shown in the account's history: the other party
	description string
	// master marks the master account, the only one allowed below zero.
	// Any other account is debited with the conditional DebitAccount.
	master bool
}

// entry is one movement of money: amount out of from and into to.
type entry struct {
	kind        string
	currency    string
	amount      int64 // positive
	initiatedBy *string
	from, to    leg
	// key is the client's Idempotency-Key, stored on from's posting.
	key *string
	// at is when it happened; zero means the database's clock.
	at time.Time
}

// posted is what post wrote: both postings and both balances after.
type posted struct {
	out, in                db.InsertPostingRow
	fromBalance, toBalance int64
}

// post writes one balanced journal entry inside the caller's database
// transaction: the entry, both balance changes and both postings, so every
// stored balance keeps equalling the sum of its transactions and every
// entry sums to zero (transactions_entry_balanced checks that at commit).
//
// Balances change in ascending account-id order, whichever way the money
// goes, so two entries between the same accounts (A→B and B→A) lock them
// in the same order and can't deadlock. Every money operation goes through
// here to keep that true.
//
// The debit is conditional, so it refuses to overdraw (ErrInsufficientFunds),
// and its row lock makes concurrent debits of one account run in turn.
func post(ctx context.Context, q *db.Queries, e entry) (posted, error) {
	var p posted
	var dbNow time.Time
	apply := func(l leg, delta int64) (int64, error) {
		if delta < 0 && !l.master {
			row, err := q.DebitAccount(ctx, db.DebitAccountParams{ID: l.account, AmountMinor: -delta})
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, ErrInsufficientFunds
			}
			dbNow = row.At
			return row.BalanceMinor, err
		}
		row, err := q.AddToBalance(ctx, db.AddToBalanceParams{ID: l.account, DeltaMinor: delta})
		dbNow = row.At
		return row.BalanceMinor, err
	}
	var err error
	if e.from.account < e.to.account {
		if p.fromBalance, err = apply(e.from, -e.amount); err == nil {
			p.toBalance, err = apply(e.to, e.amount)
		}
	} else {
		if p.toBalance, err = apply(e.to, e.amount); err == nil {
			p.fromBalance, err = apply(e.from, -e.amount)
		}
	}
	if errors.Is(err, ErrInsufficientFunds) {
		return posted{}, err
	}
	if err != nil {
		return posted{}, fmt.Errorf("update balance: %w", err)
	}

	at := e.at
	if at.IsZero() {
		at = dbNow
	}
	entryID, err := q.InsertJournalEntry(ctx, db.InsertJournalEntryParams{
		Kind: e.kind, Currency: e.currency, AmountMinor: e.amount, InitiatedBy: e.initiatedBy, CreatedAt: at,
	})
	if err != nil {
		return posted{}, fmt.Errorf("insert journal entry: %w", err)
	}
	p.out, err = q.InsertPosting(ctx, db.InsertPostingParams{
		EntryID: entryID, AccountID: e.from.account, Name: e.from.name, Description: e.from.description,
		Kind: "out", AmountMinor: -e.amount, Currency: e.currency, CreatedAt: at, IdempotencyKey: e.key,
	})
	if err != nil {
		// May be an idempotency conflict; callers check with isIdempotencyConflict.
		return posted{}, fmt.Errorf("insert posting: %w", err)
	}
	p.in, err = q.InsertPosting(ctx, db.InsertPostingParams{
		EntryID: entryID, AccountID: e.to.account, Name: e.to.name, Description: e.to.description,
		Kind: "in", AmountMinor: e.amount, Currency: e.currency, CreatedAt: at,
	})
	if err != nil {
		return posted{}, fmt.Errorf("insert posting: %w", err)
	}
	return p, nil
}

func isIdempotencyConflict(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "transactions_account_idempotency_key"
}

// LedgerProblems lists everything that breaks double-entry: stored
// balances that differ from their transactions, entries that aren't two
// postings summing to zero, and currencies whose balances don't sum to
// zero. Empty means the ledger is sound.
func LedgerProblems(ctx context.Context, q *db.Queries) ([]string, error) {
	var problems []string
	drift, err := q.ReconcileAccounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("reconcile accounts: %w", err)
	}
	for _, d := range drift {
		problems = append(problems, fmt.Sprintf("account %s: stored balance %d, transactions sum to %d", d.ID, d.BalanceMinor, d.LedgerMinor))
	}
	entries, err := q.ReconcileEntries(ctx)
	if err != nil {
		return nil, fmt.Errorf("reconcile entries: %w", err)
	}
	for _, e := range entries {
		problems = append(problems, fmt.Sprintf("journal entry %s: %d postings summing to %d", e.ID, e.Postings, e.TotalMinor))
	}
	totals, err := q.LedgerTotals(ctx)
	if err != nil {
		return nil, fmt.Errorf("ledger totals: %w", err)
	}
	for _, t := range totals {
		if t.TotalMinor != 0 {
			problems = append(problems, fmt.Sprintf("%s: balances sum to %d, want 0", t.Currency, t.TotalMinor))
		}
	}
	return problems, nil
}
