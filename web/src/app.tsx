import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { type ComponentType, useEffect } from 'react'
import type { RouteObject } from 'react-router'
import { RouterProvider, type RouterProviderProps } from 'react-router/dom'
import { ApiError } from './api/errors'
import { forgetOnUserChange } from './api/queries'
import { getSession } from './api/session'
import { Layout } from './ui/layout'
import { LearnersOnly } from './ui/learners-only'
import { Broken, NoAccess, NotFound } from './ui/messages'
import { Loading } from './ui/states'

// Each file is loaded with the first page that needs it.
const signIn = () => import('./pages/sign-in')
const pages: [path: string, load: () => Promise<ComponentType>][] = [
  ['/', async () => (await import('./pages/home')).Home],
  ['/courses', async () => (await import('./pages/courses')).Courses],
  ['/courses/:slug', async () => (await import('./pages/course')).Course],
  ['/login', async () => (await signIn()).Login],
  ['/register', async () => (await signIn()).Register],
]
const learnersPages: typeof pages = [
  ['/cart', async () => (await import('./pages/cart')).Cart],
  ['/orders', async () => (await import('./pages/orders')).Orders],
  ['/orders/:id', async () => (await import('./pages/order')).OrderPage],
  ['/library', async () => (await import('./pages/library')).Library],
  ['/learn/:courseId', async () => (await import('./pages/learn')).Learn],
  ['/orders/:id/pay', async () => (await import('./pages/pay')).Pay],
]

/** Loads all pages, so that a later click works offline and also after a new version was installed,
 * which has other files. Without an answer the click itself tries again. */
export const loadAllPages = () => Promise.allSettled([...pages, ...learnersPages].map(([, load]) => load()))

const LoadingPage = () => <Loading what="the page" />

const route = ([path, load]: (typeof pages)[number]): RouteObject => ({
  path,
  lazy: async () => ({ Component: await load() }),
  HydrateFallback: LoadingPage, // when the visit starts here
})

export const routes: RouteObject[] = [
  {
    Component: Layout,
    ErrorBoundary: Broken,
    children: [
      ...pages.map(route),
      { Component: LearnersOnly, ErrorBoundary: NoAccess, children: learnersPages.map(route) },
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
