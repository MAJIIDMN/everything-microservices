"""Request and response bodies. Names and limits follow contracts/openapi.yaml."""

from typing import Literal

from pydantic import BaseModel, Field


class Status(BaseModel):
    status: Literal["ok"]


class FieldError(BaseModel):
    field: str
    code: str


class Problem(BaseModel):
    type: str
    title: str
    status: int
    code: str
    detail: str = Field(default_factory=str)
    request_id: str
    errors: list[FieldError] = Field(default_factory=list)
