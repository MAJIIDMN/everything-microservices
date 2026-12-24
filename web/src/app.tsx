import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { RouteObject } from 'react-router'
import { RouterProvider, type RouterProviderProps } from 'react-router/dom'
import { ApiError } from './api/client'
import { Home } from './pages/home'
import { Layout } from './ui/layout'
import { Broken, NotFound } from './ui/messages'

export const routes: RouteObject[] = [
  {
    Component: Layout,
    ErrorBoundary: Broken,
    children: [
      { path: '/', Component: Home },
      { path: '*', Component: NotFound },
    ],
  },
]

export const newQueryClient = () =>
  new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 30_000,
        // Another try helps only when there was no answer or the server is in trouble.
        retry: (failures, error) =>
          failures < 2 && error instanceof ApiError && (error.status === 0 || error.status >= 500),
      },
    },
  })

export function App({ router, client }: { router: RouterProviderProps['router']; client: QueryClient }) {
  return (
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}
