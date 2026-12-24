# 0009. The checkout is a chain of events, and every step can be undone

Status: accepted, 2026-12-24

## Context

A purchase touches ordering, payments and learning. In stage 1 one transaction moved all three. Now each has its own data, so a purchase is a saga: a row of small transactions, with new ones that undo the old when a later step is impossible. Somebody has to decide what comes next. That can be one coordinator, or each module for itself.

## Decision

**Choreography.** Each module reacts to the events of the others:

```text
payments: PaymentCaptured -> ordering: paid, OrderPaid -> learning: EnrolmentGranted -> ordering: completed
learning: EnrolmentRejected -> ordering: refund_pending, RefundRequested -> payments: PaymentRefunded -> ordering: refunded
```

The status of the order is the state of the saga. Ordering is the only module that decides about it, so the whole path can be read in one file, `ordering/domain/saga.go`.

Events can be late, repeated or in another order. These rules keep the result right:

- Each step locks one row or one number, looks at the state, and does nothing when the step does not fit any more.
- Learning notes the refund of a payment that has bought nothing yet. An order that arrives later for this payment is rejected with `payment_refunded`.
- A capture that arrives after its own refund changes nothing.
- Payments answers every `RefundRequested`, also when the money is back already. Otherwise ordering could wait for ever.
- A delivered order becomes `refunded` when learning has taken the courses back, not when the money is back. So nobody sees `refunded` next to an open course.
- Ordering asks once a minute whether payments knows an old attempt. If the process died between the two modules, the attempt ends and the learner can try again. While payments cannot answer, the attempt stays open, see [ADR 0007](0007-payments-leaves-first.md).

**`market audit` compares the modules.** No transaction proves any more that they agree. The command reads all schemas at one moment and looks for money without a course, a course without money, and copies that differ. It lists orders that still move and does not judge them. A mismatch ends it with exit code 1.

`make test-faults` buys at random while the provider, the webhooks and the writes of events break. Afterwards everything works again, all orders have to come to rest, the audit must be clean, and the provider may hold money for completed orders only. A failure prints the seed that repeats it.

## Alternatives

- **An orchestrator**, one module or table that sends commands and waits for answers. It is easier to follow with many steps. Here ordering would be the orchestrator anyway, for four steps, and would have to know learning.
- **Two-phase commit.** It holds locks in all databases while one of them is slow.

## Consequences

- `paid` is visible, between the money and the course.
- Nobody sees the path of one purchase in one place. The subject of the events, `order:<id>`, connects them.
- Any order of events must give the same end. The random runs found a case that no test had thought of: a late capture of a payment that was refunded already.
- The audit knows the database only. It cannot see what the provider never reported.
