-- name: ListTransactions :many
-- One page of a user's main-account activity, newest first. The page starts after the cursor
-- (created_at, id) of the previous page's last row; NULL starts at the
-- newest. kind is an optional filter.
--
-- The rows are read per account inside the LATERAL, so Postgres walks
-- transactions_account_created_at_idx in order and stops after the page.
-- Joining accounts to transactions directly doesn't: a join only keeps its
-- outer side's order, so every page read and sorted the whole history.
SELECT t.id, t.name, t.description, t.kind, t.amount_minor, t.currency, c.minor_unit, t.created_at
FROM accounts a
CROSS JOIN LATERAL (
    SELECT t.id, t.name, t.description, t.kind, t.amount_minor, t.currency, t.created_at
    FROM transactions t
    WHERE t.account_id = a.id
      AND (t.created_at, t.id) < (COALESCE(sqlc.narg('before_created_at')::timestamptz, 'infinity'),
                                  COALESCE(sqlc.narg('before_id')::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'))
      AND (sqlc.narg('kind')::text IS NULL OR t.kind = sqlc.narg('kind')::text)
    ORDER BY t.created_at DESC, t.id DESC
    LIMIT sqlc.arg('limit')::int
) t
JOIN currencies c ON c.code = t.currency
WHERE a.user_id = sqlc.arg('user_id')::uuid AND a.kind = 'main'
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit')::int;

-- name: SearchTransactions :many
-- ListTransactions for rows whose name matches name_pattern (ILIKE, already
-- escaped). A separate query so the pattern is required: the best plan
-- depends on it (transactions_name_trgm_idx for a rare term, walking
-- transactions_account_created_at_idx for a short or common one), so it
-- must be planned with the actual pattern every time, never as a cached
-- generic plan (see pgStore.SearchTransactions).
SELECT t.id, t.name, t.description, t.kind, t.amount_minor, t.currency, c.minor_unit, t.created_at
FROM accounts a
CROSS JOIN LATERAL (
    SELECT t.id, t.name, t.description, t.kind, t.amount_minor, t.currency, t.created_at
    FROM transactions t
    WHERE t.account_id = a.id
      AND (t.created_at, t.id) < (COALESCE(sqlc.narg('before_created_at')::timestamptz, 'infinity'),
                                  COALESCE(sqlc.narg('before_id')::uuid, 'ffffffff-ffff-ffff-ffff-ffffffffffff'))
      AND (sqlc.narg('kind')::text IS NULL OR t.kind = sqlc.narg('kind')::text)
      AND t.name ILIKE sqlc.arg('name_pattern')::text
    ORDER BY t.created_at DESC, t.id DESC
    LIMIT sqlc.arg('limit')::int
) t
JOIN currencies c ON c.code = t.currency
WHERE a.user_id = sqlc.arg('user_id')::uuid AND a.kind = 'main'
ORDER BY t.created_at DESC, t.id DESC
LIMIT sqlc.arg('limit')::int;
