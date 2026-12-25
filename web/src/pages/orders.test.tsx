import { act } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Schemas } from '../api/client'
import { card, categories, learner, list, order, payment, usd } from '../test/data'
import { open, screen, waitFor } from '../test/render'
import { answer, never, problem } from '../test/server'

const completed = (more: Partial<Schemas['Order']> = {}) =>
  order({
    status: 'completed',
    payment: payment('captured'),
    expires_at: null,
    refundable_until: '2099-01-07T10:00:00Z',
    ...more,
  })
const refundPending = order({ status: 'refund_pending', payment: payment('captured'), expires_at: null })

beforeEach(() => {
  answer('listCategories', categories)
  answer('getCart', { items: [], total: { amount_minor: 0, currency: 'USD' } })
  answer('getLibrary', list())
})
afterEach(() => vi.useRealTimers())

test('orders: loading, empty, error and older ones', async () => {
  answer('listOrders', never)
  const { client, user } = open('/orders', learner)
  expect(await screen.findByText('Loading your orders')).toBeInTheDocument()
  answer('listOrders', list())
  await client.resetQueries({ queryKey: ['listOrders'] })
  expect(await screen.findByText('You have not ordered anything yet.')).toBeVisible()
  answer('listOrders', problem(500, 'internal_error'))
  client.resetQueries({ queryKey: ['listOrders'] })
  expect(await screen.findByText('Your orders did not load.')).toBeVisible()
  answer('listOrders', (request) =>
    request.url.includes('cursor')
      ? list(order({ id: 'o2', status: 'refunded' }))
      : { items: [completed()], next_cursor: 'next' },
  )
  client.resetQueries({ queryKey: ['listOrders'] })
  expect(await screen.findByRole('link', { name: 'Go basics' })).toHaveAttribute('href', '/orders/o1')
  expect(screen.getByText('Completed')).toBeVisible()
  await user.click(screen.getByRole('button', { name: 'Show older orders' }))
  expect(await screen.findByText('Refunded')).toBeVisible()
})

test('an unpaid order can be paid or cancelled', async () => {
  answer('getOrder', order())
  const { user } = open('/orders/o1', learner)
  expect(await screen.findByRole('link', { name: 'Pay for this order' })).toHaveAttribute(
    'href',
    '/orders/o1/pay',
  )
  answer('cancelOrder', order({ status: 'cancelled', expires_at: null }))
  await user.click(screen.getByRole('button', { name: 'Cancel order' }))
  expect(await screen.findByText('Cancelled')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Cancel order' })).toBeNull()
})

test('an order whose payment runs is not cancelled, and the page shows why', async () => {
  answer('getOrder', order())
  answer('cancelOrder', problem(409, 'payment_in_progress'))
  const { user } = open('/orders/o1', learner)
  await screen.findByRole('button', { name: 'Cancel order' })
  answer('getOrder', order({ payment: payment('processing') }))
  await user.click(screen.getByRole('button', { name: 'Cancel order' }))
  expect(await screen.findByText('A payment is running. Wait for its result first.')).toBeVisible()
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Cancel order' })).toBeNull())
})

test('cancelling an order that was paid meanwhile shows the paid order', async () => {
  answer('getOrder', order())
  answer('cancelOrder', problem(409, 'order_already_paid'))
  const { user } = open('/orders/o1', learner)
  await screen.findByRole('button', { name: 'Cancel order' })
  answer('getOrder', completed())
  await user.click(screen.getByRole('button', { name: 'Cancel order' }))
  expect(await screen.findByText('Completed')).toBeVisible()
})

test('a refund needs a reason, and the page follows it to the end', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  answer('getOrder', completed())
  const calls = answer('refundOrder', refundPending)
  const { user } = open('/orders/o1', learner)
  await user.click(await screen.findByText('Ask for a refund'))
  expect(screen.getByText('You can do this until Jan 7, 2099.')).toBeInTheDocument()
  await user.click(screen.getByRole('button', { name: 'Send the request' }))
  expect(await screen.findByText('Write a short reason.')).toBeVisible()
  expect(calls).toHaveLength(0)
  answer('getOrder', refundPending)
  await user.type(screen.getByLabelText('Reason'), 'Not for me')
  await user.click(screen.getByRole('button', { name: 'Send the request' }))
  expect(await screen.findByText('Refund on its way')).toBeVisible()
  expect(await calls[0]?.json()).toEqual({ reason: 'Not for me' })
  answer('getOrder', order({ status: 'refunded', payment: payment('refunded'), expires_at: null }))
  await act(() => vi.advanceTimersByTimeAsync(2000))
  expect(await screen.findByText('Refunded')).toBeVisible()
})

test('a refund that is refused shows the reason of the server', async () => {
  answer('getOrder', completed())
  answer('refundOrder', problem(409, 'refund_not_allowed', { detail: 'The 14 days are over.' }))
  const { user } = open('/orders/o1', learner)
  await user.click(await screen.findByText('Ask for a refund'))
  await user.type(screen.getByLabelText('Reason'), 'Late')
  await user.click(screen.getByRole('button', { name: 'Send the request' }))
  expect(await screen.findByText('This order cannot be refunded. The 14 days are over.')).toBeVisible()
})

test('after the 14 days there is no refund to ask for', async () => {
  answer('getOrder', completed({ refundable_until: '2020-01-01T00:00:00Z' }))
  open('/orders/o1', learner)
  expect(await screen.findByText('Completed')).toBeVisible()
  expect(screen.queryByText('Ask for a refund')).toBeNull()
})

test('an order of somebody else looks like an unknown one', async () => {
  answer('getOrder', problem(404, 'not_found'))
  open('/orders/o1', learner)
  expect(await screen.findByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
})

test('a state that this version does not know has a neutral name', async () => {
  answer('getOrder', order({ status: 'on_hold' as 'paid', expires_at: null }))
  open('/orders/o1', learner)
  expect(await screen.findByText('Unknown state')).toBeVisible()
})

test('a cancelled order puts back what is still for sale, and says what is not', async () => {
  const lines = ['Go basics', 'Gone'].map((title) => ({ course_id: title, title, price: usd(4900) }))
  answer('getOrder', order({ status: 'cancelled', lines, expires_at: null }))
  answer('addToCart', problem(409, 'course_unavailable'))
  const { user, at } = open('/orders/o1', learner)
  await user.click(await screen.findByRole('button', { name: 'Put back into your cart' }))
  expect(await screen.findByText('What was in this order is no longer for sale.')).toBeVisible()
  answer('addToCart', ({ url }) =>
    url.endsWith('Gone')
      ? problem(409, 'course_unavailable')
      : { items: [{ course: card('Go basics'), available: true }], total: usd(4900) },
  )
  await user.click(screen.getByRole('button', { name: 'Put back into your cart' }))
  expect(await screen.findByText(/^1 of 2 courses went into your cart\./)).toBeVisible()
  expect(at()).toBe('/orders/o1')
  expect(screen.getByRole('link', { name: 'Go to your cart' })).toHaveAttribute('href', '/cart')
})

test('an order whose payment runs does not ask for a payment', async () => {
  answer('getOrder', order({ payment: payment('processing') }))
  open('/orders/o1', learner)
  expect(await screen.findByText('Payment is running')).toBeVisible()
  expect(screen.queryByText('Waiting for payment')).toBeNull()
})
