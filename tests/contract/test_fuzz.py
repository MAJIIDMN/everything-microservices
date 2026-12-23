"""Schemathesis sends generated requests to a running app and checks every answer."""

import os
import subprocess
import sys
import threading
import time
from collections.abc import Iterator
from pathlib import Path

import httpx2
import pytest
import uvicorn

from market.main import create_app
from tests.api.helpers import PASSWORD
from tests.conftest import make_settings

CONTRACT = Path(__file__).parents[2] / "contracts" / "openapi.yaml"
CHECKS = (
    "not_a_server_error,status_code_conformance,"
    "content_type_conformance,response_schema_conformance"
)


@pytest.fixture
def base_url(database_url: str) -> Iterator[str]:
    settings = make_settings(database_url)
    settings.registrations_per_address = 100_000
    config = uvicorn.Config(create_app(settings), host="127.0.0.1", port=0, log_config=None)
    server = uvicorn.Server(config)
    thread = threading.Thread(target=server.run, daemon=True)
    thread.start()
    deadline = time.monotonic() + 10
    while not server.started and time.monotonic() < deadline:
        time.sleep(0.05)
    assert server.started
    port = server.servers[0].sockets[0].getsockname()[1]
    yield f"http://127.0.0.1:{port}"
    server.should_exit = True
    thread.join(timeout=15)


@pytest.mark.pg
def test_generated_requests_get_answers_from_the_contract(base_url: str) -> None:
    account = {"email": "fuzz@example.com", "password": PASSWORD, "display_name": "Fuzz"}
    response = httpx2.post(f"{base_url}/v1/auth/register", json={**account, "role": "instructor"})
    token = response.json()["access_token"]
    schemathesis = Path(sys.executable).with_name("schemathesis")
    command = [str(schemathesis), "run", str(CONTRACT), "--url", base_url]
    command += ["--header", f"Authorization: Bearer {token}", "--checks", CHECKS]
    command += ["--phases", "coverage,fuzzing", "--max-examples", "20", "--workers", "4"]
    environment = {**os.environ, "NO_COLOR": "1"}
    result = subprocess.run(  # noqa: S603
        command, capture_output=True, text=True, timeout=120, env=environment, check=False
    )
    assert result.returncode == 0, result.stdout[-6000:]
