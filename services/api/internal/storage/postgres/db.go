package postgres

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// DefaultMaxConns is the provisional bounded pool maximum for the single-instance MVP control plane.
	DefaultMaxConns int32 = 5
	// DefaultMinConns avoids holding idle connections before traffic arrives.
	DefaultMinConns int32 = 0
	// DefaultConnectTimeout bounds pool establishment and initial Ping.
	DefaultConnectTimeout = 5 * time.Second
	// DefaultQueryTimeout bounds individual repository database operations.
	DefaultQueryTimeout = 5 * time.Second
	// DefaultMaxConnLifetime recycles connections periodically.
	DefaultMaxConnLifetime = 30 * time.Minute
	// DefaultMaxConnIdleTime releases unused connections promptly.
	DefaultMaxConnIdleTime = 5 * time.Minute
)

// Config configures a bounded PostgreSQL connection pool.
type Config struct {
	DSN             string
	MaxConns        int32
	MinConns        int32
	ConnectTimeout  time.Duration
	QueryTimeout    time.Duration
	MaxConnLifetime time.Duration
	MaxConnIdleTime time.Duration
}

// Validate validates cfg and returns a normalized copy with provisional defaults applied.
// Error messages never include the raw DSN or password.
func (c Config) Validate() (Config, error) {
	out := c
	out.DSN = strings.TrimSpace(out.DSN)
	if out.DSN == "" {
		return Config{}, fmt.Errorf("%w: postgres DSN must not be empty", ErrInvalidInput)
	}
	u, err := url.Parse(out.DSN)
	if err != nil {
		return Config{}, fmt.Errorf("%w: invalid postgres DSN format", ErrInvalidInput)
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return Config{}, fmt.Errorf("%w: postgres DSN scheme must be postgres or postgresql", ErrInvalidInput)
	}
	if u.Host == "" {
		return Config{}, fmt.Errorf("%w: postgres DSN must include host", ErrInvalidInput)
	}
	dbName := strings.TrimPrefix(u.Path, "/")
	if dbName == "" || strings.Contains(dbName, "/") {
		return Config{}, fmt.Errorf("%w: postgres DSN must specify a single database name", ErrInvalidInput)
	}

	if out.MaxConns == 0 {
		out.MaxConns = DefaultMaxConns
	}
	if out.MaxConns < 1 {
		return Config{}, fmt.Errorf("%w: MaxConns must be >= 1, got %d", ErrInvalidInput, out.MaxConns)
	}
	if out.MinConns < 0 {
		return Config{}, fmt.Errorf("%w: MinConns must be >= 0, got %d", ErrInvalidInput, out.MinConns)
	}
	if out.MinConns > out.MaxConns {
		return Config{}, fmt.Errorf("%w: MinConns (%d) must not exceed MaxConns (%d)", ErrInvalidInput, out.MinConns, out.MaxConns)
	}

	if out.ConnectTimeout == 0 {
		out.ConnectTimeout = DefaultConnectTimeout
	}
	if out.ConnectTimeout <= 0 {
		return Config{}, fmt.Errorf("%w: ConnectTimeout must be positive, got %s", ErrInvalidInput, out.ConnectTimeout)
	}

	if out.QueryTimeout == 0 {
		out.QueryTimeout = DefaultQueryTimeout
	}
	if out.QueryTimeout <= 0 {
		return Config{}, fmt.Errorf("%w: QueryTimeout must be positive, got %s", ErrInvalidInput, out.QueryTimeout)
	}

	if out.MaxConnLifetime == 0 {
		out.MaxConnLifetime = DefaultMaxConnLifetime
	}
	if out.MaxConnLifetime <= 0 {
		return Config{}, fmt.Errorf("%w: MaxConnLifetime must be positive, got %s", ErrInvalidInput, out.MaxConnLifetime)
	}

	if out.MaxConnIdleTime == 0 {
		out.MaxConnIdleTime = DefaultMaxConnIdleTime
	}
	if out.MaxConnIdleTime <= 0 {
		return Config{}, fmt.Errorf("%w: MaxConnIdleTime must be positive, got %s", ErrInvalidInput, out.MaxConnIdleTime)
	}

	return out, nil
}

// RedactedDSN returns a log-safe DSN with any password replaced by "REDACTED".
func RedactedDSN(rawDSN string) string {
	u, err := url.Parse(strings.TrimSpace(rawDSN))
	if err != nil {
		return "<invalid-dsn>"
	}
	if u.User != nil {
		if _, hasPass := u.User.Password(); hasPass {
			u.User = url.UserPassword(u.User.Username(), "REDACTED")
		}
	}
	return u.String()
}

// BuildDSN constructs a properly percent-encoded PostgreSQL URI from discrete fields
// so passwords containing special characters (@, :, /, ?, #, %, &) are handled safely.
func BuildDSN(host, port, database, user, password, sslMode string) string {
	if port == "" {
		port = "5432"
	}
	if sslMode == "" {
		sslMode = "disable"
	}
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(user, password),
		Host:   host + ":" + port,
		Path:   "/" + database,
	}
	q := u.Query()
	q.Set("sslmode", sslMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// DB wraps a bounded pgxpool.Pool with explicit per-operation timeouts.
type DB struct {
	pool         *pgxpool.Pool
	queryTimeout time.Duration
}

// Open validates cfg, initializes a bounded pgxpool.Pool, and verifies connectivity via Ping.
func Open(ctx context.Context, cfg Config) (*DB, error) {
	if ctx == nil {
		return nil, fmt.Errorf("%w: context must not be nil", ErrInvalidInput)
	}
	validated, err := cfg.Validate()
	if err != nil {
		return nil, err
	}

	poolCfg, err := pgxpool.ParseConfig(validated.DSN)
	if err != nil {
		return nil, fmt.Errorf("%w: parse postgres pool config", ErrInvalidInput)
	}
	poolCfg.MaxConns = validated.MaxConns
	poolCfg.MinConns = validated.MinConns
	poolCfg.MaxConnLifetime = validated.MaxConnLifetime
	poolCfg.MaxConnIdleTime = validated.MaxConnIdleTime
	poolCfg.ConnConfig.ConnectTimeout = validated.ConnectTimeout

	connectCtx, cancel := context.WithTimeout(ctx, validated.ConnectTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(connectCtx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create postgres pool: %w", ErrStorageUnavailable)
	}

	db := &DB{pool: pool, queryTimeout: validated.QueryTimeout}
	if err := db.Ping(connectCtx); err != nil {
		pool.Close()
		return nil, err
	}
	return db, nil
}

// Ping verifies live database connectivity within the configured query timeout.
func (db *DB) Ping(ctx context.Context) error {
	if db == nil || db.pool == nil {
		return fmt.Errorf("ping postgres: %w: pool is closed", ErrStorageUnavailable)
	}
	opCtx, cancel := context.WithTimeout(ctx, db.queryTimeout)
	defer cancel()
	if err := db.pool.Ping(opCtx); err != nil {
		return classifyError("ping postgres", err)
	}
	return nil
}

// Close gracefully closes all pooled connections. Safe to call on a nil receiver.
func (db *DB) Close() {
	if db != nil && db.pool != nil {
		db.pool.Close()
	}
}

// MaxConns reports the configured pool maximum (0 if closed).
func (db *DB) MaxConns() int32 {
	if db == nil || db.pool == nil {
		return 0
	}
	return db.pool.Config().MaxConns
}
