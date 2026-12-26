# 0010. Events travel through NATS JetStream, and a poisoned event steps aside

Status: accepted, 2026-12-24

## Context

In stage 2 a relay called the listeners inside the process. A service in another process needs a way to get events that survives a restart on either side. The outbox, the inbox, the event schemas and the rules of the listeners stay. Only the way between them changes.

Three questions had no obvious answer: which broker, when an event counts as sent, and what a broken event does to those behind it.

## Decision

**NATS JetStream, one server.** It is one small program with durable consumers and redelivery. Redpanda offers the interface of Kafka, whose partitions keep an order that our listeners do not need. The one new Go dependency is `nats.go`, the client of NATS. Writing that protocol by hand would be the larger risk.

**An event counts as sent after the broker has stored it.** The relay takes an event from the outbox, sends it with its id as the message id, waits for the answer and only then sets `published_at`. If the answer gets lost, the event is sent again. The broker drops a copy that comes within 10 minutes, and the inbox drops all others.

**A listener acknowledges after its commit.** Each module has a durable consumer under its own name. It moves with the module: when payments becomes a service, the service goes on where the core stopped.

**A poisoned event steps aside.** It comes again after 1, 2, 4 and 8 seconds, and the events behind it go on in the meantime. After the fifth failure it moves to a second stream, the dead letters, together with the name of the listener and the reason. `market events` lists them, and `market events replay` sends them again. All listeners get a replay, and those that had handled the event ignore it.

- Blocking the queue would keep the order. But no listener relies on an order, see [ADR 0008](0008-calls-or-events.md), and one bad event would stop every purchase.
- An event also fails when it overtakes the one that it depends on. That heals by itself within the five attempts. If it does not, a replay heals it later.
- A listener whose database does not answer takes no events. The fault is not theirs, so it must not use up their attempts.

**Full means wait, never drop.** A stream keeps an event until every consumer has acknowledged it, and has a limit of 256 MB (64 MB for the dead letters). At the limit the broker refuses new events. They wait in the outboxes, where nothing gets lost.

**A broker that is away stops no request.** The connection is made and repaired in the background. Without it the relays leave the outboxes alone. `/readyz` reports it, as the contract says, but nothing may take the application out of service for it.

## Alternatives

- **Retry pauses at the broker** (`BackOff`, `MaxDeliver`). After the last attempt JetStream only sends a notice that somebody has to catch. The listener knows the reason of the failure, so it moves the event itself.
- **Keep events for some days.** It would allow a new listener to read old events from the broker. But the limit would then be reached by history and not by a fault. The outboxes hold the events of the last 91 days, see [ADR 0006](0006-outbox-and-inbox.md).

## Consequences

- An event crosses two more network calls and a disk. The p95 of a checkout is 347 ms in stage 2 and 398 ms in stage 3, see L3 in the [comparison](../COMPARISON.md). That difference also holds the gateway and the call to payments, so the share of the broker alone is not known.
- A consumer has to exist before the first event for it is sent. Every process creates its consumers before it sends anything.
- The stream lives on one server. If its disk is lost, events that were sent and not handled are lost with it. They are still in the outboxes, and `market audit` counts them, but no command sends them again yet.
- Tests need a broker as well. They use the same image as the deployment, because the server needs a newer Go than this project and cannot be built as one of its tools.
