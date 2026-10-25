-- name: ListAccounts :many
-- One user's accounts (main accounts only: users own no other kind).
SELECT a.id, a.kind, a.currency, c.minor_unit, a.balance_minor
FROM accounts a
JOIN currencies c ON c.code = a.currency
WHERE a.user_id = sqlc.arg('user_id')::uuid
ORDER BY a.currency;

-- name: UpsertAccount :one
INSERT INTO accounts (user_id, kind, currency)
VALUES (sqlc.arg('user_id')::uuid, sqlc.arg('kind'), sqlc.arg('currency'))
ON CONFLICT (user_id, kind, currency) DO UPDATE SET kind = EXCLUDED.kind
RETURNING id;

-- name: UpsertMasterAccount :one
-- The currency's master account, created on first use. All money enters
-- and leaves the system through it.
INSERT INTO accounts (kind, currency) VALUES ('master', $1)
ON CONFLICT (currency) WHERE kind = 'master' DO UPDATE SET kind = EXCLUDED.kind
RETURNING id;

-- name: SyncAccountBalance :exec
-- Sets the stored balance to the sum of the account's transactions. For
-- test cleanup and repairs only; money operations must update the balance
-- with each insert.
UPDATE accounts
SET balance_minor = (SELECT COALESCE(SUM(t.amount_minor), 0)::bigint FROM transactions t WHERE t.account_id = $1)
WHERE accounts.id = $1;

-- name: ReconcileAccounts :many
-- Accounts whose stored balance differs from the sum of their transactions.
-- Should always be empty.
SELECT a.id, a.balance_minor, COALESCE(SUM(t.amount_minor), 0)::bigint AS ledger_minor
FROM accounts a
LEFT JOIN transactions t ON t.account_id = a.id
GROUP BY a.id
HAVING a.balance_minor <> COALESCE(SUM(t.amount_minor), 0);

-- name: GetMainAccount :one
SELECT a.id, a.currency, c.minor_unit, a.balance_minor
FROM accounts a
JOIN currencies c ON c.code = a.currency
WHERE a.user_id = sqlc.arg('user_id')::uuid AND a.kind = 'main' AND a.currency = sqlc.arg('currency');

-- name: GetRecipient :one
-- The user with this wallet id and their main account in the currency
-- (NULL if they have none).
SELECT u.id AS user_id, u.name, u.wallet_id, a.id AS account_id
FROM users u
LEFT JOIN accounts a ON a.user_id = u.id AND a.kind = 'main' AND a.currency = sqlc.arg('currency')
WHERE u.wallet_id = sqlc.arg('wallet_id');

-- name: DebitAccount :one
-- The overdraft guard. Matches no row when the balance is too low, and the
-- row lock it takes makes concurrent debits of one account run in turn.
-- at is the database's clock (the transaction's start), so every server
-- agrees on when money moved.
UPDATE accounts
SET balance_minor = balance_minor - sqlc.arg('amount_minor')
WHERE id = sqlc.arg('id') AND balance_minor >= sqlc.arg('amount_minor')
RETURNING balance_minor, now()::timestamptz AS at;

-- name: AddToBalance :one
-- Unconditional change, for credits and for the master account (the only
-- one allowed below zero; accounts_balance_check still guards the rest).
UPDATE accounts SET balance_minor = balance_minor + sqlc.arg('delta_minor')
WHERE id = sqlc.arg('id')
RETURNING balance_minor, now()::timestamptz AS at;

-- name: GetAccountBalance :one
SELECT balance_minor FROM accounts WHERE id = $1;
