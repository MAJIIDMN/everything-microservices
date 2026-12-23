"""Parameters that several routes share."""

from typing import Annotated

from fastapi import Depends, Query, Request
from pydantic.json_schema import SkipJsonSchema

from market.config import Settings

Cursor = Annotated[str | SkipJsonSchema[None], Query()]
Limit = Annotated[int, Query(ge=1, le=50)]


def _settings(request: Request) -> Settings:
    settings: Settings = request.app.state.settings
    return settings


SettingsOf = Annotated[Settings, Depends(_settings)]
