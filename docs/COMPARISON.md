# Comparison of the three stages

<!-- Written by `make comparison` from load/results. The text is in load/measure/comparison.md. -->

The same shop, three times: a monolith, a modular monolith, and three services. All have the same rows, the same visitors, 4 CPUs and 4 GB. [ADR 0025](adr/0025-a-fair-comparison.md) tells what is fair about it and what is not, and [load/README.md](../load/README.md) how to repeat it.

75 of 75 runs are in the tables, and 0 were refused because of a problem. TBD means that the run is missing. The computer: Intel(R) Core(TM) i7-10510U CPU @ 1.80GHz, Linux 7.0.0-44-generic, Docker 29.1.3. In 39 runs the processor slowed down because of its heat, and in 0 other containers were running.

| | Commit |
|---|---|
| Stage 1 | `87cad4b2d32391b64f2e33f348034da6edf98195` |
| Stage 2 | `cbc3ea1db653e2dccf4a0283e74ca99dafd0b284` |
| Stage 3 | `45392ccbefde12949e82f282cbaa4775f4d4f3be` |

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

### L1. Mixed traffic

80 % browse, 15 % use the cart, 5 % buy, at the same fixed rate in every stage.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, p50 | 2.59 ms (2.20 to 2.86) | 3.15 ms (2.78 to 3.15) | 4.36 ms (4.34 to 4.89) |
| Browse, p95 | 5.88 ms (5.72 to 6.02) | 5.29 ms (4.91 to 5.33) | 32.4 ms (20.5 to 55.6) |
| Browse, p99 | 7.71 ms (7.54 to 7.96) | 6.02 ms (5.84 to 6.12) | 84.5 ms (84.2 to 90.3) |
| Browse, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0 % (0 to 0) |
| Recommendations, p50 | 4.76 ms (4.17 to 5.31) | 6.53 ms (6.03 to 6.62) | 9.96 ms (9.86 to 10.8) |
| Recommendations, p95 | 10.3 ms (10.1 to 10.3) | 9.87 ms (9.42 to 9.89) | 88.6 ms (84.1 to 105) |
| Recommendations, p99 | 11.9 ms (11.7 to 12.7) | 11.1 ms (10.6 to 11.4) | 177 ms (143 to 203) |
| Recommendations, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0.50 % (0.05 to 1.30) |
| Cart, p50 | 2.96 ms (2.58 to 3.18) | 2.81 ms (2.56 to 2.83) | 4.21 ms (4.08 to 4.43) |
| Cart, p95 | 7.74 ms (7.50 to 7.83) | 8.85 ms (8.54 to 8.89) | 39.0 ms (20.5 to 64.0) |
| Cart, p99 | 8.74 ms (8.38 to 9.29) | 9.50 ms (9.12 to 9.60) | 87.4 ms (84.3 to 96.5) |
| Cart, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0 % (0 to 0) |
| Checkout, p50 | 3.83 ms (3.38 to 4.00) | 3.35 ms (3.14 to 3.38) | 4.98 ms (4.88 to 5.28) |
| Checkout, p95 | 15.3 ms (14.5 to 15.5) | 17.6 ms (16.8 to 17.7) | 55.0 ms (49.4 to 56.5) |
| Checkout, p99 | 17.6 ms (17.5 to 17.8) | 19.0 ms (18.5 to 19.5) | 99.2 ms (98.8 to 103) |
| Checkout, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0 % (0 to 0) |

### L2. Saturation

The rate rises by a quarter with each step. Held means a p95 of 500 ms or less, 1 % errors or less, and every visitor served.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Highest rate held | 153 visitors/s (98 to 153) | 153 visitors/s (153 to 153) | 50 visitors/s (50 to 50) |

### L3. Checkout

From the click on pay until the page shows the course. The provider takes 200 ms of it in every stage, and the page asks every 50 ms.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| P50 | 292 ms (284 to 292) | 291 ms (290 to 291) | 303 ms (302 to 304) |
| P95 | 296 ms (295 to 297) | 347 ms (346 to 347) | 398 ms (364 to 415) |
| P99 | 297 ms (297 to 298) | 349 ms (349 to 351) | 464 ms (422 to 474) |

### L4. Without the program, or the core

One container is away for a minute during the traffic of L1. Failed counts all requests of the run, and recovery is the time from its start until the last failure.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | 13.8 % | 14.5 % | 15.1 % |
| Browse, recovery | 2.26 s | 1.57 s | 1.69 s |
| Recommendations, failed | 0 % | 0 % | 0.48 % |
| Recommendations, recovery | 0 s | 0 s | 16.3 s |
| Cart, failed | 14.2 % | 14.9 % | 15.2 % |
| Cart, recovery | 1.96 s | 1.48 s | 1.51 s |
| Checkout, failed | 5.89 % | 6.03 % | 6.41 % |
| Checkout, recovery | 3.24 s | 1.41 s | 1.29 s |

### L4. Without the database, or that of the core

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | 14.4 % | 14.4 % | 14.5 % |
| Browse, recovery | 0.21 s | 0.29 s | 0.33 s |
| Recommendations, failed | 0 % | 0 % | 0.03 % |
| Recommendations, recovery | 0 s | 0 s | 1.65 s |
| Cart, failed | 14.4 % | 14.4 % | 14.5 % |
| Cart, recovery | 0 s | 0 s | 0.26 s |
| Checkout, failed | 6.15 % | 5.91 % | 5.94 % |
| Checkout, recovery | 0 s | 0.24 s | 0.03 s |

### L4. Without the gateway

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 15.5 % |
| Browse, recovery | none | none | 3.30 s |
| Recommendations, failed | none | none | 0.81 % |
| Recommendations, recovery | none | none | 73.5 s |
| Cart, failed | none | none | 15.5 % |
| Cart, recovery | none | none | 3.15 s |
| Checkout, failed | none | none | 6.40 % |
| Checkout, recovery | none | none | 2.92 s |

### L4. Without payments

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 0.23 % |
| Recommendations, recovery | none | none | 0.74 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 5.06 % |
| Checkout, recovery | none | none | 1.19 s |

### L4. Without the database of payments

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 0.94 % |
| Recommendations, recovery | none | none | 61.3 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 4.75 % |
| Checkout, recovery | none | none | 0.16 s |

### L4. Without recommendations

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 39.5 % |
| Recommendations, recovery | none | none | 85.0 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 0 % |
| Checkout, recovery | none | none | 0 s |

### L4. Without the database of recommendations

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 34.8 % |
| Recommendations, recovery | none | none | 79.9 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 0 % |
| Checkout, recovery | none | none | 0 s |

### L4. Without the broker

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 1.65 % |
| Recommendations, recovery | none | none | 33.0 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 0 % |
| Checkout, recovery | none | none | 0 s |

### L5. Cut-over during traffic

Payments and then recommendations move into their services while visitors shop. The audit of each run found no lost and no double order, or the run would not count.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Failed requests, checkout | none | none | 0.15 % (0 to 0.24) |
| Failed requests, browse | none | none | 0 % (0 to 0) |
| Failed requests, recommendations | none | none | 1.61 % (1.04 to 1.72) |
| Time to move payments | none | none | 50.1 s (41.6 to 65.4) |
| Time to copy and move recommendations | none | none | 14.4 s (11.1 to 23.1) |

### L6. Restart of the broker during traffic

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Longest wait of an event | none | none | 4.63 s (0.08 to 4.65) |
| Orders that stay stuck | none | none | 0 (0 to 0) |
| Failed requests, checkout | none | none | 0 % (0 to 0) |

### L7. At rest

Without visitors, with all rows of the seed. Only the containers that serve the shop.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Containers | 2 (2 to 2) | 2 (2 to 2) | 9 (9 to 9) |
| Memory | 51.7 MB (51.4 to 52.9) | 89.6 MB (89.1 to 91.6) | 238 MB (228 to 246) |
| Images | 128 MB (128 to 128) | 129 MB (129 to 129) | 233 MB (233 to 233) |
| Start until ready | 5.06 s (5.04 to 5.11) | 5.10 s (5.07 to 5.20) | 11.1 s (11.0 to 11.4) |

### L8. Change one rule of payments

The report of the provider may be 4 minutes old and not 5. In stage 3 the core keeps its old copy of the module, which does nothing there.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Files to change | 1 | 1 | 1 |
| Build | 44.9 s | 30.2 s | 77.9 s |
| Deploy until healthy | 3.16 s | 3.19 s | 3.61 s |
| Containers to restart | 1 | 1 | 1 |
