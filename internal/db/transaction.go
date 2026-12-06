package db

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// WithTx executes fn inside a PostgreSQL transaction with Read Committed isolation.
func WithTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	return WithTxOptions(ctx, pool, pgx.TxOptions{}, fn)
}

// WithTxOptions executes fn inside a PostgreSQL transaction with explicit TxOptions.
func WithTxOptions(ctx context.Context, pool *pgxpool.Pool, opts pgx.TxOptions, fn func(pgx.Tx) error) error {
	tx, err := pool.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	if err := fn(tx); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}

	return nil
}

// WithRetryableTx retries serialization (40001) and deadlock (40P01) failures up to maxAttempts.
func WithRetryableTx(ctx context.Context, pool *pgxpool.Pool, opts pgx.TxOptions, maxAttempts int, onRetry func(), fn func(pgx.Tx) error) error {
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var lastErr error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := WithTxOptions(ctx, pool, opts, fn)
		if err == nil {
			return nil
		}
		lastErr = err

		if !isRetryablePgError(err) || attempt == maxAttempts-1 {
			return err
		}

		if onRetry != nil {
			onRetry()
		}

		backoff := time.Duration(10*(1<<attempt)) * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
	}

	return lastErr
}

func isRetryablePgError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	// 40001 = serialization_failure, 40P01 = deadlock_detected
	return pgErr.Code == "40001" || pgErr.Code == "40P01"
}
