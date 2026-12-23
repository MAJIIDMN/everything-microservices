from datetime import datetime
from uuid import UUID

from sqlalchemy import delete, func, select, update
from sqlalchemy.orm import Session

from market.models import RateLimitHit, RefreshToken, User


def user_by_email(db: Session, email: str) -> User | None:
    return db.scalar(select(User).where(User.email == email))


def user_by_id(db: Session, user_id: UUID) -> User | None:
    return db.get(User, user_id)


def lock_user(db: Session, user_id: UUID) -> User:
    """Makes the steps of one user wait for each other until the transaction ends."""
    query = select(User).where(User.id == user_id).with_for_update(key_share=True)
    return db.scalars(query).one()


def token_by_hash(db: Session, token_hash: bytes) -> RefreshToken | None:
    query = select(RefreshToken).where(RefreshToken.token_hash == token_hash)
    return db.scalar(query.execution_options(populate_existing=True))


def revoke_family(db: Session, family_id: UUID, now: datetime) -> None:
    unused = (RefreshToken.family_id == family_id) & RefreshToken.used_at.is_(None)
    db.execute(update(RefreshToken).where(unused).values(used_at=now))


def lock_rate_limit(db: Session, key: bytes) -> None:
    number = int.from_bytes(key[:8], signed=True)
    db.execute(select(func.pg_advisory_xact_lock(number)))


def rate_limit_hits(db: Session, key: bytes, since: datetime) -> list[datetime]:
    query = select(RateLimitHit.at).where(RateLimitHit.key == key, RateLimitHit.at > since)
    return list(db.scalars(query.order_by(RateLimitHit.at)))


def clear_rate_limit(db: Session, key: bytes) -> None:
    db.execute(delete(RateLimitHit).where(RateLimitHit.key == key))


def delete_expired_tokens(db: Session, now: datetime) -> None:
    db.execute(delete(RefreshToken).where(RefreshToken.expires_at <= now))


def delete_rate_limit_hits(db: Session, before: datetime) -> None:
    db.execute(delete(RateLimitHit).where(RateLimitHit.at <= before))
