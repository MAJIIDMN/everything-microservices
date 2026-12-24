import createClient from 'openapi-fetch'
import type { components, paths } from './schema'
import { sessionFetch } from './session'

export type Schemas = components['schemas']

export const api = createClient<paths>({ baseUrl: location.origin, fetch: sessionFetch })

/** An answer that is an error, or no answer at all. Screens decide on the code. */
export class ApiError extends Error {
  readonly code: string // of the contract, or "network"
  readonly status: number // 0 without an answer
  readonly requestId?: string
  readonly detail?: string
  readonly fields: Schemas['FieldError'][]
  readonly retryAfter?: number // seconds

  constructor(problem: Partial<Schemas['Problem']>, retryAfter?: number) {
    super(problem.title ?? 'No answer')
    this.code = problem.code ?? 'network'
    this.status = problem.status ?? 0
    this.requestId = problem.request_id
    this.detail = problem.detail
    this.fields = problem.errors ?? []
    this.retryAfter = retryAfter
  }
}

export const hasCode = (error: unknown, ...codes: string[]) =>
  error instanceof ApiError && codes.includes(error.code)

/** Waits for a call of `api` and returns its body, or throws an ApiError. */
export async function read<T>(call: Promise<{ data?: T; error?: unknown; response: Response }>): Promise<T> {
  const { data, error, response } = await call.catch(() => {
    throw new ApiError({})
  })
  if (response.ok) return data as T
  // Something in between, such as a gateway, may answer without a problem document.
  const problem = typeof error === 'object' && error !== null ? (error as Partial<Schemas['Problem']>) : {}
  throw new ApiError(
    {
      code: 'internal_error',
      status: response.status,
      request_id: response.headers.get('X-Request-Id') ?? undefined,
      ...problem,
    },
    Number(response.headers.get('Retry-After')) || undefined,
  )
}
