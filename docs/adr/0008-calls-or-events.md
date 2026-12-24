# 0008. A call for a question, an event for news

Status: accepted, 2026-12-24

## Context

Modules need each other. A call through an interface is easy to follow, but the caller fails with the module it calls. An event separates them in time, but nobody waits for its result.

## Decision

A module calls another one when it cannot answer its own request without it. There are three such pairs, all through the package `public`:

| Caller | Asks | For |
|---|---|---|
| ordering | catalog | price, title and state of courses, for the cart and the checkout |
| ordering | payments | the start of a payment, because an unknown card token is an error of this request |
| learning | catalog | titles and lessons for the library, and whether a course can still be delivered |

Everything else is an event. The table of events and listeners is in [DESIGN section 6](../DESIGN.md#6-events).

- **An event carries what its listeners need.** `OrderPaid` holds the courses, the learner and the payment. Nobody has to ask back.
- **A listener decodes only the fields that it uses**, into a type of its own. It does not import the package of the sender, so the sender does not know its listeners, and a listener does not depend on the sender.
- **An event about a changing value carries a number that grows**: the version of a course, the count of its reviews. A listener ignores what is older than its copy.

Some of this differs from the first plan:

| Plan | Now | Why |
|---|---|---|
| recommendations listens to `OrderPaid` | to `EnrolmentGranted` and `EnrolmentRevoked` | An order that is paid can still be rejected or refunded. With `OrderPaid` alone a refund would never reach the recommendations |
| payments listens to `OrderCancelled` and refunds a late capture | ordering answers a late `PaymentCaptured` with `RefundRequested` | Only ordering knows whether an order still wants the money. One place decides |
| payments stores the learner and the courses, for `PaymentRefunded` | `OrderPaid` carries `payment_id`, and learning keeps it | Learning finds what a payment has bought by itself. Payments knows nothing about courses |
| catalog has no news about sales | it counts them with `EnrolmentGranted` and `EnrolmentRevoked` | Instructors see their sales |

`OrderPlaced` and `OrderCancelled` have no listener yet. They are part of the story of an order, and a later mail or report starts with them.

## Consequences

- Ordering cannot take an order while catalog is down. That is right: it would not know the price.
- Browsing, the library and recommendations do not depend on payments.
- An answer can show old data for a moment, for example the rating of a course right after a review.
- A new listener needs no change in the module that sends.
