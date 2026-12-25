import { beforeEach, expect, test } from 'vitest'
import type { Schemas } from '../api/client'
import { categories, learner, list } from '../test/data'
import { open, screen, waitFor } from '../test/render'
import { answer, never, problem } from '../test/server'

const owned = (done: string[] = [], more: Partial<Schemas['OwnedCourse']> = {}): Schemas['OwnedCourse'] => ({
  course_id: 'c1',
  title: 'Go basics',
  lessons: ['Values', 'Functions', 'Errors'].map((title, index) => ({
    id: `l${index + 1}`,
    position: index + 1,
    title,
    duration_s: 300,
    body: `Text about **${title.toLowerCase()}**`,
    completed: done.includes(`l${index + 1}`),
  })),
  progress: { completed_lessons: done.length, total_lessons: 3 },
  own_review: null,
  ...more,
})
const review: Schemas['Review'] = {
  id: 'r1',
  author_name: 'Ada',
  rating: 5,
  body: 'Short and clear',
  created_at: '2026-12-24T10:00:00Z',
}
const item = {
  course_id: 'c1',
  slug: 'go-basics',
  title: 'Go basics',
  progress: { completed_lessons: 1, total_lessons: 3 },
  granted_at: '2026-12-24T10:00:00Z',
}

beforeEach(() => {
  answer('listCategories', categories)
  answer('getCart', { items: [], total: { amount_minor: 0, currency: 'USD' } })
  answer('getLibrary', list(item))
  answer('getOwnedCourse', owned(['l1']))
})

test('library: loading, empty, error and the courses with their progress', async () => {
  answer('getLibrary', never)
  const { client } = open('/library', learner)
  expect(await screen.findByText('Loading your library')).toBeInTheDocument()
  answer('getLibrary', list())
  await client.resetQueries({ queryKey: ['getLibrary'] })
  expect(await screen.findByText('You do not own a course yet.')).toBeVisible()
  answer('getLibrary', problem(500, 'internal_error'))
  client.resetQueries({ queryKey: ['getLibrary'] })
  expect(await screen.findByText('Your library did not load.')).toBeVisible()
  answer('getLibrary', list(item))
  client.resetQueries({ queryKey: ['getLibrary'] })
  expect(await screen.findByRole('link', { name: 'Go basics' })).toHaveAttribute('href', '/learn/c1')
  expect(screen.getByText('1 of 3 lessons done')).toBeVisible()
})

test('a course opens at the first lesson that is not done', async () => {
  open('/learn/c1', learner)
  expect(await screen.findByRole('heading', { name: 'Functions' })).toBeVisible()
  expect(screen.getByText('functions').tagName).toBe('STRONG')
  expect(screen.getByRole('link', { name: /Functions/ })).toHaveAttribute('aria-current', 'true')
  expect(screen.getByRole('link', { name: 'Values, done' })).toBeVisible()
})

test('marking a lesson updates the progress without a reload', async () => {
  const done = answer('completeLesson', { completed_lessons: 2, total_lessons: 3 })
  const { user, client } = open('/learn/c1', learner)
  const loads = answer('getOwnedCourse', owned(['l1']))
  await user.click(await screen.findByRole('button', { name: 'Mark as done' }))
  expect(await screen.findByText('2 of 3 lessons done')).toBeVisible()
  expect(new URL(done[0]?.url ?? '').pathname).toBe('/v1/library/c1/lessons/l2/completion')
  expect(loads).toHaveLength(1) // the first load only
  expect(client.getQueryState(['getLibrary'])?.isInvalidated ?? true).toBe(true)
  expect(screen.getByRole('heading', { name: 'Functions' })).toBeVisible() // it stays open
  answer('reopenLesson', { completed_lessons: 1, total_lessons: 3 })
  await user.click(screen.getByRole('button', { name: 'Mark as not done' }))
  expect(await screen.findByText('1 of 3 lessons done')).toBeVisible()
})

test('a lesson has an address, and the next one is a link away', async () => {
  const { user, at } = open('/learn/c1?lesson=l1', learner)
  expect(await screen.findByRole('heading', { name: 'Values' })).toBeVisible()
  await user.click(screen.getByRole('link', { name: 'Next: Functions' }))
  expect(at()).toBe('/learn/c1?lesson=l2')
  expect(screen.getByRole('heading', { name: 'Functions' })).toHaveFocus()
})

test('a mark that fails says so and changes nothing', async () => {
  answer('completeLesson', problem(503, 'service_unavailable'))
  const { user } = open('/learn/c1', learner)
  await user.click(await screen.findByRole('button', { name: 'Mark as done' }))
  expect(await screen.findByText(/This does not work right now/)).toBeVisible()
  expect(screen.getByText('1 of 3 lessons done')).toBeVisible()
})

test('a review is checked, sent and shown at once', async () => {
  const calls = answer('createReview', review)
  const { user } = open('/learn/c1', learner)
  await user.click(await screen.findByRole('button', { name: 'Publish review' }))
  expect(screen.getByRole('alert', { name: 'Review' })).toHaveTextContent(
    'Choose a rating and write a few words.',
  )
  expect(calls).toHaveLength(0)
  await user.click(screen.getByRole('radio', { name: '5' }))
  await user.type(screen.getByLabelText('Your review'), 'Short and clear')
  await user.click(screen.getByRole('button', { name: 'Publish review' }))
  expect(await screen.findByText('5 of 5')).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Publish review' })).toBeNull()
  expect(await calls[0]?.json()).toEqual({ rating: 5, body: 'Short and clear' })
})

test('a second review opens the first one', async () => {
  answer('createReview', problem(409, 'already_reviewed'))
  const { user } = open('/learn/c1', learner)
  await user.click(await screen.findByRole('radio', { name: '1' }))
  await user.type(screen.getByLabelText('Your review'), 'Again')
  answer('getOwnedCourse', owned(['l1'], { own_review: review }))
  await user.click(screen.getByRole('button', { name: 'Publish review' }))
  expect(await screen.findByText('Short and clear')).toBeVisible()
})

test('a review of a course that was refunded meanwhile opens the page without access', async () => {
  answer('createReview', problem(403, 'forbidden'))
  const { user } = open('/learn/c1', learner)
  await user.click(await screen.findByRole('radio', { name: '1' }))
  await user.type(screen.getByLabelText('Your review'), 'Late')
  await user.click(screen.getByRole('button', { name: 'Publish review' }))
  expect(await screen.findByRole('heading', { name: 'You have no access' })).toBeVisible()
  expect(screen.getByRole('link', { name: 'Open your library' })).toHaveAttribute('href', '/library')
  expect(screen.getByRole('banner')).toBeVisible()
})

test('a course that is not owned looks like an unknown one, and errors can be tried again', async () => {
  answer('getOwnedCourse', problem(404, 'not_found'))
  const { goTo } = open('/learn/c1', learner)
  expect(await screen.findByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
  answer('getOwnedCourse', problem(500, 'internal_error'))
  await goTo('/learn/c2')
  expect(await screen.findByText('The course did not load.')).toBeVisible()
  answer('getOwnedCourse', never)
  await goTo('/learn/c3')
  expect(await screen.findByText('Loading the course')).toBeInTheDocument()
})

test('a course without lessons does not crash', async () => {
  answer('getOwnedCourse', owned([], { lessons: [], progress: { completed_lessons: 0, total_lessons: 0 } }))
  open('/learn/c1', learner)
  await waitFor(() => expect(screen.getByText('This course has no lessons at the moment.')).toBeVisible())
})

test('the last lesson done finishes the course and leads back to the library', async () => {
  answer('getOwnedCourse', owned(['l1', 'l2']))
  answer('completeLesson', { completed_lessons: 3, total_lessons: 3 })
  const { user } = open('/learn/c1', learner)
  await user.click(await screen.findByRole('button', { name: 'Mark as done' }))
  expect(await screen.findByText('3 of 3 lessons done. You have finished this course.')).toBeVisible()
  expect(screen.getByRole('link', { name: 'Back to your library' })).toHaveAttribute('href', '/library')
})
