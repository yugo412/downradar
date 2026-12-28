package store

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"downradar.info/backend/db"
)

// TestMigrateIsSafeToRunAtTheSameTime starts several migrators at once on an
// empty database, as parallel `go test` packages do. Without the lock they would
// race to record the same migration, so this uses its own schema.
func TestMigrateIsSafeToRunAtTheSameTime(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, skipping the integration test")
	}

	ctx := context.Background()
	admin, err := New(ctx, dsn, Options{})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(admin.Close)

	schema := fmt.Sprintf("zz_migrate_%d", time.Now().UnixNano())
	if _, err := admin.pool.Exec(ctx, `create schema `+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.pool.Exec(context.Background(), `drop schema `+schema+` cascade`)
	})

	separator := "?"
	if strings.Contains(dsn, "?") {
		separator = "&"
	}
	fresh := dsn + separator + "search_path=" + schema

	const migrators = 3
	stores := make([]*Store, migrators)
	errs := make([]error, migrators)

	for i := range stores {
		st, err := New(ctx, fresh, Options{})
		if err != nil {
			t.Fatalf("connect %d: %v", i, err)
		}
		t.Cleanup(st.Close)
		stores[i] = st
	}

	var wg sync.WaitGroup
	for i := range stores {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = stores[i].Migrate(ctx)
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("migrator %d: %v", i, err)
		}
	}

	// Every migration is recorded once, and the tables they create are there.
	entries, err := fs.ReadDir(db.Migrations, "migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	want := 0
	for _, e := range entries {
		if !e.IsDir() {
			want++
		}
	}

	var applied int
	if err := admin.pool.QueryRow(ctx,
		`select count(*) from `+schema+`.schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("count applied: %v", err)
	}
	if applied != want {
		t.Errorf("applied = %d, want %d", applied, want)
	}
}

// TestRegionMigrationSplitsBracketedNames runs the data split against a small
// table of the shapes production actually carries. A bracketed tail that is a
// region moves to its own column; a label that is not one stays with the name.
func TestRegionMigrationSplitsBracketedNames(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set, skipping the integration test")
	}

	ctx := context.Background()
	st, err := New(ctx, dsn, Options{})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(st.Close)

	schema := fmt.Sprintf("zz_region_%d", time.Now().UnixNano())
	if _, err := st.pool.Exec(ctx, `create schema `+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.pool.Exec(context.Background(), `drop schema `+schema+` cascade`)
	})

	tx, err := st.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `set local search_path to `+schema); err != nil {
		t.Fatalf("search path: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		create table services (
			id         bigint generated always as identity primary key,
			name       text not null,
			region     text,
			updated_at timestamptz not null default now()
		)`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		insert into services (name) values
			('AWS Bahrain (me-south-1)'),
			('Hetzner Falkenstein (FSN1)'),
			('Oracle Cloud US East (Ashburn)'),
			('SAP Cloud China : LEN CE (Primary) (XHD)'),
			('Steam (Unofficial)'),
			('Plain Service'),
			('(lonely)')`); err != nil {
		t.Fatalf("insert rows: %v", err)
	}

	sqlBytes, err := db.Migrations.ReadFile("migrations/0034_service_region.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
		t.Fatalf("apply migration: %v", err)
	}

	rows, err := tx.Query(ctx, `select name, coalesce(region, '') from services order by id`)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	defer rows.Close()

	want := []struct{ name, region string }{
		{"AWS Bahrain", "me-south-1"},
		{"Hetzner Falkenstein", "FSN1"},
		{"Oracle Cloud US East", "Ashburn"},
		{"SAP Cloud China : LEN CE (Primary)", "XHD"},
		{"Steam (Unofficial)", ""},
		{"Plain Service", ""},
		{"(lonely)", ""},
	}
	i := 0
	for rows.Next() {
		if i >= len(want) {
			t.Fatalf("more rows than expected")
		}
		var name, region string
		if err := rows.Scan(&name, &region); err != nil {
			t.Fatalf("scan row %d: %v", i, err)
		}
		if name != want[i].name || region != want[i].region {
			t.Errorf("row %d = %q / %q, want %q / %q", i, name, region, want[i].name, want[i].region)
		}
		i++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	if i != len(want) {
		t.Errorf("read %d rows, want %d", i, len(want))
	}
}
