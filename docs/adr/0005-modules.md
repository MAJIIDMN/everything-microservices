# 0005. Six modules, and reviews belong to learning

Status: accepted, 2026-12-24

## Context

Stage 2 splits one application into parts that later could run alone. A split along technical layers, such as "all SQL", would send every feature through every part. A split that is too fine turns each request into a conversation.

## Decision

A module owns a part of the business with its rules and its data: identity, catalog, ordering, payments, learning, recommendations. Each lives in `internal/modules/<name>` with up to four packages:

| Package | Holds | Who may import it |
|---|---|---|
| `api` | HTTP: reads requests, writes answers | `internal/app` |
| `domain` | The rules, one method per use case | its own `api`, `internal/app` |
| `store` | SQL and the Go code that `sqlc` makes from it | its own `domain` |
| `public` | What other modules may ask, and the events of the module | the modules that DESIGN section 2 allows |

Identity and recommendations have no `public`. Nobody asks them anything, and they publish nothing.

**Reviews belong to learning, not to catalog.** Only a learner who owns a course may review it, and learning knows who does. With reviews in catalog, catalog would have to ask learning, while learning already asks catalog for lessons. That is a circle. Catalog shows the average, so learning sends it with each review.

**The names travel in the access token.** Reviews and courses show the name of their author, which belongs to identity. The token carries it, so no module has to ask. A user cannot change the name today. A later "rename" needs an event.

`internal/arch` checks the imports with `go list`, as a test that `make lint` runs. A small module in its `testdata` breaks the rule on purpose and has to be reported. Go hides packages under `internal/` only by their place in the tree. That rule knows neither "only through `public`" nor "ordering may ask payments, but not the other way round", and a linter with such rules would be one more dependency for about 100 lines.

## Consequences

- A forbidden import fails `make lint`, before anybody has to notice it in a review.
- The same thing exists twice where two modules need it: the card of a course has a type in catalog and one in recommendations.
- A new pair of modules that talk needs a line in the table `mayCall`, which is easy to see in a diff.
- The check knows imports only. Two modules can still meet in the database until each has its own role.
