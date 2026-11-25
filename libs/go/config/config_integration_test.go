//go:build integration

package config_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
	"github.com/jesseantonio/personal-wealth-manager/libs/go/db"
)

func useMiniStack(t *testing.T) {
	t.Helper()
	endpoint := os.Getenv("PWM_TEST_AWS_ENDPOINT")
	if endpoint == "" {
		t.Fatal("defina PWM_TEST_AWS_ENDPOINT (rode os testes com scripts/test-integration.sh)")
	}
	t.Setenv("AWS_ENDPOINT_URL", endpoint)
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
}

// O segredo criado pelo infra-init é o que os serviços leem para abrir o banco.
func TestSecretReadsDatabaseCredentials(t *testing.T) {
	useMiniStack(t)

	var cfg db.Config
	require.NoError(t, config.Secret(t.Context(), "pwm/db/collector", &cfg))

	assert.Equal(t, "collector", cfg.Username)
	assert.Equal(t, "market", cfg.Schema)
	assert.Equal(t, "postgres", cfg.Host)
	assert.Equal(t, 5432, cfg.Port)
	assert.Equal(t, "pwm", cfg.Database)
	assert.Len(t, cfg.Password, 32)
}

func TestSecretFailsForMissingSecret(t *testing.T) {
	useMiniStack(t)

	var cfg db.Config
	err := config.Secret(t.Context(), "pwm/db/nao-existe", &cfg)
	assert.ErrorContains(t, err, "pwm/db/nao-existe")
}
