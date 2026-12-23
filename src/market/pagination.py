"""Keyset pagination. A cursor holds the sort order, the sort value and the id of the last row."""

import base64
import json
from collections.abc import Callable, Sequence
from typing import Any, Protocol
from uuid import UUID

from pydantic import TypeAdapter

from market.errors import Problem


class HasId(Protocol):
    @property
    def id(self) -> UUID: ...


type After[Value] = tuple[Value, UUID] | None


def encode_cursor(sort: str, value: object, row_id: UUID) -> str:
    text = json.dumps([sort, str(value), str(row_id)])
    return base64.urlsafe_b64encode(text.encode()).decode().rstrip("=")


def decode_cursor[Value](cursor: str | None, sort: str, value: TypeAdapter[Value]) -> After[Value]:
    if cursor is None:
        return None
    try:
        padded = cursor + "=" * (-len(cursor) % 4)
        found_sort, found_value, row_id = json.loads(base64.urlsafe_b64decode(padded))
        if found_sort != sort:
            raise ValueError("cursor of another sort order")
        return value.validate_python(found_value), UUID(row_id)
    except (ValueError, TypeError, AttributeError, RecursionError) as error:
        raise Problem("validation_failed", errors=[("cursor", "invalid_format")]) from error


def encode_id_cursor(row: HasId) -> str:
    """For lists in the order of their ids: a uuid7 sorts by creation time."""
    return encode_cursor("id", "", row.id)


def decode_id_cursor(cursor: str | None) -> UUID | None:
    after = decode_cursor(cursor, "id", TypeAdapter(str))
    return after and after[1]


def cut_page[Row](
    rows: Sequence[Row], limit: int, cursor_of: Callable[[Row], str]
) -> tuple[Sequence[Row], str | None]:
    """Queries ask for one row more than the page. It only tells that there is a next page."""
    page: Any = rows[:limit]
    return page, cursor_of(page[-1]) if len(rows) > limit else None
