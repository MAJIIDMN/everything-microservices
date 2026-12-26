# 0019. The relay wakes up at a commit and reserves events for a time

Status: accepted, 2026-12-24. Updated for the broker of stage 3 on the same day

## Context

A purchase crosses four events between the report of the provider and the finished order. If the relay only looked once per second, a learner would wait about two seconds for nothing. Checkout time is one of the numbers that the three stages are compared by, so it matters how the relay finds its work. Several relays run at once, in one process and later in several.

## Decision

- **A commit wakes a relay.** `InTx` knows whether its transaction published something. After the commit it sends a signal over a Go channel. The relay that receives it sends events until none is due.
- **A poll once per second is the safety net.** It finds events that are due again, and those that another process has left behind.
- **Each module has four relays per process.** One slow answer of the broker does not hold up the others.
- **A relay reserves an event with a time, not with a lock.** It sets `next_attempt_at` to 30 seconds ahead and commits. `FOR UPDATE SKIP LOCKED` keeps two relays from choosing the same row. No transaction stays open while the broker works, and after a crash the reservation ends by itself. A relay gives up after 20 seconds, so its time is never over while it still works.
- **An event that the broker did not take is sent again after a second**, without an end. What a listener does with an event is no longer the relay's business, see [ADR 0010](0010-nats-jetstream.md).

## Alternatives

- **`LISTEN`/`NOTIFY`** also wakes the relays of other processes. It needs a connection that is always open and a second way to notice when it breaks. There is nothing to gain: the process that writes an event is the one that sends it.
- **Reading the outbox in order with one relay** would keep the order of events. Then one event that fails stops all others of the module.

## Consequences

- Without load an event leaves right after the commit. A whole checkout has a median of 292 ms in stage 1, 291 ms in stage 2 and 303 ms in stage 3, and the provider takes 200 ms of each, see L3 in the [comparison](../COMPARISON.md).
- Events overtake each other. That is why listeners compare versions and counts, see [ADR 0008](0008-calls-or-events.md).
- After a crash the events that were being sent wait for up to 30 seconds.
