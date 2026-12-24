# 0020. Traefik is the only door, and the core believes nobody else about addresses

Status: accepted, 2026-12-24

## Context

With two programs behind one contract, something has to send each path to the right one. That something also hides where a request comes from: the core sees the address of the gateway on every connection. The limits for logins and registrations count per address, so they need the real one, and a client must not be able to make one up.

## Decision

**Traefik reads its routes from a folder.** `core.yaml` sends everything to the core. A second file next to it, `payments.yaml`, sends `/v1/payments` to the service. Traefik notices the file within a moment, without a restart. To go back means to delete it.

**The gateway writes the address, and the core reads it from the gateway only.** Traefik drops the `X-Forwarded-*` headers that a client sends and writes what it sees itself. The core has one setting, `MARKET_GATEWAY_ADDRESS`. On a connection from that address it takes the last entry of `X-Forwarded-For`. On every other connection it ignores the header. The gateway has a fixed address for this, and all others come from another range.

**Each program reaches only what it needs.** There are four networks: the front with the gateway, one for each database, and one for the broker. The database of the core cannot be reached from the payments service, whatever the password. Three of the networks have no way out to the internet.

**The broker knows two users.** Payments may send its own events and read those that are meant for it. It cannot send `OrderPaid`, and it cannot delete a stream. It may still change the limits of the streams, because each program creates them when it starts.

**A health check asks `/healthz`, not `/readyz`.** Readiness fails without a broker, but requests go on without one. A check that takes the core away for that would turn a small fault into a large one.

**NATS writes every event to disk before it answers** (`sync_interval: always`). The relay marks an event as sent after that answer. By default NATS writes every two minutes, so a power cut could lose events that count as sent.

## Alternatives

- **Trust every address of the front network.** Then the payments service or the provider could claim to be any client.
- **Labels on the containers**, which Traefik can read. It needs the Docker socket for that, and whoever has the socket owns the computer.
- **The gateway checks the access tokens.** Each program would then trust its neighbours. The core checks them itself, as before.

## Consequences

- HTTPS is not part of this local setup. Without it, passwords and tokens travel in the open, so only `127.0.0.1` is published. A real deployment needs a certificate at the gateway.
- On one computer, Docker shows the gateway one address for all clients of the host. Two real clients can only be seen from containers, which is how the test does it.
- The gateway is one more process that everything depends on.
- The fake provider is published as well, because it plays the outside world and the end-to-end tests ask it.
- What `sync_interval` costs is to be determined, measured at the end, on all three stages.
