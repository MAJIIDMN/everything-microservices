"""Compare two OpenAPI documents by meaning.

References are resolved, so component names may differ. The `title` that Pydantic adds to
schemas is ignored, and `const` equals an `enum` with one value. Everything else counts,
including descriptions.
"""

from typing import Any

METHODS = {"get", "put", "post", "delete", "patch", "head", "options", "trace"}


def _resolve(node: Any, document: dict[str, Any]) -> Any:
    if isinstance(node, list):
        return [_resolve(item, document) for item in node]
    if not isinstance(node, dict):
        return node
    if "$ref" in node:
        target: Any = document
        for part in node["$ref"].removeprefix("#/").split("/"):
            target = target[part]
        return _resolve(target, document)
    resolved = {key: _resolve(value, document) for key, value in node.items()}
    if "const" in resolved:
        resolved["enum"] = [resolved.pop("const")]
    if isinstance(resolved.get("title"), str):
        del resolved["title"]
    if isinstance(resolved.get("required"), list):
        resolved["required"] = sorted(resolved["required"])
    return resolved


def operations(document: dict[str, Any]) -> dict[str, Any]:
    """Operation id -> everything a client can see of it."""
    found = {}
    for path, item in document["paths"].items():
        for method, operation in item.items():
            if method not in METHODS:
                continue
            resolved = _resolve(operation, document)
            parameters = resolved.pop("parameters", [])
            for parameter in parameters:
                # FastAPI repeats the description of a parameter in its schema.
                if parameter["schema"].get("description") == parameter.get("description"):
                    parameter["schema"].pop("description", None)
            resolved["parameters"] = {f"{p['in']} {p['name']}": p for p in parameters}
            resolved.setdefault("security", document.get("security", []))
            found[operation["operationId"]] = {"route": f"{method} {path}", **resolved}
    return found


def differences(served: Any, contract: Any, where: str = "") -> list[str]:
    if isinstance(served, dict) and isinstance(contract, dict):
        lines = []
        for key in sorted(served.keys() | contract.keys(), key=str):
            place = f"{where}/{key}"
            if key not in contract:
                lines.append(f"{place}: served, but not in the contract")
            elif key not in served:
                lines.append(f"{place}: in the contract, but not served")
            else:
                lines += differences(served[key], contract[key], place)
        return lines
    if isinstance(served, list) and isinstance(contract, list) and len(served) == len(contract):
        return [
            line
            for index, (left, right) in enumerate(zip(served, contract, strict=True))
            for line in differences(left, right, f"{where}/{index}")
        ]
    return [] if served == contract else [f"{where}: served {served!r}, contract {contract!r}"]
