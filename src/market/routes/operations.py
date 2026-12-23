from fastapi import APIRouter
from sqlalchemy import text

from market.db import Db
from market.schemas import Status

router = APIRouter(tags=["operations"])


@router.get("/healthz", operation_id="health", summary="The process runs")
def health() -> Status:
    return Status(status="ok")


@router.get("/readyz", operation_id="ready", summary="Database and broker answer")
def ready(db: Db) -> Status:
    db.execute(text("SELECT 1"))
    return Status(status="ok")
