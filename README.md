# Cashback wallet

A demo wallet where users send each other money by scanning a QR code or typing a wallet ID, on a double-entry ledger, built for Indonesian rupiah (IDR) users first. (The name is historical: the app used to have campaign cash back, which was removed.)

| Folder | What |
|---|---|
| [`server/`](server) | Go API (Gin), PostgreSQL 18, Redis 8 |
| [`app/`](app) | Expo / React Native mobile app (runs in Expo Go) |

Contributor and agent guides with more detail: [`AGENTS.md`](AGENTS.md), [`server/AGENTS.md`](server/AGENTS.md), [`app/AGENTS.md`](app/AGENTS.md).

## Quick start

```bash
cd server && docker compose up -d --build          # API :8080, Postgres :5432, Redis :6379
export DATABASE_URL='postgres://cashback:cashback@localhost:5432/cashback?sslmode=disable'
go run ./cmd/seed                                  # demo users, opening balances, a few transfers
go run ./cmd/ledger topup --email andi@example.com --amount 500000   # optional: give Andi money
cd ../app && npx expo start                        # Metro :8081, open in Expo Go
```

Demo users (no password): `andi@example.com` (wallet ID `8100000001`, starts empty), `sarah@example.com` (`8100000002`), `budi@example.com` (`8100000003`). On a simulator, type a wallet ID on the Send screen; scanning a QR code needs a real device.

---

## API

All app endpoints are under `/v1`. Request and response bodies are JSON.

### Conventions

- **Money** is always an object with a decimal string, never a JSON number:
  ```json
  { "value": "-35000.00", "currency": "IDR" }
  ```
  The value has exactly as many decimals as the currency's ISO 4217 minor unit (IDR 2, JPY 0). Negative means money out. Request amounts are always positive; the server applies the sign.
- **Times** are RFC 3339 in UTC, e.g. `"2026-10-13T07:42:00Z"`.
- **Errors** are `{"error": "message for the user", "code": "machine_code"}`. `code` is optional; clients branch on `code` and display `error`.
- **Auth (demo only):** after sign-in, send `X-User-ID: <user uuid>` on every request. There are no passwords or tokens yet. A missing, malformed or unknown id gets `401` `sign in required`.
- **Lists** are newest first and paged by cursor. `limit` is the page size (default 20, at most 100). Each response has `nextCursor`: pass it back as `cursor` for the next page; it is `null` on the last page. Cursors are opaque and stay valid while new rows arrive (no skipped or repeated rows).
- **Users are paid by wallet ID**, a public 10-digit string (`walletId`). The QR code on the app's My QR screen encodes `cashback-wallet:<walletId>`. Other users only ever see a name and a wallet ID; the user `id` is the demo credential and is never shared.
- **Timeouts:** each `/v1` request has 10 s. A request that runs out returns `503` with code `timeout`; for a money-moving request the outcome is unknown, so retry with the same `Idempotency-Key`.
- **Request ids:** every response carries `X-Request-ID` (the client's, if well-formed, or a generated one) for finding the request in the logs.

### Endpoints

| Method | Path | Auth | Idempotency-Key | Purpose |
|---|---|---|---|---|
| `GET` | `/health` | – | – | Liveness check (unversioned, plain `ok`) |
| `POST` | `/v1/auth/sign-in` | – | – | Look up a user by email |
| `GET` | `/v1/accounts` | ✓ | – | The user's balances |
| `GET` | `/v1/transactions` | ✓ | – | Main account activity |
| `GET` | `/v1/users/lookup` | ✓ | – | Who owns a wallet ID |
| `POST` | `/v1/transfers` | ✓ | **required** | Send money to another user |

#### `POST /v1/auth/sign-in`

```json
// request
{ "email": "andi@example.com" }
// 200
{ "user": { "id": "7c0e…", "email": "andi@example.com", "name": "Andi Pratama", "walletId": "8100000001" } }
```

`400` invalid email · `401` `no account for this email`.

#### `GET /v1/accounts`

```json
{
  "accounts": [
    { "id": "…", "kind": "main", "balance": { "value": "12450000.00", "currency": "IDR" } }
  ]
}
```

The master account is never returned.

#### `GET /v1/transactions?limit=20&cursor=…&kind=out&q=budi`

Main account activity. `kind` is `in` or `out`; `name` is the other party ("Budi Santoso", "Top up"). Optional filters: `kind`, and `q` (case-insensitive text in the name, at most 100 characters). Filters apply before paging, so every page holds only matches.

```json
{
  "transactions": [
    {
      "id": "…", "name": "Budi Santoso", "description": "Transfer", "kind": "out",
      "amount": { "value": "-35000.00", "currency": "IDR" },
      "createdAt": "2026-10-13T01:42:00Z"
    }
  ],
  "nextCursor": "MTc5MTg4OTYxNDI3MzU4OF9hM2Y…"
}
```

`400` for a `limit` outside 1–100, an unknown `kind`, or a `q` that's too long; `400` `invalid_cursor` for a cursor the server didn't issue.

#### `GET /v1/users/lookup?walletId=8100000003`

```json
{ "user": { "name": "Budi Santoso", "walletId": "8100000003" } }
```

The wallet ID may contain spaces or dashes (`8100 0000 03`). `400` `invalid_wallet_id` if it isn't 10 digits · `404` `recipient_not_found`.

#### `POST /v1/transfers`

Headers: `X-User-ID`, `Idempotency-Key`.

```json
// request
{ "recipientWalletId": "8100000003", "amount": { "value": "35000", "currency": "IDR" } }
// 201
{
  "transfer": {
    "transaction": { "id": "…", "name": "Budi Santoso", "description": "Transfer", "kind": "out",
                     "amount": { "value": "-35000.00", "currency": "IDR" }, "createdAt": "…" },
    "balance":   { "value": "12415000.00", "currency": "IDR" },
    "recipient": { "name": "Budi Santoso", "walletId": "8100000003" }
  }
}
```

| Status | `code` | When |
|---|---|---|
| 400 | `invalid_idempotency_key` | Header missing or not 8–128 of `[A-Za-z0-9_-]` |
| 400 | `invalid_amount` | Not a positive decimal, too many decimals, or overflow |
| 400 | `invalid_wallet_id` | Recipient wallet ID missing or not 10 digits |
| 400 | – | Malformed body |
| 404 | `recipient_not_found` | No wallet has this ID |
| 409 | `in_progress` | Same key is still being processed |
| 422 | `self_transfer` | The wallet ID is the sender's own |
| 422 | `insufficient_funds` | Balance too low |
| 422 | `unsupported_currency` | Sender or recipient has no account in that currency |
| 422 | `idempotency_key_reused` | Same key, different request |
| 503 | `unavailable` | Idempotency store (Redis) unreachable; nothing was done |
| 503 | `timeout` | Took longer than 10 s; outcome unknown, retry with the same key |

A replayed response carries the header `Idempotent-Replayed: true`.

---

## Database design: a double-entry ledger

PostgreSQL, with every schema change a [goose](https://github.com/pressly/goose) migration in [`server/migrations/`](server/migrations), applied on startup. Before the first release the development migrations were squashed into one, `00001_init.sql`. SQL is hand-written in [`server/queries/`](server/queries) and compiled to typed Go by sqlc.

```mermaid
erDiagram
    currencies ||--o{ accounts : "denominates"
    users ||--o{ accounts : "owns (main)"
    accounts ||--o{ transactions : "postings of"
    journal_entries ||--|{ transactions : "exactly two postings"
    users ||--o{ journal_entries : "initiates (transfers)"

    currencies {
        char3 code PK
        smallint minor_unit
    }
    users {
        uuid id PK
        text email UK
        text name
        text wallet_id UK "10 digits, public"
    }
    accounts {
        uuid id PK
        uuid user_id FK "NULL for master"
        text kind "main or master"
        char3 currency
        bigint balance_minor
    }
    journal_entries {
        uuid id PK
        text kind "transfer, top_up, withdrawal"
        char3 currency
        bigint amount_minor
        uuid initiated_by FK
        timestamptz created_at
    }
    transactions {
        uuid id PK
        uuid entry_id FK
        uuid account_id FK
        text kind "in or out"
        bigint amount_minor
        char3 currency
        text idempotency_key
        timestamptz created_at
    }
```

### Tables

| Table | Role |
|---|---|
| `currencies` | ISO 4217 code and `minor_unit` (decimal places). Reference data, seeded by migration. |
| `users` | Email is unique and lower-case. `wallet_id` is the public id others pay the user by. |
| `accounts` | A balance in one currency: a user's `main` account (one per user and currency), or the currency's single `master` account. |
| `journal_entries` | One movement of money: a `transfer` between users, a `top_up` (master → user) or a `withdrawal` (user → master). |
| `transactions` | The postings. Every entry has exactly two: money out of one account, into another. |

### Design decisions

- **Integer minor units.** All amounts are `BIGINT` columns named `*_minor` (Rp 35.000 is `3500000` sen). No floats, no `NUMERIC`, no Postgres `MONEY` (it depends on locale). Conversion to and from decimal strings happens only at the API edge ([`internal/money`](server/internal/money/money.go)).
- **Every movement is double-entry.** A deferred constraint trigger, `transactions_entry_balanced`, refuses to commit an entry that isn't exactly two postings, in the entry's currency, of its amount, summing to zero. All writes go through one function, `post` in [`ledger.go`](server/internal/database/ledger.go).
- **One master account per currency** is the only door in or out. It's the only account that can go negative: its balance is minus the money users hold, so **every currency's balances sum to zero**. Users can only send money to other users.
- **Stored balances, kept equal to the ledger.** `accounts.balance_minor` must always equal `SUM(transactions.amount_minor)` for that account; every write updates both in one DB transaction.
- **Checked end to end.** `go run ./cmd/ledger check` (and `assertLedger` in tests) verifies stored balances, every entry, and the zero total per currency.
- **No overdraft, without races.** User debits are one conditional statement: `UPDATE accounts SET balance_minor = balance_minor - $amt WHERE id = $id AND balance_minor >= $amt RETURNING …`. A `CHECK (kind = 'master' OR balance_minor >= 0)` backs it up.
- **No deadlocks.** Both balances of an entry change in ascending account-id order, so transfers A→B and B→A at the same moment lock in the same order.
- **Currencies can't mix.** `accounts` has `UNIQUE (id, currency)` and `transactions` references it with a composite foreign key.
- **Idempotency backstop.** `UNIQUE (account_id, idempotency_key)` on the sender's posting (see [Idempotency](#idempotency)).

### How each operation writes

| Operation | Rows written (one DB transaction) |
|---|---|
| Transfer (`POST /v1/transfers`) | `transfer` entry; sender `out` −amount (with idempotency key), recipient `in` +amount |
| Top up (`cmd/ledger topup`, seed) | `top_up` entry; master `out` −amount, user `in` +amount |
| Withdraw (`cmd/ledger withdraw`) | `withdrawal` entry; user `out` −amount (conditional), master `in` +amount |

---

## Server deep dives

### Idempotency

`POST /v1/transfers` requires an `Idempotency-Key` header (8–128 of `[A-Za-z0-9_-]`). The app sends a UUID per transfer and reuses it on every retry. The server guarantees **at most one effect per key**, using two layers:

```mermaid
sequenceDiagram
    participant App
    participant API
    participant Redis
    participant Postgres
    App->>API: POST /v1/transfers (Idempotency-Key: K)
    API->>Redis: SET NX idem:{user}:{K} {pending, fingerprint} EX 60s
    alt key new
        API->>Postgres: BEGIN → debit/credit (id order) → entry → postings (key=K) → COMMIT
        API->>Redis: SET idem:{user}:{K} {done, status, body} EX 24h
        API-->>App: 201
    else done, same fingerprint
        API-->>App: cached status + body, Idempotent-Replayed: true
    else pending
        API-->>App: 409 in_progress
    else different fingerprint
        API-->>App: 422 idempotency_key_reused
    end
```

**Layer 1: Redis** ([`internal/idempotency`](server/internal/idempotency/idempotency.go), wired by `runIdempotent` in [`idempotent.go`](server/idempotent.go)).

- Keys are scoped per user (`idem:{userID}:{key}`), so two users can't collide.
- The stored **fingerprint** is a SHA-256 of the operation name plus the request fields (`"transfer"`, recipient wallet, amount, currency).
- **Definite outcomes are cached for 24 hours**, including business refusals such as `insufficient_funds`. A retry gets the same answer instead of re-running.
- **Unexpected errors release the key**, so the client can retry safely.
- The pending lock expires after 60 seconds in case the server dies mid-request.
- Once processing starts, the outcome is recorded even if the client disconnects (`context.WithoutCancel`).
- **Fail closed:** if Redis is unreachable the endpoint returns `503 unavailable` and moves no money.

**Layer 2: Postgres backstop.** The key is stored on the sender's posting, with `UNIQUE (account_id, idempotency_key)`. If Redis lost the key (flush, eviction, a crash between commit and cache write), the second insert hits the constraint, the attempt rolls back (undoing both balance changes), and the server returns the **original** transaction with `Idempotent-Replayed: true`, logged at `warn`. If the stored transfer has a different amount or recipient, it's `422 idempotency_key_reused`. This layer is what guarantees "never twice"; Redis makes replays fast and blocks concurrent duplicates.

**On the app side** ([`pay.tsx`](app/src/app/pay.tsx), retries in [`api.ts`](app/src/lib/api.ts)), the key lives in a `useRef` tied to the amount:

- Brief failures (connection lost, `502`/`503`/`504`, `in_progress`) are retried automatically with the same key, up to 3 attempts, waiting a random time up to 0.5 s, then 1 s (exponential backoff with full jitter, capped at 4 s), so phones that failed together don't retry together.
- Unknown outcome after that (or the app's own 15 s timeout, which isn't retried automatically): keep the key; "Try again" reuses it.
- Definite decline (`insufficient_funds`, `recipient_not_found`, `self_transfer`, `unsupported_currency`): drop the key; the next attempt is a new request.
- Amount changed: new key.

### QR codes and wallet IDs

- Each user has a public, random, unique 10-digit `wallet_id` (fixed for the demo users). The user's `id` stays private, because it's the demo sign-in credential.
- **My QR** shows a QR code of `cashback-wallet:<walletId>` (drawn by `react-native-qrcode-svg`) and the ID as `8100 0000 02`, with a Share button.
- **Send** scans QR codes with `expo-camera` (both work in Expo Go), or takes a typed ID. It accepts the `cashback-wallet:` payload or a bare ID, with or without spaces ([`payee.ts`](app/src/lib/payee.ts)).
- **Pay** looks the wallet up first and shows the owner's name, so the user can check who they're paying before sending.

---

## App: localisation

The app formats everything with the **device's** locale and settings, read through [`expo-localization`](app/src/lib/locale.ts) (works in Expo Go). The server sends locale-neutral data (decimal strings, ISO currency codes, UTC timestamps); the app decides presentation.

### Device locale

[`app/src/lib/locale.ts`](app/src/lib/locale.ts) reads, once at startup and again each time the app returns to the foreground (Android can change language without a restart):

- `languageTag`: the preferred BCP 47 locale, e.g. `id-ID` (default `en-US`)
- `uses24hourClock`: the user's 12/24-hour setting
- `currencyCode` / `currencySymbol`: the device region's currency, e.g. `IDR` / `Rp`

### Money formatting

[`app/src/lib/format.ts`](app/src/lib/format.ts) (`formatMoney`, `splitMoney`, and the `Amount` component) formats with `Intl.NumberFormat` in the device locale:

| Amount | `en-US` | `id-ID` |
|---|---|---|
| `{"value":"35000.00","currency":"IDR"}` | `IDR 35,000` | `Rp 35.000` |
| `{"value":"11.99","currency":"USD"}` | `$11.99` | `US$ 11,99` |

How it works:

- **Exact for any size.** Only the integer part goes through a JS number for grouping; the fraction digits are copied straight from the server's string. Arithmetic (`addMoney`, `subtractMoney`, `compareMoney`) uses BigInt on the decimal strings, never floats.
- **Local symbol only for the local currency.** If the currency matches the device region's, the region's symbol is used (`Rp`). Other currencies keep the unambiguous form Intl gives for the locale (`IDR`, `US$`).
- **Whole rupiah.** IDR has two ISO decimals, but prices are written without them, so `,00` is dropped for whole IDR amounts (fractions are still shown if present).
- **Signs follow the locale.** For `+` on incoming money, the amount is formatted as negative and the locale's minus is swapped for `+`, so the sign sits where the locale puts it (before or after the symbol).
- **Hermes workarounds.** Hermes on iOS has no `formatToParts` and ignores `signDisplay` and `currencyDisplay: 'narrowSymbol'`, so everything is built from plain `format()` output. Bidi marks in RTL locales are stripped when finding the symbol, and locales that put the symbol last (`35.000,00 €`) are handled by `symbolFirst`.
- Formatters are cached per locale, currency and digits.

### Dates and times

[`app/src/lib/transactions.ts`](app/src/lib/transactions.ts) converts UTC timestamps to the device's time zone:

- `dayLabel`: "Today" / "Yesterday" via `Intl.RelativeTimeFormat` where available ("Hari ini" / "Kemarin" in Indonesian), otherwise `13 Okt` or `13 Okt 2025`.
- `timeLabel`, `dateTimeLabel`: follow the device's 12/24-hour setting (`8:42 AM` vs `08.42`).
- Transaction lists are grouped into day sections in local time.

### Not yet localised

UI strings are English. Hermes lacks `Intl.RelativeTimeFormat`, so "Today" / "Yesterday" fall back to English there. Real translation (a string catalogue) would cover both.

### Checking it

Test formatting in more than one locale, on the iOS simulator rather than only Node or Chrome, since Hermes behaves differently:

```bash
xcrun simctl spawn <udid> defaults write -g AppleLocale id_ID
```

Then restart Expo Go.

---

## Checks

```bash
# server/
gofmt -l . && go vet ./... && go tool sqlc diff
TEST_DATABASE_URL='postgres://cashback:cashback@localhost:5432/cashback_test?sslmode=disable' \
TEST_REDIS_URL=redis://localhost:6379/15 go test ./...

# app/
npx expo lint && npx tsc --noEmit
```

## Out of scope

Real authentication, top-up and withdrawal in the API or app (operator commands only for now), reversing a transfer, transfers across currencies, and translated UI strings.
