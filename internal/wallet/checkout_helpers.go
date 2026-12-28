package wallet

import (
	"context"
	"fmt"

	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Pool returns the store's primary transactional PostgreSQL pool.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Reports returns the store's bulkhead PostgreSQL pool for analytical queries.
func (s *Store) Reports() *pgxpool.Pool { return s.reports }

// InTx runs fn inside the store's retrying READ COMMITTED transaction loop.
func (s *Store) InTx(ctx context.Context, fn func(q *walletdb.Queries) error) error {
	return s.inTx(ctx, fn)
}

// RunTx executes fn inside a retrying READ COMMITTED PostgreSQL transaction,
// passing both the raw pgx.Tx (to bind other services with WithTx) and sqlc Queries.
func (s *Store) RunTx(ctx context.Context, fn func(tx pgx.Tx, q *walletdb.Queries) error) error {
	if s.tx != nil {
		return fn(s.tx, s.q)
	}
	return postgres.Retry(ctx, func() error {
		tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
		if err != nil {
			return fmt.Errorf("begin: %w", err)
		}
		defer tx.Rollback(ctx)
		if err := fn(tx, s.q.WithTx(tx)); err != nil {
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit: %w", err)
		}
		return nil
	})
}

// EnqueueOutbox writes an event to the wallet outbox table using transaction-bound queries.
func EnqueueOutbox(ctx context.Context, q *walletdb.Queries, typ string, aggregate uuid.UUID, data any) error {
	return enqueue(ctx, q, typ, aggregate, data)
}

// FindOwnerWallet returns ownerID's active wallet in currency, or ErrNoWallet if none exists.
func (s *Service) FindOwnerWallet(ctx context.Context, ownerID uuid.UUID, currency string) (Account, error) {
	if ownerID == uuid.Nil {
		return Account{}, ErrWalletNotFound
	}
	accs, err := s.store.q.ListAccountsByOwner(ctx, ownerID)
	if err != nil {
		return Account{}, fmt.Errorf("list owner wallets: %w", err)
	}
	for _, a := range accs {
		if a.Kind == KindWallet && a.Currency == currency {
			return a, nil
		}
	}
	return Account{}, ErrNoWallet
}
