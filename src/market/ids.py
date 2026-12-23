import secrets
from uuid import UUID

from market import clock


def uuid7() -> UUID:
    """RFC 9562 version 7: sorts by creation time. Python has its own from 3.14 on."""
    milliseconds = int(clock.now().timestamp() * 1000)
    random = secrets.randbits(74)
    value = milliseconds << 80 | 0x7 << 76 | (random >> 62) << 64 | 0b10 << 62
    return UUID(int=value | random & (1 << 62) - 1)
