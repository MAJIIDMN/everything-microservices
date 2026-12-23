"""What happens when nobody watches: expiry, lost webhooks and refunds."""

from concurrent.futures import ThreadPoolExecutor
from typing import Any

import httpx2
import pytest
from fastapi.testclient import TestClient
from sqlalchemy import func, select

from market.models import Course, RateLimitHit, RefreshToken
from market.services import orders
from tests.api.helpers import outcome
from tests.api.shop import Shop, buy, own, pay, state

pytestmark = pytest.mark.pg

HALF_AN_HOUR = 30 / (24 * 60)


def ask_refund(client: TestClient, order: dict[str, Any], reason: str = "Not for me") -> Any:
    return client.post(f"/v1/orders/{order['id']}/refund", json={"reason": reason})


def cancel(client: TestClient, order: dict[str, Any]) -> Any:
    return client.post(f"/v1/orders/{order['id']}/cancel")


def sales(shop: Shop, course: Course) -> int:
    with shop.app.state.sessions() as db:
        found = db.get(Course, course.id)
        assert found
        return int(found.sales)


def test_an_unpaid_order_is_cancelled_after_30_minutes(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    shop.days_later(HALF_AN_HOUR - 0.001, ada)
    shop.work()
    assert state(ada, order) == ("pending_payment", None)
    shop.days_later(0.001, ada)
    shop.work()
    assert state(ada, order) == ("cancelled", None)
    assert ada.get(f"/v1/orders/{order['id']}").json()["expires_at"] is None
    assert outcome(pay(ada, order)) == (409, "order_not_payable")


def test_a_capture_after_the_expiry_is_refunded(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = buy(ada, course)
    shop.clock.advance(minutes=14)
    pay(ada, order, "tok_slow")
    # The provider is slow by a quarter of an hour, its report comes after the expiry.
    shop.days_later(HALF_AN_HOUR, ada)
    with shop.app.state.sessions() as db:
        orders.expire_unpaid(db)
    assert state(ada, order) == ("cancelled", "processing")
    shop.wait(0)
    assert state(ada, order) == ("cancelled", "captured")
    shop.work()
    shop.wait(1)
    assert state(ada, order) == ("cancelled", "refunded")
    assert ada.put(f"/v1/cart/items/{course.id}").status_code == 200


def test_a_lost_webhook_is_found_by_asking(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_lost_webhook")
    shop.wait(110)
    shop.work()
    assert state(ada, order) == ("pending_payment", "processing")
    shop.wait(10)
    shop.work()
    assert state(ada, order) == ("completed", "captured")


@pytest.mark.parametrize("arrived", [True, False])
def test_a_payment_without_an_answer_is_settled(shop: Shop, arrived: bool) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    shop.provider_answers(httpx2.ReadTimeout("no answer"))
    payment = pay(ada, order).json()["payment"]
    shop.provider_is_back()
    if arrived:
        shop.provider.create(payment["id"], 4900, "USD", "tok_ok")
    shop.wait(121)
    shop.work()
    if arrived:
        assert state(ada, order) == ("completed", "captured")
    else:
        assert state(ada, order) == ("pending_payment", "failed")
        assert pay(ada, order).status_code == 202


def test_an_outage_of_the_provider_delays_the_settlement(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_lost_webhook")
    shop.wait(121)
    for answer in (httpx2.ConnectError("refused"), 500):
        shop.provider_answers(answer)
        shop.work()
        shop.wait(121)
        assert state(ada, order) == ("pending_payment", "processing")
    shop.provider_is_back()
    shop.work()
    assert state(ada, order) == ("completed", "captured")


def test_a_refund_within_14_days_takes_the_access_back(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = own(shop, ada, course)
    assert sales(shop, course) == 1
    shop.days_later(13.9, ada)
    response = ask_refund(ada, order)
    assert (response.status_code, response.json()["status"]) == (202, "refund_pending")
    assert response.json()["refundable_until"] is None
    assert ask_refund(ada, order).json() == response.json()

    shop.work()
    shop.wait(1)
    assert state(ada, order) == ("refunded", "refunded")
    assert sales(shop, course) == 0
    assert outcome(ask_refund(ada, order)) == (409, "refund_not_allowed")

    own(shop, ada, course)
    assert sales(shop, course) == 1


def test_a_refund_reaches_the_provider_after_an_outage(shop: Shop) -> None:
    ada = shop.learner()
    order = own(shop, ada, shop.course())
    ask_refund(ada, order)
    shop.provider_answers(httpx2.ConnectError("refused"))
    shop.work()
    assert state(ada, order) == ("refund_pending", "captured")
    shop.provider_is_back()
    shop.wait(121)
    shop.work()
    shop.wait(1)
    assert state(ada, order) == ("refunded", "refunded")


def test_a_lost_refund_webhook_is_found_by_asking(shop: Shop) -> None:
    ada = shop.learner()
    order = own(shop, ada, shop.course())
    ask_refund(ada, order)
    shop.work()
    (charge,) = shop.provider._charges.values()
    shop.provider._tasks.clear()
    charge.status = "refunded"
    shop.clock.advance(seconds=121)
    shop.work()
    assert state(ada, order) == ("refunded", "refunded")


def test_what_cannot_be_refunded(shop: Shop) -> None:
    ada = shop.learner()
    order = own(shop, ada, shop.course())
    unpaid = buy(ada, shop.course())
    assert outcome(ask_refund(ada, unpaid)) == (409, "refund_not_allowed")
    assert outcome(ask_refund(shop.learner("bob"), order)) == (404, "not_found")
    assert outcome(ask_refund(ada, order, "")) == (422, "validation_failed")
    shop.days_later(14, ada)
    late = ask_refund(ada, order)
    assert outcome(late) == (409, "refund_not_allowed")
    assert "14 days" in late.json()["detail"]
    assert state(ada, order) == ("completed", "captured")


def test_an_order_that_cannot_be_delivered_ends_refunded(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = buy(ada, course)
    pay(ada, order)
    shop.change(course, status="withdrawn")
    shop.wait(1)
    shop.work()
    shop.wait(1)
    assert state(ada, order) == ("refunded", "refunded")
    assert sales(shop, course) == 0


def test_parallel_workers_and_requests_refund_once(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = own(shop, ada, course)
    with ThreadPoolExecutor(6) as pool:
        answers = list(pool.map(lambda _: ask_refund(ada, order), range(6)))
        list(pool.map(lambda _: shop.work(), range(6)))
    assert {answer.status_code for answer in answers} == {202}
    shop.wait(1)
    assert state(ada, order) == ("refunded", "refunded")
    assert sales(shop, course) == 0


def test_money_taken_for_a_failed_attempt_goes_back(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_slow")
    (charge,) = shop.provider._charges.values()
    failed = {
        "id": "evt_a",
        "type": "charge.failed",
        "charge_id": charge.id,
        "failure_code": "timeout",
        "created_at": "2027-01-05T10:15:30Z",
    }
    shop.webhook(failed)
    assert state(ada, order) == ("pending_payment", "failed")
    shop.wait(8)
    shop.work()
    shop.wait(1)
    assert charge.status == "refunded"
    assert state(ada, order) == ("pending_payment", "refunded")
    assert pay(ada, order).status_code == 202


def test_cancelling(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    assert outcome(cancel(shop.learner("bob"), order)) == (404, "not_found")
    pay(ada, order, "tok_declined")
    assert outcome(cancel(ada, order)) == (409, "payment_in_progress")
    shop.wait(1)
    response = cancel(ada, order)
    assert (response.status_code, response.json()["status"]) == (200, "cancelled")
    assert cancel(ada, order).json() == response.json()
    paid = own(shop, ada, shop.course())
    assert outcome(cancel(ada, paid)) == (409, "order_already_paid")


def test_old_tokens_and_attempts_are_deleted(shop: Shop) -> None:
    ada = shop.learner()
    ada.post("/v1/auth/login", json={"email": "ada@example.com", "password": "wrong password"})
    shop.clock.advance(days=31)
    shop.work()
    with shop.app.state.sessions() as db:
        for table in (RefreshToken, RateLimitHit):
            assert db.scalar(select(func.count()).select_from(table)) == 0


def test_a_refund_of_an_earlier_attempt_keeps_the_paid_order(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = buy(ada, course)
    pay(ada, order, "tok_slow")
    (first,) = shop.provider._charges.values()
    failed = {
        "id": "evt_a",
        "type": "charge.failed",
        "charge_id": first.id,
        "created_at": "2027-01-05T10:15:30Z",
    }
    shop.webhook(failed)
    pay(ada, order, "tok_ok")
    shop.wait(1)
    assert state(ada, order) == ("completed", "captured")

    shop.wait(8)
    shop.work()
    shop.wait(1)
    assert first.status == "refunded"
    assert state(ada, order) == ("completed", "captured")
    assert ada.get(f"/v1/library/{course.id}").status_code == 200
