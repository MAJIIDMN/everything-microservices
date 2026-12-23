from dataclasses import dataclass
from datetime import timedelta
from uuid import UUID

from sqlalchemy.exc import IntegrityError
from sqlalchemy.orm import Session

from market import clock, security
from market.errors import Problem
from market.ids import uuid7
from market.models import RefreshToken, User
from market.repositories import accounts
from market.services import rate_limit

LOGIN_ATTEMPTS = 5
REFRESH_TOKEN_LIFE = timedelta(days=30)


@dataclass(frozen=True)
class SignedIn:
    user: User
    refresh_token: str


def _start_session(db: Session, user: User, family_id: UUID) -> SignedIn:
    token = security.new_refresh_token()
    db.add(
        RefreshToken(
            user_id=user.id,
            family_id=family_id,
            token_hash=security.hash_refresh_token(token),
            expires_at=clock.now() + REFRESH_TOKEN_LIFE,
        )
    )
    return SignedIn(user, token)


def register(
    db: Session,
    *,
    email: str,
    password: str,
    display_name: str,
    role: str,
    address: str,
    limit: int,
) -> SignedIn:
    rate_limit.take(db, rate_limit.limit_key("register", address), limit)
    password_hash = security.hash_password(password)
    user = User(
        id=uuid7(),
        email=email,
        password_hash=password_hash,
        display_name=display_name,
        role=role,
        created_at=clock.now(),
    )
    try:
        with db.begin():
            db.add(user)
            db.flush()
            return _start_session(db, user, uuid7())
    except IntegrityError as error:
        raise Problem("email_taken") from error


def login(db: Session, *, email: str, password: str, address: str) -> SignedIn:
    attempts = rate_limit.limit_key("login", email, address)
    rate_limit.take(db, attempts, LOGIN_ATTEMPTS)
    with db.begin():
        user = accounts.user_by_email(db, email)
    # Outside of a transaction: hashing is slow and would hold a connection.
    if not security.verify_password(user.password_hash if user else None, password) or not user:
        raise Problem("invalid_credentials")
    rate_limit.clear(db, attempts)
    with db.begin():
        return _start_session(db, user, uuid7())


def refresh(db: Session, token: str | None) -> SignedIn:
    """Swap a token for a new one. A second use means that a copy exists, so all of them end."""
    token_hash = security.hash_refresh_token(token or "")
    with db.begin():
        found = accounts.token_by_hash(db, token_hash)
        if found:
            user = accounts.lock_user(db, found.user_id)
            found = accounts.token_by_hash(db, token_hash)
        now = clock.now()
        if found and found.used_at is None and found.expires_at > now:
            found.used_at = now
            return _start_session(db, user, found.family_id)
        if found:
            accounts.revoke_family(db, found.family_id, now)
    # Raised after the commit, a rollback would undo the revocation.
    raise Problem("unauthenticated")


def logout(db: Session, token: str | None) -> None:
    with db.begin():
        found = accounts.token_by_hash(db, security.hash_refresh_token(token or ""))
        if found:
            accounts.lock_user(db, found.user_id)
            accounts.revoke_family(db, found.family_id, clock.now())


def get_user(db: Session, user_id: UUID) -> User:
    with db.begin():
        user = accounts.user_by_id(db, user_id)
    if user is None:
        raise Problem("unauthenticated")
    return user


def delete_expired(db: Session) -> None:
    now = clock.now()
    with db.begin():
        accounts.delete_expired_tokens(db, now)
        accounts.delete_rate_limit_hits(db, before=now - rate_limit.WINDOW)
