import type { ReactNode } from 'react'
import { Link, useRouteError } from 'react-router'
import { hasCode } from '../api/errors'
import { useTitle } from './title'

/** A whole page that says one thing. */
export function Message({ title, children }: { title: string; children: ReactNode }) {
  useTitle(title)
  return (
    <div className="message">
      <h1>{title}</h1>
      {children}
    </div>
  )
}

export const NotFound = () => (
  <Message title="There is nothing at this address">
    <p>The page may have moved, or the course is no longer for sale.</p>
    <Link className="button" to="/courses">
      Browse courses
    </Link>
  </Message>
)

/** Shown when a request is forbidden. Every other failure goes on to `Broken`. */
export function NoAccess() {
  const error = useRouteError()
  if (!hasCode(error, 'forbidden')) throw error
  return (
    <Message title="You have no access">
      <p>This needs a course that you own.</p>
      <Link className="button" to="/library">
        Open your library
      </Link>
    </Message>
  )
}

/** Shown when the code of a page fails. */
export const Broken = () => (
  <main>
    <Message title="This page stopped working">
      <p>Load it again. If it stops again, the fault is ours.</p>
      <button type="button" className="button" onClick={() => location.reload()}>
        Load the page again
      </button>
    </Message>
  </main>
)
