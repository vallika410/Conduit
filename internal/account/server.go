package account

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/vallika410/conduit/internal/pb"
)

// Server adapts the Store to the gRPC AccountService interface.
type Server struct {
	pb.UnimplementedAccountServiceServer
	store *Store
}

// NewServer constructs a gRPC server.
func NewServer(store *Store) *Server {
	return &Server{store: store}
}

func toProto(a *Account) *pb.Account {
	return &pb.Account{
		Id:        a.ID,
		UserId:    a.UserID,
		Currency:  a.Currency,
		Balance:   a.Balance,
		CreatedAt: a.CreatedAt.UTC().Format("2006-01-02T15:04:05Z07:00"),
	}
}

// CreateAccount creates a new account.
func (s *Server) CreateAccount(ctx context.Context, req *pb.CreateAccountRequest) (*pb.Account, error) {
	if req.GetUserId() == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id is required")
	}
	if req.GetOpeningBalance() < 0 {
		return nil, status.Error(codes.InvalidArgument, "opening_balance must be >= 0")
	}
	a, err := s.store.Create(ctx, req.GetUserId(), req.GetCurrency(), req.GetOpeningBalance())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "create: %v", err)
	}
	return toProto(a), nil
}

// GetAccount fetches an account by id.
func (s *Server) GetAccount(ctx context.Context, req *pb.GetAccountRequest) (*pb.Account, error) {
	a, err := s.store.Get(ctx, req.GetId())
	if errors.Is(err, ErrNotFound) {
		return nil, status.Error(codes.NotFound, "account not found")
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get: %v", err)
	}
	return toProto(a), nil
}

// ListAccounts lists a user's accounts.
func (s *Server) ListAccounts(ctx context.Context, req *pb.ListAccountsRequest) (*pb.ListAccountsResponse, error) {
	accts, err := s.store.List(ctx, req.GetUserId())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list: %v", err)
	}
	resp := &pb.ListAccountsResponse{}
	for _, a := range accts {
		resp.Accounts = append(resp.Accounts, toProto(a))
	}
	return resp, nil
}

// AdjustBalance applies a signed delta to an account.
func (s *Server) AdjustBalance(ctx context.Context, req *pb.AdjustBalanceRequest) (*pb.Account, error) {
	a, err := s.store.AdjustBalance(ctx, req.GetAccountId(), req.GetDelta(), req.GetAllowNegative())
	switch {
	case errors.Is(err, ErrNotFound):
		return nil, status.Error(codes.NotFound, "account not found")
	case errors.Is(err, ErrInsufficientFunds):
		return nil, status.Error(codes.FailedPrecondition, "insufficient funds")
	case err != nil:
		return nil, status.Errorf(codes.Internal, "adjust: %v", err)
	}
	return toProto(a), nil
}
