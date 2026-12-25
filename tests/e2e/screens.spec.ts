import AxeBuilder from '@axe-core/playwright'
import { expect, signIn, test } from './shop'

for (const colorScheme of ['light', 'dark'] as const) {
  for (const width of [360, 1280]) {
    test.describe(`${colorScheme}, ${width} px`, () => {
      test.use({ colorScheme, viewport: { width, height: 800 } })

      test('every screen is accessible and fits', async ({ page, person, course }) => {
        test.slow() // twenty screens
        const { course: knots } = await course()
        const { course: ropes } = await course()
        const learner = await person('Ada')
        const visit = async (path: string, text: string | RegExp) => {
          await page.goto(path)
          await check(path, text)
        }
        const check = async (screen: string, text: string | RegExp) => {
          await expect(page.getByRole('main').getByText(text).first(), screen).toBeVisible()
          const { violations } = await new AxeBuilder({ page }).analyze()
          const found = violations.map(
            ({ id, nodes }) => `${id}: ${nodes.map((node) => node.target).join(', ')}`,
          )
          expect.soft(found, screen).toEqual([])
          const tooWide = await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)
          expect.soft(tooWide, `${screen} is too wide`).toBeLessThanOrEqual(0)
          const search = await page.getByRole('button', { name: 'Search', exact: true }).boundingBox()
          expect.soft(search?.height, 'the word on the button has one line').toBeLessThan(50)
        }

        await visit('/', 'New courses')
        await visit(`/courses?q=${knots.title.split(' ').at(-1)}`, knots.title)
        await visit('/courses?q=nothing-has-this-name', /No course/)
        await visit(`/courses/${knots.slug}`, 'The bowline')
        await visit('/courses/not-a-course', 'There is nothing at this address')
        await visit('/login', 'Create an account')
        await page.getByRole('button', { name: 'Sign in' }).click()
        await check('/login with mistakes', 'Sign in')
        await visit('/register', 'Create account')

        await signIn(page, learner)
        await visit('/cart', 'Your cart is empty.')
        await visit('/orders', 'You have not ordered anything yet.')
        await visit('/library', 'You do not own a course yet.')
        await learner.call('PUT', `/cart/items/${knots.id}`)
        await visit('/cart', knots.title)
        await page.getByRole('button', { name: 'Account' }).click()
        await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible()
        await check('the account menu', knots.title)

        const unpaid = await learner.order(ropes)
        await visit(`/orders/${unpaid.id}/pay`, 'Choose a test card. No money moves.')
        await visit(`/orders/${unpaid.id}`, 'Waiting for payment')
        const other = await person('Lin')
        const paid = await other.order(knots)
        await other.pay(paid, 'tok_ok')
        await other.sees(paid, 'completed', 'captured')
        await page.getByRole('button', { name: 'Account' }).click()
        await page.getByRole('button', { name: 'Sign out' }).click()
        // Opening the next page at once would cut off the sign out.
        await expect(page.getByRole('link', { name: 'Sign in' })).toBeVisible()
        await signIn(page, other)
        await visit(`/orders/${paid.id}/pay`, 'This course is yours.')
        await visit('/orders', 'Completed')
        await visit('/library', knots.title)
        await visit(`/learn/${knots.id}`, 'The bowline')
        await page.getByRole('button', { name: 'Mark as done' }).click()
        await page.getByRole('button', { name: 'Publish review' }).click()
        await check(
          'a lesson that is done and a review with mistakes',
          'Choose a rating and write a few words.',
        )
        await page.goto(`/orders/${paid.id}`)
        await page.getByText('Ask for a refund').click()
        await check('the refund form', 'The refund covers the whole order.')
      })
    })
  }
}

test('the choice of a theme stays after a reload', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' })
  await page.goto('/')
  const background = () => page.evaluate(() => getComputedStyle(document.body).backgroundColor)
  const light = await background()
  await page.getByRole('button', { name: 'Dark theme' }).click()
  const dark = await background()
  expect(dark).not.toBe(light)
  await page.reload()
  expect(await background()).toBe(dark)
})

test('a course can be found, opened and left with the keyboard alone', async ({ page, course }) => {
  const { course: knots } = await course()
  await page.goto('/')
  const skip = page.getByRole('link', { name: 'Skip to content' })
  await expect(skip).toBeAttached() // the page may load before React has drawn it
  await page.keyboard.press('Tab')
  await expect(skip).toBeFocused()
  await page.getByRole('searchbox').focus()
  await page.keyboard.type(knots.title)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('heading', { level: 1 })).toContainText(knots.title) // the first page lists it too
  const link = page.getByRole('link', { name: knots.title })
  await expect(link).toBeVisible()
  await link.focus()
  await page.keyboard.press('Enter')
  await expect(page.getByRole('heading', { name: knots.title, level: 1, exact: true })).toBeVisible()
  await expect(page.getByRole('main')).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(page.getByRole('main').getByRole('link').first()).toBeFocused()
})

test('pages allow only their own scripts', async ({ request }) => {
  const { 'content-security-policy': policy, 'x-content-type-options': type } = (
    await request.get('/')
  ).headers()
  expect(policy).toContain("default-src 'none'")
  expect(policy).not.toContain('unsafe')
  expect(type).toBe('nosniff')
})

test('a page that nobody has opened yet still opens without a network', async ({ page, context }) => {
  const file = page.waitForResponse(/\/assets\/sign-in-.*\.js/) // it follows the first page
  await page.goto('/')
  await (await file).finished()
  const signIn = page.getByRole('link', { name: 'Sign in' })
  await expect(signIn).toBeVisible()
  await expect(page.getByText('Loading')).toHaveCount(0)
  await context.setOffline(true)
  await signIn.click()
  await expect(page.getByRole('heading', { level: 1, name: 'Sign in' })).toBeVisible()
  await expect(page.getByText('You are offline.')).toBeVisible()
})
