# 0004. Payment is asynchronous in every stage

Status: accepted, 2026-12-23

## Context

A monolith could wait for the payment provider and answer with the result. The later stages cannot, because the result arrives as an event. If the contract differed, the frontend and the end-to-end tests would differ too.

## Decision

`POST /v1/orders/{id}/payment` answers 202 in every stage. The provider reports the result with a signed webhook, and the client polls the order.

## Consequences

- One contract and one test suite for all stages.
- Stage 1 already has to handle lost, late and repeated webhooks.
- The monolith is a little more complex than it would be alone.
