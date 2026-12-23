import pytest
from fastapi.testclient import TestClient
from sqlalchemy import create_engine, text
from sqlalchemy.exc import DBAPIError
from sqlalchemy.orm import sessionmaker

from market.db import make_engine
from market.main import create_app
from tests.conftest import make_settings


@pytest.fixture
def offline() -> TestClient:
    """An app whose database does not answer."""
    app = create_app(make_settings("postgresql+psycopg://nobody@127.0.0.1:1/none"))
    return TestClient(app, raise_server_exceptions=False)


def test_health_needs_no_database(offline: TestClient) -> None:
    response = offline.get("/healthz")
    assert (response.status_code, response.json()) == (200, {"status": "ok"})


def test_not_ready_without_a_database(offline: TestClient) -> None:
    response = offline.get("/readyz")
    assert response.status_code == 503
    assert response.headers["content-type"] == "application/problem+json"
    assert response.headers["retry-after"] == "5"
    assert response.json()["code"] == "service_unavailable"


def test_errors_are_problem_documents_with_the_request_id(offline: TestClient) -> None:
    response = offline.get("/nowhere")
    body = response.json()
    assert (response.status_code, body["code"]) == (404, "not_found")
    assert body["request_id"] == response.headers["x-request-id"]


def test_wrong_method_names_the_right_one(offline: TestClient) -> None:
    response = offline.post("/healthz")
    assert (response.status_code, response.headers["allow"]) == (405, "GET")


@pytest.mark.pg
def test_ready_with_postgresql(client: TestClient) -> None:
    assert client.get("/readyz").json() == {"status": "ok"}


def test_an_unexpected_error_hides_its_cause(
    offline: TestClient, monkeypatch: pytest.MonkeyPatch
) -> None:
    def broken(*_: object) -> None:
        raise RuntimeError("secret detail")

    monkeypatch.setattr("market.services.catalog.list_categories", broken)
    response = offline.get("/v1/categories")
    assert (response.status_code, response.json()["code"]) == (500, "internal_error")
    assert "secret detail" not in response.text
    assert response.json()["request_id"] == response.headers["x-request-id"]


@pytest.mark.pg
def test_a_full_pool_answers_503(database_url: str) -> None:
    app = create_app(make_settings(database_url))
    engine = create_engine(database_url, pool_size=1, max_overflow=0, pool_timeout=0.1)
    app.state.sessions = sessionmaker(engine)
    with engine.connect():
        response = TestClient(app, raise_server_exceptions=False).get("/readyz")
    engine.dispose()
    assert (response.status_code, response.json()["code"]) == (503, "service_unavailable")


@pytest.mark.pg
def test_errors_of_the_database_do_not_log_values(database_url: str) -> None:
    engine = make_engine(make_settings(database_url))
    with engine.connect() as connection, pytest.raises(DBAPIError) as caught:
        connection.execute(text("SELECT CAST(:value AS integer)"), {"value": "ada@example.com"})
    engine.dispose()
    assert "[SQL parameters hidden" in str(caught.value)
