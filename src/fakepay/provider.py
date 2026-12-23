"""A payment provider that moves no money. The token decides what happens to a charge."""

import hashlib
import hmac
import itertools
import json
import logging
import threading
from collections.abc import Callable
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import Literal

import httpx2
from pydantic import BaseModel

log = logging.getLogger(__name__)

RETRY_AFTER_S = (1, 2, 4, 8, 16)

Status = Literal["processing", "captured", "failed", "refunded"]


class Charge(BaseModel):
    id: str
    reference: str
    amount_minor: int
    currency: str
    status: Status = "processing"
    failure_code: str | None = None


@dataclass(frozen=True)
class Outcome:
    after_s: float
    status: Status
    failure_code: str | None = None
    webhook: bool = True


OUTCOMES = {
    "tok_ok": Outcome(0.2, "captured"),
    "tok_declined": Outcome(0.2, "failed", "card_declined"),
    "tok_slow": Outcome(8, "captured"),
    "tok_lost_webhook": Outcome(0.2, "captured", webhook=False),
}
REFUND = Outcome(0.2, "refunded")


@dataclass(order=True)
class _Task:
    due: float
    number: int
    run: Callable[[], None] = field(compare=False)


def sign(secret: str, timestamp: int, body: bytes) -> str:
    message = str(timestamp).encode() + b"." + body
    return hmac.new(secret.encode(), message, hashlib.sha256).hexdigest()


class FakeProvider:
    """shortcut: charges live in memory, use a file once the provider has to survive a restart."""

    def __init__(
        self, webhook_url: str, webhook_secret: str, http: httpx2.Client, now: Callable[[], float]
    ) -> None:
        self._webhook_url = webhook_url
        self._webhook_secret = webhook_secret
        self._http = http
        self._now = now
        self._lock = threading.RLock()
        self._numbers = itertools.count(1)
        self._tasks: list[_Task] = []
        self._charges: dict[str, Charge] = {}
        self._by_reference: dict[str, Charge] = {}
        self._refunding: set[str] = set()

    def create(self, reference: str, amount_minor: int, currency: str, token: str) -> Charge:
        """Repeating a reference returns the first charge."""
        with self._lock:
            if reference in self._by_reference:
                return self._by_reference[reference]
            outcome = OUTCOMES[token]
            charge = Charge(
                id=f"ch_{next(self._numbers)}_{reference[-12:]}",
                reference=reference,
                amount_minor=amount_minor,
                currency=currency,
            )
            self._charges[charge.id] = self._by_reference[reference] = charge
            self._later(outcome.after_s, lambda: self._finish(charge, outcome))
            return charge

    def find(self, reference: str) -> Charge | None:
        with self._lock:
            return self._by_reference.get(reference)

    def get(self, charge_id: str) -> Charge | None:
        with self._lock:
            return self._charges.get(charge_id)

    def refund(self, charge: Charge) -> bool:
        """Repeating a refund changes nothing. False when there is nothing to give back."""
        with self._lock:
            if charge.status not in ("captured", "refunded"):
                return False
            if charge.id not in self._refunding:
                self._refunding.add(charge.id)
                self._later(REFUND.after_s, lambda: self._finish(charge, REFUND))
            return True

    def run_due(self) -> None:
        """Do what is due by now, and what becomes due while doing it."""
        while True:
            with self._lock:
                due = [task for task in self._tasks if task.due <= self._now()]
                if not due:
                    return
                task = min(due)
                self._tasks.remove(task)
            task.run()

    def _later(self, seconds: float, run: Callable[[], None]) -> None:
        with self._lock:
            self._tasks.append(_Task(self._now() + seconds, next(self._numbers), run))

    def _finish(self, charge: Charge, outcome: Outcome) -> None:
        with self._lock:
            charge.status, charge.failure_code = outcome.status, outcome.failure_code
            event = {
                "id": f"evt_{next(self._numbers)}_{charge.id}",
                "type": f"charge.{outcome.status}",
                "charge_id": charge.id,
                "failure_code": outcome.failure_code,
                "created_at": datetime.fromtimestamp(self._now(), UTC).isoformat(),
            }
        if outcome.webhook:
            self._deliver(json.dumps(event).encode(), attempt=0)

    def _deliver(self, body: bytes, attempt: int) -> None:
        timestamp = int(self._now())
        headers = {
            "Content-Type": "application/json",
            "X-Provider-Timestamp": str(timestamp),
            "X-Provider-Signature": sign(self._webhook_secret, timestamp, body),
        }
        try:
            self._http.post(self._webhook_url, content=body, headers=headers).raise_for_status()
        except httpx2.HTTPError as error:
            log.warning("webhook attempt %d failed: %s", attempt + 1, type(error).__name__)
            if attempt < len(RETRY_AFTER_S):
                self._later(RETRY_AFTER_S[attempt], lambda: self._deliver(body, attempt + 1))
