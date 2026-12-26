# 0029. A measurement checks its purchases one by one

Status: accepted, 2026-12-26

## Context

After every run, the measurement compares what the visitors were told with what the database holds. It compared two totals: payments that k6 had counted as accepted, and orders that were completed.

In the first night, five runs of the saturation test L2 were refused, because the shop had completed 2 to 8 orders more than k6 had counted. L2 ends early when a stage is far beyond its limit. The threshold in `saturation.js` has `abortOnFail`, and then k6 breaks off all visitors at once, without the 20 seconds that they get at a normal end. Some of them had asked to pay and had no answer yet. The shop completed those orders, as it should.

The totals had a second weakness. An order that k6 broke off and the shop sold made up for one that was accepted and lost.

## Decision

k6 names each order twice: before it asks to pay, and after the shop accepted. The runner reads these lines and compares them with the orders in the database:

- An accepted order has to be completed or still on its way. In an outage it may also have been given up, see [ADR 0007](0007-payments-leaves-first.md).
- A completed order has to be one that a visitor asked to pay for.
- An order that was asked for and not accepted may be completed or not. The result counts these as `payments_unanswered`.

## Alternatives

- **A second counter for requests to pay.** It explains the difference, but a lost purchase could still hide behind one that was broken off.
- **Ending L2 without `abortOnFail`.** The difference goes away, and a stage beyond its limit then gets minutes of traffic that it cannot serve.
- **Allowing a difference in L2.** Nobody would see a purchase that is really wrong.
- **Waiting longer.** The orders are completed already. What is missing is the answer that k6 no longer hears.

## Consequences

- k6 writes two lines for each purchase, in every stage.
- Failed requests elsewhere in the shop no longer excuse an order that nobody asked to pay for.
- The runner does not judge old results again. It trusts the problems that are written in them, and they hold no order numbers.
