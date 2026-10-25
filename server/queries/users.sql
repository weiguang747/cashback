-- name: GetUser :one
SELECT id, email, name, wallet_id FROM users WHERE id = $1;

-- name: GetUserByEmail :one
SELECT id, email, name, wallet_id FROM users WHERE email = $1;

-- name: GetUserByWalletID :one
-- Who owns a wallet id, for showing a payee's name before paying them.
SELECT id, name, wallet_id FROM users WHERE wallet_id = $1;

-- name: UpsertUser :one
-- wallet_id is optional: NULL keeps the user's id, or picks a random one
-- for a new user.
INSERT INTO users (email, name, wallet_id)
VALUES ($1, $2, COALESCE(sqlc.narg('wallet_id')::text, lpad(floor(random() * 1e10)::bigint::text, 10, '0')))
ON CONFLICT (email) DO UPDATE
SET name = EXCLUDED.name, wallet_id = COALESCE(sqlc.narg('wallet_id')::text, users.wallet_id)
RETURNING id;
