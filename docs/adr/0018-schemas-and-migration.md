# 0018. One schema, role and pool per module, and a migration under traffic

Status: accepted, 2026-12-24

## Context

The import rule stops Go code from using another module. SQL can still join any table. Stage 3 moves modules into databases of their own, so every such join would have to go then. Stage 1 also has data, and a shop cannot close for a migration.

## Decision

**Each module has a schema and a role.** The role `market_<module>` may use the tables of its schema and nothing else. Nobody can log in with it. The application connects with one user, and each connection starts with the role of its module. A query on a foreign table fails with "permission denied" in every environment, not only in a review.

**Each module has a pool of its own.** A connection keeps its role, so pools cannot be shared without changing the role for every query. `MARKET_DB_POOL_SIZE` counts per module, with a default of 10. That is up to 60 connections for a process, where stage 1 had 20. A busy module cannot take the connections of the others.

**The database changes in two halves:**

| Step | Command | Meanwhile |
|---|---|---|
| Expand | `market migrate expand` | Stage 1 serves |
| Switch | stop stage 1, start stage 2 | Requests fail for the moment of the restart |
| Contract | `market migrate` | Stage 2 serves |

- Tables move with `SET SCHEMA`. They are not copied, so no row can get lost. Views with the old names stand in for them. PostgreSQL passes reads, writes and row locks through such views, so stage 1 does not notice.
- New columns and copies are filled by triggers while stage 1 writes, and by one statement for the older rows. The triggers skip the roles of the modules, which write these values themselves.
- The files whose names end with `.contract.sql` drop the views and the triggers.
- Each file has its own transaction. It waits at most half a second for a lock, then lets the queue through and tries again. PostgreSQL looks for deadlocks after a second, so it is the migration that gives way and never a request.

`make test-upgrade` builds stage 1 from its tag, fills a database through its API, and migrates it. First without traffic: every row has the same content in the columns of stage 1. Then with traffic: no request may fail, no row may be missing, and the copies have to match their originals.

## Alternatives

- **Copy the tables into the schemas.** The plan said so. It needs triggers in both directions while both sets exist, for the same result.
- **One pool, and `SET ROLE` before each query.** Fewer connections, but one forgotten reset gives a module the rights of another one.
- **One login per module.** Stronger, because code cannot change back to another role. It needs six passwords in the configuration. The roles are there to catch mistakes, not an attacker inside of the process. Stage 3 has separate logins.

## Consequences

- No foreign key crosses a schema. An order can name a course that does not exist, if the code allows it. `market audit` will look for that.
- The user of the application needs the right to create schemas and roles for the migration, and may take the six roles afterwards.
- Roles belong to the PostgreSQL server. Two shops on one server share them, but each database grants its own rights.
- Both stages at once are not supported. Stage 1 would not see events, and stage 2 would not get those of stage 1.
- Filling the older rows locks them until the statement ends. A table with millions of rows needs batches.
