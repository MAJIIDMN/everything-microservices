# 0025. Every stage gets 4 CPUs and 4 GB

Status: accepted, 2026-12-24. Stage 3 comes from a commit since 2026-12-25

## Context

The question of this project is what microservices cost and what they bring. The answer is worth nothing when stage 3 gets three databases with a computer each. It is also worth nothing when stage 1 runs today's code, which knows everything that was learned later.

## Decision

**Each stage runs its own code.** `scripts/source.sh` takes stages 1 and 2 from their tags and stage 3 from one commit of `main`, and builds them unchanged, with their own frontend. Stage 3 also brings its own Compose file, broker settings and routes, so nothing that changes on `main` later reaches a measurement.

**The commit of stage 3 is the setting `stage3` in the protocol files.** Its tag is older than the fixes that gave each core a fair share of the requests and closed security holes. Those are mistakes of this repository and not costs of microservices, and tags never move. The setting has to be a full commit, because a branch could move between two runs. Every result names the commit that it measured. A run of another commit is repeated, and the report refuses to mix two. The first two stages had no containers. Their Compose files and the Dockerfile are on `main`, and they only pack the programs.

**One budget for everything that serves the shop: 4 CPUs and 4 GB.** Gateway, programs, broker and databases are inside. A stage that needs more parts has to share the same computer among them. That is the cost that this comparison is about.

| Container | Stages 1 and 2 | Stage 3 |
|---|---|---|
| gateway | none | 0.6 CPU, 256 MB. 0.05 CPU and 32 MB of it belong to the program that lists the cores, see [ADR 0020](0020-gateway.md) |
| market, or core | 2 CPU, 1 GB | 0.85 CPU, 512 MB |
| payments | inside | 0.25 CPU, 256 MB |
| recommendations | inside | 0.25 CPU, 256 MB |
| broker | none | 0.3 CPU, 256 MB |
| database, or core-db | 2 CPU, 3 GB | 1 CPU, 1.5 GB |
| payments-db | inside | 0.3 CPU, 640 MB |
| recommendations-db | inside | 0.45 CPU, 384 MB |

The split was written down before the first measurement. The dry runs of the load tools had changed it once: the first guess gave the database of recommendations 0.2 CPU, which was always full, and the gateway too little as well. Every recommendation then ran into the time limit of the gateway. That would have measured a bad guess and not an architecture. A test adds up the limits of the three files.

**Outside of the budget, and the same in every stage:** the payment provider, the load generator, and the commands that end before the shop opens. The provider is another company's computer. It runs from the same image with the same delay.

**The same PostgreSQL with the same settings: its own defaults.** The image is pinned, `fsync` and `synchronous_commit` stay on, and the memory for shared buffers is the default for each server.

**The same rows.** The data is made for stage 1, and the migrations of the later stages turn it into theirs, as they would in a real shop.

## What is different anyway

- **Limits that nobody can lend.** In stage 1 a busy module takes the CPU that a quiet one leaves. In stage 3 the CPU of the payments service stays unused while nobody pays. A real cluster can lend CPU between containers. This one does not, because it is the only way to keep the sum honest.
- **Shared buffers.** Three servers have three times the default of 128 MB, and each has to keep its own part of the data in it.
- **Database connections.** Stage 1 opens up to 20. Stage 2 gives 10 to each of its six modules. Stage 3 has the 60 of the core and 10 for each service.
- **Copies of events.** While recommendations works as a service, the module in the core goes on with the same events. Stage 3 handles them twice, see [ADR 0023](0023-recommendations-as-a-service.md).
- **Rechecks of payments.** Stage 3 asks the provider again about payments that have ended, see [ADR 0022](0022-rechecks.md). Stages 1 and 2 ask only about payments without an end.
- **Fields for traces.** Stage 3 has two more columns and passes a header on. Nobody records traces while a measurement runs, see [ADR 0024](0024-traces-and-metrics.md).
- **Bugs that were fixed later** stay in the earlier stages, and stage 3 is measured without those that were found after its tag. Changing the first two would compare a stage that never existed. One of them counts under load: in stages 1 and 2 a request that its client gives up costs a database connection.
- **One disk.** All databases and the broker write to the same one. Several servers that wait for the same `fsync` are slower than on several computers.

## Alternatives

- **Equal limits for each container.** Then stage 3 would have four times the computer of stage 1.
- **No limits.** The stages would compete with the load generator and with whatever else runs on this laptop.
- **All of stage 3 in one group with a common limit.** Docker Compose cannot set it, and Kubernetes is no part of this project.

## Consequences

- The split decides part of the result. With another split, stage 3 may hold more traffic of one kind and less of another. The raw results are kept, so somebody else can repeat it.
- Nothing here tells how a stage behaves on several computers. That is where stage 3 has its strongest argument, and this project cannot show it.
