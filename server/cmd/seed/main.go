// Command seed fills the database with demo users, their accounts, and
// history placed relative to "today", so the demo always shows recent
// activity. Safe to re-run: users and accounts are upserted, and history is
// only added to an empty ledger.
//
//	DATABASE_URL=postgres://... go run ./cmd/seed
//
// Every balance comes from the ledger: opening balances are top-ups from
// the master account, and the history is transfers between the demo users,
// all through the same code the API uses, so every entry is double-entry.
//
// Demo rows live here, not in a migration, so they never reach production.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"cashback/server/internal/database"
	"cashback/server/internal/db"
)

// wib is Western Indonesia Time (UTC+7), where the demo users live.
var wib = time.FixedZone("WIB", 7*60*60)

const currency = "IDR"

type demoUser struct {
	email, name string
	// walletID is fixed so the demo can type it in on a simulator without a camera.
	walletID string
	// openingMinor is topped up from the master account 30 days ago (sen:
	// rupiah × 100). Zero means none.
	openingMinor int64
}

var demoUsers = []demoUser{
	// A brand-new user: empty balance and no history.
	{email: "andi@example.com", name: "Andi Pratama", walletID: "8100000001"},
	{email: "sarah@example.com", name: "Sarah Wijaya", walletID: "8100000002", openingMinor: 350_000_000},
	{email: "budi@example.com", name: "Budi Santoso", walletID: "8100000003", openingMinor: 150_000_000},
}

type demoTransfer struct {
	from, to              string // emails
	amountMinor           int64
	daysAgo, hour, minute int
}

var demoTransfers = []demoTransfer{
	{"budi@example.com", "sarah@example.com", 3_500_000, 5, 8, 35},
	{"sarah@example.com", "budi@example.com", 12_000_000, 4, 14, 40},
	{"sarah@example.com", "budi@example.com", 8_500_000, 3, 8, 15},
}

type seeded struct {
	id, main, name string
}

func main() {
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

	q := db.New(pool)
	users := map[string]seeded{}
	for _, u := range demoUsers {
		walletID := u.walletID
		id, err := q.UpsertUser(ctx, db.UpsertUserParams{Email: u.email, Name: u.name, WalletID: &walletID})
		if err != nil {
			log.Fatalf("seed %s: %v", u.email, err)
		}
		main, err := q.UpsertAccount(ctx, db.UpsertAccountParams{UserID: id, Kind: "main", Currency: currency})
		if err != nil {
			log.Fatalf("seed %s: %v", u.email, err)
		}
		users[u.email] = seeded{id: id, main: main, name: u.name}
	}

	var existing int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM journal_entries").Scan(&existing); err != nil {
		log.Fatal(err)
	}
	if existing > 0 {
		log.Printf("upserted %d users; the ledger already has %d entries, so none were added", len(demoUsers), existing)
		return
	}

	today := time.Now().In(wib)
	at := func(daysAgo, hour, minute int) time.Time {
		day := today.AddDate(0, 0, -daysAgo)
		return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, wib)
	}
	entries := 0
	for _, u := range demoUsers {
		if u.openingMinor == 0 {
			continue
		}
		s := users[u.email]
		if _, err := database.TopUp(ctx, pool, database.MasterParams{
			UserID: s.id, UserName: s.name, Currency: currency, AmountMinor: u.openingMinor, At: at(30, 9, 0),
		}); err != nil {
			log.Fatalf("top up %s: %v", u.email, err)
		}
		entries++
	}
	for i, t := range demoTransfers {
		from, to := users[t.from], users[t.to]
		if _, err := database.Transfer(ctx, pool, database.TransferParams{
			SenderID: from.id, SenderAccountID: from.main, RecipientAccountID: to.main, Currency: currency,
			AmountMinor: t.amountMinor, SenderName: from.name, RecipientName: to.name,
			IdempotencyKey: fmt.Sprintf("seed-transfer-%d", i), Now: at(t.daysAgo, t.hour, t.minute),
		}); err != nil {
			log.Fatalf("transfer %s → %s: %v", t.from, t.to, err)
		}
		entries++
	}
	log.Printf("seeded %d users and %d journal entries", len(demoUsers), entries)
}
