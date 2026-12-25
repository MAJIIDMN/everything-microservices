# Comparison of the three stages

<!-- Written by `make comparison` from load/results. The text is in load/measure/comparison.md. -->

The same shop, three times: a monolith, a modular monolith, and three services. All have the same rows, the same visitors, 4 CPUs and 4 GB. [ADR 0025](adr/0025-a-fair-comparison.md) tells what is fair about it and what is not, and [load/README.md](../load/README.md) how to repeat it.

No run of 133 has been made yet. TBD means: measured at the end, on all three stages.

| | Commit |
|---|---|
| Stage 1 | the tag `stage-1-monolith` |
| Stage 2 | the tag `stage-2-modular` |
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
| Browse, p50 | TBD | TBD | TBD |
| Browse, p95 | TBD | TBD | TBD |
| Browse, p99 | TBD | TBD | TBD |
| Browse, failed | TBD | TBD | TBD |
| Recommendations, p50 | TBD | TBD | TBD |
| Recommendations, p95 | TBD | TBD | TBD |
| Recommendations, p99 | TBD | TBD | TBD |
| Recommendations, failed | TBD | TBD | TBD |
| Cart, p50 | TBD | TBD | TBD |
| Cart, p95 | TBD | TBD | TBD |
| Cart, p99 | TBD | TBD | TBD |
| Cart, failed | TBD | TBD | TBD |
| Checkout, p50 | TBD | TBD | TBD |
| Checkout, p95 | TBD | TBD | TBD |
| Checkout, p99 | TBD | TBD | TBD |
| Checkout, failed | TBD | TBD | TBD |

### L2. Saturation

The rate rises by a quarter with each step. Held means a p95 of 500 ms or less, 1 % errors or less, and every visitor served.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Highest rate held | TBD | TBD | TBD |

### L3. Checkout

From the click on pay until the page shows the course. The provider takes 200 ms of it in every stage, and the page asks every 50 ms.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| P50 | TBD | TBD | TBD |
| P95 | TBD | TBD | TBD |
| P99 | TBD | TBD | TBD |

### L4. Without the program, or the core

One container is away for a minute during the traffic of L1. Failed counts all requests of the run, and recovery is the time from its start until the last failure.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | TBD | TBD | TBD |
| Browse, recovery | TBD | TBD | TBD |
| Recommendations, failed | TBD | TBD | TBD |
| Recommendations, recovery | TBD | TBD | TBD |
| Cart, failed | TBD | TBD | TBD |
| Cart, recovery | TBD | TBD | TBD |
| Checkout, failed | TBD | TBD | TBD |
| Checkout, recovery | TBD | TBD | TBD |

### L4. Without the database, or that of the core

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | TBD | TBD | TBD |
| Browse, recovery | TBD | TBD | TBD |
| Recommendations, failed | TBD | TBD | TBD |
| Recommendations, recovery | TBD | TBD | TBD |
| Cart, failed | TBD | TBD | TBD |
| Cart, recovery | TBD | TBD | TBD |
| Checkout, failed | TBD | TBD | TBD |
| Checkout, recovery | TBD | TBD | TBD |

### L4. Without the gateway

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | TBD |
| Browse, recovery | none | none | TBD |
| Recommendations, failed | none | none | TBD |
| Recommendations, recovery | none | none | TBD |
| Cart, failed | none | none | TBD |
| Cart, recovery | none | none | TBD |
| Checkout, failed | none | none | TBD |
| Checkout, recovery | none | none | TBD |

### L4. Without payments

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | TBD |
| Browse, recovery | none | none | TBD |
| Recommendations, failed | none | none | TBD |
| Recommendations, recovery | none | none | TBD |
| Cart, failed | none | none | TBD |
| Cart, recovery | none | none | TBD |
| Checkout, failed | none | none | TBD |
| Checkout, recovery | none | none | TBD |

### L4. Without the database of payments

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | TBD |
| Browse, recovery | none | none | TBD |
| Recommendations, failed | none | none | TBD |
| Recommendations, recovery | none | none | TBD |
| Cart, failed | none | none | TBD |
| Cart, recovery | none | none | TBD |
| Checkout, failed | none | none | TBD |
| Checkout, recovery | none | none | TBD |

### L4. Without recommendations

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | TBD |
| Browse, recovery | none | none | TBD |
| Recommendations, failed | none | none | TBD |
| Recommendations, recovery | none | none | TBD |
| Cart, failed | none | none | TBD |
| Cart, recovery | none | none | TBD |
| Checkout, failed | none | none | TBD |
| Checkout, recovery | none | none | TBD |

### L4. Without the database of recommendations

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | TBD |
| Browse, recovery | none | none | TBD |
| Recommendations, failed | none | none | TBD |
| Recommendations, recovery | none | none | TBD |
| Cart, failed | none | none | TBD |
| Cart, recovery | none | none | TBD |
| Checkout, failed | none | none | TBD |
| Checkout, recovery | none | none | TBD |

### L4. Without the broker

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Browse, failed | none | none | TBD |
| Browse, recovery | none | none | TBD |
| Recommendations, failed | none | none | TBD |
| Recommendations, recovery | none | none | TBD |
| Cart, failed | none | none | TBD |
| Cart, recovery | none | none | TBD |
| Checkout, failed | none | none | TBD |
| Checkout, recovery | none | none | TBD |

### L5. Cut-over during traffic

Payments and then recommendations move into their services while visitors shop. The audit of each run found no lost and no double order, or the run would not count.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Failed requests, checkout | none | none | TBD |
| Failed requests, browse | none | none | TBD |
| Failed requests, recommendations | none | none | TBD |
| Time to move payments | none | none | TBD |
| Time to copy and move recommendations | none | none | TBD |

### L6. Restart of the broker during traffic

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Longest wait of an event | none | none | TBD |
| Orders that stay stuck | none | none | TBD |
| Failed requests, checkout | none | none | TBD |

### L7. At rest

Without visitors, with all rows of the seed. Only the containers that serve the shop.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Containers | TBD | TBD | TBD |
| Memory | TBD | TBD | TBD |
| Images | TBD | TBD | TBD |
| Start until ready | TBD | TBD | TBD |

### L8. Change one rule of payments

The report of the provider may be 4 minutes old and not 5. In stage 3 the core keeps its old copy of the module, which does nothing there.

| | Stage 1 | Stage 2 | Stage 3 |
|---|---|---|---|
| Files to change | TBD | TBD | TBD |
| Build | TBD | TBD | TBD |
| Deploy until healthy | TBD | TBD | TBD |
| Containers to restart | TBD | TBD | TBD |
