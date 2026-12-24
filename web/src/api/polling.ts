import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import type { Schemas } from './client'
import { invalidate, orderQuery } from './queries'

type Order = Schemas['Order']

/** The contract asks for polls after 0.5, 1, 2 and 3 seconds, then every 5. Times are milliseconds. */
export function pollDelay(elapsed: number) {
  if (elapsed < 500) return 500
  if (elapsed < 1500) return 1000
  if (elapsed < 3500) return 2000
  if (elapsed < 6500) return 3000
  return 5000
}

const isExpired = (order: Order) => order.expires_at !== null && Date.parse(order.expires_at) <= Date.now()

/** Whether the order will change without the learner doing anything. */
export function isMoving(order: Order) {
  if (order.status === 'pending_payment') return order.payment?.status === 'processing' || isExpired(order)
  return order.status === 'paid' || order.status === 'refund_pending'
}

/** When this tab first saw the order in its present state. It survives a reload. */
export function stateSince(order: Order): number {
  const name = `order-${order.id}`
  const state = `${order.status} ${order.payment?.id} ${order.payment?.status} ${isExpired(order)}`
  const saved = JSON.parse(sessionStorage.getItem(name) ?? 'null') as { state: string; at: number } | null
  if (saved?.state === state) return saved.at
  const at = Date.now()
  sessionStorage.setItem(name, JSON.stringify({ state, at }))
  return at
}

/** An order that is asked for again as long as it is moving. */
export function useWatchedOrder(id: string) {
  const client = useQueryClient()
  const query = useQuery({
    ...orderQuery(id),
    // Measured at the last answer. With the present time a render could change the delay, and that
    // starts the timer again just before it is due.
    refetchInterval: ({ state: { data, dataUpdatedAt } }) =>
      data && isMoving(data) ? pollDelay(dataUpdatedAt - stateSince(data)) : false,
  })
  const status = query.data?.status
  const before = useRef(status)
  useEffect(() => {
    // Courses come with a completed order and leave with a refunded one.
    if (before.current && status !== before.current) {
      invalidate(client, ['listOrders', 'getLibrary', 'getOwnedCourse', 'getCart', 'getRecommendations'])
    }
    before.current = status
  }, [client, status])
  return query
}

/** The time, renewed every second. */
export function useNow() {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  return now
}
