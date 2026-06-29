# Multi-stage build for ledger-service.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ledger-service ./cmd/ledger-service

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/ledger-service /ledger-service
EXPOSE 50052
USER nonroot:nonroot
ENTRYPOINT ["/ledger-service"]
