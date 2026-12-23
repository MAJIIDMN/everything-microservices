from concurrent.futures import ThreadPoolExecutor
from datetime import timedelta

import jwt
import pytest
from fastapi import FastAPI
from fastapi.testclient import TestClient

from tests.api.helpers import PASSWORD, bearer, register
from tests.conftest import TOKEN_SECRET, Clock, new_client

pytestmark = pytest.mark.pg


def login(client: TestClient, email: str, password: str) -> tuple[int, dict[str, object]]:
    response = client.post("/v1/auth/login", json={"email": email, "password": password})
    body = response.json()
    body.pop("request_id", None)
    return response.status_code, body


def test_a_new_account_is_signed_in(client: TestClient) -> None:
    session = register(client, "ada@example.com", role="instructor", name="Ada")
    assert session["expires_in"] == 900
    me = client.get("/v1/me", headers=bearer(session))
    assert me.status_code == 200
    assert me.json() == session["user"]
    assert (me.json()["email"], me.json()["role"]) == ("ada@example.com", "instructor")


def test_the_refresh_cookie_is_out_of_reach_for_scripts(client: TestClient) -> None:
    body = {"email": "a@example.com", "password": PASSWORD, "display_name": "A", "role": "learner"}
    cookie = client.post("/v1/auth/register", json=body).headers["set-cookie"].lower()
    for attribute in ("httponly", "secure", "samesite=strict", "path=/v1/auth", "max-age=2592000"):
        assert attribute in cookie


def test_an_email_belongs_to_one_account_in_any_case(client: TestClient) -> None:
    register(client, "ada@example.com")
    body = {"email": "ADA@example.com", "password": PASSWORD, "display_name": "B"}
    response = client.post("/v1/auth/register", json={**body, "role": "learner"})
    assert (response.status_code, response.json()["code"]) == (409, "email_taken")
    assert login(client, "Ada@Example.com", PASSWORD)[0] == 200


def test_invalid_input_names_the_fields(client: TestClient) -> None:
    body = {"email": "nobody", "password": "short", "role": "admin", "is_admin": True}
    response = client.post("/v1/auth/register", json=body)
    assert (response.status_code, response.json()["code"]) == (422, "validation_failed")
    assert {error["field"]: error["code"] for error in response.json()["errors"]} == {
        "email": "invalid_format",
        "password": "too_short",
        "display_name": "required",
        "role": "not_allowed",
        "is_admin": "unknown_field",
    }


def test_a_nul_character_is_invalid_input(client: TestClient) -> None:
    body = {"email": "a@example.com", "password": PASSWORD, "display_name": "a\0b"}
    response = client.post("/v1/auth/register", json={**body, "role": "learner"})
    assert response.status_code == 422


def test_unknown_email_and_wrong_password_give_the_same_answer(client: TestClient) -> None:
    register(client, "ada@example.com")
    wrong = login(client, "ada@example.com", "wrong password")
    unknown = login(client, "eve@example.com", "wrong password")
    assert wrong == unknown
    assert (wrong[0], wrong[1]["code"]) == (401, "invalid_credentials")


def test_the_sixth_wrong_password_in_15_minutes_is_refused(
    client: TestClient, clock: Clock
) -> None:
    register(client, "ada@example.com")
    register(client, "bob@example.com")
    for _ in range(5):
        assert login(client, "ada@example.com", "wrong password")[0] == 401
    body = {"email": "ada@example.com", "password": "wrong password"}
    sixth = client.post("/v1/auth/login", json=body)
    assert (sixth.status_code, sixth.json()["code"]) == (429, "rate_limited")
    assert 0 < int(sixth.headers["retry-after"]) <= 900
    assert login(client, "ada@example.com", PASSWORD)[0] == 429
    assert login(client, "bob@example.com", PASSWORD)[0] == 200
    clock.advance(minutes=15)
    assert login(client, "ada@example.com", PASSWORD)[0] == 200


def test_a_correct_password_clears_the_count(client: TestClient) -> None:
    register(client, "ada@example.com")
    for _ in range(3):
        for _ in range(4):
            assert login(client, "ada@example.com", "wrong password")[0] == 401
        assert login(client, "ada@example.com", PASSWORD)[0] == 200


def test_parallel_guesses_do_not_get_past_the_limit(client: TestClient) -> None:
    register(client, "ada@example.com")
    with ThreadPoolExecutor(12) as pool:
        guesses = [pool.submit(login, client, "ada@example.com", f"guess {n}") for n in range(12)]
    statuses = [guess.result()[0] for guess in guesses]
    assert (statuses.count(401), statuses.count(429)) == (5, 7)


def test_registrations_from_one_address_are_limited(client: TestClient) -> None:
    for number in range(20):
        register(client, f"user{number}@example.com")
    body = {"email": "one-more@example.com", "password": PASSWORD, "display_name": "A"}
    response = client.post("/v1/auth/register", json={**body, "role": "learner"})
    assert (response.status_code, response.json()["code"]) == (429, "rate_limited")


def test_refresh_gives_a_new_session(client: TestClient) -> None:
    session = register(client, "ada@example.com")
    first = client.cookies["refresh_token"]
    response = client.post("/v1/auth/refresh")
    assert response.status_code == 200
    assert response.json()["user"] == session["user"]
    assert client.cookies["refresh_token"] != first
    assert client.post("/v1/auth/refresh").status_code == 200


def refresh_with(app: FastAPI, token: str) -> int:
    client = new_client(app)
    return client.post("/v1/auth/refresh", headers={"Cookie": f"refresh_token={token}"}).status_code


def test_a_used_refresh_token_revokes_its_family(app: FastAPI, client: TestClient) -> None:
    register(client, "ada@example.com")
    stolen = client.cookies["refresh_token"]
    other_device = new_client(app)
    assert login(other_device, "ada@example.com", PASSWORD)[0] == 200
    assert client.post("/v1/auth/refresh").status_code == 200

    assert refresh_with(app, stolen) == 401

    assert client.post("/v1/auth/refresh").status_code == 401
    assert other_device.post("/v1/auth/refresh").status_code == 200


def test_one_token_refreshed_in_parallel_gives_one_session(
    app: FastAPI, client: TestClient
) -> None:
    register(client, "ada@example.com")
    token = client.cookies["refresh_token"]
    with ThreadPoolExecutor(8) as pool:
        statuses = list(pool.map(lambda _: refresh_with(app, token), range(8)))
    assert sorted(statuses) == [200] + [401] * 7


def test_refresh_without_or_with_an_unknown_cookie(app: FastAPI, client: TestClient) -> None:
    assert client.post("/v1/auth/refresh").status_code == 401
    assert refresh_with(app, "unknown") == 401


def test_sessions_expire(client: TestClient, clock: Clock) -> None:
    session = register(client, "ada@example.com")
    clock.advance(minutes=14)
    assert client.get("/v1/me", headers=bearer(session)).status_code == 200
    clock.advance(minutes=1)
    expired = client.get("/v1/me", headers=bearer(session))
    assert (expired.status_code, expired.json()["code"]) == (401, "unauthenticated")
    clock.advance(days=30)
    token = client.cookies.get("refresh_token") or ""
    assert (
        client.post("/v1/auth/refresh", headers={"Cookie": f"refresh_token={token}"}).status_code
        == 401
    )


def test_logout_revokes_the_refresh_token(app: FastAPI, client: TestClient) -> None:
    register(client, "ada@example.com")
    token = client.cookies["refresh_token"]
    response = client.post("/v1/auth/logout")
    assert response.status_code == 204
    assert "refresh_token" not in client.cookies
    assert refresh_with(app, token) == 401
    assert client.post("/v1/auth/logout").status_code == 204


def test_foreign_tokens_are_refused(client: TestClient, clock: Clock) -> None:
    session = register(client, "ada@example.com")
    claims = jwt.decode(session["access_token"], options={"verify_signature": False})
    later = {**claims, "exp": claims["exp"] + int(timedelta(days=9).total_seconds())}
    for token in (
        jwt.encode(later, "another secret, also 32 bytes long", "HS256"),
        jwt.encode(later, None, "none"),
        jwt.encode({**later, "iss": "elsewhere"}, TOKEN_SECRET, "HS256"),
        "not.a.token",
        "",
    ):
        response = client.get("/v1/me", headers={"Authorization": f"Bearer {token}"})
        assert response.status_code == 401
    assert client.get("/v1/me").status_code == 401
