"""Passwords, access tokens and refresh tokens."""

import hashlib
import secrets
from dataclasses import dataclass
from datetime import timedelta
from uuid import UUID

import jwt
from argon2 import PasswordHasher
from argon2.exceptions import VerifyMismatchError

from market import clock

ACCESS_TOKEN_LIFE = timedelta(minutes=15)
ISSUER = "market"

# OWASP's 19 MiB profile: 40 parallel logins need 760 MiB, the library default needs 2.5 GiB.
_hasher = PasswordHasher(time_cost=2, memory_cost=19 * 1024, parallelism=1)
_hash_of_nobody = _hasher.hash(secrets.token_hex())


@dataclass(frozen=True)
class Identity:
    user_id: UUID
    role: str


def hash_password(password: str) -> str:
    return _hasher.hash(password)


def verify_password(password_hash: str | None, password: str) -> bool:
    """Without a hash it does the same work, so the time does not reveal unknown emails."""
    try:
        _hasher.verify(password_hash or _hash_of_nobody, password)
    except VerifyMismatchError:
        return False
    return password_hash is not None


def new_refresh_token() -> str:
    return secrets.token_urlsafe(32)


def hash_refresh_token(token: str) -> bytes:
    return hashlib.sha256(token.encode()).digest()


def issue_access_token(identity: Identity, secret: str) -> str:
    now = clock.now()
    claims = {
        "iss": ISSUER,
        "sub": str(identity.user_id),
        "role": identity.role,
        "iat": now,
        "exp": now + ACCESS_TOKEN_LIFE,
    }
    return jwt.encode(claims, secret, algorithm="HS256")


def read_access_token(token: str, secret: str) -> Identity | None:
    try:
        # The times are checked below, against the clock that tests can move.
        claims = jwt.decode(
            token,
            secret,
            algorithms=["HS256"],
            issuer=ISSUER,
            options={
                "require": ["iss", "sub", "role", "exp"],
                "verify_exp": False,
                "verify_iat": False,
            },
        )
        if claims["exp"] <= clock.now().timestamp():
            return None
        return Identity(UUID(claims["sub"]), claims["role"])
    except (jwt.InvalidTokenError, ValueError, TypeError):
        return None
