// Package config lê a configuração do ambiente e os segredos do Secrets
// Manager. Nada é fixo no código: endpoints, nomes e credenciais vêm de fora.
package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

// String devolve a variável de ambiente, ou def se ela estiver vazia.
func String(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Required devolve a variável de ambiente, ou erro se ela estiver vazia.
func Required(key string) (string, error) {
	v := os.Getenv(key)
	if v == "" {
		return "", fmt.Errorf("config: defina a variável %s", key)
	}
	return v, nil
}

// Int devolve a variável como inteiro, ou def se ela estiver vazia.
func Int(key string, def int) (int, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("config: %s deve ser um inteiro: %w", key, err)
	}
	return n, nil
}

// Seconds devolve a variável, dada em segundos, como duração. Zero é aceito;
// valor negativo é erro.
func Seconds(key string, def time.Duration) (time.Duration, error) {
	return duration(key, def, time.Second, false)
}

// Millis devolve a variável, dada em milissegundos, como duração. Zero é
// aceito; valor negativo é erro.
func Millis(key string, def time.Duration) (time.Duration, error) {
	return duration(key, def, time.Millisecond, false)
}

// PositiveSeconds é como Seconds, para um prazo: zero também é erro. Um prazo
// zero quase nunca é "sem espera"; costuma virar "sem prazo" ou "já venceu".
func PositiveSeconds(key string, def time.Duration) (time.Duration, error) {
	return duration(key, def, time.Second, true)
}

// PositiveMillis é como Millis, para um prazo: zero também é erro.
func PositiveMillis(key string, def time.Duration) (time.Duration, error) {
	return duration(key, def, time.Millisecond, true)
}

func duration(key string, def, unit time.Duration, positive bool) (time.Duration, error) {
	n, err := Int(key, int(def/unit))
	if err != nil {
		return 0, err
	}
	if positive && n <= 0 {
		return 0, fmt.Errorf("config: %s deve ser maior que zero", key)
	}
	if n < 0 {
		return 0, fmt.Errorf("config: %s não pode ser negativo", key)
	}
	return time.Duration(n) * unit, nil
}

// Fraction devolve a variável como uma fração de 0 a 1 (uma taxa de falha,
// por exemplo), ou def se ela estiver vazia.
func Fraction(key string, def float64) (float64, error) {
	v := os.Getenv(key)
	if v == "" {
		return def, nil
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 || f > 1 {
		return 0, fmt.Errorf("config: %s deve ser um número de 0 a 1", key)
	}
	return f, nil
}

// MillisList devolve a variável, uma lista de milissegundos separados por
// vírgula ("1000,5000,15000"), como durações. Vazia, devolve nil.
func MillisList(key string) ([]time.Duration, error) {
	v := os.Getenv(key)
	if v == "" {
		return nil, nil
	}
	var out []time.Duration
	for _, part := range strings.Split(v, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("config: %s deve ser uma lista de milissegundos separados por vírgula", key)
		}
		out = append(out, time.Duration(n)*time.Millisecond)
	}
	return out, nil
}

// Secret lê o segredo secretID do Secrets Manager e decodifica o JSON em out.
//
// O cliente usa as variáveis padrão da AWS: AWS_ENDPOINT_URL (o MiniStack,
// localmente), AWS_REGION, AWS_ACCESS_KEY_ID e AWS_SECRET_ACCESS_KEY.
func Secret(ctx context.Context, secretID string, out any) error {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return fmt.Errorf("config: AWS: %w", err)
	}
	client := secretsmanager.NewFromConfig(awsCfg)

	res, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &secretID})
	if err != nil {
		return fmt.Errorf("config: segredo %s: %w", secretID, err)
	}
	if res.SecretString == nil {
		return fmt.Errorf("config: segredo %s não tem valor em texto", secretID)
	}
	if err := json.Unmarshal([]byte(*res.SecretString), out); err != nil {
		return fmt.Errorf("config: segredo %s não é o JSON esperado: %w", secretID, err)
	}
	return nil
}
