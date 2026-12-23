"""What FastAPI cannot know on its own about the contract in contracts/openapi.yaml."""

from typing import Any

from fastapi import FastAPI
from fastapi.openapi.utils import get_openapi

from market.schemas import Problem

DESCRIPTION = (
    "Served unchanged by the monolith, the modular monolith and the microservices. "
    "Rules: API_CONTRACT.md."
)
TAGS = [
    "identity",
    "catalog",
    "ordering",
    "payments",
    "learning",
    "recommendations",
    "instructor",
    "operations",
]
SECURITY_SCHEMES = {
    "bearer": {"type": "http", "scheme": "bearer", "bearerFormat": "JWT"},
    "refreshCookie": {"type": "apiKey", "in": "cookie", "name": "refresh_token"},
}
PROBLEMS = {
    401: "Not signed in",
    403: "Not allowed",
    404: "Not found, or not yours",
    409: "Conflict with the current state",
    422: "Invalid input",
    429: "Too many requests",
    503: "A part of the system is unavailable",
}


def responses(success: int = 200, *problems: int, **extra: Any) -> dict[int | str, dict[str, Any]]:
    """The `responses` argument of a route: the success status and its possible problems."""
    schema = {"$ref": "#/components/schemas/Problem"}
    content = {"application/problem+json": {"schema": schema}}
    documented: dict[int | str, dict[str, Any]] = {success: {"description": "Success", **extra}}
    for status in problems:
        documented[status] = {"description": PROBLEMS[status], "content": content}
    return documented


def install_openapi(app: FastAPI) -> None:
    def openapi() -> dict[str, Any]:
        if app.openapi_schema is None:
            document = get_openapi(
                title=app.title,
                version=app.version,
                description=DESCRIPTION,
                routes=app.routes,
                servers=[{"url": "/"}],
                tags=[{"name": name} for name in TAGS],
            )
            document["security"] = [{"bearer": []}]
            components = document.setdefault("components", {})
            components["securitySchemes"] = SECURITY_SCHEMES
            problem = Problem.model_json_schema(ref_template="#/components/schemas/{model}")
            components.setdefault("schemas", {}).update(problem.pop("$defs"), Problem=problem)
            for path in document["paths"].values():
                for operation in path.values():
                    operation.setdefault("security", [])
            app.openapi_schema = document
        return app.openapi_schema

    app.openapi = openapi  # type: ignore[method-assign]
