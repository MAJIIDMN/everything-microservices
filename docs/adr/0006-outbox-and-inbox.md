# 0006. Events go through an outbox and an inbox

Status: accepted, 2026-12-24. The relay sends to a broker since stage 3, see [ADR 0010](0010-nats-jetstream.md)

## Context

A module changes its tables and tells the others. These are two writes. If the process dies between them, either the news is lost, or others hear of something that was rolled back. A lost `PaymentCaptured` is money without a course.

## Decision

**Outbox.** `Publish` writes the event into the table `outbox` of its module, in the same transaction as the change. Both exist or neither does.

**Relay.** A background job reads the outbox and gives each event to the broker, see [ADR 0019](0019-relay.md). When the broker has stored it, the row gets the time `published_at`.

**Inbox.** Each listener reacts in a transaction of its own, under its own role. The first statement writes the id of the event into the table `inbox` of its module. If the id is there already, the listener does nothing. So an event may arrive twice and still counts once.

**An event is a JSON document** with an id, a type, a version and a time. `contracts/events/` has a JSON Schema for each type:

- Tests check every event that any test causes against its schema, and fail when a type was never sent.
- The example in each schema goes through the Go type of each listener and has to come out unchanged. A field that a listener misspells is found that way.
- A module has at most one listener for a type, so the id alone is the key of the inbox.

## Alternatives

- **One transaction over all modules**, as in stage 1. It is simpler, and it ends the day a module moves to another database.
- **`LISTEN` and `NOTIFY` alone.** PostgreSQL forgets a notification that nobody hears.
- **A broker instead of the outbox.** It has the same problem: writing to a database and to a broker are two writes.

## Consequences

- Delivery is at least once and in no promised order. Every listener has to cope with an event that is late, repeated or older than what it knows.
- Other modules lag behind for a moment. A rating is not visible in the same instant as its review.
- Each event costs an insert, two updates, and one insert for each listener.
- Nobody deletes sent events yet. The tables grow with the sales.
