from datetime import UTC, datetime


def now() -> datetime:
    """Call it as `clock.now()`, so that tests can move the time."""
    return datetime.now(UTC)
