// Package account implements the account-service: account + balance storage
// and a gRPC server exposing it.
package account

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrNotFound is returned when an account does not exist.
var ErrNotFound = errors.New("account not found")

// ErrInsufficientFunds is returned when a debit would overdraw an account
// and overdraft is not allowed.
var ErrInsufficientFunds = errors.New("insufficient funds")

// Account is the domain model stored in Postgres.
type Account struct {
	ID        string
	UserID    string
	Currency  string
	Balance   int64 // minor units
	CreatedAt time.Time
}

// Store is a Postgres-backed account repository.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore constructs a Store.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Migrate creates the accounts table if it does not exist.
func (s *Store) Migrate(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS accounts (
			id          UUID PRIMARY KEY,
			user_id     TEXT NOT NULL,
			currency    TEXT NOT NULL,
			balance     BIGINT NOT NULL DEFAULT 0,
			created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE INDEX IF NOT EXISTS idx_accounts_user ON accounts(user_id);
	`)
	return err
}

// Create inserts a new account.
func (s *Store) Create(ctx context.Context, userID, currency string, opening int64) (*Account, error) {
	if currency == "" {
		currency = "USD"
	}
	a := &Account{
		ID:       uuid.NewString(),
		UserID:   userID,
		Currency: currency,
		Balance:  opening,
	}
	err := s.pool.QueryRow(ctx,
		`INSERT INTO accounts (id, user_id, currency, balance)
		 VALUES ($1, $2, $3, $4) RETURNING created_at`,
		a.ID, a.UserID, a.Currency, a.Balance,
	).Scan(&a.CreatedAt)
	if err != nil {
		return nil, fmt.Errorf("create account: %w", err)
	}
	return a, nil
}

// Get fetches an account by id.
func (s *Store) Get(ctx context.Context, id string) (*Account, error) {
	a := &Account{}
	err := s.pool.QueryRow(ctx,
		`SELECT id, user_id, currency, balance, created_at FROM accounts WHERE id = $1`, id,
	).Scan(&a.ID, &a.UserID, &a.Currency, &a.Balance, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get account: %w", err)
	}
	return a, nil
}

// List returns all accounts for a user.
func (s *Store) List(ctx context.Context, userID string) ([]*Account, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, user_id, currency, balance, created_at
		 FROM accounts WHERE user_id = $1 ORDER BY created_at`, userID)
	if err != nil {
		return nil, fmt.Errorf("list accounts: %w", err)
	}
	defer rows.Close()

	var out []*Account
	for rows.Next() {
		a := &Account{}
		if err := rows.Scan(&a.ID, &a.UserID, &a.Currency, &a.Balance, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AdjustBalance atomically applies delta to an account's balance using a
// row-level lock. If the resulting balance would be negative and allowNegative
// is false, it returns ErrInsufficientFunds.
func (s *Store) AdjustBalance(ctx context.Context, id string, delta int64, allowNegative bool) (*Account, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	a := &Account{}
	err = tx.QueryRow(ctx,
		`SELECT id, user_id, currency, balance, created_at FROM accounts WHERE id = $1 FOR UPDATE`, id,
	).Scan(&a.ID, &a.UserID, &a.Currency, &a.Balance, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock account: %w", err)
	}

	newBalance := a.Balance + delta
	if newBalance < 0 && !allowNegative {
		return nil, ErrInsufficientFunds
	}

	_, err = tx.Exec(ctx, `UPDATE accounts SET balance = $1 WHERE id = $2`, newBalance, id)
	if err != nil {
		return nil, fmt.Errorf("update balance: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	a.Balance = newBalance
	return a, nil
}
