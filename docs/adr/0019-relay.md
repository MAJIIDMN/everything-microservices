# 0019. The relay wakes up at a commit and reserves events for a time

Status: accepted, 2026-12-24

## Context

A purchase crosses four events between the report of the provider and the finished order. If the relay only looked once per second, a learner would wait about two seconds for nothing. Checkout time is one of the numbers that the three stages are compared by, so it matters how the relay finds its work. Several relays run at once, in one process and later in several.

## Decision

- **A commit wakes a relay.** `InTx` knows whether its transaction published something. After the commit it sends a signal over a Go channel. The relay that receives it sends events until none is due.
- **A poll once per second is the safety net.** It finds events that are due again, and those that another process has left behind.
- **Each module has four relays per process.** One slow listener does not hold up the others.
- **A relay reserves an event with a time, not with a lock.** It sets `next_attempt_at` to 30 seconds ahead and commits. `FOR UPDATE SKIP LOCKED` keeps two relays from choosing the same row. No transaction stays open while the listeners work, and after a crash the reservation ends by itself. A relay gives up after 20 seconds, so its time is never over while it still works.
- **A failure is repeated after 1, 2, 4 and so on up to 60 seconds**, without an end. Listeners that have handled the event ignore it. From the fifth attempt on the log line is an error.

## Alternatives

- **`LISTEN`/`NOTIFY`** also wakes the relays of other processes. It needs a connection that is always open and a second way to notice when it breaks. With one process there is nothing to gain: the process that writes an event is the one that sends it.
- **Reading the outbox in order with one relay** would keep the order of events. Then one event that fails stops all others of the module.

## Consequences

- Without load an event leaves right after the commit. How long a checkout takes is to be determined, measured at the end, on all three stages.
- Events overtake each other. That is why listeners compare versions and counts, see [ADR 0008](0008-calls-or-events.md).
- After a crash the events that were being sent wait for up to 30 seconds.
- An event that can never be handled is repeated once per minute for ever. The dead-letter stream of stage 3 ends that.
