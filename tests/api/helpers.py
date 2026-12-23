from typing import Any

from fastapi.testclient import TestClient

PASSWORD = "correct horse battery"


def register(
    client: TestClient, email: str, *, role: str = "learner", name: str = "Someone"
) -> dict[str, Any]:
    body = {"email": email, "password": PASSWORD, "display_name": name, "role": role}
    response = client.post("/v1/auth/register", json=body)
    assert response.status_code == 201, response.text
    session: dict[str, Any] = response.json()
    return session


def bearer(session: dict[str, Any]) -> dict[str, str]:
    return {"Authorization": f"Bearer {session['access_token']}"}


def outcome(response: Any) -> tuple[int, str]:
    return response.status_code, response.json()["code"]
