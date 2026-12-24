import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createMemoryRouter } from 'react-router'
import { App, newQueryClient, routes } from '../app'

/** Opens an address of the application, as a browser would. */
export function open(path: string) {
  const router = createMemoryRouter(routes, { initialEntries: [path] })
  const client = newQueryClient()
  client.setDefaultOptions({ queries: { ...client.getDefaultOptions().queries, retry: false } })
  render(<App router={router} client={client} />)
  return { router, client, user: userEvent.setup(), at: () => router.state.location }
}

export { screen }
