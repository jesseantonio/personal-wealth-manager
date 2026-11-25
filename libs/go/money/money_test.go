package money

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAmount(t *testing.T) {
	for _, valid := range []string{"100.00", "0.01", "1", "100.5", "999999999999999.99"} {
		d, err := Amount(valid)
		require.NoError(t, err, valid)
		assert.True(t, d.IsPositive(), valid)
	}

	for name, invalid := range map[string]string{
		"vazio":             "",
		"zero":              "0.00",
		"negativo":          "-1.00",
		"três casas":        "1.001",
		"expoente":          "1e3",
		"vírgula":           "100,00",
		"espaço":            " 100.00",
		"dígitos demais":    "9999999999999999.00",
		"sem parte inteira": ".50",
		"texto":             "cem",
	} {
		_, err := Amount(invalid)
		assert.Error(t, err, name)
	}
}

func TestQuantity(t *testing.T) {
	d, err := Quantity("0.0000000001")
	require.NoError(t, err)
	assert.Equal(t, "0.0000000001", d.String())

	_, err = Quantity("0.00000000001")
	assert.Error(t, err, "onze casas")
	_, err = Quantity("0")
	assert.Error(t, err, "zero")
}

func TestBalance(t *testing.T) {
	for _, valid := range []string{"0", "0.00", "1234.56"} {
		_, err := Balance(valid)
		require.NoError(t, err, valid)
	}
	for _, invalid := range []string{"", "-1.00", "1.001", "1e3"} {
		_, err := Balance(invalid)
		assert.Error(t, err, invalid)
	}
}
