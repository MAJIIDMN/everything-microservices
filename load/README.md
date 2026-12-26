# Measuring the three stages

One command measures every stage on this computer, and a second one writes [the comparison](../docs/COMPARISON.md). Its 75 results are in [results/](results/), measured with `protocol-night.json`.

Before you repeat it, move them away. `make measure` skips every run that has a valid result, and `make comparison` reads all that are there.

## Run it

Plug in the laptop, close other programs, and stop your other containers. You need Docker, Go, pnpm, about 6 GB of free memory and 15 GB of disk. The first start builds the stages and their data, which takes about ten minutes.

```bash
make measure-dry                                  # every test for 20 seconds, to see that the tools work
make measure-plan                                 # what will run, and how long it takes
make measure PROTOCOL=load/protocol-night.json    # about 6 hours, unattended
make comparison PROTOCOL=load/protocol-night.json # docs/COMPARISON.md from load/results
```

Stop it with Ctrl+C whenever you like. The same command goes on with the runs that have no valid result. `go run ./load/measure clean` removes the containers and the data of the measurements, and keeps the results.

## Which code is measured

Stages 1 and 2 are their tags. Stage 3 is the commit in `"stage3"` of the protocol files, always a full one and the same in all three files. After a change of it, the next `make measure` builds that commit, makes its rows again and repeats every run of stage 3. Those runs then come alone and not mixed with the other stages, which the comparison has to say. `make comparison` refuses results of another commit, and names the commit of every stage in the comparison.

## Two protocols

| | `protocol.json` | `protocol-night.json` |
|---|---|---|
| Time | about 15 hours | about 6 hours |
| Mixed traffic, L1 | 5 runs of 5 minutes per stage | 5 runs of 3 minutes |
| Saturation, L2 | 5 runs of 5 minutes | 3 runs of 5 minutes |
| Checkout, L3 | 5 runs of 5 minutes | 5 runs of 2 minutes |
| One container away, L4 | 5 runs of 5 minutes for each of 12 containers | 1 run of 3 minutes for each |
| Cut-over and broker, L5 and L6 | 5 runs of 5 minutes | 3 runs of 3 minutes |

The long one is the plan of the project, and most of it is L4. The short one keeps every test, every stage and the warm-up of 60 seconds. Its L4 has no range, because one run has none.

## What a run does

1. It brings back the same rows, starts the stage and signs people in.
2. k6 sends visitors, 60 seconds of them as a warm-up that does not count. L4 to L6 stop, move or restart something meanwhile.
3. It waits until no order is on its way.
4. It compares what the visitors were told with what the database holds, order by order. Every accepted payment has to be a completed order, and every completed order one that a visitor asked to pay for. L2 ends early when a stage is far beyond its limit, and k6 then breaks off requests to pay. The shop may have completed those orders or not, and the result counts them as `payments_unanswered`, see [ADR 0029](../docs/adr/0029-purchases-one-by-one.md). In L4 it may also have failed: payments was away and never heard of it, no money moved, and the learner can pay again. The result counts these as `payments_given_up`.
5. `market audit` compares orders, payments and enrolments.
6. It writes the numbers, the state of the computer before and after, and every problem into `load/results`.

A run with a problem is in no table. The next start repeats it and keeps the reason of the first try, so that nobody picks the good runs in silence. The order of the stages is mixed, and the same after a stop.

A run on battery does not count. Heat, other containers and the load of the computer are only written down.

## What the visitors do

Of 100 visitors, 80 browse: a list, a course, its reviews and its recommendations. 15 put a course into the cart, look at it and take it out. 5 buy. The number of a visitor decides what they do, so all stages see the same ones. Visitors come at a fixed rate, also when the shop is slow. Waiting for the shop first would hide how slow it is.

**Sessions.** The runner signs people in through the login of the shop before the visitors come. Passwords go through Argon2, which is slow by design, so a test with logins would measure Argon2. The limits for logins and registrations stay as they are, and nobody meets them: each person signs in once, and nobody registers.

**The rows.** [seed.sql](seed.sql) makes 5,000 courses, 50,000 users and 200,000 orders in the tables of stage 1, always the same ones. The migrations of stages 2 and 3 turn them into theirs, and the audit has to find nothing wrong. Each run starts from a copy of these files. When the copy is gone or empty, the next start makes it again.

**Stage 1 has no audit**, because one transaction writes order, payment and enrolment there. After the run, stage 2 migrates its data and audits it. The audit of stage 2 needs an index for this many rows, which exists only while it runs.

What is fair about the comparison, and what is not, is in [ADR 0025](../docs/adr/0025-a-fair-comparison.md).

## Files

| File | Does |
|---|---|
| `shop.js` | What visitors do |
| `mixed.js`, `saturation.js`, `checkout.js` | How many come: L1 and L4 to L6, L2, L3 |
| `seed.sql` | The rows |
| `protocol*.json` | What is measured, how long and how often |
| `measure/` | The runner and the report, in Go |
| `results/` | One file per run. The numbers of dry runs never get here |
