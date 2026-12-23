import hashlib
from datetime import timedelta

from sqlalchemy.orm import Session

from market import clock
from market.errors import Problem
from market.models import RateLimitHit
from market.repositories import accounts

WINDOW = timedelta(minutes=15)


def limit_key(*parts: str) -> bytes:
    """Hashed, so the table holds neither emails nor addresses."""
    return hashlib.sha256("\0".join(parts).encode()).digest()


def take(db: Session, key: bytes, limit: int) -> None:
    """Count an attempt before it runs, so that parallel attempts cannot pass the limit."""
    with db.begin():
        accounts.lock_rate_limit(db, key)
        now = clock.now()
        hits = accounts.rate_limit_hits(db, key, since=now - WINDOW)
        if len(hits) >= limit:
            wait = hits[-limit] + WINDOW - now
            raise Problem("rate_limited", retry_after=max(1, int(wait.total_seconds())))
        db.add(RateLimitHit(key=key, at=now))


def clear(db: Session, key: bytes) -> None:
    with db.begin():
        accounts.clear_rate_limit(db, key)
