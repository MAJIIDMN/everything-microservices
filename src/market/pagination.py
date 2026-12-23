"""Keyset pagination. A cursor holds the sort order, the sort value and the id of the last row."""

import base64
import json
from collections.abc import Callable, Sequence
from typing import Any
from uuid import UUID

from pydantic import TypeAdapter

from market.errors import Problem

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
    except (ValueError, TypeError, AttributeError) as error:
        raise Problem("validation_failed", errors=[("cursor", "invalid_format")]) from error


def cut_page[Row](
    rows: Sequence[Row], limit: int, cursor_of: Callable[[Row], str]
) -> tuple[Sequence[Row], str | None]:
    """Queries ask for one row more than the page. It only tells that there is a next page."""
    page: Any = rows[:limit]
    return page, cursor_of(page[-1]) if len(rows) > limit else None
