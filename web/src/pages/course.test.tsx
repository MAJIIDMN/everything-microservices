import { within } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { card, categories, course, list } from '../test/data'
import { open, screen } from '../test/render'
import { answer, never, problem } from '../test/server'

const review = {
  id: 'r1',
  author_name: 'Bob',
  rating: 4,
  body: 'Clear and short',
  created_at: '2026-12-10T10:00:00Z',
}

beforeEach(() => {
  answer('listCategories', categories)
  answer('getCourse', course())
  answer('listReviews', list(review))
  answer('getRecommendations', { strategy: 'bought_together', items: [card('Go for the web')] })
})

test('while the course loads there is a placeholder', async () => {
  answer('getCourse', never)
  open('/courses/go-basics')
  expect(await screen.findByText('Loading the course')).toBeInTheDocument()
})

test('the page shows the text, the lessons, the price and the reviews', async () => {
  open('/courses/go-basics')
  expect(await screen.findByRole('heading', { level: 1, name: 'Go basics' })).toBeVisible()
  expect(document.title).toBe('Go basics | Syllabus')
  expect((await screen.findByText('small')).tagName).toBe('STRONG')
  expect(within(screen.getByRole('complementary')).getByText('$49.00')).toBeVisible()
  expect(screen.getByText('2 lessons, 15 min')).toBeVisible()
  expect(within(screen.getByRole('list', { name: 'Lessons' })).getByText('Functions')).toBeVisible()
  expect(await screen.findByText('Clear and short')).toBeVisible()
  expect(await screen.findByRole('link', { name: 'Go for the web' })).toBeVisible()
  expect(screen.getByRole('heading', { name: 'Often bought together' })).toBeVisible()
})

test('markup in the text of a course stays text', async () => {
  const description =
    '<img src=x onerror=alert(1)> <script>alert(2)</script> [bad](javascript:alert(3)) ![x](https://spy.example/a.png)'
  answer('getCourse', course({ description }))
  open('/courses/go-basics')
  const link = await screen.findByText('bad')
  expect(link.getAttribute('href') ?? '').not.toContain('javascript')
  expect(document.querySelector('main img, main script')).toBeNull()
  expect(screen.getByText(/onerror=alert/)).toBeVisible()
})

test('a course without reviews says so', async () => {
  answer('listReviews', list())
  open('/courses/go-basics')
  expect(
    await screen.findByText('Nobody has reviewed this course yet. Learners who own it can.'),
  ).toBeVisible()
})

test('when reviews and recommendations fail, the rest of the page stays', async () => {
  answer('listReviews', problem(503, 'service_unavailable'))
  const recommendations = answer('getRecommendations', problem(503, 'service_unavailable'))
  const { user } = open('/courses/go-basics')
  expect(await screen.findByText('The reviews did not load.')).toBeVisible()
  expect(screen.getByRole('heading', { name: 'Go basics' })).toBeVisible()
  expect(screen.queryByRole('heading', { name: 'Often bought together' })).toBeNull()
  expect(recommendations).toHaveLength(1)
  answer('listReviews', list(review))
  await user.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByText('Clear and short')).toBeVisible()
})

test('an unknown course is a page of its own, any other error can be tried again', async () => {
  answer('getCourse', problem(404, 'not_found'))
  const { goTo } = open('/courses/go-basics')
  expect(await screen.findByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
  answer('getCourse', problem(500, 'internal_error'))
  await goTo('/courses/other')
  expect(await screen.findByText('The course did not load.')).toBeVisible()
})
