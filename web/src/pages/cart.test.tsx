import { within } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import type { Schemas } from '../api/client'
import { card, categories, course, learner, list, order, usd } from '../test/data'
import { open, screen, waitFor } from '../test/render'
import { answer, never, problem } from '../test/server'

const cart = (...titles: string[]): Schemas['Cart'] => ({
  items: titles.map((title) => ({ course: card(title), available: true })),
  total: usd(4900 * titles.length),
})
const key = (request?: Request) => request?.headers.get('Idempotency-Key')

beforeEach(() => {
  answer('listCategories', categories)
  answer('getLibrary', list())
  answer('getCart', cart('Go basics'))
  answer('getOrder', order())
})

test('loading, empty and error', async () => {
  answer('getCart', never)
  const first = open('/cart', learner)
  expect(await screen.findByText('Loading your cart')).toBeInTheDocument()
  answer('getCart', cart())
  await first.client.resetQueries({ queryKey: ['getCart'] })
  expect(await screen.findByText('Your cart is empty.')).toBeVisible()
  expect(within(screen.getByRole('main')).getByRole('link', { name: 'Browse courses' })).toBeVisible()
  answer('getCart', problem(500, 'internal_error'))
  first.client.resetQueries({ queryKey: ['getCart'] })
  expect(await screen.findByText('Your cart did not load.')).toBeVisible()
})

test('checking out sends the total that was shown and opens the payment', async () => {
  const calls = answer('createOrder', order())
  const { user, at } = open('/cart', learner)
  await user.click(await screen.findByRole('button', { name: 'Check out' }))
  await waitFor(() => expect(at()).toBe('/orders/o1/pay'))
  expect(await calls[0]?.json()).toEqual({ expected_total: usd(4900) })
  expect(key(calls[0])).toMatch(/^[0-9a-f-]{36}$/)
  expect(sessionStorage.getItem('checkout')).toBeNull()
})

test('an answer that got lost is asked for again with the same key, also after a reload', async () => {
  const lost = answer('createOrder', Response.error())
  const { user } = open('/cart', learner)
  await user.click(await screen.findByRole('button', { name: 'Check out' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('There was no answer.')
  document.body.replaceChildren()
  const again = answer('createOrder', order())
  const second = open('/cart', learner)
  await second.user.click(await screen.findByRole('button', { name: 'Check out' }))
  await waitFor(() => expect(again).toHaveLength(1))
  expect(key(again[0])).toBe(key(lost[0]))
})

test('a changed cart gets a new key', async () => {
  const first = answer('createOrder', Response.error())
  answer('getCart', cart('Go basics', 'Go for the web'))
  const { user } = open('/cart', learner)
  await user.click(await screen.findByRole('button', { name: 'Check out' }))
  await screen.findByRole('alert')
  answer('removeFromCart', cart('Go basics'))
  await user.click(screen.getByRole('button', { name: 'Remove Go for the web' }))
  await waitFor(() => expect(screen.queryByText('Go for the web')).toBeNull())
  const second = answer('createOrder', Response.error())
  await user.click(screen.getByRole('button', { name: 'Check out' }))
  await waitFor(() => expect(second).toHaveLength(1))
  expect(key(second[0])).not.toBe(key(first[0]))
})

test('a changed price shows the new total and asks again', async () => {
  answer('createOrder', problem(409, 'price_changed'))
  const { user } = open('/cart', learner)
  await screen.findByRole('button', { name: 'Check out' })
  answer('getCart', { ...cart('Go basics'), total: usd(5900) })
  await user.click(screen.getByRole('button', { name: 'Check out' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('A price has changed. The total is now $59.00.')
  const calls = answer('createOrder', order())
  await user.click(screen.getByRole('button', { name: 'Check out' }))
  await waitFor(() => expect(calls).toHaveLength(1))
  expect(await calls[0]?.json()).toEqual({ expected_total: usd(5900) })
})

test('a course that is no longer for sale is taken out of the cart, by name', async () => {
  answer('createOrder', problem(409, 'course_unavailable'))
  const { user } = open('/cart', learner)
  await screen.findByRole('button', { name: 'Check out' })
  const both = cart('Go basics', 'Gone')
  answer('getCart', {
    items: both.items.map((i) => ({ ...i, available: i.course.title !== 'Gone' })),
    total: usd(4900),
  })
  const removed = answer('removeFromCart', cart('Go basics'))
  await user.click(screen.getByRole('button', { name: 'Check out' }))
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Gone is no longer for sale, so we took it out of your cart.',
  )
  expect(removed.map((r) => new URL(r.url).pathname)).toEqual(['/v1/cart/items/id-Gone'])
})

test('an owned course and an empty cart are explained', async () => {
  answer('createOrder', problem(409, 'already_enrolled'))
  const { user } = open('/cart', learner)
  await user.click(await screen.findByRole('button', { name: 'Check out' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('You own a course in this cart already.')
  answer('createOrder', problem(409, 'cart_empty'))
  answer('getCart', cart())
  await user.click(screen.getByRole('button', { name: 'Check out' }))
  expect(await screen.findByText('Your cart is empty.')).toBeVisible()
})

test('a key that belongs to another order is replaced', async () => {
  const first = answer('createOrder', problem(422, 'idempotency_key_reused'))
  const { user } = open('/cart', learner)
  await user.click(await screen.findByRole('button', { name: 'Check out' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('Check out again')
  const second = answer('createOrder', order())
  await user.click(screen.getByRole('button', { name: 'Check out' }))
  await waitFor(() => expect(second).toHaveLength(1))
  expect(key(second[0])).not.toBe(key(first[0]))
})

test('a guest is asked to sign in before a course goes into the cart', async () => {
  answer('getCourse', course())
  answer('listReviews', list())
  answer('getRecommendations', { strategy: 'popular', items: [] })
  open('/courses/go-basics')
  expect(await screen.findByRole('link', { name: 'Sign in to buy' })).toHaveAttribute(
    'href',
    '/login?next=%2Fcourses%2Fgo-basics',
  )
})

test('the course page adds to the cart, knows the cart and knows what is owned', async () => {
  answer('getCart', cart())
  answer('getCourse', course())
  answer('listReviews', list())
  answer('getRecommendations', { strategy: 'popular', items: [] })
  answer('addToCart', cart('Go basics'))
  const { user, client } = open('/courses/go-basics', learner)
  await user.click(await screen.findByRole('button', { name: 'Add to cart' }))
  const buy = within(screen.getByRole('complementary'))
  expect(await buy.findByRole('link', { name: 'Go to your cart' })).toHaveAttribute('href', '/cart')
  expect(screen.getByRole('link', { name: 'Cart, 1 course' })).toBeVisible()
  answer(
    'getLibrary',
    list({
      course_id: 'id-Go basics',
      slug: 'go-basics',
      title: 'Go basics',
      progress: { completed_lessons: 0, total_lessons: 2 },
      granted_at: '2026-12-01T10:00:00Z',
    }),
  )
  await client.invalidateQueries({ queryKey: ['getLibrary'] })
  expect(await buy.findByRole('link', { name: 'Open the course' })).toHaveAttribute(
    'href',
    '/learn/id-Go%20basics',
  )
})

test('adding a course that is owned, or gone, is explained', async () => {
  answer('getCart', cart())
  answer('getCourse', course())
  answer('listReviews', list())
  answer('getRecommendations', { strategy: 'popular', items: [] })
  answer('addToCart', problem(409, 'already_enrolled'))
  const { user } = open('/courses/go-basics', learner)
  await user.click(await screen.findByRole('button', { name: 'Add to cart' }))
  expect(await screen.findByRole('alert')).toHaveTextContent('This course is in your library already.')
  answer('addToCart', problem(409, 'course_unavailable'))
  await user.click(screen.getByRole('button', { name: 'Add to cart' }))
  await waitFor(() =>
    expect(screen.getByRole('alert')).toHaveTextContent('This course is no longer for sale.'),
  )
})
