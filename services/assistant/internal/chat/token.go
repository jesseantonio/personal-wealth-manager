package chat

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
)

// Tokens guarda o token da assinatura (claude setup-token) no Secrets
// Manager, como os outros segredos do sistema. Nunca no disco do serviço,
// nunca no log, e nunca volta numa resposta.
type Tokens interface {
	Get(ctx context.Context) (string, error)
	Set(ctx context.Context, token string) error
}

// SecretTokens é o token no Secrets Manager (MiniStack), no segredo id.
type SecretTokens struct {
	id     string
	client *secretsmanager.Client

	mu     sync.Mutex
	cached *string
}

// NewSecretTokens cria o acesso ao segredo id (CLAUDE_SECRET_ID), com as
// variáveis padrão da AWS (AWS_ENDPOINT_URL aponta para o MiniStack).
func NewSecretTokens(ctx context.Context, id string) (*SecretTokens, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	return &SecretTokens{id: id, client: secretsmanager.NewFromConfig(cfg)}, nil
}

type secretValue struct {
	OAuthToken string `json:"oauth_token"`
}

// Get devolve o token, ou "" se a assinatura não foi conectada.
func (s *SecretTokens) Get(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached != nil {
		return *s.cached, nil
	}
	res, err := s.client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &s.id})
	var notFound *smtypes.ResourceNotFoundException
	switch {
	case errors.As(err, &notFound):
		// O segredo existe (Terraform), mas ainda não tem valor: não conectado.
		empty := ""
		s.cached = &empty
		return "", nil
	case err != nil:
		return "", err
	}
	var v secretValue
	if res.SecretString != nil {
		_ = json.Unmarshal([]byte(*res.SecretString), &v)
	}
	s.cached = &v.OAuthToken
	return v.OAuthToken, nil
}

// Set troca o token. Vazio desconecta.
func (s *SecretTokens) Set(ctx context.Context, token string) error {
	raw, err := json.Marshal(secretValue{OAuthToken: token})
	if err != nil {
		return err
	}
	value := string(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err = s.client.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: &s.id, SecretString: &value})
	var notFound *smtypes.ResourceNotFoundException
	if errors.As(err, &notFound) {
		// Sem o segredo (um ambiente antigo, de antes do Terraform novo): cria.
		_, err = s.client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: &s.id, SecretString: &value})
	}
	if err != nil {
		return err
	}
	s.cached = &token
	return nil
}
