package ledger

import (
	"context"
	"errors"
	"time"

	"github.com/vallika410/conduit/internal/pb"
)

// Validation errors surfaced by the transfer/deposit/withdraw logic.
var (
	ErrInvalidAmount    = errors.New("amount must be positive")
	ErrSameAccount      = errors.New("source and destination accounts must differ")
	ErrMissingAccount   = errors.New("account id is required")
	ErrDuplicateRequest = errors.New("duplicate request: idempotency key already used")
)

// AccountAdjuster is the slice of the account-service the ledger depends on.
// It is an interface so the ledger logic can be unit-tested without gRPC/Postgres.
type AccountAdjuster interface {
	AdjustBalance(ctx context.Context, accountID string, delta int64, allowNegative bool) error
}

// Idempotency is a key/value reservation store (backed by Redis in production).
type Idempotency interface {
	// Reserve returns true if the key was newly reserved, false if it already existed.
	Reserve(ctx context.Context, key string, ttl time.Duration) (bool, error)
	// Release removes a key so a failed operation can be retried.
	Release(ctx context.Context, key string) error
}

// Service holds the transactional business logic. It is independent of gRPC.
type Service struct {
	store    *Store
	accounts AccountAdjuster
	idem     Idempotency
	idemTTL  time.Duration
}

// NewService constructs the ledger service.
func NewService(store *Store, accounts AccountAdjuster, idem Idempotency) *Service {
	return &Service{
		store:    store,
		accounts: accounts,
		idem:     idem,
		idemTTL:  24 * time.Hour,
	}
}

// reserve guards an operation by idempotency key. A no-op when key is empty.
func (s *Service) reserve(ctx context.Context, key string) error {
	if key == "" || s.idem == nil {
		return nil
	}
	ok, err := s.idem.Reserve(ctx, "idem:"+key, s.idemTTL)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDuplicateRequest
	}
	return nil
}

func (s *Service) release(ctx context.Context, key string) {
	if key == "" || s.idem == nil {
		return
	}
	_ = s.idem.Release(ctx, "idem:"+key)
}

// Deposit credits an account and records a DEPOSIT transaction.
func (s *Service) Deposit(ctx context.Context, accountID string, amount int64, idemKey string) (*Transaction, error) {
	if accountID == "" {
		return nil, ErrMissingAccount
	}
	if amount <= 0 {
		return nil, ErrInvalidAmount
	}
	if err := s.reserve(ctx, idemKey); err != nil {
		return nil, err
	}
	if err := s.accounts.AdjustBalance(ctx, accountID, amount, false); err != nil {
		s.release(ctx, idemKey)
		return nil, err
	}
	tx, err := s.store.Insert(ctx, &Transaction{
		Type:   pb.TransactionType_TRANSACTION_TYPE_DEPOSIT,
		DestID: accountID,
		Amount: amount,
	})
	if err != nil {
		// Best-effort compensation: roll the credit back.
		_ = s.accounts.AdjustBalance(ctx, accountID, -amount, true)
		s.release(ctx, idemKey)
		return nil, err
	}
	return tx, nil
}

// Withdraw debits an account and records a WITHDRAW transaction.
func (s *Service) Withdraw(ctx context.Context, accountID string, amount int64, idemKey string) (*Transaction, error) {
	if accountID == "" {
		return nil, ErrMissingAccount
	}
	if amount <= 0 {
		return nil, ErrInvalidAmount
	}
	if err := s.reserve(ctx, idemKey); err != nil {
		return nil, err
	}
	if err := s.accounts.AdjustBalance(ctx, accountID, -amount, false); err != nil {
		s.release(ctx, idemKey)
		return nil, err
	}
	tx, err := s.store.Insert(ctx, &Transaction{
		Type:     pb.TransactionType_TRANSACTION_TYPE_WITHDRAW,
		SourceID: accountID,
		Amount:   amount,
	})
	if err != nil {
		_ = s.accounts.AdjustBalance(ctx, accountID, amount, true)
		s.release(ctx, idemKey)
		return nil, err
	}
	return tx, nil
}

// Transfer moves funds from source to dest. The debit happens first (and may
// fail on insufficient funds); the credit is compensated if recording fails.
func (s *Service) Transfer(ctx context.Context, sourceID, destID string, amount int64, idemKey string) (*Transaction, error) {
	if sourceID == "" || destID == "" {
		return nil, ErrMissingAccount
	}
	if sourceID == destID {
		return nil, ErrSameAccount
	}
	if amount <= 0 {
		return nil, ErrInvalidAmount
	}
	if err := s.reserve(ctx, idemKey); err != nil {
		return nil, err
	}

	// Debit source first; this enforces the no-overdraft rule.
	if err := s.accounts.AdjustBalance(ctx, sourceID, -amount, false); err != nil {
		s.release(ctx, idemKey)
		return nil, err
	}
	// Credit destination.
	if err := s.accounts.AdjustBalance(ctx, destID, amount, false); err != nil {
		// Compensate the source debit.
		_ = s.accounts.AdjustBalance(ctx, sourceID, amount, true)
		s.release(ctx, idemKey)
		return nil, err
	}

	tx, err := s.store.Insert(ctx, &Transaction{
		Type:     pb.TransactionType_TRANSACTION_TYPE_TRANSFER,
		SourceID: sourceID,
		DestID:   destID,
		Amount:   amount,
	})
	if err != nil {
		// Compensate both legs.
		_ = s.accounts.AdjustBalance(ctx, destID, -amount, true)
		_ = s.accounts.AdjustBalance(ctx, sourceID, amount, true)
		s.release(ctx, idemKey)
		return nil, err
	}
	return tx, nil
}

// ListTransactions returns transactions touching the given account.
func (s *Service) ListTransactions(ctx context.Context, accountID string, limit int) ([]*Transaction, error) {
	if accountID == "" {
		return nil, ErrMissingAccount
	}
	return s.store.ListByAccount(ctx, accountID, limit)
}
