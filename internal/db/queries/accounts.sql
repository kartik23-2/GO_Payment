-- name: CreateAccount :one
INSERT INTO accounts (
    id, owner_id, account_type, account_class, normal_balance, currency, status
) VALUES (
    $1, $2, $3, $4, $5, $6, $7
)
RETURNING *;

-- name: GetAccountByID :one
SELECT * FROM accounts
WHERE id = $1;

-- name: LockAccountForUpdate :one
SELECT * FROM accounts
WHERE id = $1
FOR UPDATE;

-- name: ListAccountsByOwner :many
SELECT * FROM accounts
WHERE owner_id = $1
ORDER BY created_at DESC;

-- name: UpdateAccountStatus :one
UPDATE accounts
SET status = $2
WHERE id = $1
RETURNING *;

-- name: GetSystemAccountByTypeAndCurrency :one
SELECT * FROM accounts
WHERE account_type = $1
  AND account_class = $2
  AND currency = $3
ORDER BY created_at ASC
LIMIT 1;
