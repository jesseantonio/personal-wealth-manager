-- Regras gerais do banco, aplicadas uma vez pelo infra-init (como superusuário).
-- Variável psql: dbname.

-- Ninguém usa o schema public: cada serviço tem o seu.
REVOKE ALL ON SCHEMA public FROM PUBLIC;

-- Só quem recebe GRANT explícito se conecta ou cria tabelas temporárias.
REVOKE CONNECT, TEMPORARY ON DATABASE :"dbname" FROM PUBLIC;
