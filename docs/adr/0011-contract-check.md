# 0011. The contract file is served as it is, and the tests check what the code does against it

Status: accepted, 2026-12-24. Replaces the version for Python, where FastAPI generated the document from the code

## Context

`contracts/openapi.yaml` is written by hand and is OpenAPI 3.1. The standard library of Go generates no such document. An application that serves the file always matches it, also when the code does something else, so serving it proves nothing.

Generating Go code from the contract was the alternative. It would decide the shape of the handlers and hide what the project wants to show.

## Decision

The application embeds the file and serves it at `/openapi.yaml`. The tests check the code from four sides:

1. **Routes.** The list of routes equals the list of operations.
2. **Answers.** Every answer in the API tests is validated: status, content type and schema. An undocumented field is an error too. After a complete run with PostgreSQL, a success status that no test has seen fails the run.
3. **Requests.** A test derives valid and invalid bodies and parameters from the schemas and sends them.
4. **Generated requests.** Schemathesis sends them to a running application in CI.

The schemas of OpenAPI 3.1 are JSON Schema 2020-12, so the tests use a JSON Schema library, `santhosh-tekuri/jsonschema`, and about 100 lines that find the right schema. Tests with a renamed field, an extra field, a missing list and wrong formats show that the check notices them.

## Consequences

- A renamed field, a new status code or a different limit in the code fails the build.
- The check is only as good as the tests that send requests. The rule about unseen success statuses covers part of that.
- Descriptions in the contract cannot be wrong, but nothing checks that they are right.
- Numbers 0005 to 0010 are reserved for the decisions listed in the design.
