import { waitFor, within } from '@testing-library/react'
import { beforeEach, expect, test } from 'vitest'
import { card, categories, list, usd } from '../test/data'
import { open, screen } from '../test/render'
import { answer, never, problem } from '../test/server'

const query = (request?: Request) => Object.fromEntries(new URL(request?.url ?? 'http://none').searchParams)

beforeEach(() => {
  answer('listCategories', categories)
})

test('while the courses load there is a placeholder', async () => {
  answer('listCourses', never)
  open('/courses')
  expect(await screen.findByText('Loading courses')).toBeInTheDocument()
})

test('a course shows what it is about, its level, its price and its rating', async () => {
  answer(
    'listCourses',
    list(card('Go basics', { price: usd(4950), rating: { average: 4.5, count: 2 } }), card('Light')),
  )
  open('/courses')
  const row = within(await screen.findByRole('article', { name: 'Go basics' }))
  expect(row.getByRole('link', { name: 'Go basics' })).toHaveAttribute('href', '/courses/go-basics')
  expect(row.getByText('$49.50')).toBeVisible()
  expect(row.getByText('Beginner')).toBeVisible()
  expect(await row.findByText(/Programming/)).toBeVisible()
  expect(row.getByText('4.5 of 5, 2 reviews')).toBeVisible()
  expect(within(screen.getByRole('article', { name: 'Light' })).getByText('No reviews yet')).toBeVisible()
})

test('without a match there is a way back to all courses', async () => {
  answer('listCourses', list())
  const { user, at } = open('/courses?q=zebra&level=advanced')
  expect(await screen.findByText('No course matches this search.')).toBeVisible()
  await user.click(screen.getByRole('link', { name: 'Show all courses' }))
  expect(at()).toBe('/courses')
})

test('an error says what failed, with the request id and another try', async () => {
  answer('listCourses', problem(500, 'internal_error', { request_id: 'req-42' }))
  const { user } = open('/courses')
  expect(await screen.findByText('The courses did not load.')).toBeVisible()
  expect(screen.getByText(/req-42/)).toBeVisible()
  answer('listCourses', list(card('Go basics')))
  await user.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('link', { name: 'Go basics' })).toBeVisible()
})

test('filters live in the address, so they survive a reload', async () => {
  const calls = answer('listCourses', list(card('Go basics')))
  const { user, at } = open('/courses?q=go')
  await user.selectOptions(await screen.findByLabelText('Level'), 'Advanced')
  await user.selectOptions(screen.getByLabelText('Price'), 'Up to $50')
  await user.selectOptions(
    await screen.findByLabelText('Category'),
    await screen.findByRole('option', { name: 'Design' }),
  )
  await user.selectOptions(screen.getByLabelText('Sort by'), 'Lowest price')
  const address = at()
  await waitFor(() =>
    expect(query(calls.at(-1))).toEqual({
      q: 'go',
      level: 'advanced',
      max_price_minor: '5000',
      category: 'design',
      sort: 'price_asc',
    }),
  )
  document.body.replaceChildren()
  const again = answer('listCourses', list(card('Go basics')))
  open(address)
  expect(await screen.findByLabelText('Level')).toHaveValue('advanced')
  expect(screen.getByLabelText('Price')).toHaveValue('5000')
  expect(screen.getByLabelText('Sort by')).toHaveValue('price_asc')
  await waitFor(() => expect(query(again.at(-1))).toEqual(query(calls.at(-1))))
})

test('a search sorts by relevance, and a broken filter in the address is ignored', async () => {
  const calls = answer('listCourses', list())
  open('/courses?q=go&level=wizard&max_price_minor=cheap&sort=luck')
  await screen.findByText('No course matches this search.')
  expect(query(calls[0])).toEqual({ q: 'go', sort: 'relevance' })
})

test('more courses are added to the list', async () => {
  const calls = answer('listCourses', (request) =>
    query(request).cursor ? list(card('Second')) : { items: [card('First')], next_cursor: 'page-2' },
  )
  const { user } = open('/courses')
  await user.click(await screen.findByRole('button', { name: 'Show more courses' }))
  expect(await screen.findByRole('link', { name: 'Second' })).toBeVisible()
  expect(screen.getByRole('link', { name: 'First' })).toBeVisible()
  expect(screen.queryByRole('button', { name: 'Show more courses' })).toBeNull()
  expect(query(calls[1]).cursor).toBe('page-2')
})

test('the search in the header opens the list', async () => {
  answer('listCourses', list())
  const { user, at } = open('/courses?level=advanced')
  await user.type(screen.getByRole('searchbox', { name: 'Search courses' }), 'light & shade{Enter}')
  expect(at()).toBe('/courses?q=light+%26+shade')
})

test('a screen reader hears how many courses a filter leaves', async () => {
  answer('listCourses', { items: [card('Go basics'), card('Light')], next_cursor: 'next' })
  const { user } = open('/courses')
  const text = await screen.findByText('The first 2 courses')
  const status = text.closest('[role=status]')
  expect(status).not.toBeNull()
  answer('listCourses', list(card('Go basics')))
  await user.selectOptions(screen.getByLabelText('Level'), 'Advanced')
  await waitFor(() => expect(status).toHaveTextContent(/^1 course$/))
  answer('listCourses', list())
  await user.selectOptions(screen.getByLabelText('Level'), 'Beginner')
  await waitFor(() => expect(status).toHaveTextContent('No course matches this search.'))
})
