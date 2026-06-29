// Package gateway implements the public REST/JSON API. It authenticates with
// JWT and calls the account- and ledger-services over gRPC.
package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/vallika410/conduit/internal/auth"
	"github.com/vallika410/conduit/internal/pb"
)

// Gateway holds dependencies for the HTTP API.
type Gateway struct {
	users   *auth.Store
	jwt     *auth.Manager
	account pb.AccountServiceClient
	ledger  pb.LedgerServiceClient
}

// New constructs a Gateway.
func New(users *auth.Store, jwt *auth.Manager, account pb.AccountServiceClient, ledger pb.LedgerServiceClient) *Gateway {
	return &Gateway{users: users, jwt: jwt, account: account, ledger: ledger}
}

type ctxKey string

const userIDKey ctxKey = "userID"

// Routes builds the HTTP handler with all routes registered.
func (g *Gateway) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.Handle("/metrics", promhttp.Handler())

	mux.HandleFunc("/auth/register", metricsMiddleware("/auth/register", g.handleRegister))
	mux.HandleFunc("/auth/login", metricsMiddleware("/auth/login", g.handleLogin))

	mux.HandleFunc("/accounts", metricsMiddleware("/accounts", g.auth(g.handleAccounts)))
	mux.HandleFunc("/accounts/", metricsMiddleware("/accounts/{id}", g.auth(g.handleAccountByID)))

	mux.HandleFunc("/transactions/deposit", metricsMiddleware("/transactions/deposit", g.auth(g.handleDeposit)))
	mux.HandleFunc("/transactions/withdraw", metricsMiddleware("/transactions/withdraw", g.auth(g.handleWithdraw)))
	mux.HandleFunc("/transactions/transfer", metricsMiddleware("/transactions/transfer", g.auth(g.handleTransfer)))
	mux.HandleFunc("/transactions", metricsMiddleware("/transactions", g.auth(g.handleListTransactions)))

	return mux
}

// auth is JWT middleware: it requires a valid Bearer token and injects the user id.
func (g *Gateway) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		if !strings.HasPrefix(header, "Bearer ") {
			writeError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		token := strings.TrimPrefix(header, "Bearer ")
		claims, err := g.jwt.Verify(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid token")
			return
		}
		ctx := context.WithValue(r.Context(), userIDKey, claims.UserID)
		next(w, r.WithContext(ctx))
	}
}

func userID(r *http.Request) string {
	v, _ := r.Context().Value(userIDKey).(string)
	return v
}

// --- Auth handlers ---

type credentials struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type tokenResponse struct {
	Token  string `json:"token"`
	UserID string `json:"user_id"`
}

func (g *Gateway) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var c credentials
	if !decode(w, r, &c) {
		return
	}
	if c.Email == "" || len(c.Password) < 6 {
		writeError(w, http.StatusBadRequest, "email required and password must be >= 6 chars")
		return
	}
	u, err := g.users.Register(r.Context(), c.Email, c.Password)
	if errors.Is(err, auth.ErrUserExists) {
		writeError(w, http.StatusConflict, "user already exists")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not register")
		return
	}
	tok, err := g.jwt.Issue(u.ID, u.Email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not issue token")
		return
	}
	writeJSON(w, http.StatusCreated, tokenResponse{Token: tok, UserID: u.ID})
}

func (g *Gateway) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var c credentials
	if !decode(w, r, &c) {
		return
	}
	u, err := g.users.Authenticate(r.Context(), c.Email, c.Password)
	if errors.Is(err, auth.ErrInvalidCredentials) {
		writeError(w, http.StatusUnauthorized, "invalid credentials")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "login failed")
		return
	}
	tok, err := g.jwt.Issue(u.ID, u.Email)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not issue token")
		return
	}
	writeJSON(w, http.StatusOK, tokenResponse{Token: tok, UserID: u.ID})
}

// --- Account handlers ---

type createAccountRequest struct {
	Currency       string `json:"currency"`
	OpeningBalance int64  `json:"opening_balance"`
}

func (g *Gateway) handleAccounts(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var req createAccountRequest
		if !decode(w, r, &req) {
			return
		}
		acct, err := g.account.CreateAccount(r.Context(), &pb.CreateAccountRequest{
			UserId:         userID(r),
			Currency:       req.Currency,
			OpeningBalance: req.OpeningBalance,
		})
		if err != nil {
			writeGRPCError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, acct)
	case http.MethodGet:
		resp, err := g.account.ListAccounts(r.Context(), &pb.ListAccountsRequest{UserId: userID(r)})
		if err != nil {
			writeGRPCError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp.GetAccounts())
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

// handleAccountByID serves GET /accounts/{id} returning balance + details.
func (g *Gateway) handleAccountByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/accounts/")
	if id == "" {
		writeError(w, http.StatusBadRequest, "account id required")
		return
	}
	acct, err := g.account.GetAccount(r.Context(), &pb.GetAccountRequest{Id: id})
	if err != nil {
		writeGRPCError(w, err)
		return
	}
	// Ownership check: a user may only read their own accounts.
	if acct.GetUserId() != userID(r) {
		writeError(w, http.StatusForbidden, "not your account")
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

// --- Transaction handlers ---

type amountRequest struct {
	AccountID      string `json:"account_id"`
	Amount         int64  `json:"amount"`
	IdempotencyKey string `json:"idempotency_key"`
}

type transferRequest struct {
	SourceAccountID string `json:"source_account_id"`
	DestAccountID   string `json:"dest_account_id"`
	Amount          int64  `json:"amount"`
	IdempotencyKey  string `json:"idempotency_key"`
}

func (g *Gateway) handleDeposit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req amountRequest
	if !decode(w, r, &req) {
		return
	}
	tx, err := g.ledger.Deposit(r.Context(), &pb.DepositRequest{
		AccountId:      req.AccountID,
		Amount:         req.Amount,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeGRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tx)
}

func (g *Gateway) handleWithdraw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req amountRequest
	if !decode(w, r, &req) {
		return
	}
	tx, err := g.ledger.Withdraw(r.Context(), &pb.WithdrawRequest{
		AccountId:      req.AccountID,
		Amount:         req.Amount,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		writeGRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tx)
}

func (g *Gateway) handleTransfer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req transferRequest
	if !decode(w, r, &req) {
		return
	}
	tx, err := g.ledger.Transfer(r.Context(), &pb.TransferRequest{
		SourceAccountId: req.SourceAccountID,
		DestAccountId:   req.DestAccountID,
		Amount:          req.Amount,
		IdempotencyKey:  req.IdempotencyKey,
	})
	if err != nil {
		writeGRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, tx)
}

func (g *Gateway) handleListTransactions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	accountID := r.URL.Query().Get("account_id")
	if accountID == "" {
		writeError(w, http.StatusBadRequest, "account_id query param required")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	resp, err := g.ledger.ListTransactions(r.Context(), &pb.ListTransactionsRequest{
		AccountId: accountID,
		Limit:     int32(limit),
	})
	if err != nil {
		writeGRPCError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp.GetTransactions())
}

// --- helpers ---

func decode(w http.ResponseWriter, r *http.Request, dst any) bool {
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
