# 0002. Stages are tags on one branch

Status: accepted, 2026-12-23

## Context

Readers want to compare three versions of one application. The usual ways are three branches, three directories or three tags.

## Decision

One `main` branch. The tags `stage-1-monolith`, `stage-2-modular` and `stage-3-microservices` mark the finished stages.

## Consequences

- `git diff stage-1-monolith stage-2-modular` shows the exact cost of a step.
- A bug found later is fixed on `main` only. Old tags do not move. The measurement therefore takes stage 3 from a later commit, see [ADR 0025](0025-a-fair-comparison.md).
