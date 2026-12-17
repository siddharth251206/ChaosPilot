# Stage 1: Build the application
FROM golang:1.27.4 AS builder

WORKDIR /app

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /chaospilot-api ./cmd/api

# Stage 2: Runtime environment
FROM alpine:3.23

WORKDIR /app

COPY --from=builder /chaospilot-api /app/chaospilot-api

USER 65534:65534

EXPOSE 8080

CMD ["/app/chaospilot-api"]