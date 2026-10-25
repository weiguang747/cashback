package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"cashback/server/internal/db"
)

// ErrSelfTransfer: the sender and the recipient are the same account.
var ErrSelfTransfer = errors.New("can't transfer to yourself")

type TransferParams struct {
	SenderID           string
	SenderAccountID    string // the sender's main account
	RecipientAccountID string // the recipient's main account, same currency
	Currency           string
	AmountMinor        int64 // positive
	// Shown in each side's history as the other party.
	SenderName, RecipientName string
	IdempotencyKey            string
	// Now is when the transfer happens; zero means the database's clock.
	// The seed and tests set it.
	Now time.Time
}

type TransferResult struct {
	// The sender's posting (money out).
	Transaction  db.InsertPostingRow
	BalanceMinor int64 // the sender's balance after the transfer
	// Replayed is true when the key had already transferred and nothing new
	// moved (Redis lost the key; the database caught the retry).
	Replayed bool
}

// Transfer moves money from one user's main account to another's as one
// journal entry, in one database transaction.
//
// The unique (account_id, idempotency_key) constraint on the sender's
// posting means a key can only ever transfer once, even if the Redis
// idempotency layer is bypassed.
func Transfer(ctx context.Context, pool *pgxpool.Pool, p TransferParams) (TransferResult, error) {
	if p.SenderAccountID == p.RecipientAccountID {
		return TransferResult{}, ErrSelfTransfer
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return TransferResult{}, err
	}
	defer tx.Rollback(ctx)

	key := p.IdempotencyKey
	res, err := post(ctx, db.New(tx), entry{
		kind:        EntryTransfer,
		currency:    p.Currency,
		amount:      p.AmountMinor,
		initiatedBy: &p.SenderID,
		from:        leg{account: p.SenderAccountID, name: p.RecipientName, description: "Transfer"},
		to:          leg{account: p.RecipientAccountID, name: p.SenderName, description: "Transfer"},
		key:         &key,
		at:          p.Now,
	})
	if isIdempotencyConflict(err) {
		// Undo this attempt and return what the key already transferred.
		tx.Rollback(ctx)
		return replay(ctx, pool, p)
	}
	if err != nil {
		return TransferResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return TransferResult{}, fmt.Errorf("commit transfer: %w", err)
	}
	return TransferResult{Transaction: res.out, BalanceMinor: res.fromBalance}, nil
}

// replay returns the transfer an idempotency key already made, with the
// sender's current balance.
func replay(ctx context.Context, pool *pgxpool.Pool, p TransferParams) (TransferResult, error) {
	q := db.New(pool)
	key := p.IdempotencyKey
	row, err := q.GetPostingByIdempotencyKey(ctx, db.GetPostingByIdempotencyKeyParams{AccountID: p.SenderAccountID, IdempotencyKey: &key})
	if err != nil {
		return TransferResult{}, fmt.Errorf("read earlier transfer: %w", err)
	}
	if row.AmountMinor != -p.AmountMinor || row.CounterpartyAccountID != p.RecipientAccountID {
		return TransferResult{}, ErrKeyReused
	}
	balance, err := q.GetAccountBalance(ctx, p.SenderAccountID)
	if err != nil {
		return TransferResult{}, fmt.Errorf("read balance: %w", err)
	}
	return TransferResult{
		Transaction: db.InsertPostingRow{
			ID: row.ID, Name: row.Name, Description: row.Description, Kind: row.Kind,
			AmountMinor: row.AmountMinor, Currency: row.Currency, MinorUnit: row.MinorUnit, CreatedAt: row.CreatedAt,
		},
		BalanceMinor: balance,
		Replayed:     true,
	}, nil
}
