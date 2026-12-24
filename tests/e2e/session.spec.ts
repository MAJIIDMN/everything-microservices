import { expect, signIn, test } from './shop'

const isRefresh = (request: { url: () => string }) => request.url().endsWith('/v1/auth/refresh')

test('requests that fail together with an old token share one refresh', async ({ page, person }) => {
  await signIn(page, await person('Ada'))
  let refreshes = 0
  page.on('request', (request) => {
    if (isRefresh(request)) refreshes++
  })
  // The first page asks for the cart, the courses and more at once. Until the second refresh every
  // token is refused, as it is after its 15 minutes.
  let refused = 0
  await page.route('**/v1/**', async (route) => {
    if (!route.request().headers().authorization || refreshes > 1) return route.fallback()
    refused++
    await page.waitForTimeout(1100) // two tokens of the same second are equal
    await route.fulfill({
      status: 401,
      contentType: 'application/problem+json',
      json: {
        type: 'about:blank',
        title: 'Sign in',
        status: 401,
        code: 'unauthenticated',
        request_id: 'test',
      },
    })
  })
  await page.reload()
  await expect.poll(() => refreshes).toBe(2)
  await page.goto('/cart')
  await expect(page.getByText('Your cart is empty.')).toBeVisible()
  expect(refused).toBeGreaterThan(1)
  expect(refreshes).toBe(3) // one for each of the two loads, and one for all the refused requests
})

test('tabs that open together keep the session', async ({ page, context, person }) => {
  await signIn(page, await person('Ada'))
  const answers: number[] = []
  context.on('response', (response) => {
    if (isRefresh(response)) answers.push(response.status())
  })
  const tabs = await Promise.all(Array.from({ length: 5 }, () => context.newPage()))
  await Promise.all(tabs.map((tab) => tab.goto('/library')))
  for (const tab of tabs) await expect(tab.getByText('You do not own a course yet.')).toBeVisible()
  await page.reload()
  await expect(page.getByRole('button', { name: 'Account' })).toBeVisible()
  expect(new Set(answers)).toEqual(new Set([200]))
})

test('signing out ends the session in every tab', async ({ page, context, person }) => {
  await signIn(page, await person('Ada'))
  const other = await context.newPage()
  await other.goto('/library')
  await expect(other.getByText('You do not own a course yet.')).toBeVisible()

  await page.getByRole('button', { name: 'Account' }).click()
  await page.getByRole('button', { name: 'Sign out' }).click()
  await expect(page.getByRole('link', { name: 'Sign in' })).toBeVisible()
  await expect(other).toHaveURL('/login?next=%2Flibrary')
  await page.reload()
  await expect(page.getByRole('link', { name: 'Sign in' })).toBeVisible()
})

test('a private page asks for the login and comes back', async ({ page, person }) => {
  const learner = await person('Ada')
  await page.goto('/orders')
  await page.getByLabel('Email').fill(learner.email)
  await page.getByLabel('Password').fill('not the password')
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('alert')).toBeVisible()
  await page.getByLabel('Password').fill(learner.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page).toHaveURL('/orders')
  await expect(page.getByText('You have not ordered anything yet.')).toBeVisible()
})
