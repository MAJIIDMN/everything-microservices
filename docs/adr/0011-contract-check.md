# 0011. The served contract is generated from the code and compared by meaning

Status: accepted, 2026-12-23

## Context

`contracts/openapi.yaml` is written by hand. An app that serves that file as it is would always match it, also when the code does something else.

## Decision

FastAPI generates the document from the routes and schemas that handle the requests. A test resolves all references in both documents and compares every operation. Component names, the `title` Pydantic adds and `const` against a one-value `enum` are the only differences it ignores.

## Consequences

- Renaming a field, a status code or a limit in the code fails the build.
- Descriptions are compared too, so the code repeats them.
- Numbers 0005 to 0010 are reserved for the decisions listed in the design.
