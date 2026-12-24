import type { Schemas } from '../api/client'

export const usd = (amount_minor: number): Schemas['Money'] => ({ amount_minor, currency: 'USD' })

export const card = (title: string, more: Partial<Schemas['CourseCard']> = {}): Schemas['CourseCard'] => ({
  id: `id-${title}`,
  slug: title.toLowerCase().replaceAll(' ', '-'),
  title,
  summary: `About ${title}`,
  category: 'programming',
  level: 'beginner',
  price: usd(4900),
  rating: { average: null, count: 0 },
  instructor_name: 'Grace',
  ...more,
})

export const course = (more: Partial<Schemas['Course']> = {}): Schemas['Course'] => ({
  ...card('Go basics'),
  description: 'You write **small** programs.',
  lessons: [
    { id: 'l1', position: 1, title: 'Values', duration_s: 300 },
    { id: 'l2', position: 2, title: 'Functions', duration_s: 600 },
  ],
  published_at: '2026-12-01T10:00:00Z',
  ...more,
})

export const categories = {
  items: [
    { slug: 'design', name: 'Design' },
    { slug: 'programming', name: 'Programming' },
  ],
}

export const list = <T>(...items: T[]) => ({ items, next_cursor: null })

export const learner: Schemas['User'] = {
  id: 'u1',
  email: 'ada@example.com',
  display_name: 'Ada',
  role: 'learner',
}

export const session = (user = learner): Schemas['Session'] => ({
  access_token: `token-${user.id}`,
  expires_in: 900,
  user,
})

export const payment = (
  status: Schemas['Payment']['status'],
  failure_code: string | null = null,
): Schemas['Payment'] => ({ id: 'p1', status, failure_code })

export const order = (more: Partial<Schemas['Order']> = {}): Schemas['Order'] => ({
  id: 'o1',
  status: 'pending_payment',
  lines: [{ course_id: 'id-Go basics', title: 'Go basics', price: usd(4900) }],
  total: usd(4900),
  payment: null,
  created_at: '2026-12-24T10:00:00Z',
  expires_at: '2099-01-01T00:00:00Z',
  refundable_until: null,
  ...more,
})
