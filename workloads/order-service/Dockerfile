# Stage 1: Build the application
FROM golang:1.27.4 AS builder

WORKDIR /app

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /order-service ./cmd/order-service

# Stage 2: Runtime environment
FROM alpine:3.23

WORKDIR /app

COPY --from=builder /order-service /app/order-service

USER 65534:65534

EXPOSE 8081

CMD ["/app/order-service"]