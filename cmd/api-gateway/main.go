// Command api-gateway runs the public REST/JSON API. It authenticates with JWT
// and proxies to the account- and ledger-services over gRPC.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/vallika410/conduit/internal/auth"
	"github.com/vallika410/conduit/internal/config"
	"github.com/vallika410/conduit/internal/db"
	"github.com/vallika410/conduit/internal/gateway"
	"github.com/vallika410/conduit/internal/pb"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	httpAddr := config.GetEnv("GATEWAY_HTTP_ADDR", ":8080")
	dsn := config.GetEnv("GATEWAY_DB_DSN", "postgres://conduit:conduit@localhost:5432/users?sslmode=disable")
	accountAddr := config.GetEnv("ACCOUNT_GRPC_TARGET", "localhost:50051")
	ledgerAddr := config.GetEnv("LEDGER_GRPC_TARGET", "localhost:50052")
	jwtSecret := config.GetEnv("JWT_SECRET", "dev-secret-change-me")
	jwtTTL := config.GetEnvDuration("JWT_TTL", 24*time.Hour)

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("api-gateway: db connect: %v", err)
	}
	defer pool.Close()

	users := auth.NewStore(pool)
	if err := users.Migrate(ctx); err != nil {
		log.Fatalf("api-gateway: migrate: %v", err)
	}
	jwtMgr := auth.NewManager(jwtSecret, jwtTTL)

	accountConn, err := grpc.NewClient(accountAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("api-gateway: dial account-service: %v", err)
	}
	defer accountConn.Close()

	ledgerConn, err := grpc.NewClient(ledgerAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("api-gateway: dial ledger-service: %v", err)
	}
	defer ledgerConn.Close()

	gw := gateway.New(
		users,
		jwtMgr,
		pb.NewAccountServiceClient(accountConn),
		pb.NewLedgerServiceClient(ledgerConn),
	)

	srv := &http.Server{
		Addr:              httpAddr,
		Handler:           gw.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		log.Println("api-gateway: shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	log.Printf("api-gateway: listening on %s", httpAddr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Printf("api-gateway: serve stopped: %v", err)
		os.Exit(1)
	}
}
