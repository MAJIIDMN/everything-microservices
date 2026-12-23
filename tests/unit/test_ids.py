from datetime import UTC, datetime

import pytest

from market import clock
from market.ids import uuid7


def test_uuid7_has_version_variant_and_time(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(clock, "now", lambda: datetime(2022, 2, 22, 19, 22, 22, tzinfo=UTC))
    value = uuid7()
    assert value.version == 7
    assert value.variant == "specified in RFC 4122"
    # The timestamp of the example in RFC 9562, appendix A.6.
    assert str(value).startswith("017f22e2-79b0-7")
