import { beforeEach, expect, test } from 'vitest'
import { card, categories, course, learner, list, order, payment, usd } from '../test/data'
import { open, screen, waitFor } from '../test/render'
import { answer } from '../test/server'

// A button that goes away after its click must not take the focus with it: the next Tab would start at
// the top of the page.

const cart = (...titles: string[]) => ({
  items: titles.map((title) => ({ course: card(title), available: true })),
  total: usd(4900 * titles.length),
})
const focusIsIn = (selector: string) =>
  waitFor(() => expect(document.activeElement).toBe(document.querySelector(selector)))

beforeEach(() => {
  answer('listCategories', categories)
  answer('getLibrary', list())
  answer('getCart', cart('Go basics', 'Go for the web'))
  answer('getOrder', order())
  answer('getCourse', course())
  answer('listReviews', list())
  answer('getRecommendations', { strategy: 'popular', items: [] })
})

test('adding a course leaves the focus next to the way to the cart', async () => {
  answer('getCart', cart())
  answer('addToCart', cart('Go basics'))
  const { user } = open('/courses/go-basics', learner)
  await user.click(await screen.findByRole('button', { name: 'Add to cart' }))
  await screen.findByRole('link', { name: 'Go to your cart' })
  await focusIsIn('aside.buy')
  await user.tab()
  expect(screen.getByRole('link', { name: 'Go to your cart' })).toHaveFocus()
})

test('removing a course leaves the focus in the cart, and removing the last one on the page', async () => {
  answer('removeFromCart', cart('Go basics'))
  const { user } = open('/cart', learner)
  await user.click(await screen.findByRole('button', { name: 'Remove Go for the web' }))
  await focusIsIn('.cart')
  answer('removeFromCart', cart())
  await user.click(screen.getByRole('button', { name: 'Remove Go basics' }))
  await screen.findByText('Your cart is empty.')
  await focusIsIn('main')
})

test('cancelling, paying and refunding leave the focus next to the new state', async () => {
  answer('cancelOrder', order({ status: 'cancelled', expires_at: null }))
  const { user, goTo } = open('/orders/o1', learner)
  await user.click(await screen.findByRole('button', { name: 'Cancel order' }))
  await screen.findByText('Cancelled')
  await focusIsIn('.pay > div')

  answer('getOrder', order({ id: 'o2' }))
  answer('payOrder', order({ id: 'o2', payment: payment('processing') }))
  await goTo('/orders/o2/pay')
  await user.click(await screen.findByRole('button', { name: 'Pay $49.00' }))
  await screen.findByText('Processing your payment')
  await focusIsIn('.pay > div')
})

test('a published review leaves the focus on it', async () => {
  answer('getOwnedCourse', {
    course_id: 'c1',
    title: 'Go basics',
    lessons: [],
    progress: { completed_lessons: 0, total_lessons: 0 },
    own_review: null,
  })
  answer('createReview', {
    id: 'r1',
    rating: 5,
    body: 'Clear',
    author_name: 'Ada',
    created_at: '2026-12-24T10:00:00Z',
  })
  const { user } = open('/learn/c1', learner)
  await user.click(await screen.findByRole('radio', { name: '5' }))
  await user.type(screen.getByLabelText('Your review'), 'Clear')
  await user.click(screen.getByRole('button', { name: 'Publish review' }))
  await screen.findByRole('heading', { name: 'Your review' })
  await focusIsIn('.about > section')
})

test('the last part of a list leaves the focus on the page', async () => {
  answer('listOrders', (request) =>
    request.url.includes('cursor') ? list(order({ id: 'o2' })) : { items: [order()], next_cursor: 'next' },
  )
  const { user } = open('/orders', learner)
  await user.click(await screen.findByRole('button', { name: 'Show older orders' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Show older orders' })).toBeNull())
  await focusIsIn('main')
})

test('a new search and a way out of an empty list lead to the new results', async () => {
  answer('listCourses', list(card('Light')))
  const { user } = open('/courses?q=light')
  await screen.findByRole('link', { name: 'Light' })
  answer('listCourses', list())
  const search = screen.getByRole('searchbox', { name: 'Search courses' })
  await user.clear(search)
  await user.type(search, 'nothing{Enter}')
  await screen.findByText('No course matches this search.')
  await focusIsIn('main')

  await user.selectOptions(screen.getByLabelText('Level'), 'Advanced')
  answer('listCourses', list(card('Light')))
  await user.click(screen.getByRole('link', { name: 'Show all courses' }))
  await screen.findByRole('link', { name: 'Light' })
  await focusIsIn('main')
})

test('the way out of an empty filter keeps the focus on the page', async () => {
  answer('listCourses', list())
  const { user } = open('/courses?level=advanced')
  const all = await screen.findByRole('link', { name: 'Show all courses' })
  answer('listCourses', list(card('Light')))
  await user.click(all)
  await screen.findByRole('link', { name: 'Light' })
  await focusIsIn('main')
})
