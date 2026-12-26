# 0030. What the measurement found stays in its numbers

Status: accepted, 2026-12-26

## Context

The first full measurement has two large gaps, and the [comparison](../COMPARISON.md#the-two-largest-gaps) explains both. Neither is a plain cost of microservices:

- Stage 3 fails L2 at 50 or 63 visitors/s, because the database of recommendations runs into its limit of 0.45 CPU and the gateway gives up after 200 ms. This comes from the split of the 4 CPUs in [ADR 0025](0025-a-fair-comparison.md) and from the time limit in [ADR 0023](0023-recommendations-as-a-service.md).
- In L5, every recommendation fails from the moment the service gets the requests until the run ends. The copy leaves its database without statistics, so PostgreSQL reads all purchases for each request. It collects them by itself about a minute later, when the run is over. The 504 is by design, the reason for it is not.

It is tempting to change the split or the code and measure again.

## Decision

**The results stay as they are, and the text next to them says what they contain.** The split was written down before the measurement. A split that is chosen after looking at the results measures the choice.

**The rule of L2 stays.** An error is an error, also when the page can do without the answer. The comparison names the rate that stage 3 holds by time alone, so that a reader sees both.

**The missing statistics are a fault of the cut-over and are fixed there.** Since commit `8267230`, `fill` in `internal/cutover/recommendations.go` runs `ANALYZE` on the three tables, in the transaction of the copy and before the route moves. L5 was measured before that commit. The commit of stage 3 is fixed in the protocol, so the fix does not change these results. Whoever measures a later commit repeats all runs of stage 3.

**Every place that fills a database brings the statistics.** The same gap was in four more places:

| Place | When it runs `ANALYZE` |
|---|---|
| Payments moves, in both directions | After the first copy, while the old place still works. After that nobody can pay |
| `scripts/restore-payments.sh` | Before the restored database takes over. A backup of `pg_dump` holds no statistics |
| The core comes back from a backup, see the [runbook](../RUNBOOK.md#the-database-of-the-core-is-lost) | The same |
| Migration 0018, for the rows that 0011 makes from stage 1 | Before the new core starts |

## Alternatives

- **Give the database of recommendations more CPU and repeat L2.** In an extra run with 2 CPUs for it, less than 1 % of the requests failed, and the gateway was full next. Each round would improve stage 3 only, because only stage 3 has a split to choose.
- **Leave recommendations out of the errors of L2.** Then a stage could answer none of them and still count as good.
- **Let the runner call `ANALYZE` after the cut-over.** The number would look better, and the shop would still have the fault.

## Consequences

- The 23 % in L5 describes this commit and not every cut-over of this kind.
- With the rows of the seed and the limits of `compose.stage3.yaml`, the cut-over of the measured commit left 308 of 311 recommendations without an answer in the 40 seconds after it. The new one left none of 319. This is a check of the fix and no result of the measurement.
- Payments did not need it: with 200,000 rows in each table, its queries use the same indexes with and without statistics. It gets them because the next query may be another one.
