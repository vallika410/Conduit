// Command ledger-service runs the gRPC ledger-service. It depends on the
// account-service (over gRPC) and Redis (for idempotency).
package main

import (
	"context"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/vallika410/conduit/internal/config"
	"github.com/vallika410/conduit/internal/db"
	"github.com/vallika410/conduit/internal/ledger"
	"github.com/vallika410/conduit/internal/pb"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	addr := config.GetEnv("LEDGER_GRPC_ADDR", ":50052")
	dsn := config.GetEnv("LEDGER_DB_DSN", "postgres://conduit:conduit@localhost:5432/ledger?sslmode=disable")
	accountAddr := config.GetEnv("ACCOUNT_GRPC_TARGET", "localhost:50051")
	redisAddr := config.GetEnv("REDIS_ADDR", "localhost:6379")

	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("ledger-service: db connect: %v", err)
	}
	defer pool.Close()

	store := ledger.NewStore(pool)
	if err := store.Migrate(ctx); err != nil {
		log.Fatalf("ledger-service: migrate: %v", err)
	}

	// Dial the account-service.
	conn, err := grpc.NewClient(accountAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("ledger-service: dial account-service: %v", err)
	}
	defer conn.Close()
	accountClient := pb.NewAccountServiceClient(conn)

	// Redis idempotency store.
	rdb := redis.NewClient(&redis.Options{Addr: redisAddr})
	if err := waitForRedis(ctx, rdb); err != nil {
		log.Fatalf("ledger-service: redis: %v", err)
	}
	defer rdb.Close()

	svc := ledger.NewService(
		store,
		ledger.NewGRPCAccountAdjuster(accountClient),
		ledger.NewRedisIdempotency(rdb),
	)

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("ledger-service: listen: %v", err)
	}

	srv := grpc.NewServer()
	pb.RegisterLedgerServiceServer(srv, ledger.NewServer(svc))

	hs := health.NewServer()
	hs.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	healthpb.RegisterHealthServer(srv, hs)
	reflection.Register(srv)

	go func() {
		<-ctx.Done()
		log.Println("ledger-service: shutting down")
		srv.GracefulStop()
	}()

	log.Printf("ledger-service: listening on %s (account=%s, redis=%s)", addr, accountAddr, redisAddr)
	if err := srv.Serve(lis); err != nil {
		log.Printf("ledger-service: serve stopped: %v", err)
		os.Exit(1)
	}
}

func waitForRedis(ctx context.Context, rdb *redis.Client) error {
	var err error
	for i := 0; i < 15; i++ {
		if err = rdb.Ping(ctx).Err(); err == nil {
			return nil
		}
		log.Printf("ledger-service: redis ping failed: %v; retrying", err)
		time.Sleep(2 * time.Second)
	}
	return err
}
