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

## Results

<!-- tables -->
