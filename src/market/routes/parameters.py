"""Parameters that several routes share."""

from typing import Annotated

from fastapi import Depends, Query, Request
from pydantic.json_schema import SkipJsonSchema

from market.config import Settings
from market.provider import ProviderClient

Cursor = Annotated[str | SkipJsonSchema[None], Query()]
Limit = Annotated[int, Query(ge=1, le=50)]


def _settings(request: Request) -> Settings:
    settings: Settings = request.app.state.settings
    return settings


SettingsOf = Annotated[Settings, Depends(_settings)]


def _provider(request: Request) -> ProviderClient:
    provider: ProviderClient = request.app.state.provider
    return provider


Provider = Annotated[ProviderClient, Depends(_provider)]
