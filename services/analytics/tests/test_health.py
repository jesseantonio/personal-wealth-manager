from fastapi.testclient import TestClient

from analytics import main

client = TestClient(main.app)


def test_health_is_ok():
    resp = client.get("/health")
    assert resp.status_code == 200
    assert resp.json() == {"status": "ok"}


def test_ready_ok_without_checks(monkeypatch):
    monkeypatch.setattr(main, "READY_CHECKS", {})
    resp = client.get("/ready")
    assert resp.status_code == 200
    assert resp.json()["status"] == "ready"


def test_ready_unavailable_when_a_check_fails(monkeypatch):
    async def failing() -> None:
        raise ConnectionError("db down")

    monkeypatch.setattr(main, "READY_CHECKS", {"db": failing})
    resp = client.get("/ready")
    assert resp.status_code == 503
    assert resp.json()["checks"]["db"] == "db down"
