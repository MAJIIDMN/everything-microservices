import os
from collections.abc import Iterator
from datetime import UTC, datetime, timedelta

import psycopg
import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy import text
from sqlalchemy.engine import make_url

from market import clock as market_clock
from market.config import Settings
from market.main import create_app
from market.migrations import upgrade

SERVER_URL = os.environ.get(
    "MARKET_TEST_DATABASE_URL",
    "postgresql+psycopg://market:throwaway@127.0.0.1:18432/market",
)
TOKEN_SECRET = "only for tests, 32 bytes or more"
WEBHOOK_SECRET = "only for tests, webhooks, 32 bytes"
KEPT_TABLES = {"alembic_version", "categories"}


class Clock:
    """The real time plus what the test added."""

    def __init__(self) -> None:
        self.offset = timedelta()

    def now(self) -> datetime:
        return datetime.now(UTC) + self.offset

    def advance(self, **delta: float) -> None:
        self.offset += timedelta(**delta)


def make_settings(database_url: str) -> Settings:
    return Settings(
        _env_file=None,
        database_url=database_url,
        token_secret=TOKEN_SECRET,
        webhook_secret=WEBHOOK_SECRET,
        provider_url="http://127.0.0.1:1",
    )


def new_client(app: FastAPI) -> TestClient:
    # https, because the session cookie is Secure.
    return TestClient(app, base_url="https://testserver", raise_server_exceptions=False)


@pytest.fixture(scope="session")
def database_url() -> Iterator[str]:
    """A new, migrated database per test process, so that several can run side by side."""
    server = make_url(SERVER_URL)
    name = f"market_test_{os.getpid()}"
    dsn = server.set(drivername="postgresql").render_as_string(hide_password=False)
    with psycopg.connect(dsn, autocommit=True) as admin:
        admin.execute(f'CREATE DATABASE "{name}"')
        url = server.set(database=name).render_as_string(hide_password=False)
        try:
            upgrade(url)
            yield url
        finally:
            admin.execute(f'DROP DATABASE "{name}" WITH (FORCE)')


@pytest.fixture(scope="session")
def migrated_app(database_url: str) -> Iterator[FastAPI]:
    app = create_app(make_settings(database_url))
    yield app
    app.state.engine.dispose()


@pytest.fixture
def app(migrated_app: FastAPI) -> FastAPI:
    with migrated_app.state.engine.begin() as connection:
        names = connection.scalars(
            text("SELECT tablename FROM pg_tables WHERE schemaname = 'public'")
        )
        tables = ", ".join(f'"{name}"' for name in names if name not in KEPT_TABLES)
        connection.execute(text(f"TRUNCATE {tables}"))
    return migrated_app


@pytest.fixture
def client(app: FastAPI) -> TestClient:
    return new_client(app)


@pytest.fixture
def clock(monkeypatch: pytest.MonkeyPatch) -> Clock:
    clock = Clock()
    monkeypatch.setattr(market_clock, "now", clock.now)
    return clock
