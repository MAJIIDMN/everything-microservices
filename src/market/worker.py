"""Background work. Every process runs it, row locks keep them out of each other's way."""

import logging
import threading
import time
from collections.abc import Callable

from fastapi import FastAPI

from market.services import accounts, orders, payments

log = logging.getLogger(__name__)


def expire_orders(app: FastAPI) -> None:
    with app.state.sessions() as db:
        orders.expire_unpaid(db)


def settle_payments(app: FastAPI) -> None:
    with app.state.sessions() as db:
        payments.settle_due(db, app.state.provider, app.state.settings.check_payments_after)


def delete_old_rows(app: FastAPI) -> None:
    with app.state.sessions() as db:
        accounts.delete_expired(db)


# Each job with the seconds between two runs.
JOBS: list[tuple[Callable[[FastAPI], None], float]] = [
    (expire_orders, 1),
    (settle_payments, 1),
    (delete_old_rows, 600),
]


class Worker:
    def __init__(self, app: FastAPI) -> None:
        self._app = app
        self._stop = threading.Event()
        self._thread = threading.Thread(target=self._run, name="worker", daemon=True)

    def start(self) -> None:
        self._thread.start()

    def stop(self) -> None:
        self._stop.set()
        self._thread.join(timeout=10)

    def _run(self) -> None:
        due = {job: 0.0 for job, _ in JOBS}
        while not self._stop.wait(0.2):
            for job, interval in JOBS:
                if time.monotonic() < due[job]:
                    continue
                try:
                    job(self._app)
                except Exception:
                    # The next round tries again. A dead worker would leave money unsettled.
                    log.exception("job failed", extra={"fields": {"job": job.__name__}})
                due[job] = time.monotonic() + interval
