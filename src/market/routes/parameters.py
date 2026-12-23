"""Query parameters that several routes share."""

from typing import Annotated

from fastapi import Query
from pydantic.json_schema import SkipJsonSchema

Cursor = Annotated[str | SkipJsonSchema[None], Query()]
Limit = Annotated[int, Query(ge=1, le=50)]
