import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { useEffect } from 'react'
import type { RouteObject } from 'react-router'
import { RouterProvider, type RouterProviderProps } from 'react-router/dom'
import { ApiError } from './api/errors'
import { forgetOnUserChange } from './api/queries'
import { getSession } from './api/session'
import { Cart } from './pages/cart'
import { Course } from './pages/course'
import { Courses } from './pages/courses'
import { Home } from './pages/home'
import { Learn } from './pages/learn'
import { Library } from './pages/library'
import { OrderPage } from './pages/order'
import { Orders } from './pages/orders'
import { Pay } from './pages/pay'
import { Login, Register } from './pages/sign-in'
import { Layout } from './ui/layout'
import { LearnersOnly } from './ui/learners-only'
import { Broken, NoAccess, NotFound } from './ui/messages'

export const routes: RouteObject[] = [
  {
    Component: Layout,
    ErrorBoundary: Broken,
    children: [
      { path: '/', Component: Home },
      { path: '/courses', Component: Courses },
      { path: '/courses/:slug', Component: Course },
      { path: '/login', Component: Login },
      { path: '/register', Component: Register },
      {
        Component: LearnersOnly,
        ErrorBoundary: NoAccess,
        children: [
          { path: '/cart', Component: Cart },
          { path: '/orders', Component: Orders },
          { path: '/orders/:id', Component: OrderPage },
          { path: '/library', Component: Library },
          { path: '/learn/:courseId', Component: Learn },
          { path: '/orders/:id/pay', Component: Pay },
        ],
      },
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
  useEffect(() => forgetOnUserChange(client, () => getSession()?.user.id), [client])
  return (
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
}
