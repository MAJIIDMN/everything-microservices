from concurrent.futures import ThreadPoolExecutor
from datetime import datetime, timedelta
from typing import Any
from uuid import uuid4

import httpx2
import pytest

from market.provider import ProviderClient
from tests.api.helpers import outcome
from tests.api.shop import Shop, buy, own, pay, state

pytestmark = pytest.mark.pg


def test_a_captured_payment_completes_the_order(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course(price=1000), shop.course(price=250))
    response = pay(ada, order)
    assert response.status_code == 202
    assert response.json()["status"] == "pending_payment"
    assert response.json()["payment"]["status"] == "processing"

    shop.wait(1)

    paid = ada.get(f"/v1/orders/{order['id']}").json()
    assert (paid["status"], paid["payment"]["status"]) == ("completed", "captured")
    assert paid["payment"]["failure_code"] is None
    assert paid["expires_at"] is None
    left = datetime.fromisoformat(paid["refundable_until"]) - shop.clock.now()
    assert timedelta(days=13, hours=23) < left <= timedelta(days=14)
    (charge,) = shop.provider._charges.values()
    assert (charge.amount_minor, charge.currency) == (1250, "USD")


def test_a_declined_payment_can_be_tried_again(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_declined")
    shop.wait(1)
    declined = ada.get(f"/v1/orders/{order['id']}").json()
    assert (declined["status"], declined["payment"]["status"]) == ("pending_payment", "failed")
    assert declined["payment"]["failure_code"] == "card_declined"

    assert pay(ada, order).status_code == 202
    shop.wait(1)
    assert state(ada, order) == ("completed", "captured")


def test_a_slow_payment_is_processing_until_the_provider_reports(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_slow")
    shop.wait(7)
    assert state(ada, order) == ("pending_payment", "processing")
    shop.wait(1)
    assert state(ada, order) == ("completed", "captured")


def test_an_order_is_paid_once(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    with ThreadPoolExecutor(5) as pool:
        responses = list(pool.map(lambda _: pay(ada, order), range(5)))
    assert sorted(response.status_code for response in responses) == [202] + [409] * 4
    assert outcome(pay(ada, order)) == (409, "payment_in_progress")
    shop.wait(1)
    assert outcome(pay(ada, order)) == (409, "order_already_paid")
    assert len(shop.provider._charges) == 1


def test_what_cannot_be_paid(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = buy(ada, course)
    assert outcome(pay(shop.learner("bob"), order)) == (404, "not_found")
    response = pay(ada, order, "tok_unknown")
    assert response.json()["errors"] == [{"field": "payment_token", "code": "unknown"}]
    assert ada.get(f"/v1/orders/{order['id']}").json()["status"] == "pending_payment"
    shop.change(course, status="withdrawn")
    assert outcome(pay(ada, order)) == (409, "course_unavailable")
    shop.days_later(30 / (24 * 60), ada)
    assert outcome(pay(ada, order)) == (409, "order_not_payable")


def test_a_course_is_bought_once(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    waiting = buy(ada, course)
    ada.put(f"/v1/cart/items/{course.id}")
    own(shop, ada, course)
    assert outcome(ada.put(f"/v1/cart/items/{course.id}")) == (409, "already_enrolled")
    assert outcome(pay(ada, waiting)) == (409, "already_enrolled")


def test_a_cart_with_an_owned_course_is_refused(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course(price=1000)
    order = buy(ada, course)
    ada.put(f"/v1/cart/items/{course.id}")
    pay(ada, order)
    shop.wait(1)
    body = {"expected_total": {"amount_minor": 1000, "currency": "USD"}}
    response = ada.post("/v1/orders", json=body, headers={"Idempotency-Key": str(uuid4())})
    assert outcome(response) == (409, "already_enrolled")


def test_a_course_withdrawn_during_the_payment_leads_to_a_refund(shop: Shop) -> None:
    ada = shop.learner()
    kept, withdrawn = shop.course("Kept"), shop.course("Withdrawn")
    order = buy(ada, kept, withdrawn)
    pay(ada, order)
    shop.change(withdrawn, status="withdrawn")
    shop.wait(1)
    assert state(ada, order) == ("refund_pending", "captured")
    # Nothing was granted, so the other course can be bought again.
    assert ada.put(f"/v1/cart/items/{kept.id}").status_code == 200


def test_the_second_of_two_payments_for_one_course_is_refunded(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    first, second = buy(ada, course), buy(ada, course)
    pay(ada, first)
    pay(ada, second)
    shop.wait(1)
    assert state(ada, first) == ("completed", "captured")
    assert state(ada, second) == ("refund_pending", "captured")


def test_an_unreachable_provider_keeps_the_order(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    shop.provider_answers(httpx2.ConnectError("refused"))
    response = pay(ada, order)
    assert outcome(response) == (503, "payments_unavailable")
    assert int(response.headers["retry-after"]) > 0
    shop.provider_is_back()
    assert pay(ada, order).status_code == 202
    shop.wait(1)
    assert state(ada, order) == ("completed", "captured")


@pytest.mark.parametrize("answer", [httpx2.ReadTimeout("no answer"), 500])
def test_without_a_clear_answer_the_payment_stays_open(shop: Shop, answer: Exception | int) -> None:
    """The provider may have the charge, so a second one would be a risk."""
    ada = shop.learner()
    order = buy(ada, shop.course())
    shop.provider_answers(answer)
    assert pay(ada, order).status_code == 202
    assert state(ada, order) == ("pending_payment", "processing")


def test_a_webhook_may_overtake_the_answer_of_the_provider(
    shop: Shop, monkeypatch: pytest.MonkeyPatch
) -> None:
    create = ProviderClient.create_charge

    def slow_answer(*args: Any) -> Any:
        charge = create(*args)
        shop.wait(1)
        return charge

    monkeypatch.setattr(ProviderClient, "create_charge", slow_answer)
    ada = shop.learner()
    order = buy(ada, shop.course())
    assert pay(ada, order).json()["status"] == "completed"


def event(charge_id: str, kind: str = "charge.captured", number: int = 1) -> dict[str, Any]:
    return {
        "id": f"evt_test_{number}",
        "type": kind,
        "charge_id": charge_id,
        "created_at": "2027-01-05T10:15:30Z",
    }


def charge_id(shop: Shop) -> str:
    return next(iter(shop.provider._charges))


def test_a_repeated_event_changes_nothing(shop: Shop) -> None:
    ada = shop.learner()
    course = shop.course()
    order = buy(ada, course)
    pay(ada, order, "tok_slow")
    captured = event(charge_id(shop))
    with ThreadPoolExecutor(8) as pool:
        responses = list(pool.map(lambda _: shop.webhook(captured), range(8)))
    assert {response.status_code for response in responses} == {204}
    before = ada.get(f"/v1/orders/{order['id']}").json()
    assert before["status"] == "completed"
    shop.clock.advance(minutes=1)
    assert shop.webhook(captured).status_code == 204
    assert ada.get(f"/v1/orders/{order['id']}").json() == before


def test_a_final_state_ignores_late_events(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_slow")
    assert shop.webhook(event(charge_id(shop), number=1)).status_code == 204
    assert shop.webhook(event(charge_id(shop), "charge.failed", number=2)).status_code == 204
    assert state(ada, order) == ("completed", "captured")


def test_a_webhook_needs_a_fresh_and_valid_signature(shop: Shop) -> None:
    ada = shop.learner()
    order = buy(ada, shop.course())
    pay(ada, order, "tok_slow")
    captured = event(charge_id(shop))
    for response in (
        shop.webhook(captured, secret="another secret of at least 32 bytes"),
        shop.webhook(captured, signature="0" * 64),
        shop.webhook(captured, signature="é"),
        shop.webhook(captured, age_s=301),
        shop.webhook(captured, age_s=-301),
        shop.webhook(captured, age_s=10**400),
        shop.webhook(b"not json", signature="0" * 64),
    ):
        assert outcome(response) == (401, "unauthenticated")
    assert state(ada, order) == ("pending_payment", "processing")
    assert shop.webhook(captured, age_s=299).status_code == 204


def test_a_signed_webhook_is_still_validated(shop: Shop) -> None:
    assert outcome(shop.webhook(b"not json")) == (422, "validation_failed")
    unknown = {**event("ch_1"), "type": "charge.disputed"}
    response = shop.webhook(unknown)
    assert response.json()["errors"] == [{"field": "type", "code": "not_allowed"}]


def test_an_event_for_an_unknown_charge_is_accepted(shop: Shop) -> None:
    assert shop.webhook(event("ch_unknown")).status_code == 204


def test_sales_count_paid_courses(shop: Shop) -> None:
    course = shop.course()
    own(shop, shop.learner("ada"), course)
    own(shop, shop.learner("bob"), course)
    with shop.app.state.sessions() as db:
        assert db.get(type(course), course.id).sales == 2
