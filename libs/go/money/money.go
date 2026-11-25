// Package money valida os valores decimais que chegam como texto: dinheiro
// ("100.00") e quantidade de ativo ("0.00163160"). Nada aqui usa ponto
// flutuante.
//
// É a única validação desses valores no projeto: o Core usa nos pedidos da
// API, e a corretora simulada, nos pedidos de execução.
package money

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

// Limites, com folga dentro dos tipos do banco: numeric(20,2) e numeric(28,10).
const (
	amountDigits     = 15
	amountDecimals   = 2
	quantityDigits   = 18
	quantityDecimals = 10
)

// Só dígitos e um ponto: sem sinal, sem expoente, sem espaços.
var plainDecimalRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

// Amount lê um valor em reais maior que zero, com até 2 casas decimais.
func Amount(value string) (decimal.Decimal, error) {
	return positive(value, amountDigits, amountDecimals)
}

// Quantity lê uma quantidade de ativo maior que zero, com até 10 casas decimais.
func Quantity(value string) (decimal.Decimal, error) {
	return positive(value, quantityDigits, quantityDecimals)
}

// Balance lê um saldo informado em reais: como Amount, mas zero também vale.
func Balance(value string) (decimal.Decimal, error) {
	return parse(value, amountDigits, amountDecimals)
}

func positive(value string, maxDigits, maxDecimals int) (decimal.Decimal, error) {
	d, err := parse(value, maxDigits, maxDecimals)
	if err != nil {
		return decimal.Zero, err
	}
	if !d.IsPositive() {
		return decimal.Zero, errors.New("deve ser maior que zero")
	}
	return d, nil
}

// parse lê um decimal sem sinal, dentro dos limites de dígitos.
func parse(value string, maxDigits, maxDecimals int) (decimal.Decimal, error) {
	if !plainDecimalRe.MatchString(value) {
		return decimal.Zero, errors.New(`deve ser um decimal em texto, como "100.00"`)
	}
	whole, fraction, _ := strings.Cut(value, ".")
	if len(whole) > maxDigits {
		return decimal.Zero, fmt.Errorf("no máximo %d dígitos antes da vírgula", maxDigits)
	}
	if len(fraction) > maxDecimals {
		return decimal.Zero, fmt.Errorf("no máximo %d casas decimais", maxDecimals)
	}
	d, err := decimal.NewFromString(value)
	if err != nil {
		return decimal.Zero, errors.New("não é um decimal")
	}
	return d, nil
}
