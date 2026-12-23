# 0013. The provider is called outside of transactions, and the worker settles what stays open

Status: accepted, 2026-12-23

## Context

A payment touches two systems, the database and the provider, and either can fail between two steps. Webhooks can be lost, repeated, late, or faster than the answer that names the charge. The learner must never be charged twice, and money without a delivered course must go back.

## Decision

1. The payment is stored as `processing` before the provider is called, with its id as the reference. The provider makes one charge per reference. A partial unique index allows one open or captured payment per order.
2. No transaction is open during the call. A slow provider holds no row lock and no connection.
3. "Not reached" and "no answer" are different. In the first case there is no charge, so the attempt fails and the learner may try again. In the second case there may be one, so the attempt stays open.
4. Every report of the provider, from a webhook or from asking, goes through one function. It locks the order first, then moves the payment forward or does nothing.
5. The worker asks about payments that are open for more than 2 minutes and sends all refunds. It claims rows with `SKIP LOCKED` and sets the time of the next check before it calls the provider, so a crash only delays the work.

## Consequences

- A request never waits for a refund, and an outage of the provider only delays it.
- The state `paid` is not visible in stage 1, because capture, enrolment and `completed` share one transaction.
- A webhook for a charge nobody knows is stored and logged, but answers 204. It is applied when the charge id arrives.
- The worker runs in a thread of each application process. Several processes are safe.
- The fake provider keeps its charges in memory. After a restart of the provider, open payments end as failed with `not_received`, and refunds of older charges stay open.
