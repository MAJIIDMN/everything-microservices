import { ApiError } from '../api/errors'
import { count } from './format'

/** What an error of a button or a form means. A screen names the codes that it can say more about. */
export function explain(error: unknown, known: Record<string, string> = {}): string {
  if (!(error instanceof ApiError)) return 'Something went wrong. Load the page again.'
  const text = known[error.code]
  if (text) return text
  switch (error.code) {
    case 'network':
      return 'There was no answer. Check your connection and try again.'
    case 'forbidden':
      return 'You have no access to this.'
    case 'rate_limited':
      return `Too many attempts. Try again in ${wait(error.retryAfter ?? 60)}.`
    case 'service_unavailable':
      return `This does not work right now. Try again in ${wait(error.retryAfter ?? 60)}.`
  }
  return `Something went wrong on our side.${error.requestId ? ` Request id: ${error.requestId}` : ''}`
}

const wait = (seconds: number) =>
  seconds < 60 ? count(seconds, 'second') : count(Math.ceil(seconds / 60), 'minute')
