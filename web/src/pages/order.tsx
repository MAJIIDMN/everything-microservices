import { useMutation, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useId, useState } from 'react'
import { Link, useParams } from 'react-router'
import { api, type Schemas } from '../api/client'
import { ApiError, hasCode, isNowhere, read } from '../api/errors'
import { useWatchedOrder } from '../api/polling'
import { invalidate, orderQuery } from '../api/queries'
import { ActionButton, Problem } from '../ui/action-button'
import { BuyAgain } from '../ui/buy'
import { explain } from '../ui/explain'
import { date } from '../ui/format'
import { NotFound } from '../ui/messages'
import { OrderLines, statusName } from '../ui/order-lines'
import { Failure, Loading } from '../ui/states'
import { useTitle } from '../ui/title'

type Order = Schemas['Order']

export function OrderPage() {
  const { id = '' } = useParams()
  const { data: order, error, refetch } = useWatchedOrder(id)
  useTitle('Order')
  if (isNowhere(error)) return <NotFound />
  if (!order) {
    if (error) return <Failure what="Your order did not load." error={error} onRetry={refetch} />
    return <Loading what="your order" lines={9} />
  }
  return (
    <>
      <h1>Order of {date(order.created_at)}</h1>
      <div className="pay">
        <div tabIndex={-1}>
          <div role="status" className="state">
            <p>{statusName(order.status)}</p>
          </div>
          <Actions order={order} />
        </div>
        <aside aria-label="Your order">
          <OrderLines order={order} />
        </aside>
      </div>
    </>
  )
}

/** Stores the answer of a change. After a refusal the order is loaded again, because it has changed. */
function useOrderChange<Input>(order: Order, change: (input: Input) => Promise<Order>) {
  const client = useQueryClient()
  return useMutation({
    mutationFn: change,
    onSuccess: (changed) => {
      client.setQueryData(orderQuery(order.id).queryKey, changed)
      invalidate(client, ['listOrders'])
    },
    onError: () => invalidate(client, ['getOrder']),
  })
}

function Actions({ order }: { order: Order }) {
  const params = { path: { order_id: order.id } }
  const cancel = useOrderChange(order, () => read(api.POST('/v1/orders/{order_id}/cancel', { params })))
  const isPaying = order.payment?.status === 'processing'
  const canRefund = order.refundable_until !== null && Date.parse(order.refundable_until) > Date.now()
  return (
    <>
      {order.status === 'pending_payment' && (
        <>
          <Link className="button" to={`/orders/${order.id}/pay`}>
            {isPaying ? 'Follow the payment' : 'Pay for this order'}
          </Link>
          {!isPaying && (
            <ActionButton
              className="button quiet"
              pending={cancel.isPending}
              onClick={() => cancel.mutate(null)}
            >
              Cancel order
            </ActionButton>
          )}
        </>
      )}
      <Problem>
        {cancel.error && !hasCode(cancel.error, 'order_already_paid')
          ? explain(cancel.error, { payment_in_progress: 'A payment is running. Wait for its result first.' })
          : undefined}
      </Problem>
      {order.status === 'completed' && <Link to="/library">Open your library</Link>}
      {order.status === 'completed' && canRefund && <Refund order={order} until={order.refundable_until} />}
      {order.status === 'cancelled' && <BuyAgain order={order} />}
      {order.status === 'refunded' && <Link to="/courses">Browse courses</Link>}
      {order.status === 'refund_pending' && (
        <p>You keep the courses of this order until the money is back.</p>
      )}
    </>
  )
}

function Refund({ order, until }: { order: Order; until: string | null }) {
  const id = useId()
  const [mistake, setMistake] = useState<string>()
  const refund = useOrderChange(order, (reason: string) =>
    read(
      api.POST('/v1/orders/{order_id}/refund', {
        params: { path: { order_id: order.id } },
        body: { reason },
      }),
    ),
  )
  function onSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    const reason = String(new FormData(event.currentTarget).get('reason')).trim()
    setMistake(reason ? undefined : 'Write a short reason.')
    if (reason) refund.mutate(reason)
  }
  const detail = refund.error instanceof ApiError ? refund.error.detail : undefined
  return (
    <details className="refund">
      <summary>Ask for a refund</summary>
      <form noValidate onSubmit={onSubmit}>
        {until && <p>You can do this until {date(until)}.</p>}
        <p>The refund covers the whole order. The courses leave your library when the money is back.</p>
        <div className="field">
          <label htmlFor={id}>Reason</label>
          <textarea id={id} name="reason" rows={3} maxLength={500} />
        </div>
        <Problem>
          {mistake ??
            (refund.error
              ? explain(refund.error, {
                  refund_not_allowed: `This order cannot be refunded.${detail ? ` ${detail}` : ''}`,
                })
              : undefined)}
        </Problem>
        <ActionButton type="submit" pending={refund.isPending}>
          Send the request
        </ActionButton>
      </form>
    </details>
  )
}
