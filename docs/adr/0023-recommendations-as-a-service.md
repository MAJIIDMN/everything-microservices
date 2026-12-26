# 0023. Recommendations gets a copy, and moves in parts

Status: accepted, 2026-12-24

## Context

Recommendations is the second module that leaves the core. It is the opposite of payments: it calls nobody, sends no events, and nobody waits for it. It keeps a copy of the courses and of who bought what, and events keep that copy up to date. So most of the care that payments needs would be wasted here.

Two questions stay. Where does a new service get the data from before its first event? And what does the rest of the shop feel when it is gone?

## Decision

**The service starts with a copy from the core.** Replaying all events would be nicer, and it does not work here:

- The broker keeps an event only until every consumer has handled it, see [ADR 0010](0010-nats-jetstream.md). A new consumer finds the few events that somebody else has not finished yet, and nothing older.
- The outboxes hold the events of 91 days, and nothing of stage 1. Its courses and sales became rows in a migration, without events. A replay would send sales of courses that nobody has introduced.

**The copy brings the list of events that are in it.** `market cutover recommendations 10` copies three tables from one moment of the core: courses, purchases, and the inbox. The order of the steps keeps every event:

1. The service starts and makes its own consumer, `recommendations-service`. From now on the broker keeps all events for it. The command checks that first.
2. It leaves the events there, because the table `recommendations.filled` is empty.
3. The copy, a comparison of counts and checksums and the row in `filled` are one transaction. On a difference nothing of it stays.
4. Now the service takes the events that waited. Those that the core had handled before the copy are in the copied inbox, so they do not count twice.

After a break the service finds its way back from the events that waited at the broker. After a loss of its database it gets a new copy.

**Both places work at the same time.** The module in the core goes on listening under its own name, and each of the two gets all events. Two readers do no harm, so the requests can move in parts: 10, 50, 100 percent, and back with 0. The command writes the weights into a file of the gateway. There is no owner and nothing to bring back.

**The gateway waits for 300 ms.** It gives a connection 100 ms and the answer 200 ms, and then answers 504 or 502. The course page does not depend on the answer: it hides the block. The core never calls the service, so it has nothing to wait for.

**The service can read access tokens and cannot make them.** It needs to know who is asking, to leave out what they own. Until now one secret signed and checked the tokens. With that secret, somebody who breaks into this service could sign in as anybody. So the core signs with a private Ed25519 key now, which it derives from its secret, and the service gets the public half. `market token-key` prints it.

**Its rights at the broker are narrower than those of payments.** It takes its own events and sends dead letters. It cannot send an event, and it cannot make or change a stream.

`market audit` reads the copy of the service before it reads the core. What the copy lacks is then an event that the core knows of, and the courses in it are not compared. An outage of the service therefore hides no mistake elsewhere.

## Alternatives

- **The gateway asks the core when the service fails.** The learner would not notice anything. It keeps the old code in the core for ever, and an outage would hide itself.
- **The service asks the core who the caller is.** Then it could not answer without the core.
- **Keep events at the broker for weeks.** Then history would fill the stream and not a fault, see ADR 0010.

## Consequences

- When the module leaves the core for good, views over catalog and learning become the source of the copy, see [ADR 0027](0027-retiring-old-tables.md).
- While both places work, which ends with `market retire recommendations`, every event is handled twice. That is a cost of stage 3 in the measurements.
- A service that stays away for long makes the broker keep all of its events. At 256 MB the broker refuses new ones, and then no purchase goes on. Whoever switches the service off for good has to delete its consumer, see [the runbook](../RUNBOOK.md).
- Access tokens from before this change are not valid any more. The pages get a new one by themselves.
- With 200,000 orders and traffic, copy, comparison and the new route took a median of 16.0 s in three runs (11.0 to 23.5), see the [comparison](../COMPARISON.md). The service then failed every request for about a minute, because its database had no statistics yet. The copy brings them since then, see [ADR 0030](0030-gaps-stay-in-the-comparison.md).
