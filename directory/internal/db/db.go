package db

import (
	"context"
	_ "embed"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

// Connect opens a connection pool and applies the schema.
// DATABASE_URL overrides the address, for example when Postgres runs on another
// host; otherwise it is built from the POSTGRES_* values for the directory-db container.
func Connect(ctx context.Context) (*pgxpool.Pool, error) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		dbName := os.Getenv("POSTGRES_DB")
		if dbName == "" {
			dbName = "directory"
		}
		dsn = fmt.Sprintf("postgres://%s:%s@directory-db:5432/%s",
			os.Getenv("POSTGRES_USER"), os.Getenv("POSTGRES_PASSWORD"), dbName)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return pool, nil
}
