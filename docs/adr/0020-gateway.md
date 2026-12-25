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

**The gateway knows each core by its own name.** Traefik balances between the servers of its list. The list had one name for all cores, `core`, so for Traefik there was one server. Docker answers that name with all addresses in a random order, and the gateway looks it up when it opens a connection. It then keeps the connection and uses it again. A second core got what was left: 9 to 36 % of the requests in the tests. Now the list holds `core-1` and `core-2`, the names of the containers, and each gets every second request.

- **A check every second leaves out a core that does not answer.** The second one is missing most of the time, and without the check half of the requests would fail.
- **A request that found nobody is tried again, up to 20 times in all.** It covers the second until the check has noticed. That second also comes after every change of a route: Traefik then forgets what it knew, and takes a core for healthy until the next check. Four tries were not enough, because the requests of other people move the turn on and a try can meet the missing core again. A failed try takes a few milliseconds. The route that shares the requests for recommendations has the same rule, with a limit of 300 ms. Traefik does this only when it could not deliver the request, so a purchase cannot happen twice. With 100 requests a second, no request failed when one of two cores was killed, stopped or paused. A paused one held its requests for up to 3 seconds.

**NATS writes every event to disk before it answers** (`sync_interval: always`). The relay marks an event as sent after that answer. By default NATS writes every two minutes, so a power cut could lose events that count as sent.

## Alternatives

- **Trust every address of the front network.** Then the payments service or the provider could claim to be any client.
- **A new connection for each request**, with one name for all cores. It needs no list and works for any number of them. But it is a matter of luck who gets a request, and each one pays for a connection.
- **Labels on the containers**, which Traefik can read. It needs the Docker socket for that, and whoever has the socket owns the computer.
- **The gateway checks the access tokens.** Each program would then trust its neighbours. The core checks them itself, as before.

## Consequences

- HTTPS is not part of this local setup. Without it, passwords and tokens travel in the open, so only `127.0.0.1` is published. A real deployment needs a certificate at the gateway.
- On one computer, Docker shows the gateway one address for all clients of the host. Two real clients can only be seen from containers, which is how the test does it.
- A third core needs a line in `core.yaml`.
- With one core the gateway warns once per second that the second one is missing. Its log is cut at 10 MB.
- The core still knows the services by one name each. A second payments service would get an uneven share of its calls.
- The gateway is one more process that everything depends on.
- The fake provider is published as well, because it plays the outside world and the end-to-end tests ask it.
- What `sync_interval` costs is to be determined, measured at the end, on all three stages.
