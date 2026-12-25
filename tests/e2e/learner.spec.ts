import { expect, type Schemas, signIn, test } from './shop'

test('J1 a visitor registers, finds a course, buys, studies and reviews it', async ({
  page,
  course,
  request,
}) => {
  const { course: knots } = await course()
  await page.goto('/')
  await page.getByRole('link', { name: 'Sign in' }).click()
  await page.getByRole('link', { name: 'Create an account' }).click()
  await page.getByLabel('Name').fill('Ada')
  await page.getByLabel('Email').fill(`${crypto.randomUUID()}@example.com`)
  await page.getByLabel('Password').fill(crypto.randomUUID())
  await page.getByRole('button', { name: 'Create account' }).click()
  await expect(page.getByRole('button', { name: 'Account' })).toBeVisible()
  // The focus moves to a new page when it appears, so typing has to wait for that.
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Written courses')

  await page.getByRole('searchbox').fill(knots.title)
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  await expect(page.getByRole('heading', { level: 1 })).toContainText(knots.title) // the first page lists it too
  await page.getByRole('link', { name: knots.title }).click()
  await page.getByRole('button', { name: 'Add to cart' }).click()
  await page.getByRole('link', { name: 'Go to your cart' }).click()
  await page.getByRole('button', { name: 'Check out' }).click()
  await page.getByRole('radio', { name: 'Card that works' }).check()
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await page.getByRole('link', { name: 'Start learning' }).click()

  await expect(page.getByRole('heading', { name: 'The bowline' })).toBeVisible()
  await page.getByRole('button', { name: 'Mark as done' }).click()
  await expect(page.getByText('1 of 2 lessons done')).toBeVisible()
  await page.reload()
  await expect(page.getByRole('heading', { name: 'The cleat hitch' })).toBeVisible()

  await page.getByRole('radio', { name: '4' }).check()
  await page.getByLabel('Your review').fill('My boat stayed where it was')
  await page.getByRole('button', { name: 'Publish review' }).click()
  await expect(page.getByRole('heading', { name: 'Your review' })).toBeVisible()
  const rating = async () => (await (await request.get(`/v1/courses/${knots.slug}`)).json()).rating
  await expect.poll(rating, { timeout: 5000 }).toEqual({ average: 4, count: 1 })
  await page.goto(`/courses/${knots.slug}`)
  await expect(page.getByText('My boat stayed where it was')).toBeVisible()

  await page.getByRole('button', { name: 'Account' }).click()
  await page.getByRole('link', { name: 'Orders' }).click()
  await expect(page.getByText('Completed')).toBeVisible()
  await page.getByRole('button', { name: 'Account' }).click()
  await page.getByRole('link', { name: 'Library' }).click()
  await expect(page.getByRole('heading', { name: 'Library' })).toBeVisible()
  await expect(page.getByRole('link', { name: knots.title })).toBeVisible()
})

test('J2 a declined card can be replaced by another one', async ({ page, person, course, charge }) => {
  const learner = await person('Ada')
  const order = await learner.order((await course()).course)
  await signIn(page, learner)
  await page.goto(`/orders/${order.id}/pay`)
  await page.getByRole('radio', { name: 'Card that the bank declines' }).check()
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await expect(page.getByText('Your card was declined. Nothing was charged.')).toBeVisible()
  const { payment: declined } = await learner.call<Schemas['Order']>('GET', `/orders/${order.id}`)

  await page.getByRole('radio', { name: 'Card that works' }).check()
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await expect(page.getByText('This course is yours.')).toBeVisible()
  const { payment: captured } = await learner.call<Schemas['Order']>('GET', `/orders/${order.id}`)
  if (!declined || !captured) throw new Error('a payment is missing')
  expect(await charge(declined)).toMatchObject({ status: 'failed' })
  expect(await charge(captured)).toMatchObject({ status: 'captured', amount_minor: 4900 })
})

test('J3 a payment whose confirmation got lost is found by asking the provider', async ({
  page,
  person,
  course,
}) => {
  test.slow() // the stage waits before it asks
  const learner = await person('Ada')
  const order = await learner.order((await course()).course)
  await signIn(page, learner)
  await page.goto(`/orders/${order.id}/pay`)
  await page.getByRole('radio', { name: /confirmation gets lost/ }).check()
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await expect(page.getByText('Processing your payment')).toBeVisible()
  await page.reload()
  await expect(page.getByText('Processing your payment')).toBeVisible()
  await expect(page.getByText('This course is yours.')).toBeVisible({ timeout: 40_000 })
})

test('J4 the same checkout ten times at once makes one order', async ({ person, course }) => {
  const learner = await person('Ada')
  const cart = await learner.call<Schemas['Cart']>('PUT', `/cart/items/${(await course()).course.id}`)
  const key = { 'Idempotency-Key': crypto.randomUUID() }
  const answers = await Promise.all(
    Array.from({ length: 10 }, () => learner.send('POST', '/orders', { expected_total: cart.total }, key)),
  )
  expect(answers.map((answer) => answer.status())).toEqual(Array(10).fill(201))
  const orders = await Promise.all(answers.map((answer) => answer.json()))
  expect(new Set(orders.map((order) => order.id)).size).toBe(1)
  expect((await learner.call<{ items: unknown[] }>('GET', '/orders')).items).toHaveLength(1)
})

test('J5 a payment that arrives after the order expired is paid back', async ({
  page,
  person,
  course,
  charge,
}) => {
  test.setTimeout(90_000)
  const learner = await person('Ada')
  await signIn(page, learner)
  const order = await learner.order((await course()).course)
  const ordered = Date.now() // the clock of the stage may differ
  const timeToPay = Date.parse(order.expires_at ?? '') - Date.parse(order.created_at)
  expect(
    timeToPay,
    'the stage has to give 60 seconds or less to pay, or this test waits for ever',
  ).toBeLessThan(60_001)
  await page.goto(`/orders/${order.id}/pay`)
  await page.getByRole('radio', { name: /slow bank/ }).check()
  // The slow bank needs 8 seconds, so the order expires in the middle of them.
  await page.waitForTimeout(timeToPay - (Date.now() - ordered) - 4000)
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await expect(page.getByText('This order expired while your payment was running.')).toBeVisible()
  await learner.sees(order, 'cancelled', 'refunded')
  await page.reload()
  await expect(page.getByText('This order expired before your payment arrived.')).toBeVisible()
  const { payment } = await learner.call<Schemas['Order']>('GET', `/orders/${order.id}`)
  if (!payment) throw new Error('the payment is missing')
  expect(await charge(payment)).toMatchObject({ status: 'refunded' })
  expect((await learner.call<{ items: unknown[] }>('GET', '/library')).items).toEqual([])
})

test('J6 a refund within 14 days takes the course back', async ({ page, person, course, charge }) => {
  const learner = await person('Ada')
  const { course: knots } = await course()
  const order = await learner.order(knots)
  const payment = await learner.pay(order, 'tok_ok')
  await learner.sees(order, 'completed', 'captured')
  await signIn(page, learner)
  await page.goto(`/learn/${knots.id}`)
  await expect(page.getByRole('heading', { name: 'The bowline' })).toBeVisible()

  await page.goto(`/orders/${order.id}`)
  await page.getByText('Ask for a refund').click()
  await page.getByLabel('Reason').fill('I sold the boat')
  await page.getByRole('button', { name: 'Send the request' }).click()
  await expect(page.getByRole('status').getByText('Refunded')).toBeVisible()
  expect(await charge(payment)).toMatchObject({ status: 'refunded' })

  await page.goto(`/learn/${knots.id}`)
  await expect(page.getByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
  await page.goto('/library')
  await expect(page.getByText('You do not own a course yet.')).toBeVisible()
})

test('J9 the order of somebody else does not exist', async ({ page, person, course }) => {
  const [owner, other] = [await person('Ada'), await person('Lin')]
  const order = await owner.order((await course()).course)
  for (const [method, path, data] of [
    ['GET', '', undefined],
    ['POST', '/payment', { payment_token: 'tok_ok' }],
    ['POST', '/cancel', undefined],
    ['POST', '/refund', { reason: 'Mine now' }],
  ] as const) {
    expect(await other.refused(method, `/orders/${order.id}${path}`, data)).toEqual({
      status: 404,
      code: 'not_found',
    })
  }
  await signIn(page, other)
  for (const path of [`/orders/${order.id}`, `/orders/${order.id}/pay`]) {
    await page.goto(path)
    await expect(page.getByRole('heading', { name: 'There is nothing at this address' })).toBeVisible()
  }
  await owner.sees(order, 'pending_payment', 'undefined')
})

test('J10 a course that is withdrawn during the payment is paid back', async ({
  page,
  person,
  course,
  charge,
}) => {
  const learner = await person('Ada')
  const { course: knots, instructor } = await course()
  const order = await learner.order(knots)
  await signIn(page, learner)
  await page.goto(`/orders/${order.id}/pay`)
  await page.getByRole('radio', { name: /slow bank/ }).check()
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await expect(page.getByText('Processing your payment')).toBeVisible()
  await instructor.call('POST', `/instructor/courses/${knots.id}/withdraw`)

  await expect(page.getByText('This order was refunded.')).toBeVisible({ timeout: 20_000 })
  await learner.sees(order, 'refunded', 'refunded')
  const { payment } = await learner.call<Schemas['Order']>('GET', `/orders/${order.id}`)
  if (!payment) throw new Error('the payment is missing')
  expect(await charge(payment)).toMatchObject({ status: 'refunded' })
  expect((await learner.call<{ items: unknown[] }>('GET', '/library')).items).toEqual([])
})

test('J11 a learner filters, changes the cart, cancels the order and buys after all', async ({
  page,
  person,
  course,
}) => {
  const { course: knots } = await course()
  const { course: ropes } = await course()
  const learner = await person('Ada')
  await signIn(page, learner)
  for (const title of [knots.title, ropes.title]) {
    await page.getByRole('searchbox').fill(title)
    await page.getByRole('button', { name: 'Search', exact: true }).click()
    await expect(page.getByRole('heading', { level: 1 })).toContainText(title)
    await page.getByLabel('Level').selectOption('advanced')
    await expect(page.getByText('No course matches this search.')).toBeVisible()
    await page.getByLabel('Level').selectOption('beginner')
    await page.getByLabel('Category').selectOption('Design')
    await expect(page).toHaveURL(/level=beginner&category=design/)
    await page.getByRole('link', { name: title }).click()
    await page.getByRole('button', { name: 'Add to cart' }).press('Enter')
    // The button is gone, and the next Tab leads on from its place.
    await expect(page.getByRole('link', { name: 'Go to your cart' })).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(page.getByRole('link', { name: 'Go to your cart' })).toBeFocused()
  }
  await page.keyboard.press('Enter')
  await page.getByRole('button', { name: `Remove ${knots.title}` }).click()
  await expect(page.getByRole('link', { name: /^Cart.*1 course/ })).toBeVisible()
  await page.getByRole('button', { name: 'Check out' }).click()
  await expect(page.getByRole('button', { name: 'Pay $49.00' })).toBeVisible()

  await page.goto('/orders')
  await page.getByRole('link', { name: ropes.title }).click()
  await page.getByRole('button', { name: 'Cancel order' }).click()
  await expect(page.getByText('Cancelled')).toBeVisible()
  await page.getByRole('button', { name: 'Put back into your cart' }).click()
  await page.getByRole('button', { name: 'Check out' }).click()
  await page.getByRole('button', { name: 'Pay $49.00' }).click()
  await expect(page.getByText('This course is yours.')).toBeVisible()
  const { items } = await learner.call<{ items: Schemas['Order'][] }>('GET', '/orders')
  expect(items.map((order) => order.status)).toEqual(['completed', 'cancelled'])
})
