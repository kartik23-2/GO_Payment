-- name: CreateRazorpayOrder :one
INSERT INTO razorpay_orders (
    id, razorpay_order_id, target_account_id, amount_minor, currency, receipt, status, created_by
) VALUES (
    $1, $2, $3, $4, $5, $6, 'created', $7
)
RETURNING *;

-- name: GetRazorpayOrderByRzpID :one
SELECT * FROM razorpay_orders
WHERE razorpay_order_id = $1;

-- name: LockRazorpayOrderByRzpID :one
SELECT * FROM razorpay_orders
WHERE razorpay_order_id = $1
FOR UPDATE;

-- name: MarkRazorpayOrderPaid :one
UPDATE razorpay_orders
SET status = 'paid',
    razorpay_payment_id = $2,
    funding_transfer_id = $3,
    updated_at = now()
WHERE id = $1
RETURNING *;
