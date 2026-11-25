-- Cria (ou atualiza) o usuário e o schema de um serviço. Idempotente.
-- Variáveis psql: role, password, schema.
--
-- Resultado: o usuário é dono do próprio schema e não tem permissão nenhuma
-- nos schemas dos outros serviços ("permission denied for schema").

SELECT format('CREATE ROLE %I LOGIN', :'role')
 WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = :'role') \gexec

SELECT format('ALTER ROLE %I WITH LOGIN PASSWORD %L CONNECTION LIMIT 20', :'role', :'password') \gexec

SELECT format('GRANT CONNECT ON DATABASE %I TO %I', current_database(), :'role') \gexec

SELECT format('CREATE SCHEMA IF NOT EXISTS %I AUTHORIZATION %I', :'schema', :'role') \gexec
SELECT format('ALTER SCHEMA %I OWNER TO %I', :'schema', :'role') \gexec
SELECT format('REVOKE ALL ON SCHEMA %I FROM PUBLIC', :'schema') \gexec

-- Tabelas sem schema explícito (inclusive as de versão do goose e do Alembic)
-- ficam no schema do próprio serviço.
SELECT format('ALTER ROLE %I SET search_path = %I', :'role', :'schema') \gexec
