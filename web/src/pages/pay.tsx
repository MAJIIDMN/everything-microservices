import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useEffect } from 'react'
import { Link, useParams } from 'react-router'
import { api, type Schemas } from '../api/client'
import { hasCode, read } from '../api/errors'
import { stateSince, useNow, useWatchedOrder } from '../api/polling'
import { changedByOrders, invalidate, orderQuery } from '../api/queries'
import { ActionButton, Problem } from '../ui/action-button'
import { learnPath } from '../ui/buy'
import { explain } from '../ui/explain'
import { count, money } from '../ui/format'
import { NotFound } from '../ui/messages'
import { OrderLines } from '../ui/order-lines'
import { Failure, Loading } from '../ui/states'
import { useTitle } from '../ui/title'

type Order = Schemas['Order']

export function Pay() {
  const { id = '' } = useParams()
  const now = useNow() // also makes the watch notice that the time is over
  const { data: order, error, refetch } = useWatchedOrder(id)
  const client = useQueryClient()
  const status = order?.status
  useTitle('Payment')
  useEffect(() => {
    if (status === 'completed') {
      invalidate(
        client,
        changedByOrders.filter((operation) => operation !== 'getOrder'),
      )
    }
  }, [client, status])

  if (hasCode(error, 'not_found')) return <NotFound />
  if (!order) {
    if (error) return <Failure what="Your order did not load." error={error} onRetry={refetch} />
    return <Loading what="your order" lines={9} />
  }
  return (
    <>
      <h1>Payment</h1>
      <div className="pay">
        <div>
          <State order={order} now={now} />
        </div>
        <aside aria-label="Your order">
          <OrderLines order={order} />
        </aside>
      </div>
    </>
  )
}

function State({ order, now }: { order: Order; now: number }) {
  const client = useQueryClient()
  const pay = useMutation({
    mutationFn: (payment_token: string) =>
      read(
        api.POST('/v1/orders/{order_id}/payment', {
          params: { path: { order_id: order.id } },
          body: { payment_token },
        }),
      ),
    onSuccess: (paying) => {
      client.setQueryData(orderQuery(order.id).queryKey, paying)
      return invalidate(client, ['listOrders', 'getLibrary', 'getCart'])
    },
    // Every refusal says something about the order, so its present state decides what comes next.
    onError: () => invalidate(client, ['getOrder']),
  })

  const waitsForCard = order.status === 'pending_payment' && order.payment?.status !== 'processing'
  const refused =
    pay.error && !hasCode(pay.error, 'payment_in_progress', 'order_already_paid', 'order_not_payable')
      ? explain(pay.error, {
          payments_unavailable: 'Payment is not available right now. Your order is saved.',
          course_unavailable: 'A course in this order is no longer for sale. Nothing was charged.',
          already_enrolled: 'You own a course in this order already. Nothing was charged.',
        })
      : undefined
  const isLate = !waitsForCard && now - stateSince(order) > 60_000
  return (
    <>
      <div role="status" className="state">
        <p>{waitsForCard && refused ? undefined : stateText(order, isLate)}</p>
      </div>
      {waitsForCard ? (
        <>
          <Problem>{refused}</Problem>
          <Cards order={order} now={now} pending={pay.isPending} onPay={(token) => pay.mutate(token)} />
        </>
      ) : (
        <NextStep order={order} isLate={isLate} />
      )}
    </>
  )
}

function stateText(order: Order, isLate: boolean): string | undefined {
  const payment = order.payment?.status
  switch (order.status) {
    case 'pending_payment':
      if (payment === 'processing') {
        return isLate ? 'Still processing. You can close this page.' : 'Processing your payment'
      }
      if (payment !== 'failed') return undefined
      return order.payment?.failure_code === 'card_declined'
        ? 'Your card was declined. Nothing was charged.'
        : 'The payment did not go through. Nothing was charged.'
    case 'paid':
      return isLate ? 'Still processing. You can close this page.' : 'Payment received. Opening your course.'
    case 'completed':
      return order.lines.length === 1 ? 'This course is yours.' : 'These courses are yours.'
    case 'cancelled':
      if (payment === 'processing') {
        return 'This order expired while your payment was running. If your card is charged, the money comes back by itself.'
      }
      if (payment === 'captured' || payment === 'refunded') {
        return 'This order expired before your payment arrived. Your money is on its way back.'
      }
      return 'This order expired. Nothing was charged.'
    case 'refund_pending':
      return 'We could not add this course. Your refund is on its way.'
    case 'refunded':
      return 'This order was refunded.'
    default:
      return 'This order is in a state that this page does not know yet.'
  }
}

function NextStep({ order, isLate }: { order: Order; isLate: boolean }) {
  const [line, ...others] = order.lines
  if (order.status === 'completed') {
    return (
      <Link className="button" to={line && others.length === 0 ? learnPath(line.course_id) : '/library'}>
        Start learning
      </Link>
    )
  }
  if (order.status === 'cancelled') {
    return (
      <Link className="button" to="/cart">
        Back to your cart
      </Link>
    )
  }
  if (isLate || order.status === 'refund_pending' || order.status === 'refunded') {
    return <Link to={`/orders/${order.id}`}>See the order</Link>
  }
  return null
}

const cards = [
  ['tok_ok', 'Card that works'],
  ['tok_declined', 'Card that the bank declines'],
  ['tok_slow', 'Card of a slow bank, takes about 8 seconds'],
  ['tok_lost_webhook', 'Card whose confirmation gets lost, takes a few minutes'],
] as const

function Cards(props: { order: Order; now: number; pending: boolean; onPay: (token: string) => void }) {
  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    props.onPay(String(new FormData(event.currentTarget).get('card')))
  }
  const left = props.order.expires_at ? Date.parse(props.order.expires_at) - props.now : 0
  return (
    <form className="cards" onSubmit={onSubmit}>
      <fieldset>
        <legend>Choose a test card. No money moves.</legend>
        {cards.map(([token, name], index) => (
          <label key={token}>
            <input type="radio" name="card" value={token} defaultChecked={index === 0} />
            {name}
          </label>
        ))}
      </fieldset>
      <ActionButton type="submit" pending={props.pending}>
        Pay {money(props.order.total)}
      </ActionButton>
      <p className="soft">
        {left > 0
          ? `This order is kept for you for ${count(Math.ceil(left / 60_000), 'more minute')}.`
          : 'The time for this order is over.'}
      </p>
    </form>
  )
}
