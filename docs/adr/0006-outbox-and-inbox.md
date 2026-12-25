# 0006. Events go through an outbox and an inbox

Status: accepted, 2026-12-24. Old rows are deleted since 2026-12-25. The relay sends to a broker since stage 3, see [ADR 0010](0010-nats-jetstream.md)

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

**Old rows are deleted, and old events are refused.** Every 10 minutes a job of each module deletes sent events after 91 days and notes after 92. The difficult question is what may come back after its note is gone. A dead letter can wait for months until somebody replays it. A listener that is switched off finds its old events at the broker. A backup holds events that count as unsent. No retention is safely longer than all of these.

So the listener draws the line itself. An event that is older than 90 days and has no note is not handled. After five attempts it lies in the dead letters with the reason that it is too old, and a replay refuses it as well. A late duplicate therefore never counts twice, whenever it comes. The price is an event that nobody has handled for 90 days: a person has to look at it. Its order has then been on the list of stuck orders for the same 90 days.

- The three times are a day apart, so a clock that is wrong by some hours changes nothing. The event goes before its notes, because `market audit` takes an event without a note for one that is on its way.
- An event that the broker has not got stays, however old it is.
- The id of an event begins with its time, so the job goes along the primary key and needs no other index. It deletes 1,000 rows in one transaction and skips rows that somebody has locked. A purchase only adds rows and touches unsent ones, so the two never wait for each other.
- The place that payments has left deletes nothing, see [ADR 0021](0021-cutover.md).
- `payments.provider_events` stays complete. It is the record of what the provider has said about money.

## Alternatives

- **Partitions by month**, where old rows go with their table. Faster for millions of events per day, and much more to understand.
- **Ask the broker for its oldest event and keep the notes since then.** It covers the dead letters, but no backup, and the answer is old once the cleanup begins.

- **One transaction over all modules**, as in stage 1. It is simpler, and it ends the day a module moves to another database.
- **`LISTEN` and `NOTIFY` alone.** PostgreSQL forgets a notification that nobody hears.
- **A broker instead of the outbox.** It has the same problem: writing to a database and to a broker are two writes.

## Consequences

- Delivery is at least once and in no promised order. Every listener has to cope with an event that is late, repeated or older than what it knows.
- Other modules lag behind for a moment. A rating is not visible in the same instant as its review.
- Each event costs an insert, two updates, and one insert for each listener.
- The tables hold the events of three months. Whoever needs an older history has to copy it before.
