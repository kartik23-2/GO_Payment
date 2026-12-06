-- name: InsertLedgerEntry :one
INSERT INTO ledger_entries (
    id, transfer_id, account_id, direction, amount_minor, sequence_no
) VALUES (
    $1, $2, $3, $4, $5, $6
)
RETURNING *;

-- name: ListLedgerEntriesByAccount :many
SELECT * FROM ledger_entries
WHERE account_id = $1
ORDER BY created_at DESC, sequence_no DESC
LIMIT $2 OFFSET $3;

-- name: ListLedgerEntriesByTransfer :many
SELECT * FROM ledger_entries
WHERE transfer_id = $1
ORDER BY sequence_no ASC;

-- name: GetAccountDebitNetBalance :one
SELECT COALESCE(SUM(
    CASE
        WHEN direction = 'debit' THEN amount_minor
        ELSE -amount_minor
    END
), 0)::bigint AS debit_net_minor
FROM ledger_entries
WHERE account_id = $1;

-- name: GetGlobalLedgerTotals :one
SELECT
    COALESCE(SUM(amount_minor) FILTER (WHERE direction = 'debit'), 0)::bigint AS total_debits,
    COALESCE(SUM(amount_minor) FILTER (WHERE direction = 'credit'), 0)::bigint AS total_credits
FROM ledger_entries;

-- name: CountUnbalancedPostedTransfers :one
SELECT COUNT(*)::bigint AS unbalanced_count
FROM transfers t
WHERE t.status = 'posted'
  AND (
      (SELECT COALESCE(SUM(amount_minor) FILTER (WHERE direction = 'debit'), 0)
       FROM ledger_entries le WHERE le.transfer_id = t.id)
      <>
      (SELECT COALESCE(SUM(amount_minor) FILTER (WHERE direction = 'credit'), 0)
       FROM ledger_entries le WHERE le.transfer_id = t.id)
  );
