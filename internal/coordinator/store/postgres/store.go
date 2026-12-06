package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/kurwall/kurwall/internal/coordinator/metrics"
	"github.com/kurwall/kurwall/internal/platform/apperr"
	"github.com/pressly/goose/v3"

	"github.com/kurwall/kurwall/migrations"
)

// Store is the PostgreSQL-backed coordinator repository.
type Store struct {
	pool    *pgxpool.Pool
	metrics *metrics.Metrics
}

// postgresProbeTimeout bounds the scrape-time PostgreSQL ping so a hung pool
// cannot stall a Prometheus scrape.
const postgresProbeTimeout = 2 * time.Second

// SetMetrics attaches coordinator metrics, the lazy pool stat callback and the
// scrape-time PostgreSQL health probe.
func (s *Store) SetMetrics(m *metrics.Metrics) {
	s.metrics = m
	if m == nil {
		return
	}
	m.SetPostgresPoolStats(func() metrics.PoolStat {
		stat := s.pool.Stat()
		return metrics.PoolStat{
			Total: stat.TotalConns(), Idle: stat.IdleConns(),
			Acquired: stat.AcquiredConns(), Max: stat.MaxConns(),
		}
	})
	m.SetPostgresProbe(func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), postgresProbeTimeout)
		defer cancel()
		return s.pool.Ping(ctx) == nil
	})
}

// Open connects to PostgreSQL and runs embedded Goose migrations.
func Open(ctx context.Context, dsn string, maxConns int32) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse postgres dsn: %w", err)
	}
	if maxConns > 0 {
		cfg.MaxConns = maxConns
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	if err := migrate(dsn); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func migrate(dsn string) error {
	db, err := goose.OpenDBWithDriver("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open migration connection: %w", err)
	}
	defer db.Close()
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("set goose dialect: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if err := goose.UpContext(ctx, db, "postgres"); err != nil {
		return fmt.Errorf("run postgres migrations: %w", err)
	}
	return nil
}

// Health verifies PostgreSQL connectivity.
func (s *Store) Health(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		return apperr.Unavailable("POSTGRES_UNAVAILABLE", "postgres is unavailable", err)
	}
	return nil
}

// Close releases the connection pool.
func (s *Store) Close() { s.pool.Close() }

// Pool exposes the pool for integration tests and probes.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }
