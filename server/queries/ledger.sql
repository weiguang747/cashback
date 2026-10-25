-- name: InsertJournalEntry :one
INSERT INTO journal_entries (kind, currency, amount_minor, initiated_by, created_at)
VALUES ($1, $2, $3, $4, $5)
RETURNING id;

-- name: InsertPosting :one
-- One leg of a journal entry. Returns it as the API shows it, so callers
-- needn't read it back.
INSERT INTO transactions (entry_id, account_id, name, description, kind, amount_minor, currency, created_at, idempotency_key)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING id, name, description, kind, amount_minor, currency,
          (SELECT c.minor_unit FROM currencies c WHERE c.code = transactions.currency) AS minor_unit, created_at;

-- name: GetPostingByIdempotencyKey :one
-- The posting an idempotency key created on an account, and the account on
-- the other side of its entry.
SELECT t.id, t.name, t.description, t.kind, t.amount_minor, t.currency, c.minor_unit, t.created_at,
       other.account_id AS counterparty_account_id
FROM transactions t
JOIN currencies c ON c.code = t.currency
JOIN transactions other ON other.entry_id = t.entry_id AND other.id <> t.id
WHERE t.account_id = $1 AND t.idempotency_key = $2;

-- name: ReconcileEntries :many
-- Journal entries that aren't exactly two postings of the entry's amount
-- summing to zero. Should always be empty (transactions_entry_balanced
-- refuses to commit them).
SELECT e.id, count(t.id)::int AS postings, COALESCE(SUM(t.amount_minor), 0)::bigint AS total_minor
FROM journal_entries e
LEFT JOIN transactions t ON t.entry_id = e.id
GROUP BY e.id
HAVING count(t.id) <> 2 OR COALESCE(SUM(t.amount_minor), 0) <> 0
    OR MAX(t.amount_minor) <> MAX(e.amount_minor);

-- name: LedgerTotals :many
-- The sum of every balance per currency. Double-entry makes it zero: the
-- master account's negative balance is exactly the money users hold.
SELECT currency, SUM(balance_minor)::bigint AS total_minor
FROM accounts
GROUP BY currency
ORDER BY currency;
