import pytest
from fastapi.testclient import TestClient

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
