# 0024. Traces and metrics with OpenTelemetry, off by default

Status: accepted, 2026-12-24

## Context

A purchase in stage 3 runs through three programs and a broker. Each writes its own log, and no log shows where a purchase waits. An event may lie in an outbox while the broker is away, so a request id that ends with the request does not help.

The three stages will be measured against each other. Whatever watches the shop must not be part of that measurement.

## Decision

**One new family of dependencies: the OpenTelemetry library for Go.** It is the only standard that Traefik, Jaeger, Prometheus and Go all speak. It brings gRPC and Protocol Buffers along, which makes it the largest dependency of this repository. The packages that wrap `net/http` and `pgx` by themselves stay out: a page of our own code does it, and it shows a newcomer what a span is.

**The trace goes where the event goes.** A trace crosses a border as the text `traceparent`. Over HTTP it is a header. In an event it is an optional field of the envelope, written in the same transaction as the event. The relay and every listener go on from there, whether that is after a millisecond or after an outage.

**A payment remembers its trace.** The provider reports the result in a request of its own, or the worker asks for it. Neither knows the purchase. So the row of the payment keeps the `traceparent` of its start, and the result goes on with it. The provider is another company and does not get our header.

**The gateway decides which requests are recorded.** `TRACE_SHARE` is a number from 0 to 1. All programs behind it follow the decision, which travels in the header. So a trace is complete or not there. With OBSERVE=1 the default is 1, which is right for one person who looks around and too much for a busy shop.

**Off means off.** Without `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` and `OTEL_EXPORTER_OTLP_METRICS_ENDPOINT` the library hands out spans and counters that do nothing, no goroutine sends, and no gauge asks the database. What stays is a function call per step and two empty columns. `deploy/compose.observe.yaml` sets the variables and starts Jaeger and Prometheus. `make up` leaves it out.

**On, a slow receiver costs traces and no sale.** Spans wait in memory and leave in the background. When that memory is full they are dropped.

**Nothing personal leaves.** Spans of our programs carry the pattern of a route, a status, a module, and the ids of an event and its order. Metrics carry patterns and names from our own code and no ids: each new value of a label is one more series to keep, and a client could make up as many as it likes. That includes the method, which is only there as a part of a known pattern. Traefik writes addresses, browsers and search words into its spans. Jaeger deletes them before it stores anything.

**Five alerts look at the metrics.** Orders that are stuck, an old outbox, a listener that is behind, dead letters, and no metrics at all. Each names a part of the runbook, and `promtool` tries them against made-up numbers in CI. Prometheus shows them on its page. An Alertmanager that writes to somebody is left out, because this repository has nobody to write to.

**One failed look does not silence the others.** The library sends no number at all when a callback returns an error. A broker that is away would then hide the age of the outbox, which is what its alert looks at. So the callbacks log an error and return none.

**The core reports the lag of every consumer**, not only of its own modules. A service that has stopped cannot say how much waits for it.

## Alternatives

- **Only a request id in the logs.** It is still there. It ends at the outbox, which is where the interesting part begins.
- **Prometheus reads `/metrics` of each program.** The usual way. It needs one more library and one more route on each program that the gateway must not show. Sending uses the library that is there already.
- **A collector between the programs and the tools.** It would delete the personal data in one place. For one computer it is one more container that explains nothing.

## Consequences

- A client can send its own `traceparent` and so ask to be recorded. On a public shop the gateway would have to drop that header first.
- Work that the shop starts by itself, such as the end of an unpaid order, begins a new trace.
- Three programs ask for the lag of the same consumer. A chart takes the largest answer and not the sum.
- What tracing costs is not known. Nobody records traces while a measurement runs, so no result compares the two.
