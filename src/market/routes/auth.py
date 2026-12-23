"""Who is calling: dependencies for the other routes."""

from typing import Annotated

from fastapi import Depends, Request
from fastapi.security import APIKeyCookie, HTTPAuthorizationCredentials, HTTPBearer

from market.errors import Problem
from market.security import Identity, read_access_token

_bearer = HTTPBearer(bearerFormat="JWT", scheme_name="bearer", auto_error=False)
_refresh_cookie = APIKeyCookie(name="refresh_token", scheme_name="refreshCookie", auto_error=False)

RefreshCookie = Annotated[str | None, Depends(_refresh_cookie)]


def _signed_in(
    request: Request,
    credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(_bearer)],
) -> Identity:
    secret = request.app.state.settings.token_secret.get_secret_value()
    identity = credentials and read_access_token(credentials.credentials, secret)
    if not identity:
        raise Problem("unauthenticated")
    return identity


SignedInUser = Annotated[Identity, Depends(_signed_in)]


def _maybe_signed_in(request: Request) -> Identity | None:
    """For routes that work without a token. A bad one counts as none."""
    scheme, _, token = request.headers.get("Authorization", "").partition(" ")
    secret = request.app.state.settings.token_secret.get_secret_value()
    return read_access_token(token, secret) if scheme.lower() == "bearer" else None


OptionalUser = Annotated[Identity | None, Depends(_maybe_signed_in)]


def _instructor(caller: SignedInUser) -> Identity:
    if caller.role != "instructor":
        raise Problem("forbidden")
    return caller


Instructor = Annotated[Identity, Depends(_instructor)]


def client_address(request: Request) -> str:
    # Behind a proxy, uvicorn's --forwarded-allow-ips decides whose X-Forwarded-For counts.
    return request.client.host if request.client else ""
