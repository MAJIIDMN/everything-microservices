"""The whole shop for one test: the app, a provider next to it and signed-in learners."""

import json
from typing import Any
from uuid import uuid4

import httpx2
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import update

from fakepay.app import make_app
from fakepay.provider import FakeProvider, sign
from market import clock as market_clock
from market.models import Course
from market.provider import ProviderClient
from market.worker import JOBS
from tests.api.helpers import bearer, register
from tests.api.seed import add_course
from tests.conftest import WEBHOOK_SECRET, Clock, new_client

WEBHOOK = "/v1/payments/webhook"


class Shop:
    def __init__(self, app: FastAPI, clock: Clock) -> None:
        self.app = app
        self.clock = clock
        self.provider = FakeProvider(
            WEBHOOK, WEBHOOK_SECRET, new_client(app), lambda: market_clock.now().timestamp()
        )
        self.provider_http = TestClient(make_app(self.provider), base_url="http://provider")
        app.state.provider = ProviderClient(self.provider_http)

    def learner(self, name: str = "ada") -> TestClient:
        client = new_client(self.app)
        client.headers.update(bearer(register(client, f"{name}@example.com", name=name)))
        return client

    def course(self, title: str = "Python basics", **values: Any) -> Course:
        return add_course(self.app, title, **values)

    def change(self, course: Course, **values: Any) -> None:
        with self.app.state.sessions.begin() as db:
            db.execute(update(Course).where(Course.id == course.id).values(**values))

    def wait(self, seconds: float) -> None:
        """Let the time pass at the provider. Its webhooks arrive before this returns."""
        self.clock.advance(seconds=seconds)
        self.provider.run_due()

    def work(self) -> None:
        """One round of the background worker."""
        for job, _ in JOBS:
            job(self.app)

    def days_later(self, days: float, *clients: TestClient) -> None:
        """Access tokens last 15 minutes, so the clients sign in again."""
        self.clock.advance(days=days)
        for client in clients:
            session = client.post("/v1/auth/refresh")
            assert session.status_code == 200, session.text
            client.headers.update(bearer(session.json()))

    def provider_answers(self, answer: Exception | int) -> None:
        def handler(_: httpx2.Request) -> httpx2.Response:
            if isinstance(answer, Exception):
                raise answer
            return httpx2.Response(answer)

        http = httpx2.Client(transport=httpx2.MockTransport(handler), base_url="http://provider")
        self.app.state.provider = ProviderClient(http)

    def provider_is_back(self) -> None:
        self.app.state.provider = ProviderClient(self.provider_http)

    def webhook(
        self,
        event: dict[str, Any] | bytes,
        *,
        secret: str = WEBHOOK_SECRET,
        age_s: int = 0,
        signature: str | None = None,
    ) -> Any:
        body = event if isinstance(event, bytes) else json.dumps(event).encode()
        timestamp = int(market_clock.now().timestamp()) - age_s
        headers = {
            b"X-Provider-Timestamp": str(timestamp).encode(),
            b"X-Provider-Signature": (signature or sign(secret, timestamp, body)).encode("latin-1"),
        }
        return new_client(self.app).post(WEBHOOK, content=body, headers=headers)


def buy(client: TestClient, *courses: Course) -> dict[str, Any]:
    """An unpaid order for these courses."""
    for course in courses:
        response = client.put(f"/v1/cart/items/{course.id}")
        assert response.status_code == 200, response.text
    total = client.get("/v1/cart").json()["total"]
    headers = {"Idempotency-Key": str(uuid4())}
    response = client.post("/v1/orders", json={"expected_total": total}, headers=headers)
    assert response.status_code == 201, response.text
    order: dict[str, Any] = response.json()
    return order


def pay(client: TestClient, order: dict[str, Any], token: str = "tok_ok") -> Any:
    return client.post(f"/v1/orders/{order['id']}/payment", json={"payment_token": token})


def state(client: TestClient, order: dict[str, Any]) -> tuple[str, str | None]:
    """Status of the order and of its latest payment."""
    found = client.get(f"/v1/orders/{order['id']}").json()
    return found["status"], found["payment"] and found["payment"]["status"]


def own(shop: Shop, client: TestClient, *courses: Course) -> dict[str, Any]:
    """Buy, pay and get access."""
    order = buy(client, *courses)
    assert pay(client, order).status_code == 202
    shop.wait(1)
    assert state(client, order) == ("completed", "captured")
    return order
