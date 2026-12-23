"""Request and response bodies. Names and limits follow contracts/openapi.yaml."""

from typing import Literal

from pydantic import BaseModel


class Status(BaseModel):
    status: Literal["ok"]
