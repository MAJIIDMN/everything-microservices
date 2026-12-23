from concurrent.futures import ThreadPoolExecutor
from typing import Any
from uuid import uuid4

import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import update

from market.models import Course
from tests.api.helpers import bearer, outcome, register
from tests.api.seed import add_course
from tests.conftest import new_client

pytestmark = pytest.mark.pg


@pytest.fixture
def ada(client: TestClient) -> TestClient:
    """A signed-in learner."""
    client.headers.update(bearer(register(client, "ada@example.com")))
    return client


def usd(amount: int) -> dict[str, Any]:
    return {"amount_minor": amount, "currency": "USD"}


def fill_cart(client: TestClient, *courses: Course) -> None:
    for course in courses:
        assert client.put(f"/v1/cart/items/{course.id}").status_code == 200


def order(client: TestClient, total: int, key: str | None = None) -> Any:
    headers = {"Idempotency-Key": key or str(uuid4())}
    return client.post("/v1/orders", json={"expected_total": usd(total)}, headers=headers)


def change(app: FastAPI, course: Course, **values: Any) -> None:
    with app.state.sessions.begin() as db:
        db.execute(update(Course).where(Course.id == course.id).values(**values))


def test_the_cart_adds_up_current_prices(app: FastAPI, ada: TestClient) -> None:
    assert ada.get("/v1/cart").json() == {"items": [], "total": usd(0)}
    first, second = add_course(app, "First", price=1000), add_course(app, "Second", price=250)
    fill_cart(ada, first, second, first)
    change(app, second, price_minor=300)
    cart = ada.get("/v1/cart").json()
    assert [(x["course"]["title"], x["available"]) for x in cart["items"]] == [
        ("First", True),
        ("Second", True),
    ]
    assert cart["total"] == usd(1300)
    cart = ada.delete(f"/v1/cart/items/{first.id}").json()
    assert ([x["course"]["title"] for x in cart["items"]], cart["total"]) == (["Second"], usd(300))
    assert ada.delete(f"/v1/cart/items/{first.id}").status_code == 200


def test_a_withdrawn_course_stays_visible_but_does_not_count(app: FastAPI, ada: TestClient) -> None:
    course = add_course(app)
    fill_cart(ada, course, add_course(app, price=100))
    change(app, course, status="withdrawn")
    cart = ada.get("/v1/cart").json()
    assert [x["available"] for x in cart["items"]] == [False, True]
    assert cart["total"] == usd(100)
    assert outcome(order(ada, 100)) == (409, "course_unavailable")


def test_what_cannot_go_into_a_cart(app: FastAPI, ada: TestClient) -> None:
    draft, withdrawn = add_course(app, status="draft"), add_course(app, status="withdrawn")
    assert outcome(ada.put(f"/v1/cart/items/{draft.id}")) == (404, "not_found")
    assert outcome(ada.put(f"/v1/cart/items/{uuid4()}")) == (404, "not_found")
    assert outcome(ada.put(f"/v1/cart/items/{withdrawn.id}")) == (409, "course_unavailable")


def test_an_order_copies_titles_and_prices_and_empties_the_cart(
    app: FastAPI, ada: TestClient
) -> None:
    course = add_course(app, "First", price=1000)
    fill_cart(ada, course, add_course(app, "Second", price=250))
    response = order(ada, 1250)
    assert response.status_code == 201
    created = response.json()
    assert (created["status"], created["total"]) == ("pending_payment", usd(1250))
    assert (created["payment"], created["refundable_until"]) == (None, None)
    assert created["expires_at"] > created["created_at"]
    assert ada.get("/v1/cart").json()["items"] == []

    change(app, course, price_minor=9999, title="Renamed")
    lines = ada.get(f"/v1/orders/{created['id']}").json()["lines"]
    assert {(x["title"], x["price"]["amount_minor"]) for x in lines} == {
        ("First", 1000),
        ("Second", 250),
    }


def test_ten_parallel_calls_with_one_key_create_one_order(app: FastAPI, ada: TestClient) -> None:
    fill_cart(ada, add_course(app, price=1000))
    key = str(uuid4())
    with ThreadPoolExecutor(10) as pool:
        responses = list(pool.map(lambda _: order(ada, 1000, key), range(10)))
    assert {response.status_code for response in responses} == {201}
    assert len({response.json()["id"] for response in responses}) == 1
    assert len(ada.get("/v1/orders").json()["items"]) == 1


def test_parallel_calls_with_different_keys_sell_the_cart_once(
    app: FastAPI, ada: TestClient
) -> None:
    fill_cart(ada, add_course(app, price=1000))
    with ThreadPoolExecutor(5) as pool:
        responses = list(pool.map(lambda _: order(ada, 1000), range(5)))
    assert sorted(response.status_code for response in responses) == [201] + [409] * 4


def test_a_key_belongs_to_one_body_and_one_learner(app: FastAPI, ada: TestClient) -> None:
    course = add_course(app, price=1000)
    fill_cart(ada, course)
    key = str(uuid4())
    first = order(ada, 1000, key).json()
    assert outcome(order(ada, 999, key)) == (422, "idempotency_key_reused")
    bob = new_client(app)
    bob.headers.update(bearer(register(bob, "bob@example.com")))
    fill_cart(bob, course)
    assert order(bob, 1000, key).json()["id"] != first["id"]


def test_a_changed_price_needs_a_new_consent(app: FastAPI, ada: TestClient) -> None:
    course = add_course(app, price=1000)
    fill_cart(ada, course)
    change(app, course, price_minor=1100)
    key = str(uuid4())
    assert outcome(order(ada, 1000, key)) == (409, "price_changed")
    # Nothing was created, so the cart is intact and the key is still free.
    assert order(ada, 1100, key).status_code == 201


def test_the_total_has_a_currency(app: FastAPI, ada: TestClient) -> None:
    fill_cart(ada, add_course(app, price=1000))
    body = {"expected_total": {"amount_minor": 1000, "currency": "EUR"}}
    response = ada.post("/v1/orders", json=body, headers={"Idempotency-Key": str(uuid4())})
    assert outcome(response) == (409, "price_changed")


def test_an_empty_cart_and_a_missing_key(ada: TestClient) -> None:
    assert outcome(order(ada, 0)) == (409, "cart_empty")
    response = ada.post("/v1/orders", json={"expected_total": usd(0)})
    assert response.json()["errors"] == [{"field": "Idempotency-Key", "code": "required"}]
    assert outcome(order(ada, 0, "not-a-uuid")) == (422, "validation_failed")


def test_orders_of_others_do_not_exist(app: FastAPI, ada: TestClient) -> None:
    fill_cart(ada, add_course(app, price=1000))
    created = order(ada, 1000).json()
    bob = new_client(app)
    bob.headers.update(bearer(register(bob, "bob@example.com")))
    assert outcome(bob.get(f"/v1/orders/{created['id']}")) == (404, "not_found")
    assert bob.get("/v1/orders").json()["items"] == []


def test_own_orders_newest_first_in_pages(app: FastAPI, ada: TestClient) -> None:
    created = []
    for _ in range(3):
        fill_cart(ada, add_course(app, price=1000))
        created.append(order(ada, 1000).json())
    first = ada.get("/v1/orders", params={"limit": 2}).json()
    assert first["items"] == [created[2], created[1]]
    second = ada.get("/v1/orders", params={"limit": 2, "cursor": first["next_cursor"]}).json()
    assert second == {"items": [created[0]], "next_cursor": None}


def test_guests_have_neither_cart_nor_orders(client: TestClient) -> None:
    assert outcome(client.get("/v1/cart")) == (401, "unauthenticated")
    assert outcome(client.get("/v1/orders")) == (401, "unauthenticated")
