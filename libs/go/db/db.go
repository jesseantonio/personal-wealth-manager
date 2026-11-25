// Package db abre o pool de conexões do serviço e aplica as migrações do
// schema dele: primeiro as tabelas comuns (outbox e inbox), depois as do
// próprio serviço.
package db

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"hash/fnv"
	"io/fs"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"
)

//go:embed migrations/*.sql
var baseMigrations embed.FS

// Config é o conteúdo do segredo pwm/db/<serviço> no Secrets Manager.
type Config struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Database string `json:"dbname"`
	Username string `json:"username"`
	Password string `json:"password"`
	Schema   string `json:"schema"`
}

// DefaultMaxConns é o tamanho do pool de cada processo. Cada conexão do
// Postgres é um processo de 5 a 10 MB, então o pool é pequeno de propósito.
//
// Cada processo usa ainda uma conexão fora do pool, para o LISTEN da outbox:
// são 5 no total. O limite por usuário do banco (CONNECTION LIMIT 20, em
// infra/postgres/service.sql) comporta 3 réplicas do mesmo serviço.
const DefaultMaxConns = 4

// Open abre o pool. O schema do serviço vem do search_path do próprio usuário
// (definido pelo infra-init), então as consultas não qualificam o schema.
func Open(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	dsn := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.Username, cfg.Password),
		Host:   cfg.Host + ":" + strconv.Itoa(cfg.Port),
		Path:   "/" + cfg.Database,
	}
	return OpenDSN(ctx, dsn.String(), "")
}

// OpenDSN abre o pool a partir de uma DSN. Com searchPath não vazio, toda
// conexão usa esse schema (útil em testes, com um schema por teste).
func OpenDSN(ctx context.Context, dsn, searchPath string) (*pgxpool.Pool, error) {
	poolCfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("db: DSN inválida: %w", err)
	}
	poolCfg.MaxConns = DefaultMaxConns
	poolCfg.MaxConnIdleTime = 5 * time.Minute
	if searchPath != "" {
		poolCfg.ConnConfig.RuntimeParams["search_path"] = searchPath
	}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: sem conexão com o banco: %w", err)
	}
	return pool, nil
}

// Migrate aplica as tabelas comuns e depois as migrações do serviço (arquivos
// goose na raiz de fsys). Passe nil se o serviço ainda não tem migrações.
//
// Um advisory lock do Postgres serializa a execução, então várias réplicas
// podem subir ao mesmo tempo.
func Migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS) error {
	if err := MigrateBase(ctx, pool); err != nil {
		return err
	}
	if fsys == nil {
		return nil
	}
	return migrate(ctx, pool, fsys, goose.DefaultTablename)
}

// MigrateBase aplica só as tabelas comuns: outbox e inbox.
func MigrateBase(ctx context.Context, pool *pgxpool.Pool) error {
	fsys, err := fs.Sub(baseMigrations, "migrations")
	if err != nil {
		return err
	}
	return migrate(ctx, pool, fsys, "pwm_base_version")
}

func migrate(ctx context.Context, pool *pgxpool.Pool, fsys fs.FS, versionTable string) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer func() { _ = sqlDB.Close() }()

	store, err := database.NewStore(database.DialectPostgres, versionTable)
	if err != nil {
		return err
	}
	// O lock é por schema: réplicas do mesmo serviço esperam umas pelas
	// outras, mas serviços diferentes migram ao mesmo tempo. Quem não pega o
	// lock tenta de novo a cada segundo, por até um minuto.
	var schema string
	if err := pool.QueryRow(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
		return fmt.Errorf("db: migrações (%s): %w", versionTable, err)
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(schema))
	locker, err := lock.NewPostgresSessionLocker(
		lock.WithLockID(int64(hash.Sum64())), // só precisa ser estável por schema
		lock.WithLockTimeout(1, 60),
	)
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider("", sqlDB, fsys,
		goose.WithStore(store),
		goose.WithSessionLocker(locker),
	)
	if errors.Is(err, goose.ErrNoMigrations) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("db: migrações (%s): %w", versionTable, err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("db: migrações (%s): %w", versionTable, err)
	}
	return nil
}
