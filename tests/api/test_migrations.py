import pytest

from market.migrations import differences


@pytest.mark.pg
def test_migrations_build_exactly_the_models(database_url: str) -> None:
    assert differences(database_url) == []
