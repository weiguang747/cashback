// Command ledger moves money into and out of the system for operators, and
// checks the books.
//
//	DATABASE_URL=postgres://... go run ./cmd/ledger topup --email sarah@example.com --amount 500000 [--currency IDR]
//	DATABASE_URL=postgres://... go run ./cmd/ledger withdraw --email sarah@example.com --amount 100000 [--currency IDR]
//	DATABASE_URL=postgres://... go run ./cmd/ledger check
//
// Money enters and leaves only through the currency's master account: a
// top up moves it from master to the user's main account, a withdrawal
// back. Amounts are in major units (rupiah), parsed exactly.
//
// check verifies double-entry across the whole database (stored balances,
// every journal entry, every currency summing to zero) and exits 1 on any
// problem.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cashback/server/internal/database"
	"cashback/server/internal/db"
	"cashback/server/internal/money"
)

const usage = `usage:
  ledger topup --email EMAIL --amount AMOUNT [--currency IDR]      master account → user
  ledger withdraw --email EMAIL --amount AMOUNT [--currency IDR]   user → master account
  ledger check                                                     verify double-entry; exit 1 on any problem`

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		log.Fatal(usage)
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		log.Fatal("DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := database.Open(ctx, url)
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()

	switch os.Args[1] {
	case "topup":
		err = move(ctx, pool, os.Args[2:], database.TopUp, "topped up")
	case "withdraw":
		err = move(ctx, pool, os.Args[2:], database.Withdraw, "withdrew")
	case "check":
		err = check(ctx, pool)
	default:
		log.Fatal(usage)
	}
	if err != nil {
		log.Fatal(err)
	}
}

type operation func(context.Context, *pgxpool.Pool, database.MasterParams) (database.MasterResult, error)

func move(ctx context.Context, pool *pgxpool.Pool, args []string, op operation, done string) error {
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	email := fs.String("email", "", "the user's email")
	amount := fs.String("amount", "", "amount in major units, e.g. 500000")
	currency := fs.String("currency", "IDR", "ISO 4217 currency code")
	fs.Parse(args)
	if *email == "" || *amount == "" {
		return errors.New(usage)
	}

	q := db.New(pool)
	user, err := q.GetUserByEmail(ctx, *email)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("no user with email %s", *email)
	}
	if err != nil {
		return err
	}
	var exponent int
	if err := pool.QueryRow(ctx, "SELECT minor_unit FROM currencies WHERE code = $1", *currency).Scan(&exponent); err != nil {
		return fmt.Errorf("currency %s: %w", *currency, err)
	}
	minor, err := money.Parse(*amount, exponent)
	if err != nil {
		return fmt.Errorf("amount: %w", err)
	}

	res, err := op(ctx, pool, database.MasterParams{UserID: user.ID, UserName: user.Name, Currency: *currency, AmountMinor: minor})
	if errors.Is(err, database.ErrInsufficientFunds) {
		return fmt.Errorf("%s has less than %s %s", *email, *amount, *currency)
	}
	if err != nil {
		return err
	}
	m := func(v int64) string { return money.Money{Minor: v, Currency: *currency, Exponent: exponent}.Decimal() }
	fmt.Printf("%s %s %s for %s; balance now %s\n", done, m(minor), *currency, *email, m(res.BalanceMinor))
	return nil
}

func check(ctx context.Context, pool *pgxpool.Pool) error {
	q := db.New(pool)
	problems, err := database.LedgerProblems(ctx, q)
	if err != nil {
		return err
	}
	for _, p := range problems {
		fmt.Println(p)
	}
	if len(problems) > 0 {
		os.Exit(1)
	}
	totals, err := q.LedgerTotals(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("ledger balanced: %d currencies, every entry and account checks out\n", len(totals))
	return nil
}
