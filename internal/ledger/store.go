// Package ledger implements the ledger-service: it records transactions with
// double-entry style integrity and adjusts balances via the account-service.
package ledger

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vallika410/conduit/internal/pb"
)

// Transaction is the domain model persisted in Postgres.
type Transaction struct {
	ID        string
	Type      pb.TransactionType
	SourceID  string // empty for deposits
	DestID    string // empty for withdrawals
	Amount    int64  // minor units, always positive
	Currency  string
	CreatedAt time.Time
}

// Store persists ledger transactions.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore constructs a Store.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Migrate creates the transactions table.
func (s *Store) Migrate(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS transactions (
			id          UUID PRIMARY KEY,
			type        INT NOT NULL,
			source_id   TEXT,
			dest_id     TEXT,
			amount      BIGINT NOT NULL,
			currency    TEXT NOT NULL DEFAULT 'USD',
			created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX IF NOT EXISTS idx_tx_source ON transactions(source_id);
		CREATE INDEX IF NOT EXISTS idx_tx_dest ON transactions(dest_id);
	`)
	return err
}

// Insert records a transaction.
func (s *Store) Insert(ctx context.Context, t *Transaction) (*Transaction, error) {
	if t.ID == "" {
		t.ID = uuid.NewString()
	}
	if t.Currency == "" {
		t.Currency = "USD"
	}
	err := s.pool.QueryRow(ctx,
		`INSERT INTO transactions (id, type, source_id, dest_id, amount, currency)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING created_at`,
		t.ID, int32(t.Type), nullable(t.SourceID), nullable(t.DestID), t.Amount, t.Currency,
	).Scan(&t.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("insert transaction: %w", err)
	}
	return t, nil
}

// ListByAccount returns transactions touching an account (as source or dest).
func (s *Store) ListByAccount(ctx context.Context, accountID string, limit int) ([]*Transaction, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, type, COALESCE(source_id, ''), COALESCE(dest_id, ''), amount, currency, created_at
		 FROM transactions
		 WHERE source_id = $1 OR dest_id = $1
		 ORDER BY created_at DESC
		 LIMIT $2`, accountID, limit)
	if err != nil {
		return nil, fmt.Errorf("list transactions: %w", err)
	}
	defer rows.Close()

	var out []*Transaction
	for rows.Next() {
		t := &Transaction{}
		var typ int32
		if err := rows.Scan(&t.ID, &typ, &t.SourceID, &t.DestID, &t.Amount, &t.Currency, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.Type = pb.TransactionType(typ)
		out = append(out, t)
	}
	return out, rows.Err()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
