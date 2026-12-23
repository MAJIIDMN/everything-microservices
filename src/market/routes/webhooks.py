from typing import Annotated

from fastapi import APIRouter, Depends, Header, Request
from fastapi.exceptions import RequestValidationError
from pydantic import ValidationError

from market.db import Db
from market.openapi import responses
from market.routes.parameters import SettingsOf
from market.schemas import ProviderEvent
from market.services import payments

router = APIRouter(prefix="/v1/payments", tags=["payments"])

EVENT_SCHEMA = {"application/json": {"schema": ProviderEvent.model_json_schema()}}


async def _raw_body(request: Request) -> bytes:
    return await request.body()


@router.post(
    "/webhook",
    operation_id="providerWebhook",
    summary="Called by the payment provider, never by the frontend",
    status_code=204,
    responses=responses(204, 401, 422),
    openapi_extra={"requestBody": {"required": True, "content": EVENT_SCHEMA}},
)
def provider_webhook(
    body: Annotated[bytes, Depends(_raw_body)],
    timestamp: Annotated[int, Header(alias="X-Provider-Timestamp")],
    signature: Annotated[
        str,
        Header(
            alias="X-Provider-Signature",
            description="Hex HMAC-SHA256 of timestamp, a dot and the raw body",
        ),
    ],
    settings: SettingsOf,
    db: Db,
) -> None:
    # The body is parsed by hand: nothing in it counts before the signature is checked.
    secret = settings.webhook_secret.get_secret_value()
    payments.verify_signature(secret, timestamp, signature, body)
    try:
        event = ProviderEvent.model_validate_json(body)
    except ValidationError as error:
        errors = [{**item, "loc": ("body", *item["loc"])} for item in error.errors()]
        raise RequestValidationError(errors) from error
    payments.handle_event(db, event)
