from collections.abc import Iterator

import pytest
from fastapi import FastAPI

from tests.api.shop import Shop
from tests.conftest import Clock


@pytest.fixture
def shop(app: FastAPI, clock: Clock) -> Iterator[Shop]:
    real = app.state.provider
    yield Shop(app, clock)
    app.state.provider = real
