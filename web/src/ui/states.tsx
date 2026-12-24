import type { ReactNode } from 'react'
import { ApiError } from '../api/errors'

/** Holds the place of what is loading. It appears after 200 ms, so a fast answer does not flicker. */
export function Loading({ what, lines = 3 }: { what: string; lines?: number }) {
  return (
    <div className="skeleton">
      <p className="hidden">Loading {what}</p>
      {Array.from({ length: lines }, (_, line) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: the lines are all the same
        <i key={line} style={{ width: `${[45, 90, 70][line % 3]}%` }} />
      ))}
    </div>
  )
}

/** Says what failed, why as far as we know, and offers another try. */
export function Failure({ what, error, onRetry }: { what: string; error: unknown; onRetry: () => void }) {
  const known = error instanceof ApiError ? error : undefined
  return (
    <div className="notice" role="alert">
      <p className="trouble">{what}</p>
      <p>
        {known?.status === 0
          ? 'There was no answer. Check your connection.'
          : 'Something went wrong on our side.'}
        {known?.retryAfter ? ` It may work again in ${known.retryAfter} seconds.` : ''}
      </p>
      {known?.requestId && <p className="soft">Request id: {known.requestId}</p>}
      <button type="button" className="button quiet" onClick={onRetry}>
        Try again
      </button>
    </div>
  )
}

export function Empty({ children, action }: { children: ReactNode; action?: ReactNode }) {
  return (
    <div className="notice">
      <p>{children}</p>
      {action}
    </div>
  )
}
