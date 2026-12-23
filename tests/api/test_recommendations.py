from typing import Any
from uuid import uuid4

import pytest
from fastapi.testclient import TestClient

from market.models import Course
from tests.api.shop import Shop, buy, own
from tests.conftest import new_client

pytestmark = pytest.mark.pg


def recommend(client: TestClient, course: Course | None = None, **query: Any) -> Any:
    if course:
        query["course_id"] = str(course.id)
    response = client.get("/v1/recommendations", params=query)
    assert response.status_code == 200, response.text
    body = response.json()
    return body["strategy"], [item["title"] for item in body["items"]]


def test_a_new_shop_recommends_popular_courses(shop: Shop) -> None:
    guest = new_client(shop.app)
    assert recommend(guest) == ("popular", [])
    shop.course("Older", age_days=1)
    newer = shop.course("Newer")
    shop.course("Draft", status="draft")
    assert recommend(guest) == ("popular", ["Newer", "Older"])
    assert recommend(guest, newer) == ("popular", ["Older"])
    assert recommend(guest, course_id=str(uuid4())) == ("popular", ["Newer", "Older"])


def test_a_pair_bought_together_ranks_first(shop: Shop) -> None:
    python, sql, bread = shop.course("Python"), shop.course("SQL"), shop.course("Bread")
    own(shop, shop.learner("a"), python, bread)
    own(shop, shop.learner("b"), python, sql)
    own(shop, shop.learner("c"), python, sql)
    for name in "def":
        own(shop, shop.learner(name), bread)
    guest = new_client(shop.app)
    assert recommend(guest, python) == ("bought_together", ["SQL", "Bread"])
    assert recommend(guest, sql) == ("bought_together", ["Python"])
    assert recommend(guest, python, limit=1) == ("bought_together", ["SQL"])
    # Without a course, a guest sees what sells best.
    assert recommend(guest)[0] == "popular"
    assert recommend(guest)[1][0] == "Bread"


def test_owned_courses_are_left_out(shop: Shop) -> None:
    python, sql, bread = shop.course("Python"), shop.course("SQL"), shop.course("Bread")
    for name in "ab":
        own(shop, shop.learner(name), python, sql, bread)
    ada = shop.learner("ada")
    own(shop, ada, sql)
    assert set(recommend(ada, python)[1]) == {"Bread"}
    strategy, titles = recommend(ada)
    assert (strategy, set(titles)) == ("bought_together", {"Python", "Bread"})
    own(shop, ada, python, bread)
    assert recommend(ada) == ("popular", [])


def test_unpaid_refunded_and_withdrawn_courses_do_not_count(shop: Shop) -> None:
    python, sql, bread = shop.course("Python"), shop.course("SQL"), shop.course("Bread")
    ada, bob = shop.learner("ada"), shop.learner("bob")
    buy(ada, python, sql)
    order = own(shop, bob, python, bread)
    guest = new_client(shop.app)
    assert recommend(guest, python) == ("bought_together", ["Bread"])
    shop.change(bread, status="withdrawn")
    assert recommend(guest, python) == ("popular", ["SQL"])
    shop.change(bread, status="published")
    bob.post(f"/v1/orders/{order['id']}/refund", json={"reason": "Not for me"})
    assert recommend(guest, python)[0] == "popular"


def test_an_invalid_token_counts_as_a_guest(shop: Shop) -> None:
    shop.course("Python")
    guest = new_client(shop.app)
    guest.headers["Authorization"] = "Bearer expired"
    assert recommend(guest) == ("popular", ["Python"])


def test_the_limit_is_checked(shop: Shop) -> None:
    guest = new_client(shop.app)
    for limit in (0, 13):
        assert guest.get("/v1/recommendations", params={"limit": limit}).status_code == 422
