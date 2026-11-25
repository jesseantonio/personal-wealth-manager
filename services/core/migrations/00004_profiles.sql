-- Perfis (ADR-036): mais de uma pessoa no mesmo sistema. Cada conta e cada
-- salário é de um perfil; o resto (lançamentos, ordens, financiamentos,
-- assinaturas) é de um perfil pela conta.
--
-- Tudo o que já existia fica no perfil Principal, que também é o perfil de
-- quem não diz qual quer (os scripts, o seed, os cenários de falha).

-- +goose Up
CREATE TABLE profile (
    id         uuid PRIMARY KEY,
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO profile (id, name) VALUES ('0193a1c4-0000-7000-8000-000000000001', 'Principal');

ALTER TABLE account
    ADD COLUMN profile_id uuid NOT NULL DEFAULT '0193a1c4-0000-7000-8000-000000000001' REFERENCES profile (id);
ALTER TABLE salary
    ADD COLUMN profile_id uuid NOT NULL DEFAULT '0193a1c4-0000-7000-8000-000000000001' REFERENCES profile (id);

CREATE INDEX account_profile_idx ON account (profile_id);

-- +goose Down
DROP INDEX account_profile_idx;
ALTER TABLE salary DROP COLUMN profile_id;
ALTER TABLE account DROP COLUMN profile_id;
DROP TABLE profile;
