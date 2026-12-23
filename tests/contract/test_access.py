from pathlib import Path
from typing import Any
from uuid import uuid4

import pytest
import yaml
from fastapi.testclient import TestClient

from market.main import create_app
from tests.conftest import make_settings
from tests.contract.openapi_diff import operations

CONTRACT = Path(__file__).parents[2] / "contracts" / "openapi.yaml"
PROTECTED = {
    name: operation["route"]
    for name, operation in operations(yaml.safe_load(CONTRACT.read_text())).items()
    if operation["security"] == [{"bearer": []}]
}


@pytest.fixture(scope="module")
def offline() -> TestClient:
    """Without a database: a request that gets past the check answers 503 or 422, not 401."""
    app = create_app(make_settings("postgresql+psycopg://nobody@127.0.0.1:1/none"))
    return TestClient(app, raise_server_exceptions=False)


def test_the_contract_protects_what_belongs_to_somebody() -> None:
    assert len(PROTECTED) == 21


@pytest.mark.parametrize("name", PROTECTED)
def test_a_guest_is_refused_before_anything_else(offline: TestClient, name: str) -> None:
    method, path = PROTECTED[name].split(" ")
    url = path.format_map({"course_id": uuid4(), "order_id": uuid4(), "lesson_id": uuid4()})
    body: dict[str, Any] = {} if method in ("get", "delete") else {"json": {}}
    response = offline.request(method, url, **body)
    assert (response.status_code, response.json()["code"]) == (401, "unauthenticated")
