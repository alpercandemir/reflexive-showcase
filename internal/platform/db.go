package platform

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

type DBConfig struct {
	Host             string
	Port             string
	Database         string
	MigratorUser     string
	MigratorPassword string
	OrdersUser       string
	OrdersPassword   string
	PaymentsUser     string
	PaymentsPassword string
}

func DBConfigFromEnv() DBConfig {
	return DBConfig{
		Host:             envOr("DATABASE_HOST", "127.0.0.1"),
		Port:             envOr("DATABASE_PORT", "5439"),
		Database:         envOr("DATABASE_NAME", "reflexive_showcase"),
		MigratorUser:     envOr("DB_MIGRATOR_USER", "migrator_role"),
		MigratorPassword: envOr("DB_MIGRATOR_PASSWORD", "migrator_dev_password"),
		OrdersUser:       envOr("DB_ORDERS_USER", "orders_role"),
		OrdersPassword:   envOr("DB_ORDERS_PASSWORD", "orders_dev_password"),
		PaymentsUser:     envOr("DB_PAYMENTS_USER", "payments_role"),
		PaymentsPassword: envOr("DB_PAYMENTS_PASSWORD", "payments_dev_password"),
	}
}

func (c DBConfig) DSN(user, password string) string {
	return fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=disable", user, password, c.Host, c.Port, c.Database)
}

type DBPools struct {
	Migrator *pgxpool.Pool
	Orders   *pgxpool.Pool
	Payments *pgxpool.Pool
}

func OpenPools(ctx context.Context, cfg DBConfig) (*DBPools, error) {
	migrator, err := pgxpool.New(ctx, cfg.DSN(cfg.MigratorUser, cfg.MigratorPassword))
	if err != nil {
		return nil, fmt.Errorf("open migrator pool: %w", err)
	}
	if err := migrator.Ping(ctx); err != nil {
		migrator.Close()
		return nil, fmt.Errorf("ping migrator pool at %s:%s (hint: run `make up` or `make reset` for disposable PostgreSQL): %w", cfg.Host, cfg.Port, err)
	}

	orders, err := pgxpool.New(ctx, cfg.DSN(cfg.OrdersUser, cfg.OrdersPassword))
	if err != nil {
		migrator.Close()
		return nil, fmt.Errorf("open orders pool: %w", err)
	}
	if err := orders.Ping(ctx); err != nil {
		migrator.Close()
		orders.Close()
		return nil, fmt.Errorf("ping orders pool: %w", err)
	}

	payments, err := pgxpool.New(ctx, cfg.DSN(cfg.PaymentsUser, cfg.PaymentsPassword))
	if err != nil {
		migrator.Close()
		orders.Close()
		return nil, fmt.Errorf("open payments pool: %w", err)
	}
	if err := payments.Ping(ctx); err != nil {
		migrator.Close()
		orders.Close()
		payments.Close()
		return nil, fmt.Errorf("ping payments pool: %w", err)
	}

	return &DBPools{
		Migrator: migrator,
		Orders:   orders,
		Payments: payments,
	}, nil
}

func (p *DBPools) Close() {
	if p == nil {
		return
	}
	if p.Orders != nil {
		p.Orders.Close()
	}
	if p.Payments != nil {
		p.Payments.Close()
	}
	if p.Migrator != nil {
		p.Migrator.Close()
	}
}

// RunMigrations applies all SQL files in migrationsDir in lexical order using migrator_role.
func RunMigrations(ctx context.Context, migrator *pgxpool.Pool, migrationsDir string) error {
	_, err := migrator.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS orders.schema_migrations (
			filename TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)
	`)
	if err != nil {
		return fmt.Errorf("ensure schema_migrations table: %w", err)
	}

	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		return fmt.Errorf("read migrations dir %s: %w", migrationsDir, err)
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			files = append(files, entry.Name())
		}
	}
	sort.Strings(files)

	for _, name := range files {
		var alreadyApplied bool
		if err := migrator.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM orders.schema_migrations WHERE filename = $1)`, name).Scan(&alreadyApplied); err != nil {
			return fmt.Errorf("check migration %s: %w", name, err)
		}
		if alreadyApplied {
			continue
		}
		sqlBytes, err := os.ReadFile(filepath.Join(migrationsDir, name))
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		tx, err := migrator.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("exec migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO orders.schema_migrations (filename) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record migration %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %s: %w", name, err)
		}
	}
	return nil
}

// TruncateAllTables resets disposable test data while preserving schemas, migrations, and roles.
func TruncateAllTables(ctx context.Context, migrator *pgxpool.Pool) error {
	rows, err := migrator.Query(ctx, `
		SELECT table_schema || '.' || table_name
		FROM information_schema.tables
		WHERE table_schema IN ('orders', 'payments')
		  AND table_type = 'BASE TABLE'
		  AND table_name <> 'schema_migrations'
		ORDER BY table_schema, table_name
	`)
	if err != nil {
		return fmt.Errorf("list tables for truncate: %w", err)
	}
	defer rows.Close()

	var tables []string
	for rows.Next() {
		var tbl string
		if err := rows.Scan(&tbl); err != nil {
			return err
		}
		tables = append(tables, tbl)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(tables) == 0 {
		return nil
	}
	_, err = migrator.Exec(ctx, "TRUNCATE TABLE "+strings.Join(tables, ", ")+" RESTART IDENTITY CASCADE")
	if err != nil {
		return fmt.Errorf("truncate tables: %w", err)
	}
	return nil
}

func FindRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not locate go.mod from working directory")
		}
		dir = parent
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}
