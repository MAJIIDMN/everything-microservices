# 0020. Traefik is the only door, and the core believes nobody else about addresses

Status: accepted, 2026-12-24. Two cores since 2026-12-25

## Context

With two programs behind one contract, something has to send each path to the right one. That something also hides where a request comes from: the core sees the address of the gateway on every connection. The limits for logins and registrations count per address, so they need the real one, and a client must not be able to make one up.

## Decision

**Traefik reads its routes from a folder.** `core.yaml` sends everything to the core. A second file next to it, `payments.yaml`, sends `/v1/payments` to the service. Traefik notices the file within a moment, without a restart. To go back means to delete it.

**The gateway writes the address, and the core reads it from the gateway only.** Traefik drops the `X-Forwarded-*` headers that a client sends and writes what it sees itself. The core has one setting, `MARKET_GATEWAY_ADDRESS`. On a connection from that address it takes the last entry of `X-Forwarded-For`. On every other connection it ignores the header. The gateway has a fixed address for this, and all others come from another range.

**Each program reaches only what it needs.** There are four networks: the front with the gateway, one for each database, and one for the broker. The database of the core cannot be reached from the payments service, whatever the password. Three of the networks have no way out to the internet.

**The broker knows two users.** Payments may send its own events and read those that are meant for it. It cannot send `OrderPaid`, and it cannot delete a stream. It may still change the limits of the streams, because each program creates them when it starts.

**A health check asks `/healthz`, not `/readyz`.** Readiness fails without a broker, but requests go on without one. A check that takes the core away for that would turn a small fault into a large one.

**The gateway knows each core by its own name.** Traefik balances between the servers of its list. The list had one name for all cores, `core`, so for Traefik there was one server. Docker answers that name with all addresses in a random order, and the gateway looks it up when it opens a connection. It then keeps the connection and uses it again. A second core got what was left: 9 to 36 % of the requests in the tests. Now each core is in the list with the name of its container, and each gets every second request.

**The list holds only cores that run and have answered.** A small program, `market watch-cores`, asks the DNS of Docker twice a second which cores run, asks each for `/healthz`, and writes those that answer into `cores.yaml`. It holds no password, and it is in the front network only. `--scale core=2` needs nothing else, for any number of cores.

- **Why the gateway does not check by itself.** Traefik takes every server in its files for healthy until its first check, a second later. It forgets what it knew whenever one of the files changes, which every cut-over does. No setting makes a server start as unhealthy. The first version listed two fixed names, and the second core is missing most of the time. So each cut-over sent some requests into nothing, and learners got a 502.
- **An address outside of its own network is never a core.** When no core runs, Docker hands the question on to the DNS of the computer. Some networks answer every name with an address of their own, and learners would send their passwords there.
- **No name of a container leaves the computer.** The list is not the only place with such names. The gateway looks up a core that has just stopped, and the core looks up payments, with a card token and its own service token in the request. So every container in the front network has the setting `ndots:1` and no search domain. With both, Docker answers names without a dot itself or not at all. A real provider has a name with dots and is still found. A test compares the Compose files with this.
- **When no core answers, the list stays as it is.** An empty one would help nobody, and a single core is found again at once after its restart.
- **If the program itself stops, nobody notices at first.** The gateway goes on with the last list. Only a core that starts or stops in that time is not noticed. Docker starts the program again.
- **A request that found nobody is tried again, up to four times in all.** It covers the moment in which a core has stopped and is still in the list. Traefik does this only when it could not deliver the request, also for a `POST`, so a purchase cannot happen twice. Its setting `retryNonIdempotentMethod` is something else: it would repeat a `POST` that a core has received, and stays off.

**NATS writes every event to disk before it answers** (`sync_interval: always`). The relay marks an event as sent after that answer. By default NATS writes every two minutes, so a power cut could lose events that count as sent.

## Alternatives

- **Trust every address of the front network.** Then the payments service or the provider could claim to be any client.
- **A new connection for each request**, with one name for all cores. It needs no list and works for any number of them. But it is a matter of luck who gets a request, and each one pays for a connection.
- **Labels on the containers**, which Traefik can read. It leaves out containers that are not healthy, so it would do the same without a program of ours. But it needs the Docker socket, and whoever has the socket owns the computer. The gateway is the one program that everybody can reach.
- **Two fixed names and many more tries.** With 4 tries a few requests in the second after a change still failed, with 20 none did. It makes the fault rare and leaves its cause.
- **The gateway checks the access tokens.** Each program would then trust its neighbours. The core checks them itself, as before.

## Consequences

- HTTPS is not part of this local setup. Without it, passwords and tokens travel in the open, so only `127.0.0.1` is published. A real deployment needs a certificate at the gateway.
- On one computer, Docker shows the gateway one address for all clients of the host. Two real clients can only be seen from containers, which is how the test does it.
- The new program takes 0.05 CPU and 32 MB from the share of the gateway, so stage 3 on `main` still has 4 CPUs and 4 GB. The measurement runs with the program and with one core, see [ADR 0025](0025-a-fair-comparison.md).
- The core still knows the services by one name each. A second payments service would get an uneven share of its calls.
- The gateway is one more process that everything depends on.
- The fake provider is published as well, because it plays the outside world and the end-to-end tests ask it.
- What `sync_interval` costs is not known. Every run used `always`, so no result compares it with the default.
