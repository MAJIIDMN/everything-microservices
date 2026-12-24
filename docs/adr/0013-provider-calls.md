# 0013. The provider is called outside of transactions, and the worker settles what stays open

Status: accepted, 2026-12-23. Updated for Go and for stage 2 on 2026-12-24

## Context

A payment touches two systems, the database and the provider, and either can fail between two steps. Webhooks can be lost, repeated, late, or faster than the answer that names the charge. The learner must never be charged twice, and money without a delivered course must go back.

## Decision

1. The payment is stored as `processing` before the provider is called, with its id as the reference. The provider makes one charge per reference. A partial unique index allows one open or captured payment per order.
2. No transaction is open during the call. A slow provider holds no row lock and no connection. Once the payment is stored, the call goes on even when the learner closes the page.
3. "Not reached" and "no answer" are different. In the first case the connection failed and there is no charge, so the attempt fails and the learner may try again. In the second case there may be one, so the attempt stays open.
4. Every report of the provider, from a webhook or from asking, goes through one function, `apply`. It locks the payment first, then moves it forward or does nothing. An event tells ordering, see [ADR 0009](0009-checkout-choreography.md).
5. The worker asks about payments that are open for more than 2 minutes and sends all refunds. It claims one payment at a time with `SKIP LOCKED` and sets the time of the next check before it calls the provider, so a crash only delays the work.
6. The worker also asks about payments that have ended, at growing intervals and for 30 days, see [ADR 0022](0022-rechecks.md).

## Consequences

- A request never waits for a refund, and an outage of the provider only delays it.
- In stage 1 the order was locked instead of the payment, and capture, enrolment and `completed` shared one transaction, so `paid` was never visible.
- A webhook for a charge nobody knows is stored and logged, but answers 204. It is applied when the charge id arrives.
- The worker runs in each application process. Several processes are safe.
- Since stage 3 the same difference counts between the core and payments, see [ADR 0007](0007-payments-leaves-first.md).
- The fake provider keeps its charges in memory. After a restart of the provider, open payments end as failed with `not_received`, and refunds of older charges stay open.
