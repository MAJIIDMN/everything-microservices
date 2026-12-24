import { delay, HttpResponse, http } from 'msw'
import { setupServer } from 'msw/node'
import type { Schemas } from '../api/client'
import type { operations } from '../api/schema'

export const server = setupServer()

type Success<Op extends keyof operations> = operations[Op]['responses'] extends infer R
  ? { [Status in keyof R]: Status extends 200 | 201 | 202 ? Body<R[Status]> : never }[keyof R]
  : never
type Body<R> = R extends { content: { 'application/json': infer B } } ? B : never

const routes = {
  register: ['post', '/v1/auth/register'],
  login: ['post', '/v1/auth/login'],
  refresh: ['post', '/v1/auth/refresh'],
  logout: ['post', '/v1/auth/logout'],
  listCategories: ['get', '/v1/categories'],
  listCourses: ['get', '/v1/courses'],
  getCourse: ['get', '/v1/courses/:slug'],
  listReviews: ['get', '/v1/courses/:course_id/reviews'],
  createReview: ['post', '/v1/courses/:course_id/reviews'],
  getRecommendations: ['get', '/v1/recommendations'],
  getCart: ['get', '/v1/cart'],
  addToCart: ['put', '/v1/cart/items/:course_id'],
  removeFromCart: ['delete', '/v1/cart/items/:course_id'],
  listOrders: ['get', '/v1/orders'],
  createOrder: ['post', '/v1/orders'],
  getOrder: ['get', '/v1/orders/:order_id'],
  payOrder: ['post', '/v1/orders/:order_id/payment'],
  cancelOrder: ['post', '/v1/orders/:order_id/cancel'],
  refundOrder: ['post', '/v1/orders/:order_id/refund'],
  getLibrary: ['get', '/v1/library'],
  getOwnedCourse: ['get', '/v1/library/:course_id'],
  completeLesson: ['put', '/v1/library/:course_id/lessons/:lesson_id/completion'],
  reopenLesson: ['delete', '/v1/library/:course_id/lessons/:lesson_id/completion'],
} as const satisfies Partial<Record<keyof operations, readonly ['get' | 'post' | 'put' | 'delete', string]>>

type Operation = keyof typeof routes
type Answer<Op extends Operation> = Success<Op> | Response
type Answers<Op extends Operation> = Answer<Op> | ((request: Request) => Answer<Op> | Promise<Answer<Op>>)

/** Answers an operation of the contract. The body has to fit the generated types. Returns the calls. */
export function answer<Op extends Operation>(operation: Op, body: Answers<Op>): Request[] {
  const [method, path] = routes[operation]
  const calls: Request[] = []
  server.use(
    http[method](path, async ({ request }) => {
      calls.push(request.clone())
      const value = typeof body === 'function' ? await body(request) : body
      return value instanceof Response ? value.clone() : HttpResponse.json(value as object)
    }),
  )
  return calls
}

/** An error as the API sends it. */
export function problem(
  status: number,
  code: string,
  more: Partial<Schemas['Problem']> = {},
  headers: Record<string, string> = {},
): Response {
  const body = {
    type: 'about:blank',
    title: code,
    status,
    code,
    request_id: 'request-1',
    errors: [],
    ...more,
  }
  return HttpResponse.json(body, {
    status,
    headers: { 'Content-Type': 'application/problem+json', ...headers },
  })
}

export const never = () => delay('infinite') as Promise<never>
