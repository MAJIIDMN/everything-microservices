import { useInfiniteQuery } from '@tanstack/react-query'
import { Link } from 'react-router'
import { ordersQuery } from '../api/queries'
import { date, money } from '../ui/format'
import { More } from '../ui/more'
import { statusName } from '../ui/order-lines'
import { Empty, Failure, Loading } from '../ui/states'
import { useTitle } from '../ui/title'

export function Orders() {
  useTitle('Orders')
  const list = useInfiniteQuery(ordersQuery)
  const orders = list.data?.pages.flatMap((page) => page.items)
  return (
    <>
      <h1>Orders</h1>
      {orders ? (
        orders.length > 0 ? (
          <ul className="orders">
            {orders.map((order) => (
              <li key={order.id}>
                <Link to={`/orders/${order.id}`}>{order.lines.map((line) => line.title).join(', ')}</Link>
                <span>{statusName(order.status)}</span>
                <span className="soft">{date(order.created_at)}</span>
                <span className="price">{money(order.total)}</span>
              </li>
            ))}
          </ul>
        ) : (
          <Empty
            action={
              <Link className="button" to="/courses">
                Browse courses
              </Link>
            }
          >
            You have not ordered anything yet.
          </Empty>
        )
      ) : list.error ? (
        <Failure what="Your orders did not load." error={list.error} onRetry={list.refetch} />
      ) : (
        <Loading what="your orders" lines={9} />
      )}
      <More list={list}>Show older orders</More>
    </>
  )
}
