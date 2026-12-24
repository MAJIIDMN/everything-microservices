# 0007. Payments leaves first, and a call without an answer may have worked

Status: accepted, 2026-12-24

## Context

Stage 3 takes modules out of the process one by one. The first one teaches the most, so it should be worth the effort. Its border also has to hold: every call across it can now fail in a way that a call inside a process cannot.

## Decision

**Payments goes first.** Other modules ask it only two things, `Start` and `Known`. Everything else travels as events already. It has the strictest rules for failures, and it is the part whose fault should not stop people from browsing. Recommendations would be easier, but it answers no other module, so it would not show what a call between services costs.

**It is a program of its own, `cmd/payments`,** with its own database, role, migrations and settings. It runs the same module as the core, from the same source. A test walks through its imports and fails when another module is among them. No table is shared. Two secrets are, because both sides need them: one for the calls, and one with the provider for the webhooks.

**The tables exist in both databases, and one of them owns the data.** The row in `payments.ownership` says which one. A trigger refuses every write in the other database, also from a process that has not noticed the move. The core reads the row before each call and then calls its own module or the service.

**The core proves who it is with a token for one call.** It is a JWT, signed for this pair of services, valid for 30 seconds and only for the audience `payments`. It is never the token of the learner: that one would let the service act as the learner everywhere. [payments-internal.yaml](../../contracts/payments-internal.yaml) is the contract of these calls. It is separate from the public one, because only one caller depends on it.

**A call has three results.** This is what changed most in the code of ordering:

| What the core sees | What it means | What happens |
|---|---|---|
| `202` | It started | The order waits for an event |
| No connection, or an answer that says that nothing happened | It did not start | The attempt ends as failed, and the learner may try again at once |
| No answer, an answer that nobody planned, or a `500` | Nobody knows | The attempt stays open. The learner gets the order with a payment that is processing |

After a minute ordering asks `Known`. If payments has never heard of the attempt, it ends as failed. If payments cannot answer that either, the attempt stays open until it can. In that time the learner can neither pay again nor cancel. That is annoying, but the other choice is to take the money twice.

**A call that arrives too late starts nothing.** It may be stuck in the network until ordering has given its attempt up. Its token is too old by then, because 30 seconds are less than the minute that ordering waits.

**The times fit into each other.** Each one is longer than the one inside of it:

| Limit | Time | Reason |
|---|---|---|
| Connection to the service | 1 s | It runs next to the core. If it does not take a connection within that time, it is not there |
| Service to provider | 5 s | As before |
| Core to service | 8 s | Longer than the provider may take. Otherwise a slow provider would look like a lost answer |
| Request of the learner | 10 s | It has to outlast the call, so that the core can note the result |

The core never repeats `Start` by itself. After a lost answer only `Known` can tell more.

## Alternatives

- **Start by event.** Then the core would need no answer, and payments could be away for hours. But an unknown card token is an error of the request, and the contract answers it with 422.
- **mTLS between the services.** It needs certificates that somebody renews. For one pair of services a shared secret does the same job.
- **A repository for the service.** Two copies of the module would drift apart while both places have to work the same.

## Consequences

- One environment variable runs the whole test suite with payments in the service: `make test-service`. The tests did not need other expectations.
- A migration of payments has to be written twice until the module leaves the core. A test compares the two schemas.
- Clocks of the two machines may differ by less than the 30 seconds, or no payment starts.
- The tokens are signed with a shared secret, so whoever has it can call as the core. It has to be changed on both sides at the same time.
