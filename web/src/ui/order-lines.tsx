import type { Schemas } from '../api/client'
import { money } from './format'

export const OrderLines = ({ order }: { order: Schemas['Order'] }) => (
  <>
    <ul className="lines">
      {order.lines.map((line) => (
        <li key={line.course_id}>
          <span>{line.title}</span>
          <span className="price">{money(line.price)}</span>
        </li>
      ))}
    </ul>
    <p className="sum">
      Total <strong className="price">{money(order.total)}</strong>
    </p>
  </>
)

const statuses: Record<string, string> = {
  pending_payment: 'Waiting for payment',
  paid: 'Paid',
  completed: 'Completed',
  cancelled: 'Cancelled',
  refund_pending: 'Refund on its way',
  refunded: 'Refunded',
}
export const statusName = ({ status, payment }: Schemas['Order']) =>
  status === 'pending_payment' && payment?.status === 'processing'
    ? 'Payment is running'
    : (statuses[status] ?? 'Unknown state')
