import json

import httpx2
import pytest

from fakepay.provider import FakeProvider, sign


class Shop:
    """Receives webhooks and answers with the status the test chose."""

    def __init__(self) -> None:
        self.time = 1000.0
        self.status = 204
        self.received: list[httpx2.Request] = []
        http = httpx2.Client(transport=httpx2.MockTransport(self.answer))
        self.provider = FakeProvider("http://shop/webhook", "secret", http, lambda: self.time)

    def answer(self, request: httpx2.Request) -> httpx2.Response:
        self.received.append(request)
        return httpx2.Response(self.status)

    def wait(self, seconds: float) -> None:
        self.time += seconds
        self.provider.run_due()

    def event_types(self) -> list[str]:
        return [json.loads(request.content)["type"] for request in self.received]


def test_the_signature_covers_timestamp_and_body() -> None:
    # Checked with: printf '1000.{}' | openssl dgst -sha256 -hmac secret
    assert sign("secret", 1000, b"{}") == (
        "026360fb6284f077f1148b1ae7c62679730497810a6a0321574de01e8b009e7a"
    )


@pytest.mark.parametrize(
    ("token", "after", "status", "events"),
    [
        ("tok_ok", 1, "captured", ["charge.captured"]),
        ("tok_declined", 1, "failed", ["charge.failed"]),
        ("tok_slow", 7, "processing", []),
        ("tok_slow", 8, "captured", ["charge.captured"]),
        ("tok_lost_webhook", 1, "captured", []),
    ],
)
def test_the_token_decides_the_outcome(
    token: str, after: float, status: str, events: list[str]
) -> None:
    shop = Shop()
    charge = shop.provider.create("payment-1", 4900, "USD", token)
    assert charge.status == "processing"
    shop.wait(after)
    assert charge.status == status
    assert shop.event_types() == events


def test_a_repeated_reference_is_charged_once() -> None:
    shop = Shop()
    first = shop.provider.create("payment-1", 4900, "USD", "tok_ok")
    assert shop.provider.create("payment-1", 4900, "USD", "tok_ok") is first
    shop.wait(1)
    assert shop.event_types() == ["charge.captured"]


def test_a_refund_happens_once_and_only_after_a_capture() -> None:
    shop = Shop()
    charge = shop.provider.create("payment-1", 4900, "USD", "tok_ok")
    assert not shop.provider.refund(charge)
    shop.wait(1)
    assert shop.provider.refund(charge)
    assert shop.provider.refund(charge)
    shop.wait(1)
    assert charge.status == "refunded"
    assert shop.event_types() == ["charge.captured", "charge.refunded"]


def test_a_refused_webhook_is_sent_again_with_the_same_event() -> None:
    shop = Shop()
    shop.status = 503
    shop.provider.create("payment-1", 4900, "USD", "tok_ok")
    shop.wait(1)
    shop.status = 204
    shop.wait(1)
    shop.wait(60)
    first, second = shop.received
    assert first.content == second.content
    assert first.headers["x-provider-timestamp"] != second.headers["x-provider-timestamp"]
