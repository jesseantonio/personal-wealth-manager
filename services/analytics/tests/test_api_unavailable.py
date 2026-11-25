from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import create_engine

from analytics import api, main

# Sem o "with": o lifespan não roda, como num serviço que ainda está subindo.
client = TestClient(main.app)


def test_read_endpoints_answer_503_while_starting():
    for path in ("accounts", "holdings", "net-worth", "spending?month=2026-11"):
        resp = client.get("/api/analytics/" + path)
        assert resp.status_code == 503, path
        assert resp.json() == {"error": "o Analytics ainda está iniciando"}


def test_unknown_route_uses_the_same_error_format():
    resp = client.get("/api/analytics/nada")
    assert resp.status_code == 404
    assert set(resp.json()) == {"error"}


def test_database_down_is_a_503_and_not_a_500():
    # Uma porta em que ninguém escuta: a conexão é recusada na hora.
    unreachable = create_engine(
        "postgresql+psycopg://x:x@127.0.0.1:9/x", connect_args={"connect_timeout": 2}
    )
    app = FastAPI()
    api.install(app)
    app.dependency_overrides[api.engine] = lambda: unreachable

    resp = TestClient(app, raise_server_exceptions=False).get("/api/analytics/accounts")
    assert resp.status_code == 503
    assert resp.json() == {"error": "o banco dos resumos não respondeu"}
