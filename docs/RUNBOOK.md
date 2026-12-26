# Runbook

What to do when stage 3 needs a person. All commands start in the root of the repository, with the containers of `make up`. Each of them was run against such a stage before it was written down.

```bash
export STAGE3_USER=$(id -u):$(id -g)
dc="docker compose --file deploy/compose.stage3.yaml"
```

## Where to look first

Start with the audit. It compares orders, payments, courses and copies, changes nothing and can run at any time, also without the broker. `$dc run --rm operator help` lists the other commands.

```bash
$dc run --rm operator audit
```

| It says | What to do |
| --- | --- |
| `0 mismatches`, `0 orders in motion` | The data is right. Look at the containers: `$dc ps` |
| orders in motion, and the same ones a few minutes later | [Stuck order](#an-order-is-stuck) |
| many events on their way, and more each time | [Growing outbox](#the-outbox-grows) |
| payment of an order that does not exist | [Core database](#the-database-of-the-core-is-lost) |
| events that failed | [Dead letters](#there-are-dead-letters) |
| events wait for the recommendations service | [Recommendations](#the-recommendations-service-is-lost) |
| payments is moving between the core and its service | [Cut-over](#a-cut-over-has-to-go-back) |
| the broker does not answer | The databases were compared, the dead letters were not. [Bring the broker back](#the-outbox-grows), then look again |
| mismatches | Keep the output. It names the rows, and none of the cases below should leave one |

With `make up OBSERVE=1`, Prometheus watches the same signs. <http://127.0.0.1:18087/alerts> shows which alert is on, and each one names the part of this page that helps:

| Alert | It means |
| --- | --- |
| `OrdersStuck` | An order waits in one state for more than 5 minutes |
| `OutboxOld` | The broker has not taken an event for more than a minute |
| `ConsumerBehind` | More than 100 events have waited for one listener for 5 minutes |
| `DeadLetters` | A listener gave an event up |
| `NoMetrics` | No core has sent anything for 7 minutes, so the other alerts are blind. Look at `$dc ps core` |

Nobody gets a message: that needs an Alertmanager and an address to write to. The rules are in `deploy/prometheus/alerts.yml`, and `make test-alerts` tries them.

## An order is stuck

An order counts as stuck when it waits for more than 5 minutes. A single order that waits for less is normal: when a report of the provider gets lost, payments asks for it after 2 minutes.

See what the order waits for:

```bash
$dc exec core-db psql -U market -c "SELECT id, status, payment_status, payment_id, moving_since FROM ordering.orders
  WHERE status IN ('paid', 'refund_pending') OR payment_status = 'processing' OR status = 'cancelled' AND payment_status = 'captured'
  ORDER BY moving_since LIMIT 20"
```

| Order | It waits for | Look at |
| --- | --- | --- |
| `pending_payment`, `processing` | the provider, or the event of payments | [Provider](#the-payment-provider-is-down), then [outbox](#the-outbox-grows) |
| `paid` | learning, which gives access to the courses | [Dead letters](#there-are-dead-letters) |
| `cancelled`, `captured` | the provider: the money came too late and goes back. The alert calls it `refund_pending` | [Provider](#the-payment-provider-is-down), then [outbox](#the-outbox-grows) |
| `refund_pending` | the provider, or learning | [Provider](#the-payment-provider-is-down), then [dead letters](#there-are-dead-letters) |

The payment itself:

```bash
$dc exec payments-db psql -U payments -c "SELECT id, order_id, status, provider_ref, refund_requested_at, next_check_at
  FROM payments.payments WHERE status = 'processing' OR refund_requested_at IS NOT NULL AND status <> 'refunded'"
```

Do not set a status by hand. The order, the payment and the access to the course live in three modules, and the next event would meet a state that no code path makes. Remove the cause, and the order goes on by itself.

## The core is too slow

Start a second one. The gateway finds it within a second and gives it every second request:

```bash
$dc up --detach --wait --no-recreate --scale core=2 core
$dc up --detach --wait --no-recreate --scale core=1 core # and back
```

Both use the same database, so this helps when the programs are busy and not when PostgreSQL is. `docker stats` tells which of them it is. If the gateway does not find the new core, look at `$dc logs cores` and at `deploy/traefik/routes/cores.yaml`.

## The outbox grows

Every event waits in the outbox of its module until the broker has stored it. A growing outbox means that the broker does not answer or refuses to store.

```bash
for module in catalog ordering learning; do
  $dc exec -T core-db psql -U market -Atc "SELECT '$module', count(*), min(occurred_at) FROM $module.outbox WHERE published_at IS NULL"
done
$dc exec -T payments-db psql -U payments -Atc "SELECT 'payments', count(*), min(occurred_at) FROM payments.outbox WHERE published_at IS NULL"
$dc ps nats
$dc logs --tail 20 nats
```

If the broker is stopped, start it with `$dc start nats`. Nothing else is needed: payments that learners started in the meantime are complete a few seconds later. Until then the shop takes orders and payments, and an order stays `processing`.

If the broker runs, one listener may have stopped taking events. The stream ends at 256 MB and then refuses new ones. This shows how much waits for whom:

```bash
$dc exec -T nats wget -qO- "http://127.0.0.1:8222/jsz?consumers=true" |
  jq -c '.account_details[].stream_detail[] | [.name, .state.bytes, ((.consumer_detail // [])[] | {(.name): (.num_pending + .num_ack_pending)})]'
```

Bring the listener back. If it is `recommendations-service` and the service stays off, [take it off the list](#switch-it-off-for-good).

## There are dead letters

An event that a module fails on five times leaves the queue, so that the others go on. It waits in the stream `market-dead`. Its order stands still.

```bash
$dc run --rm operator events
$dc logs core payments | grep '"level":"ERROR"' | tail
```

The first command names the event, its type and the module. The second one shows why it failed. Repair the cause first, or the event comes back. Then send all of them again:

```bash
$dc run --rm operator events replay
$dc run --rm operator audit
```

Sending an event twice does no harm: each module remembers what it has handled.

It remembers for three months. An event that is older than 90 days is refused, and the replay says so. Look at its order or course, put right by hand what is missing, and remove the dead letters:

```bash
docker run --rm --network everything-ms_broker --env-file deploy/.env \
  natsio/nats-box:0.19.2@sha256:8031d190c7ee24081f3f27cc939fb647a1eeb29ebb5c60fef9b5b6c7a846d6a2 \
  sh -c 'nats --server nats://core:$NATS_CORE_PASSWORD@nats:4222 stream purge market-dead --force'
```

## The payment provider is down

| The provider | The learner | Afterwards |
| --- | --- | --- |
| refuses the connection | gets 503 at once and can pay again | nothing to do |
| does not answer | waits 5 seconds, then the order says `processing` | payments asks every 10 seconds until it gets an answer |
| takes the money and the report gets lost | sees `processing` | payments asks again after 2 minutes |

So wait for the provider. Browsing, carts and the library do not need it. This shows how often it fails:

```bash
$dc logs --since 10m payments | grep -c -e 'payment not started' -e 'payment without an answer' -e 'payment not settled'
```

When the provider is back, look at the audit after half a minute: only payments that never reached the provider are still in motion, and they end 2 minutes after they started. To see all of this happen, take the fake provider away with `$dc pause fakepay` or `$dc stop fakepay`, and bring it back with `unpause` or `start`.

## A cut-over has to go back

Payments goes back into the core with all that happened in the meantime:

```bash
make rollback
$dc run --rm operator audit
```

Nothing is lost when the command is interrupted, with Ctrl+C or by a crash. While the tables are closed, payments answer 503 and all else works. Run `make rollback` again to go back, or `make cutover` to go forward. Both start with a look at how far the last one came.

Both need both databases. If the service's database is lost, there is nothing to bring back: [restore it](#the-database-of-payments-is-lost) first.

Recommendations has no data to bring back. One command sends all requests to the core again:

```bash
make cutover-recommendations SHARE=0
```

Neither works after `market retire`, see [below](#the-old-tables-can-go).

## The old tables can go

The core keeps the tables of a module that has moved, for the way back. When all points of [ADR 0027](adr/0027-retiring-old-tables.md) are true, above all 30 days without a rollback and a backup of the service that somebody has tried, remove them:

```bash
$dc run --rm operator audit                             # 0 mismatches
$dc run --rm operator retire payments                   # only looks, and says what it has found
$dc run --rm operator retire payments for good
$dc run --rm operator retire recommendations for good
```

**Afterwards nothing can move back.** The command refuses while a cut-over is not complete or the service lacks a row. If it was interrupted, run it again.

## The database of payments is lost

A backup, while the shop runs:

```bash
$dc exec -T payments-db pg_dump -U payments -Fc payments > payments.dump
```

Make one after each cut-over: a backup from before it belongs to an empty service, and the script refuses it. Keep it on another computer.

The way back. If the volume itself is gone, `$dc up --detach --wait` makes an empty one first.

```bash
scripts/restore-payments.sh payments.dump
$dc run --rm operator audit
```

A backup alone is not enough. The core knows orders whose payments came later, and learners have those courses. The script asks the core for these payments and asks the provider what became of them. It also asks again for refunds that the backup does not know. The old database stays until the new one is complete. The audit has to say `0 mismatches` within a minute.

What does not come back: attempts that failed before the latest one of an order. The latest attempt is all that the core keeps.

## The database of the core is lost

It is the only place that knows the learners, the courses and the orders. What came after its last backup is gone. But payments still has its events, so orders that are in the backup can go on. A backup, while the shop runs:

```bash
$dc exec -T core-db pg_dump -U market -Fc market > core.dump
```

The way back. If the volume itself is gone, `$dc up --detach --wait` makes an empty one first. The old database goes when the new one is complete:

```bash
$dc stop core
$dc exec -T core-db psql -U market -d postgres -c 'CREATE DATABASE restored'
$dc exec -T core-db pg_restore -U market -d restored --exit-on-error < core.dump
$dc exec -T core-db psql -U market -d restored -c ANALYZE # a backup holds no statistics, and queries would read whole tables
$dc exec -T payments-db psql -U payments -Atc 'SELECT state FROM payments.ownership'
```

The last line says who owns payments. After `here`, tell the core so. **A backup from before the cut-over says something else, and then two places take money.** After `away` leave this command out:

```bash
$dc exec -T core-db psql -U market -d restored -c "UPDATE payments.ownership SET state = 'away'"
```

Then let payments send its events since the backup again. This needs a backup that is younger than 90 days: older events are deleted, and refused. Write the time of the backup into the command, or an earlier one: what the core knows already changes nothing. The broker drops what it got a second time within 10 minutes, and a restart makes it forget that.

```bash
$dc exec -T core-db psql -U market -d postgres -c 'DROP DATABASE market WITH (FORCE)' -c 'ALTER DATABASE restored RENAME TO market'
$dc restart nats
$dc exec -T payments-db psql -U payments -c "UPDATE payments.outbox SET published_at = NULL, next_attempt_at = now()
  WHERE occurred_at > '2026-12-25 02:00+00'"
$dc up --detach --wait
```

The recommendations service knows sales that are gone now. [Give it a new copy](#the-recommendations-service-is-lost). Half a minute later the audit names what nobody can repair: each `payment of an order that does not exist` is a sale after the backup. Give the money back, with the id from the audit:

```bash
$dc exec payments-db psql -U payments -c "UPDATE payments.payments SET refund_requested_at = now(), next_check_at = now()
  WHERE id = '...' AND status = 'captured'"
```

These payments stay in the audit, and their events end as [dead letters](#there-are-dead-letters) that you can remove. An order that was open for longer than 30 minutes is cancelled when the core starts, and a payment for it goes back by itself.

## The recommendations service is lost

Its database holds a copy, so it needs no backup. Send the requests to the core, throw the copy away and get a new one:

```bash
make cutover-recommendations SHARE=0
$dc rm --stop --force recommendations recommendations-db
docker volume rm everything-ms_recommendations-db
$dc up --detach --wait recommendations
make cutover-recommendations SHARE=100
```

After `market retire recommendations` the core cannot answer. Leave out the first command: the pages hide the block until the last one is done.

If only the service stopped, start it. It reads what waited for it.

### Switch it off for good

The broker keeps events for a listener that stays away, until the stream is full and no purchase goes on. So the listener has to go too. This command brings a tool of its own:

```bash
make cutover-recommendations SHARE=0
$dc stop recommendations
docker run --rm --network everything-ms_broker --env-file deploy/.env \
  natsio/nats-box:0.19.2@sha256:8031d190c7ee24081f3f27cc939fb647a1eeb29ebb5c60fef9b5b6c7a846d6a2 \
  sh -c 'nats --server nats://core:$NATS_CORE_PASSWORD@nats:4222 consumer rm market recommendations-service --force'
```

From now on its copy is old. To switch it on again, take the five commands above.
