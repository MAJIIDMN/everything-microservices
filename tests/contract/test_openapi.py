import copy
from pathlib import Path
from typing import Any

import pytest
import yaml
from fastapi.testclient import TestClient

from market.main import create_app
from tests.conftest import make_settings
from tests.contract.openapi_diff import differences, operations

CONTRACT = Path(__file__).parents[2] / "contracts" / "openapi.yaml"

# Operations of the contract that no code serves yet. A served one must leave this list.
NOT_BUILT = {
    *("register", "login", "refresh", "logout", "getMe"),
    *("listCategories", "listCourses", "getCourse"),
    *("listReviews", "createReview", "getRecommendations"),
    *("getCart", "addToCart", "removeFromCart"),
    *("listOrders", "createOrder", "getOrder", "payOrder", "cancelOrder", "refundOrder"),
    *("getLibrary", "getOwnedCourse", "completeLesson", "reopenLesson"),
    *("listOwnCourses", "createCourse", "getOwnCourse", "updateCourse"),
    *("publishCourse", "withdrawCourse", "providerWebhook"),
}


@pytest.fixture(scope="module")
def contract() -> dict[str, Any]:
    document: dict[str, Any] = yaml.safe_load(CONTRACT.read_text())
    return document


@pytest.fixture(scope="module")
def served() -> dict[str, Any]:
    app = create_app(make_settings("postgresql+psycopg://nobody@127.0.0.1:1/none"))
    document: dict[str, Any] = TestClient(app).get("/openapi.json").json()
    return document


def test_served_operations_equal_the_contract(
    served: dict[str, Any], contract: dict[str, Any]
) -> None:
    expected = operations(contract)
    assert expected.keys() >= NOT_BUILT
    built = {name: value for name, value in expected.items() if name not in NOT_BUILT}
    assert differences(operations(served), built) == []


def test_served_document_header_equals_the_contract(
    served: dict[str, Any], contract: dict[str, Any]
) -> None:
    for key in ("openapi", "info", "servers", "security", "tags"):
        assert served[key] == contract[key]
    schemes = "securitySchemes"
    assert served["components"][schemes] == contract["components"][schemes]


def test_a_renamed_field_is_reported(contract: dict[str, Any]) -> None:
    changed = copy.deepcopy(contract)
    properties = changed["components"]["schemas"]["Money"]["properties"]
    properties["amount"] = properties.pop("amount_minor")
    lines = differences(operations(changed), operations(contract))
    price = "/getCart/responses/200/content/application/json/schema/properties/total/properties"
    assert f"{price}/amount: served, but not in the contract" in lines
    assert f"{price}/amount_minor: in the contract, but not served" in lines


def test_a_changed_status_and_a_dropped_token_are_reported(contract: dict[str, Any]) -> None:
    changed = copy.deepcopy(contract)
    operation = changed["paths"]["/v1/orders"]["post"]
    operation["responses"]["200"] = operation["responses"].pop("201")
    operation["security"] = []
    lines = differences(operations(changed), operations(contract))
    assert "/createOrder/responses/201: in the contract, but not served" in lines
    assert any(line.startswith("/createOrder/security") for line in lines)
