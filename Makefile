.PHONY: build test vet proto up down clean tidy run-local

# Build all binaries.
build:
	go build ./...

# Run the unit test suite.
test:
	go test ./... -count=1

# Static analysis.
vet:
	go vet ./...

# Regenerate gRPC Go code from the .proto files.
# Requires protoc + protoc-gen-go + protoc-gen-go-grpc on PATH.
proto:
	protoc \
		--go_out=. --go_opt=module=github.com/vallika410/conduit \
		--go-grpc_out=. --go-grpc_opt=module=github.com/vallika410/conduit \
		proto/account.proto proto/ledger.proto

# Bring the full stack up (postgres + redis + 3 services), rebuilding images.
up:
	docker compose up -d --build

# Tear the stack down and remove volumes.
down:
	docker compose down -v

# Tidy module dependencies.
tidy:
	go mod tidy

clean:
	go clean
	rm -rf out/
