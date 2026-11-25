package config_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/jesseantonio/personal-wealth-manager/libs/go/config"
)

func TestDurationsUseTheDefaultWhenEmpty(t *testing.T) {
	t.Setenv("PWM_TEST_DURATION", "")

	d, err := config.Seconds("PWM_TEST_DURATION", 60*time.Second)
	require.NoError(t, err)
	assert.Equal(t, 60*time.Second, d)

	d, err = config.PositiveMillis("PWM_TEST_DURATION", 5*time.Second)
	require.NoError(t, err)
	assert.Equal(t, 5*time.Second, d)
}

func TestDurationsRejectNegativeValues(t *testing.T) {
	t.Setenv("PWM_TEST_DURATION", "-1")

	for name, read := range map[string]func(string, time.Duration) (time.Duration, error){
		"Seconds":         config.Seconds,
		"Millis":          config.Millis,
		"PositiveSeconds": config.PositiveSeconds,
		"PositiveMillis":  config.PositiveMillis,
	} {
		_, err := read("PWM_TEST_DURATION", time.Second)
		assert.Error(t, err, name)
	}
}

// Zero é uma latência válida, mas não é um prazo: um cliente HTTP com prazo
// zero não tem prazo, e uma ordem com prazo zero já nasce vencida.
func TestOnlyDeadlinesRejectZero(t *testing.T) {
	t.Setenv("PWM_TEST_DURATION", "0")

	d, err := config.Millis("PWM_TEST_DURATION", time.Second)
	require.NoError(t, err)
	assert.Zero(t, d)

	_, err = config.PositiveMillis("PWM_TEST_DURATION", time.Second)
	require.ErrorContains(t, err, "PWM_TEST_DURATION")
	_, err = config.PositiveSeconds("PWM_TEST_DURATION", time.Second)
	require.Error(t, err)
}

func TestFraction(t *testing.T) {
	t.Setenv("PWM_TEST_RATE", "")
	rate, err := config.Fraction("PWM_TEST_RATE", 0.1)
	require.NoError(t, err)
	assert.InDelta(t, 0.1, rate, 1e-9)

	t.Setenv("PWM_TEST_RATE", "1")
	rate, err = config.Fraction("PWM_TEST_RATE", 0)
	require.NoError(t, err)
	assert.InDelta(t, 1.0, rate, 1e-9)

	for _, invalid := range []string{"-0.1", "1.5", "metade"} {
		t.Setenv("PWM_TEST_RATE", invalid)
		_, err := config.Fraction("PWM_TEST_RATE", 0)
		assert.Error(t, err, invalid)
	}
}
