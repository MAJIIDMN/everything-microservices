# 0027. An operator gives up the way back, and then the old tables go

Status: accepted, 2026-12-25

## Context

After a cut-over the core still has the tables of payments, and its own copy for recommendations. That is on purpose: a rollback needs them. But they never go away by themselves. The rows of payments get old, and somebody who reads them there gets wrong answers. The copy of recommendations costs work for every event.

Removing them ends the possibility to go back. A migration that runs with the next version cannot decide that. It does not know whether this shop has moved at all, and somebody who starts a new version does not expect to lose something.

## Decision

**A command removes the tables, and no migration does.** `market migrate` never runs the files in `internal/database/contract/`. Only `market retire payments` and `market retire recommendations` do, one module at a time.

**Without `for good` the command only looks.** It checks everything, prints what it has found and changes nothing.

**It refuses while something is missing.** For payments:

- The core says `away` and the service says `here`. Every other pair is a move that has not ended.
- The gateway has the route to the service.
- Every payment and every report of the provider that the core knows is also in the service. The service may know more, because it went on.

For recommendations: the service is ready and has its copy, and the gateway sends it 100 percent.

The command holds the same locks as a cut-over, so no move can start in between. A change of the share of recommendations holds its lock until the route is written, or the gateway could send requests to a core that was retired a moment before. The lock ends with its connection, so each command looks at the connection after it has written a route. When it is gone, the command takes the lock again, makes the route fit what the databases say, and fails. The tables go over the connection that holds the lock, so a command without the lock drops nothing. The migration of payments looks at the owner once more, in the transaction that drops the tables.

**What a program cannot check, the operator decides.** All of these have to be true:

1. `market audit` finds no mismatch, after the move and again today.
2. The service has worked through its longest cycle alone. A refund is possible for 14 days, and the worker asks about a payment for up to 30 days. So wait for 30 days after the cut-over.
3. A backup of the service's database exists that was made after the cut-over, and somebody has restored it once as a trial. From now on it is the only other copy.
4. No core from before this version runs, and nobody plans to start one. An old version reads the tables.
5. Nobody would answer a problem of the service with a rollback any more. If somebody would, it is too early.

**The row `payments.ownership` stays.** It is what tells the core to ask the service.

**Views take the place of the copy of recommendations.** They have the same names and columns, and get their rows from catalog and learning. So a service that lost its database still gets a new copy with `market cutover recommendations 100`, and the audit can still compare. They are slow, but only these two commands read them.

**The broker forgets the core's consumer for recommendations.** Without that it would keep every event for a module that never comes, until the stream is full and nobody can buy. A core that starts in that moment can make the consumer again, and a command that dies can leave it. So a core without the tables removes it as well, when it starts and while it runs. The consumer of payments stays, because both places share one.

## Alternatives

- **A normal migration with a check inside.** A shop that has not moved yet could then not start the next version, or the file would be marked as done without doing anything.
- **Rename the tables and drop them later.** It looks careful. But a rollback does not work with renamed tables either, so it is the same decision with one more step.
- **Delete the code of both modules in the core as well.** A core that never moved still needs it, and stage 2 is the same program.

## Consequences

- There is no way back. `market cutover payments rollback` and a share below 100 percent are refused with a clear message.
- A later migration that changes tables of these two modules in the core has to accept that they are missing: `ALTER TABLE IF EXISTS`.
- The views hold on to the columns that they read. A migration that removes or changes one of them in catalog or learning has to replace the view first.
- If the service of recommendations is down, nobody sends its requests to the core any more. The pages hide the block, as before.
- PostgreSQL gives the disk space back at once, because the tables are dropped and not emptied.
