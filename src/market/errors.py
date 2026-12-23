"""Every error leaves the app as application/problem+json, see contracts/API_CONTRACT.md."""

import logging
from collections.abc import Sequence
from typing import Any

from fastapi import FastAPI, Request
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from sqlalchemy.exc import OperationalError, SQLAlchemyError
from sqlalchemy.exc import TimeoutError as PoolTimeoutError
from starlette.exceptions import HTTPException

from market.request_id import current_request_id

log = logging.getLogger(__name__)

CATALOGUE: dict[str, tuple[int, str]] = {
    "unauthenticated": (401, "Not signed in"),
    "invalid_credentials": (401, "Wrong email or password"),
    "forbidden": (403, "Not allowed"),
    "not_found": (404, "Not found"),
    "method_not_allowed": (405, "Method not allowed"),
    "email_taken": (409, "This email has an account"),
    "already_enrolled": (409, "This course is in your library"),
    "course_unavailable": (409, "This course is no longer for sale"),
    "cart_empty": (409, "The cart is empty"),
    "price_changed": (409, "The price has changed"),
    "order_already_paid": (409, "This order is paid"),
    "payment_in_progress": (409, "A payment is in progress"),
    "order_not_payable": (409, "This order can no longer be paid"),
    "refund_not_allowed": (409, "This order cannot be refunded"),
    "already_reviewed": (409, "You reviewed this course"),
    "course_not_publishable": (409, "This course cannot be on sale"),
    "course_not_published": (409, "This course was never on sale"),
    "version_conflict": (409, "Somebody else saved this course"),
    "validation_failed": (422, "Invalid input"),
    "idempotency_key_reused": (422, "This key belongs to another request"),
    "rate_limited": (429, "Too many attempts"),
    "internal_error": (500, "Something went wrong"),
    "payments_unavailable": (503, "Payment is not available right now"),
    "service_unavailable": (503, "Service unavailable"),
}

FIELD_CODES = {
    "missing": "required",
    "extra_forbidden": "unknown_field",
    "string_too_short": "too_short",
    "string_too_long": "too_long",
    "too_long": "too_long",
    "greater_than_equal": "too_small",
    "less_than_equal": "too_large",
    "literal_error": "not_allowed",
    "json_invalid": "invalid_json",
}


class Problem(Exception):
    def __init__(
        self,
        code: str,
        detail: str | None = None,
        *,
        errors: Sequence[tuple[str, str]] = (),
        retry_after: int | None = None,
    ) -> None:
        super().__init__(code)
        self.code = code
        self.detail = detail
        self.errors = errors
        self.retry_after = retry_after


def problem_response(problem: Problem) -> JSONResponse:
    status, title = CATALOGUE[problem.code]
    body: dict[str, Any] = {
        "type": "about:blank",
        "title": title,
        "status": status,
        "code": problem.code,
        "request_id": current_request_id(),
        "errors": [{"field": field, "code": code} for field, code in problem.errors],
    }
    if problem.detail:
        body["detail"] = problem.detail
    headers = {"Retry-After": str(problem.retry_after)} if problem.retry_after else None
    return JSONResponse(body, status, headers, media_type="application/problem+json")


def _field_error(error: dict[str, Any]) -> tuple[str, str]:
    # The first part of the location is "body", "query", "path" or "header".
    location = [str(part) for part in error["loc"][1:]]
    code = FIELD_CODES.get(error["type"], "invalid_format")
    return ("" if code == "invalid_json" else ".".join(location)), code


def install_error_handlers(app: FastAPI) -> None:
    @app.exception_handler(Problem)
    def on_problem(_: Request, error: Problem) -> JSONResponse:
        return problem_response(error)

    @app.exception_handler(RequestValidationError)
    def on_invalid_request(_: Request, error: RequestValidationError) -> JSONResponse:
        fields = [_field_error(item) for item in error.errors()]
        return problem_response(Problem("validation_failed", errors=fields))

    @app.exception_handler(HTTPException)
    def on_http_error(_: Request, error: HTTPException) -> JSONResponse:
        code = {404: "not_found", 405: "method_not_allowed"}.get(error.status_code)
        response = problem_response(Problem(code or "validation_failed"))
        response.headers.update(error.headers or {})
        return response

    @app.exception_handler(OperationalError)
    @app.exception_handler(PoolTimeoutError)
    def on_database_down(_: Request, error: SQLAlchemyError) -> JSONResponse:
        cause = getattr(error, "orig", None) or error
        log.error("database unavailable: %s", type(cause).__name__)
        return problem_response(Problem("service_unavailable", retry_after=5))
