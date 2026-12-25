import { onlineManager } from '@tanstack/react-query'
import { act } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Schemas } from '../api/client'
import { pollDelay } from '../api/polling'
import { card, categories, learner, list, order, payment, usd } from '../test/data'
import { open, screen, waitFor } from '../test/render'
import { answer, never, problem } from '../test/server'

beforeEach(() => {
  answer('listCategories', categories)
  answer('getCart', { items: [], total: { amount_minor: 0, currency: 'USD' } })
  answer('getLibrary', list())
})
afterEach(() => {
  vi.useRealTimers()
  onlineManager.setOnline(true)
})

/** Time only moves when the test says so. */
const stopTime = () => vi.useFakeTimers({ shouldAdvanceTime: true, now: new Date('2026-12-24T10:00:00Z') })
const pass = (seconds: number) => act(() => vi.advanceTimersByTimeAsync(seconds * 1000))

test('polling waits 0.5, 1, 2, 3 and then always 5 seconds', () => {
  const waits: number[] = []
  let elapsed = 0
  for (let poll = 0; poll < 6; poll++) {
    waits.push(pollDelay(elapsed))
    elapsed += pollDelay(elapsed)
  }
  expect(waits).toEqual([500, 1000, 2000, 3000, 5000, 5000])
})

test('without a payment there is a choice of cards, the price and the time that is left', async () => {
  stopTime()
  answer('getOrder', order({ expires_at: '2026-12-24T10:29:30Z' }))
  open('/orders/o1/pay', learner)
  expect(await screen.findByRole('button', { name: 'Pay $49.00' })).toBeEnabled()
  expect(screen.getAllByRole('radio')).toHaveLength(4)
  expect(screen.getByText('This order is kept for you for 30 more minutes.')).toBeVisible()
})

test('paying shows the progress and then the course', async () => {
  let status: Schemas['Order'] = order()
  answer('getOrder', () => status)
  const calls = answer('payOrder', () => {
    status = order({ payment: payment('processing') })
    return status
  })
  const { user } = open('/orders/o1/pay', learner)
  await user.click(await screen.findByRole('radio', { name: /declines/ }))
  await user.click(screen.getByRole('radio', { name: /Card that works/ }))
  await user.click(screen.getByRole('button', { name: 'Pay $49.00' }))
  expect(await screen.findByText('Processing your payment')).toBeVisible()
  expect(screen.queryByRole('button', { name: /Pay/ })).toBeNull()
  expect(await calls[0]?.json()).toEqual({ payment_token: 'tok_ok' })
  status = order({ status: 'completed', payment: payment('captured'), expires_at: null })
  expect(await screen.findByRole('link', { name: 'Start learning' })).toHaveAttribute(
    'href',
    '/learn/id-Go%20basics',
  )
})

const states: [string, Partial<Schemas['Order']>, string | RegExp][] = [
  ['processing', { payment: payment('processing') }, 'Processing your payment'],
  [
    'declined',
    { payment: payment('failed', 'card_declined') },
    'Your card was declined. Nothing was charged.',
  ],
  [
    'failed for another reason',
    { payment: payment('failed', 'new_code') },
    'The payment did not go through. Nothing was charged.',
  ],
  [
    'paid',
    { status: 'paid', payment: payment('captured'), expires_at: null },
    'Payment received. Opening your course.',
  ],
  [
    'cancelled',
    { status: 'cancelled', expires_at: null },
    'This order was cancelled, or its time ran out. Nothing was charged.',
  ],
  [
    'cancelled while a payment ran',
    { status: 'cancelled', payment: payment('processing'), expires_at: null },
    'This order expired while your payment was running. If your card is charged, the money comes back by itself.',
  ],
  [
    'cancelled and paid back',
    { status: 'cancelled', payment: payment('refunded'), expires_at: null },
    'This order expired before your payment arrived. Your money is on its way back.',
  ],
  [
    'refund pending',
    { status: 'refund_pending', payment: payment('captured'), expires_at: null },
    'We could not add this course. Your refund is on its way.',
  ],
  [
    'refunded',
    { status: 'refunded', payment: payment('refunded'), expires_at: null },
    'This order was refunded.',
  ],
  [
    'completed',
    { status: 'completed', payment: payment('captured'), expires_at: null },
    'This course is yours.',
  ],
]
test.each(states)(
  'an order that is %s has its own screen, also after a reload',
  async (_name, state, text) => {
    answer('getOrder', order(state))
    open('/orders/o1/pay', learner)
    expect(await screen.findByText(text)).toBeVisible()
    document.body.replaceChildren()
    open('/orders/o1/pay', learner)
    expect(await screen.findByText(text)).toBeVisible()
  },
)

test('a declined card can be replaced, and the courses of an expired order go back into the cart', async () => {
  answer('getOrder', order({ payment: payment('failed', 'card_declined') }))
  const { user, at, client } = open('/orders/o1/pay', learner)
  expect(await screen.findByRole('button', { name: 'Pay $49.00' })).toBeEnabled()
  answer('getOrder', order({ status: 'cancelled', expires_at: null }))
  await client.resetQueries({ queryKey: ['getOrder'] })
  const calls = answer('addToCart', {
    items: [{ course: card('Go basics'), available: true }],
    total: usd(4900),
  })
  await user.click(await screen.findByRole('button', { name: 'Put back into your cart' }))
  await waitFor(() => expect(at()).toBe('/cart'))
  expect(calls.map((call) => new URL(call.url).pathname)).toEqual(['/v1/cart/items/id-Go%20basics'])
})

test('after 60 seconds in one state the page may be closed, also when it was loaded again', async () => {
  stopTime()
  answer('getOrder', order({ payment: payment('processing') }))
  open('/orders/o1/pay', learner)
  await screen.findByText('Processing your payment')
  await pass(50)
  expect(screen.getByText('Processing your payment')).toBeVisible()
  await pass(15)
  expect(screen.getByText('Still processing. You can close this page.')).toBeVisible()
  expect(screen.getByRole('link', { name: 'See the order' })).toHaveAttribute('href', '/orders/o1')
  document.body.replaceChildren()
  open('/orders/o1/pay', learner)
  expect(await screen.findByText('Still processing. You can close this page.')).toBeVisible()
})

test('polling stops when the order is done', async () => {
  stopTime()
  const calls = answer(
    'getOrder',
    order({ status: 'completed', payment: payment('captured'), expires_at: null }),
  )
  open('/orders/o1/pay', learner)
  await screen.findByRole('link', { name: 'Start learning' })
  await pass(20)
  expect(calls).toHaveLength(1)
})

test('when the time runs out the order is asked for again', async () => {
  stopTime()
  answer('getOrder', order({ expires_at: '2026-12-24T10:00:03Z' }))
  open('/orders/o1/pay', learner)
  await screen.findByRole('button', { name: 'Pay $49.00' })
  answer('getOrder', order({ status: 'cancelled', expires_at: null }))
  await pass(10)
  expect(await screen.findByText(/its time ran out/)).toBeVisible()
})

test.each([
  ['payments_unavailable', 503, 'Payment is not available right now. Your order is saved.'],
  ['course_unavailable', 409, 'A course in this order is no longer for sale. Nothing was charged.'],
  ['already_enrolled', 409, 'You own a course in this order already. Nothing was charged.'],
])('%s is explained next to the cards', async (code, status, text) => {
  answer('getOrder', order())
  answer('payOrder', problem(status, code))
  const { user } = open('/orders/o1/pay', learner)
  await user.click(await screen.findByRole('button', { name: 'Pay $49.00' }))
  expect(await screen.findByText(text)).toBeVisible()
})

test.each(['payment_in_progress', 'order_already_paid', 'order_not_payable'])(
  '%s shows the state that the order has now',
  async (code) => {
    let now = order()
    answer('getOrder', () => now)
    answer('payOrder', () => {
      now = order({ payment: payment('processing') })
      return problem(409, code)
    })
    const { user } = open('/orders/o1/pay', learner)
    await user.click(await screen.findByRole('button', { name: 'Pay $49.00' }))
    expect(await screen.findByText('Processing your payment')).toBeVisible()
  },
)

test('loading, a foreign order and an error', async () => {
  answer('getOrder', never)
  const { client } = open('/orders/o1/pay', learner)
  expect(await screen.findByText('Loading your order')).toBeInTheDocument()
  answer('getOrder', problem(404, 'not_found'))
  await client.resetQueries({ queryKey: ['getOrder'] }).catch(() => {})
  expect(await screen.findByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
  answer('getOrder', problem(500, 'internal_error'))
  client.resetQueries({ queryKey: ['getOrder'] })
  expect(await screen.findByText('Your order did not load.')).toBeVisible()
})

test('nobody can pay while the browser is offline', async () => {
  answer('getOrder', order())
  open('/orders/o1/pay', learner)
  await screen.findByRole('button', { name: 'Pay $49.00' })
  act(() => onlineManager.setOnline(false))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Pay $49.00' })).toBeDisabled())
})
