# Comparison of the three stages

<!-- Written by `make comparison` from load/results. The text is in load/measure/comparison.md. -->

The same shop, three times: a monolith, a modular monolith, and three services. All have the same rows, the same visitors, 4 CPUs and 4 GB. [ADR 0025](adr/0025-a-fair-comparison.md) tells what is fair about it and what is not, and [load/README.md](../load/README.md) how to repeat it.

<!-- runs -->

<!-- commits -->

Stage 3 is a later commit of `main` and not its tag, because the tag still has faults that would be measured as costs of the architecture, see [ADR 0025](adr/0025-a-fair-comparison.md).

A cell is the median of the repeats, with the lowest and the highest in brackets.

## What got worse

Known without a measurement, because it is in the code:

- **More parts.** Stage 1 and 2 are two containers. Stage 3 is nine, and each of them can be away while the others run.
- **A purchase crosses the network.** Stage 1 marks an order as paid and opens the course in one transaction. Stage 2 needs four events for it. Stage 3 sends them through a broker and asks payments over HTTP.
- **Nobody sees a purchase at one moment.** Stage 1 can join orders and payments. Stage 3 has to compare two databases that have no common moment, and `market audit` exists only for that.
- **Work is done twice.** Courses and purchases are stored in the core and again in the recommendations service, and both places handle the same events.

What got better is just as real: payments can stop without stopping the shop, and a change of it restarts one small program. The tables under L4 and L8 show how much that is.

## The largest gap, and one that was a fault

The numbers come from the result files. What each container did was watched in extra runs of the same tests on a throwaway stage, with the code of the first measurement. Those runs are in no table.

### What limits stage 3

**The split of the 4 CPUs, first at the database of recommendations.** L2 says that stage 3 holds 50 visitors/s and the others 153. The step that stage 3 fails first, 63, is not slow: in all three runs its p95 is 204 ms or less, where 500 ms are allowed. It fails because more than 1 % of the requests get an error: 2.50, 1.35 and 9.68 %.

- **Which requests.** Of the failures that the extra run wrote down before its end, every one is a 504 of the gateway for recommendations. The gateway waits 200 ms for that answer and then gives up, so that a page never waits for an optional block ([ADR 0023](adr/0023-recommendations-as-a-service.md)). Recommendations are about a fifth of all requests, so a small part of them is enough for 1 %.
- **Why they are late.** "Bought together" reads every order that holds the course, and everything else in those orders. In stages 1 and 2 it may use the 2 CPUs of the one database. In stage 3 its database has 0.45 CPU. In a clean extra run it was stopped by its limit in 18 % of all periods of 100 ms at 63 visitors/s, and in 93 % at 78, where the errors began.
- **The proof.** Two more runs started at 78 visitors/s, each with one limit lifted to 2 CPUs. With the database of recommendations lifted, less than 1 % of the requests failed up to 122 visitors/s. With the gateway lifted, 17 % failed at 122.
- **What comes next.** The gateway has 0.55 CPU and is almost full at the same step. Behind it comes the database of the core, which is full at 122.
- **What is not the limit.** The core, payments and the broker had CPU left at every step. More hops cost time, and L1 shows how much, but they do not end the test.
- **The same slowness counts differently.** Stages 1 and 2 have no limit of 200 ms, so a slow recommendation is only slow there. By time and visitors served alone, stage 3 passes every step up to 98 visitors/s in all three runs, and fails at 122. That says more about the rest of the shop, although the requests that the gateway gave up made its work lighter. It is still less than 153.

Another split would move the limit. It was written down before the measurement and stays, see [ADR 0025](adr/0025-a-fair-comparison.md).

The p99 of L1 fits the same picture. A container that has used its share of CPU stands still until its next period of 100 ms begins. Most requests never meet that: the median of browse in stage 3 is 4.36 ms. Those that do wait for most of a period, and the p99 is 84.5 ms.

### What the cut-over of recommendations cost

**It was a fault, and most of it is gone.** The first measurement of stage 3 took commit `657e484`. In L5, 23.0 % of the recommendations failed (22.3 to 30.5). After the fix it is 1.61 % (1.04 to 1.72).

- **What was wrong.** The copy fills an empty database, and nobody told PostgreSQL what is in it. It expected many more rows than there are, and read the whole table of about 267,000 purchases for each request instead of using the index. That ended only when PostgreSQL collected its statistics by itself, up to a minute later. Now the copy brings its statistics before the route moves, see [ADR 0030](adr/0030-gaps-stay-in-the-comparison.md).
- **What changed.** Before, every request failed from the new route until the visitors stopped: 1285, 1756 and 1322 of them. Now 93, 60 and 99 fail.
- **What did not change.** The failures still begin when the route moves, and none comes before. Half of them fall into the first 2.5 seconds in all three runs. In two runs the last one comes 12 and 5 seconds after the move, and in the third a few follow until the end. Moving all requests at once still costs some answers.
- **What is not known.** The files do not tell why the first seconds fail. L1 loses 0.05 to 1.30 % of the recommendations without any cut-over, so some of the later ones may come from the same limit as those.
- **What the visitors saw.** No request to browse or to the cart failed, before the fix or after it. A page without recommendations is complete.

The runs move all requests at once. `make cutover-recommendations SHARE=10` begins with a tenth of them. No run measures that.

## Measured at two times

Stages 1 and 2 ran in the morning of 26 December, mixed with the first measurement of stage 3. The runs of stage 3 in the tables were made alone in the afternoon, after the fix. The rows, the visitors and the computer are the same, but a slow hour of the computer no longer hits all stages alike.

Apart from L5, stage 3 is where it was. The first measurement had a p95 of 25.3 ms for browse in L1 and now it is 32.4 ms, but the ranges overlap (13.2 to 31.1, and 20.5 to 55.6). In L3 the p95 was 396 ms and is 398 ms. L2 went up by one step, from 40 (40 to 50) to 50 in all three runs. The fix cannot be the reason, because the database of L2 had its statistics before as well. The results of the first measurement are in the history of `load/results`.

## What the heat means

In 39 of the 75 runs the processor slowed down at least once, and the runs are in the tables. The counter tells how often it happened and not for how long. It hit stage 3 more than the others: 27 of its 33 runs, and 12 of the 42 runs of stages 1 and 2.

- **L1.** All five runs of stage 3 were slowed, so nothing here shows what it does without heat. In stages 1 and 2 the slowed repeats differ little from the others.
- **L2.** All three runs of stage 1 were slowed, all three of stage 3, and one of stage 2. One run of stage 1 held 98 visitors/s and not 153. A clean extra run of stage 3 held 63. A step is a quarter, so read these numbers as one or two steps more or less. The gap between 63 and 153 is four steps.
- **L3.** Slowed repeats differ little from the others of the same stage.
- **L6.** In one run no event waited longer than 0.08 s, and in the other two one waited for 4.6 s. The files do not tell why.
- **L8.** Every build was slowed, by far the most in stage 2, and each was made once. Do not compare the build times with each other.
- **L4** has one run for each container, so it cannot show how much chance is in its numbers. Without the gateway, the core, payments or one of their databases, at most 0.94 % of the recommendations fail in stage 3. L1 loses up to 1.30 % with everything running, so these are not costs of the outage, and their recovery is only the time of the last failure.

## Results

<!-- tables -->
