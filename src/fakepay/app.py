"""HTTP interface of the fake provider. Run it next to the application, never in public."""

import threading
import time
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

import httpx2
from fastapi import FastAPI, HTTPException
from pydantic import BaseModel, Field, SecretStr
from pydantic_settings import BaseSettings, SettingsConfigDict

from fakepay.provider import OUTCOMES, Charge, FakeProvider


class Settings(BaseSettings):
    model_config = SettingsConfigDict(env_prefix="FAKEPAY_", env_file=".env", extra="ignore")

    webhook_url: str
    webhook_secret: SecretStr = Field(min_length=32)


class ChargeRequest(BaseModel):
    reference: str
    amount_minor: int = Field(gt=0)
    currency: str
    token: str


def make_app(provider: FakeProvider) -> FastAPI:
    @asynccontextmanager
    async def lifespan(_: FastAPI) -> AsyncIterator[None]:
        stop = threading.Event()

        def work() -> None:
            while not stop.wait(0.05):
                provider.run_due()

        worker = threading.Thread(target=work, name="fakepay", daemon=True)
        worker.start()
        yield
        stop.set()
        worker.join(timeout=5)

    app = FastAPI(title="Fake payment provider", lifespan=lifespan)

    @app.post("/charges", status_code=201)
    def create_charge(body: ChargeRequest) -> Charge:
        if body.token not in OUTCOMES:
            raise HTTPException(422, "unknown token")
        return provider.create(body.reference, body.amount_minor, body.currency, body.token)

    @app.get("/charges")
    def find_charge(reference: str) -> Charge:
        charge = provider.find(reference)
        if charge is None:
            raise HTTPException(404)
        return charge

    @app.post("/charges/{charge_id}/refund")
    def refund_charge(charge_id: str) -> Charge:
        charge = provider.get(charge_id)
        if charge is None:
            raise HTTPException(404)
        if not provider.refund(charge):
            raise HTTPException(409, "nothing was captured")
        return charge

    return app


def create_app() -> FastAPI:
    settings = Settings()
    secret = settings.webhook_secret.get_secret_value()
    http = httpx2.Client(timeout=5)
    return make_app(FakeProvider(settings.webhook_url, secret, http, time.time))
