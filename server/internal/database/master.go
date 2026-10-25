package database

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"cashback/server/internal/db"
)

// MasterParams is money entering or leaving the system for one user,
// through the currency's master account.
type MasterParams struct {
	UserID      string
	UserName    string // names the master account's side of the entry
	Currency    string
	AmountMinor int64 // positive
	// At is when it happened; zero means the database's clock. The seed
	// backdates opening balances with it.
	At time.Time
}

type MasterResult struct {
	Transaction  db.InsertPostingRow // the user's posting
	BalanceMinor int64               // the user's balance after
}

// TopUp moves money from the master account into the user's main account
// (created if they have none in the currency): money entering the system.
func TopUp(ctx context.Context, pool *pgxpool.Pool, p MasterParams) (MasterResult, error) {
	return withMaster(ctx, pool, p, func(master, main string) entry {
		return entry{
			kind: EntryTopUp, currency: p.Currency, amount: p.AmountMinor, at: p.At,
			from: leg{account: master, name: p.UserName, description: "Top up", master: true},
			to:   leg{account: main, name: "Top up", description: "Top up"},
		}
	})
}

// Withdraw moves money from the user's main account to the master account:
// money leaving the system. It can't take more than the balance
// (ErrInsufficientFunds).
func Withdraw(ctx context.Context, pool *pgxpool.Pool, p MasterParams) (MasterResult, error) {
	return withMaster(ctx, pool, p, func(master, main string) entry {
		return entry{
			kind: EntryWithdrawal, currency: p.Currency, amount: p.AmountMinor, at: p.At,
			from: leg{account: main, name: "Withdrawal", description: "Withdrawal"},
			to:   leg{account: master, name: p.UserName, description: "Withdrawal", master: true},
		}
	})
}

func withMaster(ctx context.Context, pool *pgxpool.Pool, p MasterParams, build func(master, main string) entry) (MasterResult, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return MasterResult{}, err
	}
	defer tx.Rollback(ctx)
	q := db.New(tx)

	// Both upserts lock their row (ON CONFLICT DO UPDATE): always master
	// first, then the user's account. Transfers never touch master, so this
	// can't form a cycle with them.
	master, err := q.UpsertMasterAccount(ctx, p.Currency)
	if err != nil {
		return MasterResult{}, fmt.Errorf("master account: %w", err)
	}
	main, err := q.UpsertAccount(ctx, db.UpsertAccountParams{UserID: p.UserID, Kind: "main", Currency: p.Currency})
	if err != nil {
		return MasterResult{}, fmt.Errorf("main account: %w", err)
	}
	e := build(master, main)
	res, err := post(ctx, q, e)
	if err != nil {
		return MasterResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return MasterResult{}, fmt.Errorf("commit: %w", err)
	}
	if e.from.master {
		return MasterResult{Transaction: res.in, BalanceMinor: res.toBalance}, nil
	}
	return MasterResult{Transaction: res.out, BalanceMinor: res.fromBalance}, nil
}
