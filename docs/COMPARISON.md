# Comparison of the three stages

<!-- Written by `make comparison` from load/results. The text is in load/measure/comparison.md. -->

The same shop, three times: a monolith, a modular monolith, and three services. All have the same rows, the same visitors, 4 CPUs and 4 GB. [ADR 0025](adr/0025-a-fair-comparison.md) tells what is fair about it and what is not, and [load/README.md](../load/README.md) how to repeat it.

75 of 75 runs are in the tables, and 0 were refused because of a problem. TBD means that the run is missing. The computer: Intel(R) Core(TM) i7-10510U CPU @ 1.80GHz, Linux 7.0.0-44-generic, Docker 29.1.3. In 31 runs the processor slowed down because of its heat, and in 0 other containers were running.

| | Commit |
|---|---|
| Stage 1 | `87cad4b2d32391b64f2e33f348034da6edf98195` |
| Stage 2 | `cbc3ea1db653e2dccf4a0283e74ca99dafd0b284` |
| Stage 3 | `657e484616ca4e30d73085c5b2a7ddb56304d17e` |

Stage 3 is a later commit of `main` and not its tag, because the tag still has faults that would be measured as costs of the architecture, see [ADR 0025](adr/0025-a-fair-comparison.md).

A cell is the median of the repeats, with the lowest and the highest in brackets.

## What got worse

Known without a measurement, because it is in the code:

- **More parts.** Stage 1 and 2 are two containers. Stage 3 is nine, and each of them can be away while the others run.
- **A purchase crosses the network.** Stage 1 marks an order as paid and opens the course in one transaction. Stage 2 needs four events for it. Stage 3 sends them through a broker and asks payments over HTTP.
- **Nobody sees a purchase at one moment.** Stage 1 can join orders and payments. Stage 3 has to compare two databases that have no common moment, and `market audit` exists only for that.
- **Work is done twice.** Courses and purchases are stored in the core and again in the recommendations service, and both places handle the same events.

What got better is just as real: payments can stop without stopping the shop, and a change of it restarts one small program. The tables under L4 and L8 show how much that is.

## Results

### L1. Mixed traffic

80 % browse, 15 % use the cart, 5 % buy, at the same fixed rate in every stage.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, p50 | 2.59 ms (2.20 to 2.86) | 3.15 ms (2.78 to 3.15) | 4.35 ms (4.00 to 4.51) |
| Browse, p95 | 5.88 ms (5.72 to 6.02) | 5.29 ms (4.91 to 5.33) | 25.3 ms (13.2 to 31.1) |
| Browse, p99 | 7.71 ms (7.54 to 7.96) | 6.02 ms (5.84 to 6.12) | 85.1 ms (83.1 to 86.9) |
| Browse, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0 % (0 to 0) |
| Recommendations, p50 | 4.76 ms (4.17 to 5.31) | 6.53 ms (6.03 to 6.62) | 9.88 ms (9.13 to 10.1) |
| Recommendations, p95 | 10.3 ms (10.1 to 10.3) | 9.87 ms (9.42 to 9.89) | 85.9 ms (80.0 to 90.0) |
| Recommendations, p99 | 11.9 ms (11.7 to 12.7) | 11.1 ms (10.6 to 11.4) | 170 ms (129 to 193) |
| Recommendations, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0.35 % (0.07 to 0.78) |
| Cart, p50 | 2.96 ms (2.58 to 3.18) | 2.81 ms (2.56 to 2.83) | 4.17 ms (4.06 to 4.28) |
| Cart, p95 | 7.74 ms (7.50 to 7.83) | 8.85 ms (8.54 to 8.89) | 35.3 ms (16.3 to 41.4) |
| Cart, p99 | 8.74 ms (8.38 to 9.29) | 9.50 ms (9.12 to 9.60) | 87.0 ms (82.0 to 92.9) |
| Cart, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0 % (0 to 0) |
| Checkout, p50 | 3.83 ms (3.38 to 4.00) | 3.35 ms (3.14 to 3.38) | 4.93 ms (4.86 to 5.01) |
| Checkout, p95 | 15.3 ms (14.5 to 15.5) | 17.6 ms (16.8 to 17.7) | 51.2 ms (44.2 to 56.8) |
| Checkout, p99 | 17.6 ms (17.5 to 17.8) | 19.0 ms (18.5 to 19.5) | 98.3 ms (94.5 to 100) |
| Checkout, failed | 0 % (0 to 0) | 0 % (0 to 0) | 0 % (0 to 0) |

### L2. Saturation

The rate rises by a quarter with each step. Held means a p95 of 500 ms or less, 1 % errors or less, and every visitor served.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Highest rate held | 153 visitors/s (98 to 153) | 153 visitors/s (153 to 153) | 40 visitors/s (40 to 50) |

### L3. Checkout

From the click on pay until the page shows the course. The provider takes 200 ms of it in every stage, and the page asks every 50 ms.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| P50 | 292 ms (284 to 292) | 291 ms (290 to 291) | 303 ms (301 to 303) |
| P95 | 296 ms (295 to 297) | 347 ms (346 to 347) | 396 ms (381 to 408) |
| P99 | 297 ms (297 to 298) | 349 ms (349 to 351) | 454 ms (435 to 495) |

### L4. Without the program, or the core

One container is away for a minute during the traffic of L1. Failed counts all requests of the run, and recovery is the time from its start until the last failure.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | 13.8 % | 14.5 % | 15.2 % |
| Browse, recovery | 2.26 s | 1.57 s | 1.72 s |
| Recommendations, failed | 0 % | 0 % | 1.18 % |
| Recommendations, recovery | 0 s | 0 s | 55.7 s |
| Cart, failed | 14.2 % | 14.9 % | 15.2 % |
| Cart, recovery | 1.96 s | 1.48 s | 1.54 s |
| Checkout, failed | 5.89 % | 6.03 % | 6.21 % |
| Checkout, recovery | 3.24 s | 1.41 s | 1.32 s |

### L4. Without the database, or that of the core

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | 14.4 % | 14.4 % | 14.8 % |
| Browse, recovery | 0.21 s | 0.29 s | 0.31 s |
| Recommendations, failed | 0 % | 0 % | 1.08 % |
| Recommendations, recovery | 0 s | 0 s | 8.76 s |
| Cart, failed | 14.4 % | 14.4 % | 14.8 % |
| Cart, recovery | 0 s | 0 s | 0.11 s |
| Checkout, failed | 6.15 % | 5.91 % | 6.06 % |
| Checkout, recovery | 0 s | 0.24 s | 0 s |

### L4. Without the gateway

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 15.5 % |
| Browse, recovery | none | none | 3.21 s |
| Recommendations, failed | none | none | 0.16 % |
| Recommendations, recovery | none | none | 6.20 s |
| Cart, failed | none | none | 15.5 % |
| Cart, recovery | none | none | 3.20 s |
| Checkout, failed | none | none | 6.38 % |
| Checkout, recovery | none | none | 3.11 s |

### L4. Without payments

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 0.21 % |
| Recommendations, recovery | none | none | 70.0 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 5.59 % |
| Checkout, recovery | none | none | 1.72 s |

### L4. Without the database of payments

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 0.09 % |
| Recommendations, recovery | none | none | 75.1 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 4.79 % |
| Checkout, recovery | none | none | 0.11 s |

### L4. Without recommendations

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 36.1 % |
| Recommendations, recovery | none | none | 68.0 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 0 % |
| Checkout, recovery | none | none | 0 s |

### L4. Without the database of recommendations

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 36.7 % |
| Recommendations, recovery | none | none | 68.0 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 0 % |
| Checkout, recovery | none | none | 0 s |

### L4. Without the broker

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | 0 % |
| Browse, recovery | none | none | 0 s |
| Recommendations, failed | none | none | 1.88 % |
| Recommendations, recovery | none | none | 89.1 s |
| Cart, failed | none | none | 0 % |
| Cart, recovery | none | none | 0 s |
| Checkout, failed | none | none | 0 % |
| Checkout, recovery | none | none | 0 s |

### L5. Cut-over during traffic

Payments and then recommendations move into their services while visitors shop. The audit of each run found no lost and no double order, or the run would not count.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Failed requests, checkout | none | none | 0.10 % (0 to 0.18) |
| Failed requests, browse | none | none | 0 % (0 to 0) |
| Failed requests, recommendations | none | none | 23.0 % (22.3 to 30.5) |
| Time to move payments | none | none | 55.3 s (49.1 to 68.9) |
| Time to copy and move recommendations | none | none | 16.0 s (11.0 to 23.5) |

### L6. Restart of the broker during traffic

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Longest wait of an event | none | none | 4.43 s (4.20 to 5.15) |
| Orders that stay stuck | none | none | 0 (0 to 0) |
| Failed requests, checkout | none | none | 0 % (0 to 0) |

### L7. At rest

Without visitors, with all rows of the seed. Only the containers that serve the shop.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Containers | 2 (2 to 2) | 2 (2 to 2) | 9 (9 to 9) |
| Memory | 51.7 MB (51.4 to 52.9) | 89.6 MB (89.1 to 91.6) | 240 MB (236 to 249) |
| Images | 128 MB (128 to 128) | 129 MB (129 to 129) | 233 MB (233 to 233) |
| Start until ready | 5.06 s (5.04 to 5.11) | 5.10 s (5.07 to 5.20) | 11.1 s (10.8 to 11.9) |

### L8. Change one rule of payments

The report of the provider may be 4 minutes old and not 5. In stage 3 the core keeps its old copy of the module, which does nothing there.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Files to change | 1 | 1 | 1 |
| Build | 44.9 s | 30.2 s | 104 s |
| Deploy until healthy | 3.16 s | 3.19 s | 4.24 s |
| Containers to restart | 1 | 1 | 1 |
