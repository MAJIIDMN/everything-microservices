import { beforeEach, expect, test, vi } from 'vitest'
import { answer, problem, server } from '../test/server'
import type { Schemas } from './client'

const user = { id: 'u1', email: 'ada@example.com', display_name: 'Ada', role: 'learner' as const }
const session = (token: string, expires_in = 900): Schemas['Session'] => ({
  access_token: token,
  expires_in,
  user,
})
const cart: Schemas['Cart'] = { items: [], total: { amount_minor: 0, currency: 'USD' } }

/** Every copy of the module is one tab. They share the locks and the broadcast channel. */
async function openTab() {
  vi.resetModules()
  const { getSession, renew, shareSession } = await import('./session')
  const { api } = await import('./client')
  return { getSession, renew, shareSession, cart: () => api.GET('/v1/cart') }
}

/** getCart accepts this token only. */
const cartFor = (valid: string) =>
  answer('getCart', (request) =>
    request.headers.get('Authorization') === `Bearer ${valid}` ? cart : problem(401, 'unauthenticated'),
  )

beforeEach(async () => {
  ;(await openTab()).shareSession(null)
})

test('parallel 401 answers cause one refresh, and every request is repeated', async () => {
  const tab = await openTab()
  tab.shareSession(session('old'))
  const refreshes = answer('refresh', session('new'))
  const calls = cartFor('new')
  const answers = await Promise.all([tab.cart(), tab.cart(), tab.cart()])
  expect(answers.map((a) => a.data)).toEqual([cart, cart, cart])
  expect(refreshes).toHaveLength(1)
  expect(calls).toHaveLength(6)
})

test('two tabs share one refresh', async () => {
  const [one, two] = [await openTab(), await openTab()]
  one.shareSession(session('old'))
  await vi.waitFor(() => expect(two.getSession()?.access_token).toBe('old'))
  const refreshes = answer('refresh', async () => {
    await new Promise((done) => setTimeout(done, 50))
    return session('new')
  })
  cartFor('new')
  const answers = await Promise.all([one.cart(), two.cart(), one.cart(), two.cart()])
  expect(answers.map((a) => a.response.status)).toEqual([200, 200, 200, 200])
  expect(refreshes).toHaveLength(1)
})

test('a tab refreshes itself when the tab before it failed', async () => {
  const [one, two] = [await openTab(), await openTab()]
  let attempts = 0
  answer('refresh', async () => {
    await new Promise((done) => setTimeout(done, 20))
    return ++attempts === 1 ? problem(503, 'service_unavailable') : session('new')
  })
  const [first, second] = await Promise.allSettled([one.renew(), two.renew()])
  expect([first.status, second.status].sort()).toEqual(['fulfilled', 'rejected'])
  await vi.waitFor(() => expect(one.getSession()?.access_token).toBe('new'))
})

test('a refused refresh ends the session in every tab', async () => {
  const [one, two] = [await openTab(), await openTab()]
  one.shareSession(session('old'))
  await vi.waitFor(() => expect(two.getSession()).toBeTruthy())
  answer('refresh', problem(401, 'unauthenticated'))
  const calls = cartFor('none')
  expect((await one.cart()).response.status).toBe(401)
  expect(calls).toHaveLength(1)
  expect(one.getSession()).toBeNull()
  await vi.waitFor(() => expect(two.getSession()).toBeNull())
})

test('a guest who gets a 401 does not refresh', async () => {
  const tab = await openTab()
  tab.shareSession(null)
  cartFor('none')
  expect((await tab.cart()).response.status).toBe(401) // a refresh would be an unhandled request
})

test('a request is not repeated in the name of somebody else', async () => {
  const tab = await openTab()
  tab.shareSession(session('old'))
  // While the request was on its way, another account signed in, in this tab or in another one.
  const calls = answer('getCart', () => {
    tab.shareSession({ ...session('of Grace'), user: { ...user, id: 'u2' } })
    return problem(401, 'unauthenticated')
  })
  expect((await tab.cart()).response.status).toBe(401)
  expect(calls).toHaveLength(1)
})

test('an expired token is replaced before the request, because public answers do not refuse it', async () => {
  const tab = await openTab()
  tab.shareSession(session('old', -1))
  answer('refresh', session('new'))
  const calls = cartFor('new')
  await tab.cart()
  expect(calls).toHaveLength(1)
})

test('a request with a body can be repeated', async () => {
  const tab = await openTab()
  tab.shareSession(session('old'))
  answer('refresh', session('new'))
  const bodies: unknown[] = []
  answer('refundOrder', async (request) => {
    bodies.push(await request.json())
    return problem(
      bodies.length === 1 ? 401 : 409,
      bodies.length === 1 ? 'unauthenticated' : 'refund_not_allowed',
    )
  })
  const { api } = await import('./client')
  await api.POST('/v1/orders/{order_id}/refund', {
    params: { path: { order_id: 'o1' } },
    body: { reason: 'x' },
  })
  expect(bodies).toEqual([{ reason: 'x' }, { reason: 'x' }])
  server.resetHandlers()
})
