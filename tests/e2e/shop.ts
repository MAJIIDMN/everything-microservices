import { type APIRequestContext, test as base, expect, type Page } from '@playwright/test'
import type { components } from '../../web/src/api/schema'

export { expect }
export type Schemas = components['schemas']

const providerURL = process.env.PROVIDER_URL ?? 'http://127.0.0.1:18081'

/** A signed-in user who calls the API. */
export class Person {
  constructor(
    private readonly http: APIRequestContext,
    readonly name: string,
    readonly email: string,
    readonly password: string,
    private readonly token: string,
  ) {}

  send(method: string, path: string, data?: unknown, headers: Record<string, string> = {}) {
    return this.http.fetch(`/v1${path}`, {
      method,
      data,
      headers: { Authorization: `Bearer ${this.token}`, ...headers },
    })
  }

  /** For a call that has to work. */
  async call<Answer>(method: string, path: string, data?: unknown): Promise<Answer> {
    const response = await this.send(method, path, data)
    expect(response.ok(), `${method} ${path}: ${response.status()} ${await response.text()}`).toBe(true)
    return response.json()
  }

  /** For a call that has to fail. */
  async refused(method: string, path: string, data?: unknown): Promise<{ status: number; code: string }> {
    const response = await this.send(method, path, data)
    const { status, code } = await response.json()
    return { status, code }
  }

  /** Puts the course in the cart and makes an order of it. */
  async order(course: Schemas['InstructorCourse']): Promise<Schemas['Order']> {
    const cart = await this.call<Schemas['Cart']>('PUT', `/cart/items/${course.id}`)
    const key = { 'Idempotency-Key': crypto.randomUUID() }
    const response = await this.send('POST', '/orders', { expected_total: cart.total }, key)
    expect(response.status(), await response.text()).toBe(201)
    return response.json()
  }

  async pay(order: Schemas['Order'], token: string): Promise<Schemas['Payment']> {
    const path = `/orders/${order.id}/payment`
    const { payment } = await this.call<Schemas['Order']>('POST', path, { payment_token: token })
    if (!payment) throw new Error('a paid order without a payment')
    return payment
  }

  /** Waits until the order and its last payment are in these states. */
  async sees(order: Schemas['Order'], status: Schemas['OrderStatus'], payment: string, timeout = 15_000) {
    await expect
      .poll(
        async () => {
          const now = await this.call<Schemas['Order']>('GET', `/orders/${order.id}`)
          return `${now.status}, ${now.payment?.status}`
        },
        { timeout },
      )
      .toBe(`${status}, ${payment}`)
  }
}

/** A word that is in no other course, to search for. */
export const uniqueWord = () => `w${crypto.randomUUID().replaceAll('-', '')}`

export function draft(more: Partial<Schemas['CourseInput']> = {}): Schemas['CourseInput'] {
  return {
    title: `Knots for boats ${uniqueWord()}`,
    summary: 'Tie three knots that hold',
    description: 'Bring a **rope**.',
    category: 'design',
    level: 'beginner',
    price_minor: 4900,
    lessons: [
      { title: 'The bowline', body: 'A loop that does not slip.', duration_s: 300 },
      { title: 'The cleat hitch', body: 'Two turns and a lock.', duration_s: 240 },
    ],
    ...more,
  }
}

export async function signIn(page: Page, person: Person) {
  await page.goto('/login')
  await page.getByLabel('Email').fill(person.email)
  await page.getByLabel('Password').fill(person.password)
  await page.getByRole('button', { name: 'Sign in' }).click()
  await expect(page.getByRole('button', { name: 'Account' })).toBeVisible()
}

type Fixtures = {
  person: (name: string, role?: 'learner' | 'instructor') => Promise<Person>
  /** A course for sale and the instructor who wrote it. */
  course: () => Promise<{ course: Schemas['InstructorCourse']; instructor: Person }>
  /** What the payment provider knows about a payment. */
  charge: (payment: Schemas['Payment']) => Promise<{ status: string; amount_minor: number }>
}

export const test = base.extend<Fixtures>({
  // Every tab of every test fails on an error in the console, such as something that the content
  // security policy blocked. Answers with 4xx are fine: a guest gets one on each first page.
  context: async ({ context }, use) => {
    const errors: string[] = []
    context.on('weberror', (error) => errors.push(String(error.error())))
    context.on('console', (message) => {
      if (message.type() === 'error' && !/server responded with a status of 4\d\d/.test(message.text())) {
        errors.push(message.text())
      }
    })
    await use(context)
    expect(errors, 'errors in the console').toEqual([])
  },
  person: async ({ request }, use) => {
    await use(async (display_name, role = 'learner') => {
      const email = `${crypto.randomUUID()}@example.com`
      const password = crypto.randomUUID()
      const response = await request.post('/v1/auth/register', {
        data: { email, password, display_name, role },
      })
      expect(response.status(), await response.text()).toBe(201)
      const { access_token } = await response.json()
      return new Person(request, display_name, email, password, access_token)
    })
  },
  course: async ({ person }, use) => {
    await use(async () => {
      const instructor = await person('Noor', 'instructor')
      const { id } = await instructor.call<Schemas['InstructorCourse']>(
        'POST',
        '/instructor/courses',
        draft(),
      )
      return { course: await instructor.call('POST', `/instructor/courses/${id}/publish`), instructor }
    })
  },
  charge: async ({ request }, use) => {
    await use(async (payment) => {
      const response = await request.get(`${providerURL}/charges?reference=${payment.id}`)
      expect(response.status()).toBe(200)
      return response.json()
    })
  },
})
