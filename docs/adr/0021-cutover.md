# 0021. Payments moves in one step, and the pair of owners says how far it is

Status: accepted, 2026-12-24

## Context

Payments has to leave the database of the core while people buy. The guideline moves a part of the traffic first, then more. That works for a service that only reads. With payments it would mean two databases that both accept payments, and the rule "one open payment per order" is an index in one database. Two of them can take the money twice.

The command that moves the rows can die at any moment: the laptop closes, the connection breaks. Nobody should have to repair anything by hand then.

## Decision

**All of payments moves at once.** `market cutover payments` does it, and `market cutover payments rollback` brings it back. There is no share of 10 percent.

**Each database has a row that says whether it owns payments:** `here`, `moving` or `away`. The command changes one row at a time, so the pair always tells how far a move has come:

| Old place | New place | Next step |
|---|---|---|
| here | away | Copy the rows while the old place works on. Then close it |
| moving | away | Nobody writes. Copy the rest, compare, then open the new place |
| moving | here | The new place works. Tell the old one that it is over |
| away | here | Move the routes of the gateway. Done |

The way back is the same table with the places swapped. A command does not remember anything. It reads the pair and goes on from there, also when the last command was going the other way.

**The database keeps the old place from writing.** A trigger on each table of payments looks at the row. To close a place, the command waits for the transactions that write there. Those that come later see the new state and are refused. So it does not matter whether a process has noticed the move.

**Counts and checksums are compared before the new place opens.** For each of the four tables both databases return a checksum of every row, at the same time and once, because payments stands still meanwhile. The rows that the last copy has written are read again. The command counts them and makes one checksum per table of them. On a difference the old place opens again, and the command fails with both numbers. The new place was never open, so nothing has to be undone.

**If opening the new place fails, the old one stays closed.** The answer may have got lost although it worked. Payments then stands still until somebody runs the command again, which reads what is true. Standing still costs a sale. Two owners cost money.

**Two commands exclude each other in both databases.** One lock would be too little: a command that has lost its connection to one database could still open a place in the other one.

**During the move nobody gets an error who does not have to.**

- A new payment waits in the core for up to 5 seconds and then starts in the new place. Nothing has started before that, so asking again is safe.
- A webhook gets 503, and the provider sends it again. If all six reports get lost, the worker of the new place asks the provider, also about payments that have ended.
- An event for payments stays at the broker, which has one consumer for both places.
- Unsent events move with the outbox and leave from the new place. What was sent from both places is dropped by its id.
- `market audit` refuses to judge while payments moves, and reports two owners as the worst mistake.

## Alternatives

- **Logical replication of PostgreSQL.** It keeps the second copy current, but the question who may write stays the same, and it needs other settings of the server and a user with more rights.
- **A list of the finished steps in a file.** The file could say something else than the databases.
- **Stop the shop for a minute.** Simple and honest. But then the project would not show how to move a service under load.

## Consequences

- The first copy runs while the shop works, so the time without an owner depends on what is new since then and on the checksums over all rows. With 200,000 orders and traffic, the whole command took a median of 55.3 s in three runs (49.1 to 68.9), see the [comparison](../COMPARISON.md). The part without an owner was not timed by itself.
- Payments stands still while both sides compute the checksums of all rows, so the time grows with the table. With 200,000 payments it is longer than the 5 seconds, and learners are asked to try again. After 30 seconds the command gives up and the old place goes on. A shop with a million payments has to compare ranges of keys, or only what changed since the first copy.
- A command that died loses no report for good. The provider reports each change six times within 31 seconds, and the worker finds what was missed once payments works again, see [ADR 0022](0022-rechecks.md). Until then nobody can pay.
- The command holds one checksum per row of each side in memory, about 105 MB for 200,000 payments. The operator container may use 256 MB. Give it more before a shop with over 400,000 payments moves, or it swaps while payments stands still.
- The old place keeps its rows as they were. They are overwritten when payments comes back. `market retire payments` drops them once nobody wants to go back, see [ADR 0027](0027-retiring-old-tables.md).
- The command needs the rights of both database owners, so only the container `operator` gets them, and it only runs when somebody starts it.
- The tests stop the command after each of its steps, in both directions, and then go on or turn around. The random runs with faults do the same.
