//go:build integration

package db_test

import (
	"context"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/testenv"
)

var serviceMigrations = fstest.MapFS{
	"00001_widget.sql": {Data: []byte("-- +goose Up\nCREATE TABLE widget (id int PRIMARY KEY);\n")},
}

func tables(t *testing.T, query func(dest any) error) []string {
	t.Helper()
	var names []string
	require.NoError(t, query(&names))
	return names
}

func TestMigrateCreatesBaseAndServiceTables(t *testing.T) {
	pool := testenv.Postgres(t) // já aplicou as tabelas comuns

	// Três réplicas subindo ao mesmo tempo: o advisory lock serializa.
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			assert.NoError(t, db.Migrate(context.Background(), pool, serviceMigrations))
		})
	}
	wg.Wait()

	// Rodar de novo não muda nada.
	require.NoError(t, db.Migrate(t.Context(), pool, serviceMigrations))

	names := tables(t, func(dest any) error {
		return pool.QueryRow(t.Context(), `
			SELECT array_agg(table_name::text ORDER BY table_name)
			  FROM information_schema.tables
			 WHERE table_schema = current_schema()`).Scan(dest)
	})
	assert.Equal(t, []string{"goose_db_version", "inbox", "outbox", "pwm_base_version", "widget"}, names)
}

func TestMigrateWithoutServiceMigrations(t *testing.T) {
	pool := testenv.Postgres(t)
	require.NoError(t, db.Migrate(t.Context(), pool, nil))
	require.NoError(t, db.Migrate(t.Context(), pool, fstest.MapFS{}))
}
