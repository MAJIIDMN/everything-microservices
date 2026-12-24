import { expect, test } from 'vitest'
import { card, categories, learner, list } from '../test/data'
import { open, screen } from '../test/render'
import { answer, problem } from '../test/server'

test('the first page leads to categories, new courses and popular ones', async () => {
  answer('listCategories', categories)
  answer('listCourses', list(card('Newest')))
  answer('getRecommendations', { strategy: 'popular', items: [card('Best seller')] })
  open('/')
  expect(await screen.findByRole('link', { name: 'Design' })).toHaveAttribute(
    'href',
    '/courses?category=design',
  )
  expect(await screen.findByRole('link', { name: 'Newest' })).toBeVisible()
  expect(await screen.findByRole('link', { name: 'Best seller' })).toBeVisible()
  expect(screen.getByRole('heading', { name: 'Popular courses' })).toBeVisible()
})

test('recommendations for a learner are asked for with the session', async () => {
  answer('listCategories', categories)
  answer('listCourses', list())
  const calls = answer('getRecommendations', { strategy: 'bought_together', items: [card('Next one')] })
  open('/', learner)
  expect(await screen.findByRole('heading', { name: 'Goes with your courses' })).toBeVisible()
  expect(calls).toHaveLength(1) // not once as a guest and once more after the refresh
  expect(calls[0]?.headers.get('Authorization')).toBe('Bearer token-u1')
})

test('one part that fails leaves the others', async () => {
  answer('listCategories', problem(500, 'internal_error'))
  answer('listCourses', list(card('Newest')))
  answer('getRecommendations', problem(500, 'internal_error'))
  open('/')
  expect(await screen.findByRole('link', { name: 'Newest' })).toBeVisible()
  expect(await screen.findByText('The categories did not load.')).toBeVisible()
})
