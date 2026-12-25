import { beforeEach, expect, test } from 'vitest'
import { shareSession } from '../api/session'
import { categories, course, learner, list, session } from '../test/data'
import { open, screen, waitFor } from '../test/render'
import { answer, problem } from '../test/server'

// In the account menu, which jsdom never shows because it has no popovers.
const signOutButton = { name: 'Sign out', hidden: true }

beforeEach(() => {
  answer('listCategories', categories)
  answer('listCourses', list())
  answer('getRecommendations', { strategy: 'popular', items: [] })
  answer('getCart', { items: [], total: { amount_minor: 0, currency: 'USD' } })
  answer('getLibrary', list())
})

test('after signing in the page that asked opens', async () => {
  answer('listOrders', list())
  const calls = answer('login', session())
  const { user, at } = open('/orders?from=mail')
  await user.type(await screen.findByLabelText('Email'), 'ada@example.com')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery')
  await user.click(screen.getByRole('button', { name: 'Sign in' }))
  await waitFor(() => expect(at()).toBe('/orders?from=mail'))
  expect(await calls[0]?.json()).toEqual({ email: 'ada@example.com', password: 'correct horse battery' })
})

test.each([
  'https://evil.example/',
  '//evil.example',
  '//',
  '/\\evil.example',
  '/.//evil.example',
  'javascript:alert(1)',
])('a return path to %s is ignored', async (next) => {
  answer('login', session())
  const { user, at } = open(`/login?next=${encodeURIComponent(next)}`)
  await user.type(await screen.findByLabelText('Email'), 'ada@example.com')
  await user.type(screen.getByLabelText('Password'), 'x{Enter}')
  await waitFor(() => expect(at()).toBe('/'))
})

test('wrong credentials are said on the form', async () => {
  answer('login', problem(401, 'invalid_credentials'))
  const { user } = open('/login')
  await user.type(await screen.findByLabelText('Email'), 'ada@example.com')
  await user.type(screen.getByLabelText('Password'), 'wrong{Enter}')
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'This email and password do not belong together.',
  )
})

test('too many attempts name the time to wait', async () => {
  answer('login', problem(429, 'rate_limited', {}, { 'Retry-After': '240' }))
  const { user } = open('/login')
  await user.type(await screen.findByLabelText('Email'), 'ada@example.com')
  await user.type(screen.getByLabelText('Password'), 'wrong{Enter}')
  expect(await screen.findByRole('alert')).toHaveTextContent('Too many attempts. Try again in 4 minutes.')
})

test('the form checks the limits of the contract before it sends anything', async () => {
  const { user } = open('/register')
  await user.click(await screen.findByRole('button', { name: 'Create account' }))
  expect(screen.getByLabelText('Name')).toHaveAccessibleDescription('Enter your name.')
  expect(screen.getByLabelText('Name')).toHaveFocus()
  expect(screen.getByLabelText('Email')).toHaveAccessibleDescription(
    'Enter an email address, such as you@example.com.',
  )
  await user.type(screen.getByLabelText('Password'), 'too short')
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  expect(screen.getByLabelText('Password')).toHaveAccessibleDescription(/at least 12 characters/)
})

test('a new account is a learner, and a taken email is said on its field', async () => {
  const calls = answer('register', problem(409, 'email_taken'))
  const { user, at } = open('/register?next=%2Fcart')
  await user.type(await screen.findByLabelText('Name'), 'Ada')
  await user.type(screen.getByLabelText('Email'), 'ada@example.com')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery{Enter}')
  await waitFor(() =>
    expect(screen.getByLabelText('Email')).toHaveAccessibleDescription(
      'This email has an account already. Sign in instead.',
    ),
  )
  expect(await calls[0]?.json()).toMatchObject({ role: 'learner', display_name: 'Ada' })
  answer('register', session())
  await user.click(screen.getByRole('button', { name: 'Create account' }))
  await waitFor(() => expect(at()).toBe('/cart'))
})

test('fields that only the server refuses are marked', async () => {
  answer(
    'register',
    problem(422, 'validation_failed', { errors: [{ field: 'email', code: 'invalid_format' }] }),
  )
  const { user } = open('/register')
  await user.type(await screen.findByLabelText('Name'), 'Ada')
  await user.type(screen.getByLabelText('Email'), 'adä@example.com')
  await user.type(screen.getByLabelText('Password'), 'correct horse battery{Enter}')
  await waitFor(() =>
    expect(screen.getByLabelText('Email')).toHaveAccessibleDescription(/Enter an email address/),
  )
})

test('signing out forgets the learner and leaves private pages', async () => {
  answer('listOrders', list())
  const out = answer('logout', new Response(null, { status: 204 }))
  const { user, at, client } = open('/orders', learner)
  await user.click(await screen.findByRole('button', signOutButton))
  await waitFor(() => expect(at()).toBe('/'))
  expect(out).toHaveLength(1)
  expect(client.getQueryData(['getCart'])).toBeUndefined()
  expect(screen.getByRole('link', { name: 'Sign in' })).toBeVisible()
})

test('a session that ends elsewhere leads to the login with the way back', async () => {
  answer('listOrders', list())
  const { at } = open('/orders', learner)
  await screen.findByRole('button', signOutButton)
  shareSession(null)
  await waitFor(() => expect(at()).toBe('/login?next=%2Forders'))
})

test('when nobody can tell whether there is a session, a private page offers another try', async () => {
  answer('getCourse', course())
  const { user } = open('/orders')
  answer('refresh', problem(503, 'service_unavailable'))
  const retry = await screen.findByRole('button', { name: 'Try again' })
  answer('refresh', session())
  answer('listOrders', list())
  await user.click(retry)
  expect(await screen.findByRole('heading', { name: 'Orders' })).toBeVisible()
})

test.each([
  ['just before', 'opens', 'shares'],
  ['just after', 'shares', 'opens'],
])('what the learner opens %s the session arrives stays open', async (_, ...steps) => {
  const { at, goTo } = open('/register')
  await screen.findByRole('button', { name: 'Create account' })
  for (const step of steps) {
    if (step === 'opens') goTo('/courses?q=knots')
    else shareSession(session())
  }
  await screen.findByRole('button', { name: 'Account' })
  await waitFor(() => expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('knots'))
  expect(at()).toBe('/courses?q=knots')
})
