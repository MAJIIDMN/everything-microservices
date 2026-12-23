from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

from fastapi import FastAPI
from sqlalchemy.orm import sessionmaker

from market.config import Settings
from market.db import make_engine
from market.errors import install_error_handlers
from market.observability import RequestIdMiddleware, configure_logging
from market.openapi import install_openapi
from market.provider import ProviderClient
from market.routes import (
    catalog,
    identity,
    instructor,
    learning,
    operations,
    ordering,
    recommendations,
    webhooks,
)
from market.worker import Worker

ROUTES = (
    identity,
    catalog,
    instructor,
    ordering,
    webhooks,
    learning,
    recommendations,
    operations,
)


@asynccontextmanager
async def lifespan(app: FastAPI) -> AsyncIterator[None]:
    worker = Worker(app)
    worker.start()
    yield
    worker.stop()
    app.state.provider.close()
    app.state.engine.dispose()


def create_app(settings: Settings | None = None) -> FastAPI:
    settings = settings or Settings()
    configure_logging()
    app = FastAPI(
        title="Course marketplace API",
        version="1.0.0",
        docs_url=None,
        redoc_url=None,
        lifespan=lifespan,
    )
    app.state.settings = settings
    app.state.engine = make_engine(settings)
    app.state.sessions = sessionmaker(app.state.engine, expire_on_commit=False)
    app.state.provider = ProviderClient.for_url(settings.provider_url)
    install_error_handlers(app)
    install_openapi(app)
    app.add_middleware(RequestIdMiddleware)
    for module in ROUTES:
        app.include_router(module.router)
    return app
