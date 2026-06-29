// Command account-service runs the gRPC account-service.
package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/vallika410/conduit/internal/account"
	"github.com/vallika410/conduit/internal/config"
	"github.com/vallika410/conduit/internal/db"
	"github.com/vallika410/conduit/internal/pb"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	addr := config.GetEnv("ACCOUNT_GRPC_ADDR", ":50051")
	dsn := config.GetEnv("ACCOUNT_DB_DSN", "postgres://conduit:conduit@localhost:5432/accounts?sslmode=disable")

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("account-service: db connect: %v", err)
	}
	defer pool.Close()

	store := account.NewStore(pool)
	if err := store.Migrate(ctx); err != nil {
		log.Fatalf("account-service: migrate: %v", err)
	}

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("account-service: listen: %v", err)
	}

	srv := grpc.NewServer()
	pb.RegisterAccountServiceServer(srv, account.NewServer(store))

	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, hs)
	reflection.Register(srv)

	go func() {
		<-ctx.Done()
		log.Println("account-service: shutting down")
		srv.GracefulStop()
	}()

	log.Printf("account-service: listening on %s", addr)
	if err := srv.Serve(lis); err != nil {
		log.Printf("account-service: serve stopped: %v", err)
		os.Exit(1)
	}
}
