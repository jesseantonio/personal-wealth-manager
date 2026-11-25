//go:build integration

package db_test

import (
	"net/url"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
)

// Os outros testes usam o superusuário, num schema por teste. Este usa o
// usuário de verdade de um serviço, com as credenciais do Secrets Manager:
// é o caminho que os serviços percorrem ao subir.
func TestServiceRoleMigratesItsOwnSchemaAndNothingElse(t *testing.T) {
	endpoint, dsn := os.Getenv("PWM_TEST_AWS_ENDPOINT"), os.Getenv("PWM_TEST_PG_DSN")
	if endpoint == "" || dsn == "" {
		t.Fatal("defina PWM_TEST_AWS_ENDPOINT e PWM_TEST_PG_DSN (rode os testes com scripts/test-integration.sh)")
	}
	t.Setenv("AWS_ENDPOINT_URL", endpoint)
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	var cfg db.Config
	require.NoError(t, config.Secret(t.Context(), "pwm/db/notification", &cfg))

	// O segredo aponta para o nome do contêiner. Daqui de fora, o banco está
	// na porta publicada para os testes.
	testURL, err := url.Parse(dsn)
	require.NoError(t, err)
	cfg.Host = testURL.Hostname()
	cfg.Port, err = strconv.Atoi(testURL.Port())
	require.NoError(t, err)

	pool, err := db.Open(t.Context(), cfg)
	require.NoError(t, err)
	defer pool.Close()

	var schema string
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT current_schema()`).Scan(&schema))
	assert.Equal(t, "notification", schema, "o schema vem do search_path do usuário")

	require.NoError(t, db.Migrate(t.Context(), pool, nil))
	require.NoError(t, db.Migrate(t.Context(), pool, nil), "rodar de novo não muda nada")

	var tables []string
	require.NoError(t, pool.QueryRow(t.Context(), `
		SELECT array_agg(table_name::text ORDER BY table_name)
		  FROM information_schema.tables
		 WHERE table_schema = 'notification' AND table_name IN ('inbox', 'outbox', 'pwm_base_version')`).
		Scan(&tables))
	assert.Equal(t, []string{"inbox", "outbox", "pwm_base_version"}, tables)

	_, err = pool.Exec(t.Context(), `SELECT 1 FROM core.outbox`)
	assert.ErrorContains(t, err, "permission denied for schema core")
}
