import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter } from 'react-router'
import type { Schemas } from '../api/client'
import { shareSession } from '../api/session'
import { App, loadAllPages, newQueryClient, routes } from '../app'
import { session } from './data'
import { answer, problem } from './server'

await loadAllPages() // as in the browser, a moment after the first page

/** Opens an address of the application, as a browser would. Without a user as a guest. */
export function open(path: string, user?: Schemas['User']) {
  shareSession(undefined)
  answer('refresh', user ? session(user) : problem(401, 'unauthenticated'))
  const router = createMemoryRouter(routes, { initialEntries: [path] })
  const client = newQueryClient()
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retry: false } })
  render(<App router={router} client={client} />)
  return {
    client,
    user: userEvent.setup(),
    at: () => router.state.location.pathname + router.state.location.search,
    goTo: (to: string) => router.navigate(to),
  }
}

export { screen, waitFor }
