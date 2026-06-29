# conduit

A digital-wallet / ledger backend built as a small but real **Go microservices**
system. It demonstrates a clean gRPC-between-services + REST-at-the-edge
architecture with JWT auth, Postgres persistence, Redis-backed idempotency, and
Prometheus metrics.

> Money is stored in **minor units** (e.g. cents) as `int64` throughout — never
> floats — to avoid rounding errors.

---

## Architecture

```
                        ┌──────────────────────────────────────────┐
                        │                 clients                   │
                        │            (curl / web / mobile)          │
                        └───────────────────┬──────────────────────┘
                                            │ HTTPS / JSON  (port 8080)
                                            │ Bearer JWT
                            ┌───────────────▼───────────────┐
                            │          api-gateway           │
                            │  net/http REST + JWT + /metrics│
                            │  user store (Postgres: users)  │
                            └───────┬───────────────┬────────┘
                                    │ gRPC          │ gRPC
                     ┌──────────────▼──────┐   ┌─────▼─────────────────┐
                     │   account-service   │   │    ledger-service     │
                     │  balances (gRPC)    │◄──┤  transactions (gRPC)  │
                     │  Postgres: accounts │   │  Postgres: ledger     │
                     └──────────┬──────────┘   └──────┬─────────┬──────┘
                                │                      │         │
                          ┌─────▼─────┐          ┌─────▼───┐ ┌───▼────┐
                          │ Postgres  │          │ Postgres│ │ Redis  │
                          │ accounts  │          │ ledger  │ │ idemp. │
                          └───────────┘          └─────────┘ └────────┘
```

- **api-gateway** — public REST/JSON API. Authenticates requests with JWT,
  exposes Prometheus `/metrics`, and proxies to the two services over gRPC.
- **account-service** — owns accounts and balances. Balance mutations use a
  `SELECT ... FOR UPDATE` row lock so concurrent transfers stay consistent.
- **ledger-service** — records deposits/withdrawals/transfers with double-entry
  style integrity. It debits before crediting (enforcing no-overdraft), records
  the transaction, and compensates on partial failure. Redis provides
  idempotency-key dedupe so a retried request never double-spends.

---

## Tech stack

| Concern            | Choice                                         |
| ------------------ | ---------------------------------------------- |
| Language           | Go 1.25 (single module / monorepo)             |
| Inter-service RPC  | gRPC + Protocol Buffers (`google.golang.org/grpc`) |
| Public API         | REST/JSON over `net/http`                      |
| Auth               | JWT (`golang-jwt/jwt/v5`), bcrypt password hashing |
| Database           | PostgreSQL via `jackc/pgx/v5`                  |
| Idempotency cache  | Redis via `redis/go-redis/v9` (SETNX)          |
| Metrics            | Prometheus (`prometheus/client_golang`)        |
| Containers         | Multi-stage Docker → distroless                |
| Orchestration      | docker-compose (local) + Kubernetes manifests  |
| CI                 | GitHub Actions (`vet` + `build` + `test -race`)|

---

## Quick start

Requires Docker + Docker Compose.

```bash
docker compose up -d --build
# wait a few seconds for postgres/redis health checks to pass
curl -s localhost:8080/healthz
```

The gateway listens on **host port 8080**. Postgres and Redis are *not* exposed
to the host — they live on the internal compose network.

Tear down (and wipe volumes):

```bash
docker compose down -v
```

### Run the tests / build locally

```bash
make build   # go build ./...
make test    # go test ./...
make vet     # go vet ./...
```

---

## API examples

All money amounts are integer **minor units** (cents).

```bash
BASE=http://localhost:8080

# 1. Register (returns a JWT)
TOKEN=$(curl -s -X POST $BASE/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"alice@example.com","password":"hunter2"}' | jq -r .token)

# (or log in later)
curl -s -X POST $BASE/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"alice@example.com","password":"hunter2"}'

# 2. Create two accounts
A=$(curl -s -X POST $BASE/accounts -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"currency":"USD"}' | jq -r .id)
B=$(curl -s -X POST $BASE/accounts -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"currency":"USD"}' | jq -r .id)

# 3. Deposit 10.00 into account A
curl -s -X POST $BASE/transactions/deposit -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"account_id\":\"$A\",\"amount\":1000,\"idempotency_key\":\"dep-1\"}"

# 4. Transfer 4.00 from A to B
curl -s -X POST $BASE/transactions/transfer -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"source_account_id\":\"$A\",\"dest_account_id\":\"$B\",\"amount\":400,\"idempotency_key\":\"xfer-1\"}"

# 5. Withdraw 1.00 from B
curl -s -X POST $BASE/transactions/withdraw -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"account_id\":\"$B\",\"amount\":100,\"idempotency_key\":\"wd-1\"}"

# 6. Check balance + list transactions
curl -s $BASE/accounts/$A -H "Authorization: Bearer $TOKEN"
curl -s "$BASE/transactions?account_id=$A" -H "Authorization: Bearer $TOKEN"

# Prometheus metrics
curl -s localhost:8080/metrics | grep conduit_http_requests_total
```

### Endpoint summary

| Method | Path                         | Auth | Description                    |
| ------ | ---------------------------- | ---- | ----------------------------- |
| POST   | `/auth/register`             | no   | Create user, return JWT       |
| POST   | `/auth/login`                | no   | Authenticate, return JWT      |
| POST   | `/accounts`                  | yes  | Create an account             |
| GET    | `/accounts`                  | yes  | List your accounts            |
| GET    | `/accounts/{id}`             | yes  | Get one account + balance     |
| POST   | `/transactions/deposit`      | yes  | Credit an account             |
| POST   | `/transactions/withdraw`     | yes  | Debit an account              |
| POST   | `/transactions/transfer`     | yes  | Move funds between accounts   |
| GET    | `/transactions?account_id=`  | yes  | List an account's transactions|
| GET    | `/healthz`                   | no   | Liveness probe                |
| GET    | `/metrics`                   | no   | Prometheus metrics            |

---

## Kubernetes

Manifests live in [`deploy/k8s/`](deploy/k8s) — a `Namespace`, plus a
`Deployment` + `Service` for Postgres, Redis, and each of the three services.

```bash
# Build & load images into your cluster first (example for kind):
docker build -t conduit/account-service:latest -f cmd/account-service/Dockerfile .
docker build -t conduit/ledger-service:latest  -f cmd/ledger-service/Dockerfile .
docker build -t conduit/api-gateway:latest     -f cmd/api-gateway/Dockerfile .
kind load docker-image conduit/account-service:latest conduit/ledger-service:latest conduit/api-gateway:latest

kubectl apply -f deploy/k8s/
kubectl -n conduit get pods
kubectl -n conduit port-forward svc/api-gateway 8080:80
```

The gateway `Service` is a `LoadBalancer`; the gateway pods carry
`prometheus.io/scrape` annotations so a Prometheus operator can discover them.

---

## Project structure

```
conduit/
├── cmd/                         # service entrypoints (main + Dockerfile each)
│   ├── account-service/
│   ├── ledger-service/
│   └── api-gateway/
├── internal/
│   ├── account/                 # account store + gRPC server
│   ├── ledger/                  # transfer logic, gRPC server, adapters, tests
│   ├── auth/                    # JWT manager + bcrypt user store (+ tests)
│   ├── gateway/                 # REST handlers, JWT middleware, metrics
│   ├── config/                  # env-var config helpers
│   ├── db/                      # Postgres pool w/ startup retry
│   └── pb/                      # generated protobuf/gRPC code (committed)
├── proto/                       # .proto definitions
├── deploy/
│   ├── init-db.sql              # creates per-service databases
│   └── k8s/                     # Kubernetes manifests
├── docker-compose.yml
├── Makefile                     # build / test / proto / up / down
├── .github/workflows/ci.yml
├── .env.example
├── go.mod / go.sum
└── README.md
```

### Regenerating gRPC code

The generated `*.pb.go` files are **committed** so the project builds without
`protoc`. To regenerate after changing a `.proto`:

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
make proto
```

---

## Design notes

- **No-overdraft + atomicity** — `account-service.AdjustBalance` locks the row
  (`FOR UPDATE`) and refuses negative results unless `allow_negative` is set.
  Transfers debit the source first; if the credit fails, the debit is
  compensated, so balances never drift.
- **Idempotency** — every mutating ledger call accepts an `idempotency_key`.
  The first use is reserved in Redis (`SETNX`, 24h TTL); a replay returns
  `409 Conflict` instead of repeating the money movement. Keys are released if
  the underlying operation fails so the client can safely retry.
- **Separation of concerns** — the ledger's business logic (`internal/ledger/
  service.go`) depends on small interfaces (`AccountAdjuster`, `Idempotency`),
  which is what makes the table-driven unit tests possible without a database.
