# Multi-stage build for account-service.
FROM golang:1.25 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/account-service ./cmd/account-service

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/account-service /account-service
EXPOSE 50051
USER nonroot:nonroot
ENTRYPOINT ["/account-service"]
