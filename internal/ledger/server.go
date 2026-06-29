package ledger

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/vallika410/conduit/internal/account"
	"github.com/vallika410/conduit/internal/pb"
)

// Server adapts Service to the gRPC LedgerService interface.
type Server struct {
	pb.UnimplementedLedgerServiceServer
	svc *Service
}

// NewServer constructs a gRPC server.
func NewServer(svc *Service) *Server {
	return &Server{svc: svc}
}

func txToProto(t *Transaction) *pb.Transaction {
	return &pb.Transaction{
		Id:              t.ID,
		Type:            t.Type,
		SourceAccountId: t.SourceID,
		DestAccountId:   t.DestID,
		Amount:          t.Amount,
		Currency:        t.Currency,
		CreatedAt:       t.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
}

func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrInvalidAmount), errors.Is(err, ErrSameAccount), errors.Is(err, ErrMissingAccount):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, ErrDuplicateRequest):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, account.ErrInsufficientFunds):
		return status.Error(codes.FailedPrecondition, "insufficient funds")
	case errors.Is(err, account.ErrNotFound):
		return status.Error(codes.NotFound, "account not found")
	default:
		// Already-mapped gRPC statuses pass through; otherwise wrap as Internal.
		if _, ok := status.FromError(err); ok {
			return err
		}
		return status.Errorf(codes.Internal, "%v", err)
	}
}

// Deposit handles a deposit RPC.
func (s *Server) Deposit(ctx context.Context, req *pb.DepositRequest) (*pb.Transaction, error) {
	tx, err := s.svc.Deposit(ctx, req.GetAccountId(), req.GetAmount(), req.GetIdempotencyKey())
	if err != nil {
		return nil, mapErr(err)
	}
	return txToProto(tx), nil
}

// Withdraw handles a withdraw RPC.
func (s *Server) Withdraw(ctx context.Context, req *pb.WithdrawRequest) (*pb.Transaction, error) {
	tx, err := s.svc.Withdraw(ctx, req.GetAccountId(), req.GetAmount(), req.GetIdempotencyKey())
	if err != nil {
		return nil, mapErr(err)
	}
	return txToProto(tx), nil
}

// Transfer handles a transfer RPC.
func (s *Server) Transfer(ctx context.Context, req *pb.TransferRequest) (*pb.Transaction, error) {
	tx, err := s.svc.Transfer(ctx, req.GetSourceAccountId(), req.GetDestAccountId(), req.GetAmount(), req.GetIdempotencyKey())
	if err != nil {
		return nil, mapErr(err)
	}
	return txToProto(tx), nil
}

// ListTransactions handles a list RPC.
func (s *Server) ListTransactions(ctx context.Context, req *pb.ListTransactionsRequest) (*pb.ListTransactionsResponse, error) {
	txs, err := s.svc.ListTransactions(ctx, req.GetAccountId(), int(req.GetLimit()))
	if err != nil {
		return nil, mapErr(err)
	}
	resp := &pb.ListTransactionsResponse{}
	for _, t := range txs {
		resp.Transactions = append(resp.Transactions, txToProto(t))
	}
	return resp, nil
}

// --- Concrete adapters wiring the service to gRPC + Redis ---

// GRPCAccountAdjuster implements AccountAdjuster by calling the account-service.
type GRPCAccountAdjuster struct {
	client pb.AccountServiceClient
}

// NewGRPCAccountAdjuster wraps an account-service gRPC client.
func NewGRPCAccountAdjuster(client pb.AccountServiceClient) *GRPCAccountAdjuster {
	return &GRPCAccountAdjuster{client: client}
}

// AdjustBalance calls the account-service AdjustBalance RPC.
func (g *GRPCAccountAdjuster) AdjustBalance(ctx context.Context, accountID string, delta int64, allowNegative bool) error {
	_, err := g.client.AdjustBalance(ctx, &pb.AdjustBalanceRequest{
		AccountId:     accountID,
		Delta:         delta,
		AllowNegative: allowNegative,
	})
	return err
}

// RedisIdempotency implements Idempotency using Redis SETNX semantics.
type RedisIdempotency struct {
	rdb *redis.Client
}

// NewRedisIdempotency wraps a Redis client.
func NewRedisIdempotency(rdb *redis.Client) *RedisIdempotency {
	return &RedisIdempotency{rdb: rdb}
}

// Reserve sets the key only if it does not already exist.
func (r *RedisIdempotency) Reserve(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return r.rdb.SetNX(ctx, key, "1", ttl).Result()
}

// Release deletes a previously reserved key.
func (r *RedisIdempotency) Release(ctx context.Context, key string) error {
	return r.rdb.Del(ctx, key).Err()
}
