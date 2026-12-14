package model

import (
	"context"
	"database/sql"
	"sync"
	"testing"

	_ "github.com/mattn/go-sqlite3"
	"gorm.io/gorm"
)

type resetDuringPreparePool struct {
	*sql.DB
	reset func()
	once  sync.Once
}

func (pool *resetDuringPreparePool) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	// The cache already contains an entry whose sql.Stmt is still nil here.
	// PostgreSQL schema changes can reset that cache while a query prepares.
	pool.once.Do(pool.reset)
	return pool.DB.PrepareContext(ctx, query)
}

func TestPreparedStatementResetDuringPreparation(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	pool := &resetDuringPreparePool{DB: db}
	prepared := gorm.NewPreparedStmtDB(pool)
	pool.reset = prepared.Reset
	defer prepared.Close()

	// A schema reset may invalidate the in-flight statement. It must wait
	// for preparation before closing it and keep the next query usable.
	_, _ = prepared.ExecContext(context.Background(), "SELECT 1")
	if _, err := prepared.ExecContext(context.Background(), "SELECT 2"); err != nil {
		t.Fatalf("query after prepared statement reset: %v", err)
	}
}
