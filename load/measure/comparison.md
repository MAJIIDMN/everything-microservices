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

## The two largest gaps

The numbers come from the result files. What each container did was watched in extra runs of the same tests on a throwaway stage. Those runs are in no table.

### What limits stage 3

**The split of the 4 CPUs, first at the database of recommendations.** L2 says that stage 3 holds 40 visitors/s and the others 153. The step that stage 3 fails first is not slow: in all three runs its p95 is 187 ms or less, where 500 ms are allowed. It fails because more than 1 % of the requests get an error.

- **Which requests.** Of the failures that the extra run wrote down before its end, every one is a 504 of the gateway for recommendations. The gateway waits 200 ms for that answer and then gives up, so that a page never waits for an optional block ([ADR 0023](adr/0023-recommendations-as-a-service.md)). Recommendations are about a fifth of all requests, so a small part of them is enough for 1 %.
- **Why they are late.** "Bought together" reads every order that holds the course, and everything else in those orders. In stages 1 and 2 it may use the 2 CPUs of the one database. In stage 3 its database has 0.45 CPU. In a clean extra run it was stopped by its limit in 18 % of all periods of 100 ms at 63 visitors/s, and in 93 % at 78, where the errors began.
- **The proof.** Two more runs started at 78 visitors/s, each with one limit lifted to 2 CPUs. With the database of recommendations lifted, less than 1 % of the requests failed up to 122 visitors/s. With the gateway lifted, 17 % failed at 122.
- **What comes next.** The gateway has 0.55 CPU and is almost full at the same step. Behind it comes the database of the core, which is full at 122.
- **What is not the limit.** The core, payments and the broker had CPU left at every step. More hops cost time, and L1 shows how much, but they do not end the test.
- **The same slowness counts differently.** Stages 1 and 2 have no limit of 200 ms, so a slow recommendation is only slow there. By time and visitors served alone, stage 3 passes every step up to 98 visitors/s in all three runs, and fails at 122. That says more about the rest of the shop, although the requests that the gateway gave up made its work lighter. It is still less than 153.

Another split would move the limit. It was written down before the measurement and stays, see [ADR 0025](adr/0025-a-fair-comparison.md).

The p99 of L1 fits the same picture. A container that has used its share of CPU stands still until its next period of 100 ms begins. Most requests never meet that: the median of browse in stage 3 is 4.35 ms. Those that do wait for most of a period, and the p99 is 85.1 ms.

### Why recommendations fail during a cut-over

**Part of it is by design, and the 23 % are not.** By design, a page without recommendations stays complete, and the gateway answers 504 after 200 ms so that nobody waits. No request to browse or to the cart failed in these runs. But the service should have answered.

- **When.** In all three runs, no recommendation fails before the cut-over has sent the requests to the service, 125 to 140 s after the measurement began. From then on every one fails, until the visitors stop 40 to 55 s later. So 23 % is the share of the run that was left, and not a chance of 23 % for each request.
- **Why.** The copy fills an empty database, and nobody tells PostgreSQL what is in it. Without statistics it expects many more rows than there are, and reads the whole table of about 267,000 purchases for each request instead of using the index. On 0.45 CPU that takes far longer than 200 ms.
- **How long.** PostgreSQL collects the statistics by itself, and looks for work once a minute. In the extra run, which went on for longer, they came 55 s after the copy. The plan changed to the index, and the failures ended. The measured runs were over before that.
- **Why no other test shows it.** Their data was copied in advance, and the runner had PostgreSQL collect the statistics afterwards.

This is a fault of the cut-over, which should collect the statistics before it moves the route. It is not repaired in these numbers, see [ADR 0030](adr/0030-gaps-stay-in-the-comparison.md). The runs also move all requests at once. `make cutover-recommendations SHARE=10` sends only a tenth of them into that minute.

Commit `8267230` fixes the fault: the copy now brings its statistics. L5 was measured before it, on the commit of stage 3 named above.

## What the heat means

In 31 of the 75 runs the processor slowed down at least once, and the runs are in the tables. The counter tells how often it happened and not for how long.

- **L1 and L3.** Slowed repeats differ little from the others of the same stage, so the gaps between the stages are not made of heat.
- **L2.** All three runs of stage 1 were slowed, and two of three in stage 3. One run of stage 1 held 98 visitors/s and not 153. Stage 3 held 40 in its two slowed runs and 50 in the other. The clean extra run of stage 3, with the same settings, held 63. A step is a quarter, so read these numbers as one or two steps more or less. The gap to 153 is four steps even then.
- **L8.** Every build was slowed, by far the most in stage 2, and each was made once. Do not compare the build times with each other.
- **L4** has one run for each container, so it cannot show how much chance is in its numbers.

## Results

<!-- tables -->
