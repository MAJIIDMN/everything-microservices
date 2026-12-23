import os
from collections.abc import Iterator

import psycopg
import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient
from sqlalchemy.engine import make_url

from market.config import Settings
from market.main import create_app

SERVER_URL = os.environ.get(
    "MARKET_TEST_DATABASE_URL",
    "postgresql+psycopg://market:throwaway@127.0.0.1:18432/market",
)


def make_settings(database_url: str) -> Settings:
    return Settings(_env_file=None, database_url=database_url)


@pytest.fixture(scope="session")
def database_url() -> Iterator[str]:
    """A new database per test process, so that several can run side by side."""
    server = make_url(SERVER_URL)
    name = f"market_test_{os.getpid()}"
    dsn = server.set(drivername="postgresql").render_as_string(hide_password=False)
    with psycopg.connect(dsn, autocommit=True) as admin:
        admin.execute(f'CREATE DATABASE "{name}"')
        yield server.set(database=name).render_as_string(hide_password=False)
        admin.execute(f'DROP DATABASE "{name}" WITH (FORCE)')


@pytest.fixture(scope="session")
def app(database_url: str) -> Iterator[FastAPI]:
    app = create_app(make_settings(database_url))
    yield app
    app.state.engine.dispose()


@pytest.fixture
def client(app: FastAPI) -> TestClient:
    # https, because the session cookie is Secure.
    return TestClient(app, base_url="https://testserver", raise_server_exceptions=False)
